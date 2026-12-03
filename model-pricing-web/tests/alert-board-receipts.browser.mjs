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
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const fulfill = (route, data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ code: status === 200 ? 0 : 10000, message: status === 200 ? 'ok' : '测试读取失败', data }) });
  const empty = { total: 0, items: [], next_cursor: null };
  await page.route('**/api/internal/alert-board?**', route => fulfill(route, { as_of: new Date().toISOString(), source_watermark: null, data_status: 'empty', stats: { high: 0, low: 0, open: 0, handling: 0, resolved: 0 }, pinned: empty, others: empty, resolved: empty }));
  let calls = 0;
  let fail = false;
  await page.route('**/api/internal/ops-alert-receipts?**', route => {
    calls++;
    if (fail) { fail = false; return fulfill(route, null, 500); }
    const params = new URL(route.request().url()).searchParams;
    const filtered = params.get('source_event_id') === 'msg-filter';
    const second = params.get('cursor') === '20';
    return fulfill(route, { total: filtered ? 1 : 21, next_cursor: filtered || second ? null : '20', items: [{ source_id: 'monitor', source_event_id: filtered ? 'msg-filter' : second ? 'msg-last' : 'msg-first', received_at: '2026-12-02T10:00:00Z', outcome: 'created', incident_id: '123', observation_id: '456' }] });
  });
  await page.route('**/api/internal/ops-alerts/**', route => fulfill(route, null, 500));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  assert.equal(calls, 0);
  await page.getByRole('button', { name: '告警接收记录', exact: true }).click();
  const panel = page.getByRole('region', { name: '告警接收记录', exact: true });
  await panel.getByText('msg-first', { exact: true }).waitFor();
  await panel.getByRole('button', { name: '下一页', exact: true }).click();
  await panel.getByText('msg-last', { exact: true }).waitFor();
  await panel.getByLabel('消息 ID', { exact: true }).fill(' msg-filter ');
  await panel.getByRole('button', { name: '查询', exact: true }).click();
  await panel.getByText('msg-filter', { exact: true }).waitFor();
  assert.equal(await panel.getByRole('button', { name: '上一页', exact: true }).isDisabled(), true);
  fail = true;
  await panel.getByRole('button', { name: '刷新', exact: true }).click();
  await panel.getByRole('alert').waitFor();
  assert.equal(await panel.getByText('msg-filter', { exact: true }).count(), 0);
  await panel.getByRole('button', { name: '重试', exact: true }).click();
  await panel.getByText('msg-filter', { exact: true }).waitFor();
  await panel.getByRole('button', { name: '查看告警 123', exact: true }).click();
  await page.locator('.board-detail-drawer').getByRole('alert').waitFor();
  await page.getByRole('button', { name: '关闭告警详情', exact: true }).click();
  const before = calls;
  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  await page.locator('.alert-board .el-switch').click();
  await panel.waitFor({ state: 'hidden' });
  assert.equal(calls, before);
  assert.deepEqual(errors, []);
  console.log('PASS receipt UI: lazy query, filters, pagination, failure/retry, detail navigation and preview isolation');
} finally {
  await browser?.close();
  await server.close();
}
