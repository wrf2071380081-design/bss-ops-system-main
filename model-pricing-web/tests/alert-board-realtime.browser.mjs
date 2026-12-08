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
  await page.clock.install();
  await page.clock.pauseAt(new Date());
  const empty = { total: 0, items: [], next_cursor: null };
  const row = {
    id: '1', kind: 'CHANNEL_ERROR', severity: 'HIGH', platform: '测试平台', channel: '测试渠道',
    model: '模型', error_type: '限流', window_seconds: 300, users: ['用户'], uid: null,
    owner_name: '运营', owner_color: '#1e40af', status: 'OPEN', recovery_status: 'UNRECOVERED',
    first_triggered_at: '2026-12-08T02:00:00Z', resolved_at: null, pending_count: 1,
    workflow_revision: 1, observation_count: 1, error_threshold: 10, rpm_threshold: null, tpm_threshold: null,
    latest: { id: '1', observed_at: '2026-12-08T02:00:00Z', total: 10, errors: 8, rpm: null, tpm: null, request_id: 'request-1', preview: '首次窗口' },
    timeline: [],
  };
  const records = Array.from({ length: 75 }, (_, index) => ({
    id: String(index + 1), at: '2026-12-08T02:00:00Z', actor: '测试员工', action: `办理记录 ${index + 1}`,
  }));
  let failDetail = false;
  let detailRequests = 0;
  let boardRequests = 0;
  let heldDetail;
  let holdNextDetail = false;
  let signalHeld;
  let appendDuringHistoryPage = false;
  const fulfill = (route, data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ code: status === 200 ? 0 : 10000, message: '测试响应', data }) });
  await page.route('**/api/internal/alert-board**', route => {
    boardRequests++;
    const closed = row.status === 'RESOLVED' && row.recovery_status === 'RECOVERED';
    return fulfill(route, {
      as_of: new Date().toISOString(), source_watermark: row.latest.observed_at, data_status: 'available',
      stats: { high: 1, low: 0, open: Number(row.status === 'OPEN'), handling: Number(row.status === 'HANDLING'), resolved: Number(row.status === 'RESOLVED') },
      pinned: closed ? empty : { total: 1, items: [row], next_cursor: null }, others: empty,
      resolved: closed ? { total: 1, items: [row], next_cursor: null } : empty,
    });
  });
  await page.route('**/api/internal/ops-alerts/**', async route => {
    const url = new URL(route.request().url());
    if (url.pathname.endsWith('/observations')) return fulfill(route, empty);
    if (url.pathname.endsWith('/timeline')) {
      const offset = Number(url.searchParams.get('cursor') || 0);
      if (offset === 50 && appendDuringHistoryPage) {
        appendDuringHistoryPage = false;
        records.push({ id: '127', at: '2026-12-08T02:15:00Z', actor: '监控来源', action: '分页期间收到新窗口' });
      }
      const items = records.slice(offset, offset + 50);
      return fulfill(route, { total: records.length, items, next_cursor: offset + items.length < records.length ? String(offset + items.length) : null });
    }
    detailRequests++;
    if (holdNextDetail) {
      holdNextDetail = false;
      heldDetail = { route, snapshot: structuredClone(row) };
      signalHeld?.();
      return;
    }
    return fulfill(route, row, failDetail ? 503 : 200);
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  await page.locator('.channel-group').getByRole('button', { name: '查看详情', exact: true }).click();
  const drawer = page.locator('.board-detail-drawer');
  const field = label => drawer.locator('.detail-item').filter({ has: page.locator('.detail-label', { hasText: new RegExp(`^${label}$`) }) }).locator('.detail-value');
  await drawer.getByText('测试员工 · 办理记录 50', { exact: true }).waitFor();
  await drawer.getByRole('button', { name: '加载更多时间线', exact: true }).click();
  await drawer.getByText('测试员工 · 办理记录 75', { exact: true }).waitFor();
  await drawer.locator('.drawer-content').evaluate(element => { element.scrollTop = 350; });
  const scrollTop = await drawer.locator('.drawer-content').evaluate(element => element.scrollTop);
  row.status = 'HANDLING';
  row.workflow_revision++;
  records.push({ id: '76', at: '2026-12-08T02:05:00Z', actor: '另一位员工', action: '受理告警' });
  await page.clock.runFor(5000);
  await field('处理状态').getByText('处理中', { exact: true }).waitFor();
  await drawer.getByText('另一位员工 · 受理告警', { exact: true }).waitFor();
  assert.equal(await drawer.getByText('测试员工 · 办理记录 75', { exact: true }).count(), 1);
  assert.equal(await drawer.locator('.drawer-content').evaluate(element => element.scrollTop), scrollTop);
  assert.equal(await drawer.getByText('责任人受理，状态更新为「处理中」，联系供应商', { exact: true }).count(), 0);
  console.log('PASS: opened drawer receives external status and new timeline, retaining loaded records and scroll');

  row.status = 'RESOLVED';
  row.recovery_status = 'RECOVERED';
  row.resolved_at = '2026-12-08T02:10:00Z';
  row.workflow_revision++;
  row.latest = { ...row.latest, id: '2', preview: '后续窗口', observed_at: '2026-12-08T02:10:00Z' };
  records.push({ id: '77', at: '2026-12-08T02:10:00Z', actor: '监控来源', action: '收到恢复通知' });
  await page.clock.runFor(5000);
  await field('闭环状态').getByText('已闭环', { exact: true }).waitFor();
  await drawer.getByText('监控来源 · 收到恢复通知', { exact: true }).waitFor();
  await drawer.getByText('后续窗口', { exact: true }).waitFor();
  assert.equal(await drawer.locator('.timeline-item.pending').count(), 0);
  const beforeBoardRefresh = boardRequests;
  await Promise.all([page.waitForResponse(response => response.url().includes('/alert-board?')), page.clock.runFor(30000)]);
  assert.ok(boardRequests > beforeBoardRefresh, 'list must continue polling while the drawer is open');
  assert.equal(await field('闭环状态').innerText(), '已闭环');
  console.log('PASS: recovery completes closure without reopening; list also continues refreshing');

  failDetail = true;
  await page.clock.runFor(5000);
  await drawer.getByRole('alert').filter({ hasText: /自动刷新失败/ }).waitFor();
  assert.equal(await field('闭环状态').innerText(), '已闭环');
  assert.equal(await drawer.getByText('测试员工 · 办理记录 75', { exact: true }).count(), 1);
  failDetail = false;
  await page.clock.runFor(5000);
  await drawer.getByRole('alert').filter({ hasText: /自动刷新失败/ }).waitFor({ state: 'hidden' });
  console.log('PASS: refresh failure retains last good detail and recovers on the next tick');

  holdNextDetail = true;
  const heldStarted = new Promise(resolve => { signalHeld = resolve; });
  await page.clock.runFor(5000);
  await heldStarted;
  assert.ok(heldDetail);
  const beforePendingTick = detailRequests;
  await page.clock.runFor(10000);
  assert.equal(detailRequests, beforePendingTick, 'pending refresh must not overlap');
  await drawer.getByRole('button', { name: '关闭告警详情', exact: true }).click();
  await page.clock.runFor(300);
  await drawer.waitFor({ state: 'hidden' });
  await fulfill(heldDetail.route, heldDetail.snapshot);
  await page.clock.runFor(5000);
  assert.equal(detailRequests, beforePendingTick, 'closed drawer must stop detail polling');

  row.status = 'OPEN';
  row.recovery_status = 'UNRECOVERED';
  records.length = 0;
  records.push(...Array.from({ length: 125 }, (_, index) => ({ id: String(index + 1), at: '2026-12-08T02:00:00Z', actor: '测试员工', action: `办理记录 ${index + 1}` })));
  await page.reload();
  await page.locator('.channel-group').getByRole('button', { name: '查看详情', exact: true }).click();
  await drawer.getByText('测试员工 · 办理记录 50', { exact: true }).waitFor();
  records.push({ id: '126', at: '2026-12-08T02:12:00Z', actor: '监控来源', action: '旧历史尚未加载时收到新窗口' });
  await page.clock.runFor(5000);
  await drawer.getByText('监控来源 · 旧历史尚未加载时收到新窗口', { exact: true }).waitFor();
  assert.equal(await drawer.getByText('测试员工 · 办理记录 51', { exact: true }).count(), 0);
  appendDuringHistoryPage = true;
  await drawer.getByRole('button', { name: '加载更多时间线', exact: true }).click();
  await drawer.getByText('测试员工 · 办理记录 100', { exact: true }).waitFor();
  await page.clock.runFor(5000);
  await drawer.getByText('监控来源 · 分页期间收到新窗口', { exact: true }).waitFor();
  await drawer.getByRole('button', { name: '加载更多时间线', exact: true }).click();
  await drawer.getByText('测试员工 · 办理记录 125', { exact: true }).waitFor();
  assert.equal(await drawer.locator('.timeline-item:not(.pending)').count(), 127);
  assert.equal(await drawer.getByText('监控来源 · 分页期间收到新窗口', { exact: true }).count(), 1);
  const timelineText = await drawer.locator('.timeline-item:not(.pending) .timeline-text').allTextContents();
  assert.equal(timelineText[99], '测试员工 · 办理记录 100');
  assert.equal(timelineText[126], '监控来源 · 分页期间收到新窗口');
  console.log('PASS: newest events remain visible across unloaded history gaps, ordered and deduplicated');

  records.push(...Array.from({ length: 60 }, (_, index) => ({ id: String(index + 128), at: '2026-12-08T02:20:00Z', actor: '监控来源', action: `批量窗口 ${index + 1}` })));
  await page.clock.runFor(5000);
  await drawer.getByText('监控来源 · 批量窗口 60', { exact: true }).waitFor();
  assert.equal(await drawer.locator('.timeline-item:not(.pending)').count(), 187);
  assert.equal(await drawer.getByRole('button', { name: '加载更多时间线', exact: true }).count(), 0);
  console.log('PASS: more than one page of newly arrived events is fetched without losing earlier records');

  await page.evaluate(() => Object.defineProperty(document, 'hidden', { configurable: true, value: true }));
  const beforeHidden = detailRequests;
  await page.clock.runFor(15000);
  assert.equal(detailRequests, beforeHidden);
  row.status = 'HANDLING';
  await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, value: false }); document.dispatchEvent(new Event('visibilitychange')); });
  await field('处理状态').getByText('处理中', { exact: true }).waitFor();
  assert.equal(await drawer.locator('.timeline-item:not(.pending)').count(), 187);
  console.log('PASS: hidden page pauses requests and becoming visible immediately refreshes the open drawer');
  assert.deepEqual(errors, []);
  console.log('PASS: no overlapping refresh requests; close invalidates in-flight responses and stops detail polling');
} finally {
  await browser?.close();
  await server.close();
}
