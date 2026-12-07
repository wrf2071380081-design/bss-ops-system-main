import test from 'node:test';
import assert from 'node:assert/strict';
import { alertModelLabel, alertModels, matchesAlert, type BoardAlert, type BoardQuery } from '../src/domain/alertBoard.ts';

const row = {
  kind: 'CHANNEL_ERROR', platform: '平台', channel: '渠道', model: 'legacy model label',
  models: [' beta-model ', 'alpha-model', 'beta-model', ''], users: ['username-only'], uid: null,
  latest: { total: 100, errors: 20, rpm: null, tpm: null, request_id: 'request' },
} as BoardAlert;

test('model display normalizes a complete collection without mutating the old model or latest metrics', () => {
  const before = structuredClone(row);
  assert.deepEqual(alertModels(row), ['alpha-model', 'beta-model']);
  assert.equal(alertModelLabel(row), 'alpha-model、beta-model');
  assert.deepEqual(row, before);
});

test('search matches every model without dropping the legacy label or changing aggregate metrics', () => {
  const before = structuredClone(row);
  for (const [q, expected] of [['alpha-model', true], ['BETA-MODEL', true], ['legacy model label', true], ['username-only', true], ['missing-model', false]] as const) {
    assert.equal(matchesAlert(row, { kind: 'CHANNEL_ERROR', q } as BoardQuery), expected, q);
  }
  assert.deepEqual(row, before);
});

test('legacy string-only alerts remain searchable when models is absent or empty', () => {
  for (const models of [undefined, []]) {
    assert.equal(matchesAlert({ ...row, models }, { kind: 'CHANNEL_ERROR', q: 'LEGACY MODEL' } as BoardQuery), true);
    assert.equal(alertModelLabel({ ...row, models }), 'legacy model label');
  }
  assert.equal(alertModelLabel({ ...row, models: [' ', ''], model: 'single legacy/model' }), 'single legacy/model');
  assert.equal(alertModelLabel({ ...row, models: [], model: '' }), '—');
});
