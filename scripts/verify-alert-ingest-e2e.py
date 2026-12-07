from pathlib import Path
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.request

repo = Path(__file__).resolve().parents[1]
out = repo / '.deploy-tmp' / ('alert-e2e-' + time.strftime('%Y%m%d-%H%M%S'))
out.mkdir(parents=True, exist_ok=False)
database = 'bss_alert_test_e2e_' + secrets.token_hex(5)
container = 'bss-alert-e2e-' + secrets.token_hex(5)
created_database = False
created_container = False

def run(arguments, data=None):
    result = subprocess.run(arguments, input=data, capture_output=True)
    if result.returncode:
        raise RuntimeError('Local verification command failed: ' + arguments[0])
    return result.stdout

def info(name):
    return json.loads(run(['docker', 'inspect', name]))[0]

pg = info('model_bss_pg')
api = info('model_bss_api_latest')
pg_env = dict(value.split('=', 1) for value in pg['Config']['Env'] if '=' in value)
main = pg_env['POSTGRES_DB']
user = pg_env['POSTGRES_USER']
assert database.startswith('bss_alert_test_e2e_') and database != main
network = next(iter(pg['NetworkSettings']['Networks']))
sql = ['docker', 'exec', '-i', 'model_bss_pg', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', user, '-d']

def query(name, statement):
    return run(sql + [name, '-Atc', statement]).strip()

def fingerprint():
    tables = ['ops_owner_binding', 'ops_alert_incident', 'ops_alert_observation', 'ops_alert_timeline', 'ops_alert_group', 'ops_alert_receipt']
    if query(main, "SELECT to_regclass('ops_alert_source_incident') IS NOT NULL") == b't':
        tables.append('ops_alert_source_incident')
    return {table: query(main, "SELECT count(*)::text||':'||md5(coalesce(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text)::text,'[]')) FROM " + table + ' t').decode() for table in tables}

before = fingerprint()
assert query(main, 'SELECT version::text||dirty::text FROM schema_migrations') in [b'91false', b'92false', b'93false', b'99false']
token = secrets.token_urlsafe(48)
source = 'isolated-e2e-monitor'
configuration = {
    'server': {'host': '0.0.0.0', 'port': 8080, 'mode': 'release', 'timeout': '30s'},
    'db': {'host': 'model_bss_pg', 'port': 5432, 'user': user, 'password': pg_env['POSTGRES_PASSWORD'], 'dbname': database, 'sslmode': 'disable', 'timezone': 'Asia/Shanghai', 'max_open': 5, 'max_idle': 2},
    'redis': {'enable': False},
    'auth': {'token_secret': secrets.token_urlsafe(48), 'access_ttl': '12h', 'refresh_ttl': '24h', 'max_login_fail': 5, 'lock_duration': '15m'},
    'log': {'level': 'warn', 'format': 'json'},
    'worker': {'enable': False},
    'test_platform': {'enable': False, 'base_url': '', 'token': '', 'simulate': False},
    'docs': {'enable': False},
    'uploads': {'dir': '/tmp/e2e-uploads'},
}
config_file = out / 'config.json'
env_file = out / '.env'

try:
    assert query(main, "SELECT count(*) FROM pg_database WHERE datname='" + database + "'") == b'0'
    snapshot = run(['docker', 'exec', 'model_bss_pg', 'pg_dump', '-Fc', '-U', user, '-d', main])
    run(sql + [main, '-c', 'CREATE DATABASE ' + database])
    created_database = True
    run(['docker', 'exec', '-i', 'model_bss_pg', 'pg_restore', '-U', user, '-d', database], snapshot)
    if query(database, 'SELECT version FROM schema_migrations') == b'91':
        migration = (repo / 'model-pricing-backend/migrations/000098_ops_alert_source_incident.up.sql').read_text(encoding='utf-8')
        run(sql + [database, '-c', 'BEGIN;' + migration + 'UPDATE schema_migrations SET version=92;COMMIT;'])
    if query(database, 'SELECT version FROM schema_migrations') == b'92':
        migration = (repo / 'model-pricing-backend/migrations/000099_ops_alert_source_groups.up.sql').read_text(encoding='utf-8')
        run(sql + [database, '-c', 'BEGIN;' + migration + 'UPDATE schema_migrations SET version=93;COMMIT;'])
    run(sql + [database, '-c', 'TRUNCATE ops_alert_receipt,ops_alert_timeline,ops_alert_observation,ops_alert_incident,ops_alert_group,ops_owner_binding RESTART IDENTITY CASCADE'])
    config_file.write_text(json.dumps(configuration), encoding='utf-8')
    env_file.write_text('MODEL_BSS_CONFIG=/e2e/config.json\nMODEL_BSS_OPS_ALERT_SOURCE_ID=' + source + '\nMODEL_BSS_OPS_ALERT_INGEST_TOKEN=' + token + '\n', encoding='utf-8')
    if os.name == 'nt':
        import csv
        account = next(csv.reader(run(['whoami', '/user', '/fo', 'csv', '/nh']).decode(errors='replace').strip().splitlines()))
        for private_file in [config_file, env_file]:
            run(['icacls', str(private_file), '/inheritance:r', '/grant:r', '*' + account[1] + ':(F)'])
    else:
        config_file.chmod(0o600)
        env_file.chmod(0o600)
    run(['docker', 'run', '-d', '--pull', 'never', '--name', container, '--network', network, '-p', '127.0.0.1::8080', '--mount', f'type=bind,source={config_file},target=/e2e/config.json,readonly', '--env-file', str(env_file), os.environ.get('ALERT_E2E_IMAGE', api['Image'])])
    created_container = True
    stage = info(container)
    port = stage['NetworkSettings']['Ports']['8080/tcp'][0]['HostPort']
    target = 'http://127.0.0.1:' + port
    for attempt in range(60):
        try:
            with urllib.request.urlopen(target + '/healthz', timeout=2) as response:
                if response.status == 200:
                    break
        except Exception:
            time.sleep(1)
    else:
        raise RuntimeError('Isolated API did not become healthy')
    node = Path('D:/CodingSoftware/nodejs/node.exe')
    assert node.is_file(), 'Use the documented local Node runtime'
    environment = dict(os.environ, ALERT_E2E_API=target, ALERT_E2E_TOKEN=token, ALERT_E2E_SOURCE=source, ALERT_E2E_OUTPUT=str(out), GIT_CONFIG_COUNT='1', GIT_CONFIG_KEY_0='safe.directory', GIT_CONFIG_VALUE_0=repo.as_posix())
    result = subprocess.run([str(node), 'tests/alert-board-push.live.browser.mjs'], cwd=repo / 'model-pricing-web', env=environment, capture_output=True)
    (out / 'browser.log').write_bytes(result.stdout + result.stderr)
    if result.returncode:
        raise RuntimeError('Browser flow failed; inspect ' + str(out / 'browser.log'))
    assertions = json.loads((out / 'result.json').read_text(encoding='utf-8'))
    assert assertions['passed']
    assert query(database, 'SELECT count(*) FROM ops_alert_incident') == b'4'
    assert query(database, 'SELECT count(*) FROM ops_alert_observation') == b'7'
    assert query(database, 'SELECT count(*) FROM ops_alert_receipt') == b'10'
    assert query(database, 'SELECT count(*) FROM ops_owner_binding') == b'1'
    assert query(database, 'SELECT count(*) FROM ops_alert_source_incident') == b'4'
    assert query(database, "SELECT count(*) FROM ops_alert_incident WHERE severity='HIGH' AND status='RESOLVED' AND recovery_status='RECOVERED' AND pending_count=0") == b'2'
    assertions['database_verified'] = True
    (out / 'result.json').write_text(json.dumps(assertions, ensure_ascii=False, indent=2), encoding='utf-8')
    print(result.stdout.decode(errors='replace').strip())
    print('PASS direct database verification: four incidents, seven windows, ten receipts, owner binding, both high rounds closed')
finally:
    if created_container:
        run(['docker', 'rm', '-f', container])
    if created_database:
        assert database.startswith('bss_alert_test_e2e_') and database != main
        run(sql + [main, '-c', 'DROP DATABASE ' + database + ' WITH (FORCE)'])
    for private_file in [config_file, env_file]:
        if private_file.exists():
            private_file.unlink()
    assert fingerprint() == before, 'Main alert data changed during isolated verification'
    assert info('model_bss_api_latest')['Id'] == api['Id']
    assert info('model_bss_pg')['Id'] == pg['Id']
    print('PASS cleanup: main business data and running services unchanged; temporary credentials removed')
