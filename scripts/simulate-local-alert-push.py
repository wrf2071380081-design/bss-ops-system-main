from pathlib import Path
from datetime import datetime, timedelta, timezone
import argparse
import csv
import hashlib
import json
import os
import re
import subprocess
import urllib.error
import urllib.parse
import urllib.request

parser = argparse.ArgumentParser(description='Push clearly marked simulation alerts into the current local BSS and retain them.')
parser.add_argument('--write-current-local-db', action='store_true', required=True)
args = parser.parse_args()
repo = Path(__file__).resolve().parents[1]
run_id = 'sim-local-' + datetime.now(timezone(timedelta(hours=8))).strftime('%Y%m%d-%H%M%S')
assert re.fullmatch(r'sim-local-[0-9-]+', run_id)
output = repo / '.deploy-tmp' / run_id
output.mkdir(parents=True, exist_ok=False)

def command(arguments):
    result = subprocess.run(arguments, capture_output=True)
    if result.returncode:
        raise RuntimeError('Local verification command failed: ' + arguments[0])
    return result.stdout

if os.name == 'nt':
    account = next(csv.reader(command(['whoami', '/user', '/fo', 'csv', '/nh']).decode(errors='replace').strip().splitlines()))
    command(['icacls', str(output), '/inheritance:r', '/grant:r', '*' + account[1] + ':(OI)(CI)(F)'])
pg = json.loads(command(['docker', 'inspect', 'model_bss_pg']))[0]
values = dict(item.split('=', 1) for item in pg['Config']['Env'])
sql = ['docker', 'exec', 'model_bss_pg', 'psql', '-X', '-v', 'ON_ERROR_STOP=1', '-U', values['POSTGRES_USER'], '-d', values['POSTGRES_DB'], '-Atc']

def query(statement):
    return command(sql + [statement]).decode().strip()

schema = query('SELECT version::text||dirty::text FROM schema_migrations')
assert schema in ['92false', '93false', '99false']
existing_incident = "incident_id IN (SELECT id FROM ops_alert_incident WHERE coalesce(snapshot->>'platform_id','') NOT LIKE '" + run_id + "%')"
filters = {
    'ops_alert_incident': "coalesce(snapshot->>'platform_id','') NOT LIKE '" + run_id + "%'",
    'ops_alert_observation': existing_incident,
    'ops_alert_timeline': existing_incident,
    'ops_owner_binding': "platform_id NOT LIKE '" + run_id + "%'",
    'ops_alert_group': "definition::text NOT LIKE '%" + run_id + "%'",
    'ops_alert_receipt': "source_event_id NOT LIKE '" + run_id + "%'",
    'ops_alert_source_incident': "source_incident_id NOT LIKE '" + run_id + "%'",
}

def original_fingerprint():
    return {table: query("SELECT count(*)::text||':'||md5(coalesce(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text)::text,'[]')) FROM " + table + ' t WHERE ' + condition) for table, condition in filters.items()}

before = original_fingerprint()
(output / 'before.dump').write_bytes(command(['docker', 'exec', 'model_bss_pg', 'pg_dump', '-Fc', '-U', values['POSTGRES_USER'], '-d', values['POSTGRES_DB']]))
private = dict(line.split('=', 1) for line in (repo / 'deploy/ops-alert-ingest/.env').read_text(encoding='utf-8').splitlines() if '=' in line)
integration_token = private['MODEL_BSS_OPS_ALERT_INGEST_TOKEN']
employee_token = None
receipts = []
scenarios = []
binding_count = 0
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def request(path, data=None, token=None, expected=200, key=None):
    headers = {'Content-Type': 'application/json'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    if key:
        headers['Idempotency-Key'] = hashlib.sha256(key.encode()).hexdigest()
    encoded = None if data is None else json.dumps(data, ensure_ascii=False).encode()
    call = urllib.request.Request('http://127.0.0.1:8080/api/' + path, data=encoded, headers=headers)
    try:
        with opener.open(call, timeout=20) as response:
            status, body = response.status, json.loads(response.read())
    except urllib.error.HTTPError as error:
        status, body = error.code, json.loads(error.read())
    assert status == expected, (path, status, body.get('message'))
    if status == 200:
        assert body['code'] == 0, (path, body.get('message'))
    return body.get('data')

def login():
    return request('internal/auth/login', {'login_id': 'smoke_admin', 'password': 'Test@1234'})['token']

def detail(identifier):
    return request('internal/ops-alerts/' + identifier, token=employee_token)

def action(identifier, state):
    row = detail(identifier)
    assert row['platform_id'].startswith(run_id)
    return request('internal/ops-alerts/' + identifier + '/actions', {'action': state, 'expected_revision': row['workflow_revision']}, employee_token, key=run_id + '-' + identifier + '-' + state)

def push(payload, outcome, status=200):
    result = request('integration/ops-alert-windows', payload, integration_token, status)
    record = {'payload': payload, 'http_status': status, 'result': result}
    with (output / 'pushes.jsonl').open('a', encoding='utf-8') as stream:
        stream.write(json.dumps(record, ensure_ascii=False) + '\n')
    receipts.append(record)
    if outcome:
        assert result['outcome'] == outcome, (outcome, result)
    return result

base = datetime.now(timezone.utc).replace(microsecond=0) - timedelta(minutes=30)
stamp = lambda value: value.isoformat()
models = ['doubao-seed-2-0-mini', 'moonshot-ai/kimi-k3.1-pro', 'gpt-6.1-terra', 'gemini-4-argon']
errors = ['请求失败', '限流', '上游超时', '鉴权失败', '上下文超限', '内容审核']
suppliers = ['网宿科技', 'OpenAI', 'Azure', '网易云', '京东云']
platform_names = ['Token Mall', 'tokenhub', 'Supertoken']

def payload(index, number, severity, users, source_id=None, end=None):
    seconds = 300 if index % 2 == 0 else 120
    first = base + timedelta(seconds=index * 8)
    time = end or first + timedelta(seconds=seconds * number)
    total = 20 + index * 7 + number * 9
    failures = max(1, int(total * (0.55 if severity == 'HIGH' else 0.16 if severity == 'MEDIUM' else 0.04)))
    return {
        'source_event_id': f'{run_id}-{index:03d}-window-{number}',
        'source_incident_id': source_id or f'{run_id}-event-{index:03d}',
        'signal': 'ALERT', 'severity': severity,
        'platform_id': f'{run_id}-platform-{index % 3}', 'platform_name': '【模拟联调】' + platform_names[index % 3],
        'channel_id': f'{run_id}-channel-{index:03d}', 'channel_name': f'【模拟联调】{suppliers[index % 5]}/渠道-{index:03d}',
        'supplier_name': '【模拟联调】' + suppliers[index % 5], 'model_name': models[index % 4], 'error_type_name': errors[index % 6],
        'window_type': 'ROLLING', 'window_seconds': seconds, 'window_end_at': stamp(time), 'first_triggered_at': stamp(first),
        'affected_users': users, 'metrics': {'total_requests': total, 'error_requests': failures}, 'thresholds': {'error_rate_percent': 5},
        'request_id': f'{run_id}-request-{index:03d}-{number}', 'error_preview': f'【模拟联调 {run_id}】status_code=500; {errors[index % 6]}; 窗口 {number + 1}，非生产故障',
    }

def recover(row, suffix):
    return {'source_event_id': run_id + '-recovery-' + suffix, 'source_incident_id': row['source_incident_id'], 'signal': 'RECOVERY', 'observed_at': stamp(datetime.fromisoformat(row['window_end_at']) + timedelta(seconds=1))}

try:
    employee_token = login()
    options = request('internal/ops-alert-owner-options', token=employee_token)['list']
    owners = [row for row in options if not re.search('test|smoke|测试', row['name'], re.I)] or options
    assert owners
    for index in range(31):
        severity = 'HIGH' if index < 16 else 'MEDIUM' if index < 24 else 'LOW'
        users = [{'external_user_id': f'{run_id}-uid-{index:03d}', 'username': f'模拟用户_{index:03d}'}]
        if index in [3, 4]:
            users.append({'external_user_id': f'{run_id}-uid-{index:03d}-extra', 'username': f'模拟用户_{index:03d}_乙'})
        if index != 2:
            for position, user in enumerate(users):
                owner = owners[(index + (position if index == 4 else 0)) % len(owners)]
                request('internal/ops-owner-bindings', {'platform_id': f'{run_id}-platform-{index % 3}', 'external_user_id': user['external_user_id'], 'ops_staff_id': owner['staff_id'], 'customer_profile_id': None, 'expected_revision': 0}, employee_token, key=run_id + '-binding-' + user['external_user_id'])
                binding_count += 1
        count = 4 if index == 0 else 1 + index % 4
        first = None
        for number in range(count):
            last = payload(index, number, severity, users)
            result = push(last, 'created' if number == 0 else 'updated')
            first = first or result['incident_id']
            assert result['incident_id'] == first
        if index == 0:
            push(last, 'duplicate')
            push({**last, 'error_preview': '【模拟联调】同一消息改内容，预期拒绝'}, None, 409)
            last = {**last, 'source_event_id': last['source_event_id'] + '-revision', 'source_revision': 2, 'error_preview': f'【模拟联调 {run_id}】同窗修订后错误摘要'}
            push(last, 'updated')
        if index in [5, 6, 7, 11]:
            action(first, 'ACCEPT')
        if index == 5:
            last = payload(index, count, severity, users)
            push(last, 'updated')
            count += 1
            assert detail(first)['sms_eligible'] is False
        if index in [8, 9, 12, 14, 15]:
            action(first, 'RESOLVE')
        if index in [10, 11, 12, 13, 14, 15]:
            recovery = recover(last, str(index))
            push(recovery, 'recovered')
            if index == 12:
                push(recovery, 'duplicate')
        if index == 13:
            action(first, 'RESOLVE')
        row = detail(first)
        assert row['observation_count'] == count
        assert row['pending_count'] == (0 if row['is_closed'] or severity != 'HIGH' else count)
        if index == 2:
            assert row['owner_staff_id'] is None
        if index == 3:
            assert row['owner_staff_id'] is not None
        scenarios.append({'case': index, 'id': first, 'source_incident_id': last['source_incident_id'], 'severity': severity, 'status': row['status'], 'recovery_status': row['recovery_status'], 'is_closed': row['is_closed'], 'observations': count, 'latest_message_id': last['source_event_id']})
        if index == 15:
            recurrence_source = f'{run_id}-event-015-recurrence'
            for extra in range(2):
                recurrence = payload(index, count + extra, severity, users, recurrence_source)
                result = push(recurrence, 'created' if extra == 0 else 'updated')
                recurring_id = result['incident_id']
            assert recurring_id != first and detail(recurring_id)['pending_count'] == 2
            scenarios.append({'case': '15-recurrence', 'id': recurring_id, 'source_incident_id': recurrence_source, 'severity': 'HIGH', 'status': 'OPEN', 'is_closed': False, 'observations': 2, 'latest_message_id': recurrence['source_event_id']})
        (output / 'progress.json').write_text(json.dumps(scenarios, ensure_ascii=False, indent=2), encoding='utf-8')
    board = request('internal/alert-board?' + urllib.parse.urlencode({'kind': 'CHANNEL_ERROR', 'q': run_id, 'size': 100}), token=employee_token)
    expected = {'active_high': 13, 'medium_low': 15, 'closed': 4}
    for field, count in expected.items():
        assert board['channel_stats'][field] == count, (field, board['channel_stats'])
    assert len(scenarios) == 32
    manifest = {'run_id': run_id, 'output': str(output), 'ui_url': 'http://localhost:5173/#/internal/alert-board', 'cases': scenarios, 'expected': expected, 'bindings_created': binding_count, 'push_requests': len(receipts), 'accepted_receipts': sum(item['http_status'] == 200 and item['result']['outcome'] != 'duplicate' for item in receipts), 'notifications_sent': False, 'data_retained': True}
    (output / 'manifest.json').write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding='utf-8')
    environment = dict(os.environ, ALERT_LOCAL_MANIFEST=str(output / 'manifest.json'))
    result = subprocess.run(['D:/CodingSoftware/nodejs/node.exe', 'tests/alert-board-retained.live.browser.mjs'], cwd=repo / 'model-pricing-web', env=environment, capture_output=True)
    (output / 'browser.log').write_bytes(result.stdout + result.stderr)
    assert result.returncode == 0, 'Inspect ' + str(output / 'browser.log')
    observation_count = int(query("SELECT count(*) FROM ops_alert_observation WHERE incident_id IN (SELECT id FROM ops_alert_incident WHERE snapshot->>'platform_id' LIKE '" + run_id + "%')"))
    mapping_count = int(query("SELECT count(*) FROM ops_alert_source_incident WHERE source_incident_id LIKE '" + run_id + "%'"))
    assert observation_count == sum(item['observations'] for item in scenarios) and mapping_count == 32
    assert original_fingerprint() == before, 'Pre-existing alert data changed; no automatic rollback performed'
    manifest.update({'passed': True, 'observations': observation_count, 'mappings': mapping_count, 'original_alert_data_unchanged': True, 'database_schema': int(schema.removesuffix('false')), 'browser_verified': True})
    (output / 'manifest.json').write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding='utf-8')
    print(json.dumps({'passed': True, 'run_id': run_id, 'incidents': 32, 'observations': observation_count, 'sections': expected, 'push_requests': len(receipts), 'output': str(output), 'data_retained': True, 'notifications_sent': False}, ensure_ascii=False))
finally:
    if employee_token:
        try:
            request('internal/auth/logout', {}, employee_token)
        except Exception:
            pass
