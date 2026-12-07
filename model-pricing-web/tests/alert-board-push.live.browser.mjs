import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { createServer } from 'vite';

const target = process.env.ALERT_E2E_API;
const integrationToken = process.env.ALERT_E2E_TOKEN;
const source = process.env.ALERT_E2E_SOURCE;
const output = process.env.ALERT_E2E_OUTPUT;
assert.ok(target?.startsWith('http://127.0.0.1:') && integrationToken && source === 'isolated-e2e-monitor' && output, 'Run through verify-alert-ingest-e2e.py, never against a business database');
process.env.VITE_AUTH_ENABLED = 'true';
process.env.VITE_MOCK_ENABLED = 'false';
process.env.VITE_API_BASE_URL = '/api';
const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
const server = await createServer({ server: { host: '127.0.0.1', port: 0, proxy: { '/api': { target, changeOrigin: true } } }, logLevel: 'error' });
let browser;
let page;
let employeeToken;
const results = [];
try {
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  page = await browser.newPage({ viewport: { width: 1600, height: 1050 } });
  page.setDefaultTimeout(20000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  async function request(path, data, token = employeeToken, status = 200, key) {
    const headers = { Authorization: `Bearer ${token}` };
    if (key) headers['Idempotency-Key'] = key;
    const response = await page.request.fetch(origin + '/api/' + path, { method: data === undefined ? 'GET' : 'POST', headers, ...(data === undefined ? {} : { data }) });
    const body = await response.json();
    assert.equal(response.status(), status, `${path}: ${JSON.stringify(body)}`);
    if (status === 200) assert.equal(body.code, 0);
    return body.data;
  }
  async function send(data, expected) {
    const receipt = await request('integration/ops-alert-windows', data, integrationToken);
    if (expected) assert.equal(receipt.outcome, expected);
    return receipt;
  }
  const detail = id => request(`internal/ops-alerts/${id}`);
  const board = () => request('internal/alert-board?kind=CHANNEL_ERROR');
  async function login() {
    await page.locator('#login-account, .board-tools-button').first().waitFor();
    if (await page.locator('#login-account').isVisible()) {
      await page.locator('#login-account').fill('smoke_admin');
      await page.locator('#login-password').fill('Test@1234');
      await page.getByRole('button', { name: '登录', exact: true }).click();
    }
    await page.getByRole('button', { name: '看板工具', exact: true }).waitFor();
    employeeToken = await page.evaluate(() => document.querySelector('#app').__vue_app__.config.globalProperties.$pinia._s.get('session').token);
    assert.ok(employeeToken);
  }
  await page.goto(origin + '/#/internal/alert-board');
  await login();
  const choices = await request('internal/ops-alert-owner-options');
  const owner = choices.list[0];
  assert.ok(owner);
  await request('internal/ops-owner-bindings', { platform_id: 'e2e-platform', external_user_id: '000001', ops_staff_id: owner.staff_id, customer_profile_id: null, expected_revision: 0 }, employeeToken, 200, 'e2e-binding');
  results.push('真实员工登录与真实归属登记');

  const anchor = Date.parse('2026-12-02T09:00:00Z');
  const stamp = seconds => new Date(anchor + seconds * 1000).toISOString();
  function window(number, severity = 'HIGH') {
    return { source_event_id: `e2e-${severity}-${number}`, source_incident_id: `e2e-${severity}-${number < 4 ? 'one' : 'two'}`, signal: 'ALERT', severity,
      platform_id: 'e2e-platform', platform_name: '全流程测试平台', channel_id: '189', channel_name: '全流程测试渠道', supplier_name: '告警侧测试供应商', model_name: '测试模型', error_type_name: '请求失败',
      window_type: 'ROLLING', window_seconds: 300, window_end_at: stamp(number * 300), first_triggered_at: stamp(0),
      affected_users: [{ external_user_id: '000001', username: '模拟用户' }], metrics: { total_requests: 11, error_requests: 1 }, thresholds: { error_rate_percent: 5 }, request_id: `req-e2e-${number}`, error_preview: `模拟窗口 ${number}` };
  }
  await request('integration/ops-alert-windows', window(0), 'invalid-token', 401);
  await request('integration/ops-alert-windows', { ...window(0), source_id: 'other-source' }, integrationToken, 403);
  const first = await send(window(0), 'created');
  assert.equal(first.source_incident_id, 'e2e-HIGH-one');
  const id = first.incident_id;
  assert.equal((await detail(id)).owner_staff_id, owner.staff_id);
  await send(window(1), 'updated');
  const last = window(2);
  assert.equal((await send(last, 'updated')).incident_id, id);
  await send(last, 'duplicate');
  await request('integration/ops-alert-windows', { ...last, error_preview: '错误的同ID改内容' }, integrationToken, 409);
  const revision = { ...last, source_event_id: 'e2e-HIGH-2-revision', source_revision: 2, metrics: { total_requests: 12, error_requests: 2 }, error_preview: '窗口修订后数据' };
  await send(revision, 'updated');
  let row = await detail(id);
  assert.equal(row.pending_count, 3);
  assert.equal(row.observation_count, 3);
  assert.equal(row.latest.total, 12);
  assert.equal(row.supplier_name, '告警侧测试供应商');
  assert.equal(row.sms_eligible, true);
  assert.equal((await board()).channel_stats.active_high, 1);
  results.push('真实HTTP推送入库、同组累计、重送幂等、冲突拒绝及同窗修订');

  const ui = page.locator('.alert-board');
  const navigation = ui.getByRole('navigation', { name: '渠道告警分类' });
  const card = key => ui.locator(`[data-alert-id="${key}"]`);
  async function refresh() {
    const waiting = page.waitForResponse(response => response.url().includes('/api/internal/alert-board?'));
    await ui.locator('.channel-filters').getByRole('button', { name: '刷新', exact: true }).click();
    assert.equal((await waiting).status(), 200);
  }
  await page.reload();
  await login();
  await refresh();
  await card(id).getByRole('combobox').waitFor();
  assert.equal(await card(id).getByRole('combobox').inputValue(), 'OPEN');
  await card(id).getByText(owner.name, { exact: true }).waitFor();
  await card(id).getByText('告警侧测试供应商', { exact: true }).waitFor();
  await card(id).getByRole('button', { name: /展开报错组明细/ }).click();
  await card(id).locator('.group-observation').nth(2).waitFor();
  assert.equal(await card(id).locator('.group-observation').count(), 3);
  await card(id).getByText('窗口修订后数据', { exact: true }).waitFor();
  await page.screenshot({ path: join(output, '01-ingested.png'), fullPage: true });
  results.push('真实前端展示指标、匹配负责人及数据库窗口历史');

  async function change(key, state, closes = false) {
    const response = page.waitForResponse(item => item.url().endsWith(`/ops-alerts/${key}/actions`));
    await card(key).getByRole('combobox').selectOption(state);
    assert.equal((await response).status(), 200);
    if (closes) await card(key).waitFor({ state: 'hidden' });
    else await card(key).locator(`select.state-${state.toLowerCase()}`).waitFor();
  }
  await change(id, 'HANDLING');
  const following = window(3);
  delete following.supplier_name;
  assert.equal((await send(following, 'updated')).incident_id, id);
  row = await detail(id);
  assert.equal(row.supplier_name, '告警侧测试供应商');
  assert.equal(row.status, 'HANDLING');
  assert.equal(row.pending_count, 4);
  assert.equal(row.sms_eligible, false);
  await change(id, 'RESOLVED');
  row = await detail(id);
  assert.equal(row.is_closed, false);
  assert.equal(row.pending_count, 4);
  assert.equal((await board()).channel_stats.waiting_recovery, 1);
  results.push('页面人工受理和处理完、处理中继续累计但不满足短信条件、未恢复不闭环');

  const recover = (suffix, seconds) => ({ source_event_id: `e2e-recovery-${suffix}`, source_incident_id: `e2e-HIGH-${suffix}`, signal: 'RECOVERY', observed_at: stamp(seconds) });
  const recovery = recover('one', 901);
  await send(recovery, 'recovered');
  await send(recovery, 'duplicate');
  row = await detail(id);
  assert.equal(row.is_closed, true);
  assert.equal(row.pending_count, 0);
  assert.equal(row.observation_count, 4);
  const timeline = await request(`internal/ops-alerts/${id}/timeline?size=100`);
  assert.ok(timeline.items.some(item => item.action.includes('受理告警')));
  assert.ok(timeline.items.some(item => item.action.includes('处理完')));
  assert.ok(timeline.items.some(item => item.action.includes('恢复')));
  await refresh();
  await navigation.getByRole('button', { name: /^已闭环/ }).click();
  await card(id).locator('.closed-pill').waitFor();
  assert.equal(await card(id).getByText('已恢复', { exact: true }).count(), 1);
  await page.screenshot({ path: join(output, '02-closed.png'), fullPage: true });
  results.push('真实恢复推送、重复恢复幂等、绿灯闭环和累计清零且历史保留');

  const second = await send(window(4), 'created');
  assert.notEqual(second.incident_id, id);
  row = await detail(second.incident_id);
  assert.equal(row.pending_count, 1);
  assert.equal(row.status, 'OPEN');
  await send(recover('two', 1201), 'recovered');
  assert.equal((await detail(second.incident_id)).is_closed, false);
  await refresh();
  await navigation.getByRole('button', { name: /^高渠道错误率告警/ }).click();
  await card(second.incident_id).getByRole('combobox').waitFor();
  await change(second.incident_id, 'RESOLVED', true);
  assert.equal((await detail(second.incident_id)).is_closed, true);
  results.push('同组闭环后新建一轮，以及先恢复后处理完的反向闭环');

  await send(window(5, 'MEDIUM'), 'created');
  await send(window(5, 'LOW'), 'created');
  const current = await board();
  assert.equal(current.channel_stats.closed, 2);
  assert.equal(current.channel_stats.medium_low, 2);
  assert.ok(current.others.items.every(item => item.pending_count === 0));
  await refresh();
  await navigation.getByRole('button', { name: /^中 \/ 低等级告警/ }).click();
  await ui.locator('.channel-low-table tbody tr').nth(1).waitFor();
  assert.equal(await ui.locator('.channel-low-table select').count(), 0);
  results.push('中低等级真实数据显示，且不进入人工办理和积压');

  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  await page.getByRole('button', { name: '告警接收记录', exact: true }).click();
  const receipts = page.getByRole('region', { name: '告警接收记录', exact: true });
  await receipts.getByText('e2e-recovery-two', { exact: true }).waitFor();
  assert.equal((await request('internal/ops-alert-receipts?size=100')).total, 10);
  await receipts.getByLabel('消息 ID', { exact: true }).fill('e2e-recovery-two');
  await receipts.getByRole('button', { name: '查询', exact: true }).click();
  await receipts.getByRole('button', { name: `查看告警 ${second.incident_id}`, exact: true }).waitFor();
  await receipts.getByRole('button', { name: `查看告警 ${second.incident_id}`, exact: true }).click();
  await page.locator('.board-detail-drawer').getByRole('heading', { name: '告警概览', exact: true }).waitFor();
  await page.locator('.board-detail-drawer').getByText('已闭环', { exact: true }).waitFor();
  await page.screenshot({ path: join(output, '03-receipt-detail.png'), fullPage: true });
  assert.deepEqual(errors, []);
  results.push('真实接收记录筛选和关联详情、完整时间线，无浏览器异常');
  await writeFile(join(output, 'result.json'), JSON.stringify({ passed: true, assertions: results, backend: 'current Docker API image', data_mode: 'real HTTP + isolated PostgreSQL; no API mocks', notifications_sent: false, remote_server_deployed: false }, null, 2));
  console.log('PASS full real-data pipeline: ' + results.length + ' scenario groups');
} catch (error) {
  if (page) await page.screenshot({ path: join(output, 'failure.png'), fullPage: true }).catch(() => {});
  throw error;
} finally {
  if (page && employeeToken) await page.request.post(`http://127.0.0.1:${server.httpServer.address().port}/api/internal/auth/logout`, { headers: { Authorization: `Bearer ${employeeToken}` } }).catch(() => {});
  await browser?.close();
  await server.close();
}
