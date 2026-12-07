import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { createServer } from 'vite';

const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({ server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' });
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  const page = await browser.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const row = {
    id: 'models-77', kind: 'CHANNEL_ERROR', severity: 'HIGH', platform: '平台甲', channel: '渠道甲',
    model: '旧模型展示名', models: ['alpha-model', 'beta-model', 'gamma-model'], error_type: '限流',
    window_seconds: 180, users: ['username-only'], uid: null, owner_name: '运营甲', owner_color: '#1e40af',
    status: 'OPEN', recovery_status: 'UNKNOWN', first_triggered_at: '2026-12-01T01:00:00Z',
    resolved_at: null, pending_count: 1, observation_count: 1, workflow_revision: 1,
    error_threshold: 10, rpm_threshold: null, tpm_threshold: null,
    latest: { id: '900', observed_at: '2026-12-01T01:06:00Z', total: 100, errors: 20, rpm: null, tpm: null, request_id: 'request-models', preview: 'upstream limited' },
    timeline: [],
  };
  const empty = { total: 0, items: [], next_cursor: null };
  const fulfill = (route, data) => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data }) });
  const searches = [];
  await page.route('**/api/internal/alert-board**', route => {
    const query = new URL(route.request().url()).searchParams.get('q') || '';
    searches.push(query);
    const visible = !query || [...row.models || [], row.model].some(model => model.toLowerCase().includes(query.toLowerCase()));
    return fulfill(route, {
      as_of: new Date().toISOString(), source_watermark: row.latest.observed_at, data_status: 'available',
      stats: { high: Number(visible), low: Number(visible), open: Number(visible), handling: 0, resolved: 0 },
      pinned: visible ? { total: 1, items: [row], next_cursor: null } : empty,
      others: visible ? { total: 1, items: [{ ...row, id: 'models-low', severity: 'MEDIUM' }], next_cursor: null } : empty, resolved: empty,
    });
  });
  await page.route('**/api/internal/ops-alerts/**', route => fulfill(route,
    /\/(observations|timeline)$/.test(new URL(route.request().url()).pathname) ? empty : row));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  const board = page.locator('.alert-board');
  const group = board.locator('[data-alert-id="models-77"]');
  await group.waitFor();
  for (const model of row.models) assert.ok((await group.innerText()).includes(model), `collapsed card must display ${model}`);
  assert.equal(await board.locator('.channel-group').count(), 1);
  assert.equal(await board.locator('.channel-kpi strong').first().innerText(), '1');
  assert.ok((await group.innerText()).includes('username-only'));
  assert.ok((await group.innerText()).includes('待接入'));
  assert.doesNotMatch(await group.innerText(), /\bUID\b|ID username-only/);
  await group.getByRole('button', { name: /展开报错组明细/ }).click();
  assert.equal(await group.locator('.group-observation').count(), 1);
  for (const model of row.models) assert.ok((await group.locator('.detail-meta').innerText()).includes(model));
  await group.getByRole('button', { name: '查看详情', exact: true }).click();
  const drawer = page.locator('.board-detail-drawer');
  await drawer.getByRole('heading', { name: '告警概览', exact: true }).waitFor();
  for (const selector of ['.drawer-head p', '.keybox code', '.detail-meta', '.detail-item:has(.detail-label:text-is("模型"))']) {
    for (const model of row.models) assert.ok((await drawer.locator(selector).innerText()).includes(model), `${selector} must include ${model}`);
  }
  assert.equal(await drawer.locator('.detail-observation').count(), 1);
  assert.doesNotMatch(await drawer.innerText(), /\bUID\b|ID username-only/);
  await drawer.getByRole('button', { name: '关闭告警详情', exact: true }).click();
  await drawer.waitFor({ state: 'hidden' });
  for (const query of ['alpha-model', 'BETA-MODEL', 'gamma-model', 'not-a-model']) {
    const response = page.waitForResponse(response => response.url().includes('/alert-board?') && new URL(response.url()).searchParams.get('q') === query);
    await board.getByRole('textbox', { name: '搜索告警', exact: true }).fill(query);
    await response;
    if (query === 'not-a-model') await group.waitFor({ state: 'hidden' });
    else {
      await group.waitFor();
      assert.equal(await board.locator('.channel-group').count(), 1);
      for (const model of row.models) assert.ok((await group.innerText()).includes(model));
    }
  }
  assert.ok(searches.includes('BETA-MODEL'));
  const matches = await page.evaluate(async fixture => {
    const { matchesAlert } = await import('/src/domain/alertBoard.ts');
    return ['alpha-model', 'BETA-MODEL', 'gamma-model', '旧模型展示名', 'not-a-model'].map(q => matchesAlert(fixture, { kind: 'CHANNEL_ERROR', q }));
  }, row);
  assert.deepEqual(matches, [true, true, true, true, false]);
  const modelCollection = [...row.models];
  for (const models of [undefined, []]) {
    row.models = models;
    await board.getByRole('textbox', { name: '搜索告警', exact: true }).fill('');
    await board.getByRole('button', { name: '刷新', exact: true }).click();
    await group.locator('.model-collection').getByText('旧模型展示名', { exact: true }).waitFor();
    assert.equal(await board.locator('.channel-group').count(), 1);
    await group.getByRole('button', { name: '查看详情', exact: true }).click();
    await drawer.getByRole('heading', { name: '告警概览', exact: true }).waitFor();
    assert.ok((await drawer.locator('.keybox code').innerText()).includes('旧模型展示名'));
    await drawer.getByRole('button', { name: '关闭告警详情', exact: true }).click();
    await drawer.waitFor({ state: 'hidden' });
  }
  row.models = modelCollection;
  const lowResponse = page.waitForResponse(response => response.url().includes('/alert-board?'));
  await board.getByRole('button', { name: '刷新', exact: true }).click();
  await lowResponse;
  await board.getByRole('navigation', { name: '渠道告警分类' }).getByRole('button', { name: /中 \/ 低等级告警/ }).click();
  const low = board.locator('[data-alert-id="models-low"]');
  await low.waitFor();
  for (const model of modelCollection) assert.ok((await low.locator('code.model').innerText()).includes(model));
  assert.equal(await low.getByRole('combobox').count(), 0);
  assert.deepEqual(errors, []);
  console.log('PASS: full model collection in one card, group basis/details, searchable models, unchanged observation count, no invented UID/supplier');
} finally {
  await browser?.close();
  await server.close();
}
