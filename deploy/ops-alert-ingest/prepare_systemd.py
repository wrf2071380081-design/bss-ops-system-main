from pathlib import Path
import csv
import os
import secrets
import subprocess
import configparser

folder = Path(__file__).resolve().parent
target = folder / 'systemd' / '.env'
example = folder / 'systemd' / 'ops-alert-ingest.env.example'
dropin = folder / 'systemd' / 'model-bss.service.d' / 'ops-alert-ingest.conf'

configuration = configparser.ConfigParser(interpolation=None)
configuration.read(dropin, encoding='utf-8')
assert configuration.sections() == ['Service']
assert dict(configuration['Service']) == {'environmentfile': '/app/model_bss/configs/ops-alert-ingest.env'}
assert example.read_text(encoding='utf-8').splitlines() == [
    'MODEL_BSS_OPS_ALERT_SOURCE_ID=wecom-channel-alerts',
    'MODEL_BSS_OPS_ALERT_INGEST_TOKEN=',
]

if not target.exists():
    descriptor = os.open(target, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    with os.fdopen(descriptor, 'w', encoding='utf-8', newline='\n') as stream:
        stream.write('MODEL_BSS_OPS_ALERT_SOURCE_ID=wecom-channel-alerts\n')
        stream.write('MODEL_BSS_OPS_ALERT_INGEST_TOKEN=' + secrets.token_urlsafe(48) + '\n')

if os.name == 'nt':
    account = next(csv.reader(subprocess.check_output(['whoami', '/user', '/fo', 'csv', '/nh']).decode(errors='replace').strip().splitlines()))
    result = subprocess.run(['icacls', str(target), '/inheritance:r', '/grant:r', '*' + account[1] + ':(F)'], capture_output=True)
    assert result.returncode == 0, 'Credential file ACL validation failed'
else:
    target.chmod(0o600)

values = dict(line.split('=', 1) for line in target.read_text(encoding='utf-8').splitlines())
assert set(values) == {'MODEL_BSS_OPS_ALERT_SOURCE_ID', 'MODEL_BSS_OPS_ALERT_INGEST_TOKEN'}
assert values['MODEL_BSS_OPS_ALERT_SOURCE_ID'] == 'wecom-channel-alerts'
token = values['MODEL_BSS_OPS_ALERT_INGEST_TOKEN']
assert len(token) >= 32 and all(character.isalnum() or character in '-_' for character in token)
local = folder / '.env'
if local.exists():
    local_values = dict(line.split('=', 1) for line in local.read_text(encoding='utf-8').splitlines())
    assert token != local_values.get('MODEL_BSS_OPS_ALERT_INGEST_TOKEN'), 'Server credential must differ from local Docker credential'

repo = folder.parents[1]
ignored = subprocess.run(['git', '-c', 'safe.directory=' + repo.as_posix(), '-C', str(repo), 'check-ignore', '--quiet', str(target)], capture_output=True)
assert ignored.returncode == 0, 'Credential file must remain git ignored'
print('PASS: systemd drop-in and environment template validated')
print('PASS: independent private credential prepared; repeated runs preserve the existing credential')
print('Local preparation only: no SSH, upload, database migration or service restart performed')
