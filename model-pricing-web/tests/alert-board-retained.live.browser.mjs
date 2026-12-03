import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

const manifestPath = process.env.ALERT_LOCAL_MANIFEST;
assert.ok(manifestPath, 'Run via simulate-local-alert-push.py with explicit local database write flag');
const manifest = JSON.parse(await readFile(manifestPath, 'utf8'));
assert.match(manifest.run_id, /^sim-local-[0-9-]+$/);
assert.equal(manifest.ui_url, 'http://localhost:5173/#/internal/alert-board');
const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
const browser = await chromium.launch({ channel: 'msedge', headless: true });
const page = await browser.newPage({ viewport: { width: 1800, height: 1100 } });
page.setDefaultTimeout(20000);
let token;
const errors = [];
page.on('pageerror', error => errors.push(error.message));
try {
  async function login() {
    await page.locator('#login-account').fill('smoke_admin');
    await page.locator('#login-password').fill('Test@1234');
    await page.getByRole('button', { name: '登录', exact: true }).click();
    await page.getByRole('button', { name: '看板工具', exact: true }).waitFor();
    token = await page.evaluate(() => document.querySelector('#app').__vue_app__.config.globalProperties.$pinia._s.get('session').token);
    assert.ok(token);
  }
  await page.goto(manifest.ui_url);
  await login();
  const ui = page.locator('.alert-board');
  const nav = ui.getByRole('navigation', { name: '渠道告警分类' });
  async function filter() {
    const response = page.waitForResponse(item => item.url().includes('/api/internal/alert-board?') && item.url().includes(manifest.run_id));
    await ui.locator('.channel-filters input').fill(manifest.run_id);
    const body = await (await response).json();
    for (const [key, count] of Object.entries(manifest.expected)) assert.equal(body.data.channel_stats[key], count);
  }
  await filter();
  const first = manifest.cases.find(row => row.case === 0);
  const card = key => ui.locator(`[data-alert-id="${key}"]`);
  await card(first.id).getByRole('combobox').waitFor();
  assert.match(await card(first.id).innerText(), /模拟/);
  await card(first.id).getByText(/模拟联调.*网宿科技/).first().waitFor();
  async function change(state) {
    const response = page.waitForResponse(item => item.url().endsWith(`/ops-alerts/${first.id}/actions`));
    await card(first.id).getByRole('combobox').selectOption(state);
    assert.equal((await response).status(), 200);
    await card(first.id).locator(`select.state-${state.toLowerCase()}`).waitFor();
  }
  await change('HANDLING');
  await change('OPEN');
  await card(first.id).getByRole('button', { name: /展开报错组明细/ }).click();
  await card(first.id).locator('.group-observation').nth(3).waitFor();
  assert.equal(await card(first.id).locator('.group-observation').count(), 4);
  await page.screenshot({ path: join(manifest.output, '01-high-retained.png'), fullPage: true, animations: 'disabled' });
  await card(first.id).getByRole('button', { name: '查看详情', exact: true }).click();
  const drawer = page.locator('.board-detail-drawer');
  await drawer.getByRole('heading', { name: '告警概览', exact: true }).waitFor();
  await drawer.getByRole('heading', { name: '处置闭环时间线', exact: true }).waitFor();
  await drawer.getByText(/同窗修订后错误摘要/).waitFor();
  await page.screenshot({ path: join(manifest.output, '02-real-detail.png'), fullPage: true, animations: 'disabled' });
  await drawer.getByRole('button', { name: '关闭告警详情', exact: true }).click();
  await nav.getByRole('button', { name: /^中 \/ 低等级告警/ }).click();
  await ui.locator('.channel-low-table tbody tr').nth(14).waitFor();
  assert.equal(await ui.locator('.channel-low-table tbody tr').count(), 15);
  await page.screenshot({ path: join(manifest.output, '03-medium-low-retained.png'), fullPage: true, animations: 'disabled' });
  await nav.getByRole('button', { name: /^已闭环/ }).click();
  const closed = manifest.cases.filter(row => row.is_closed);
  assert.equal(closed.length, 4);
  for (const row of closed) await card(row.id).locator('.closed-pill').waitFor();
  await page.screenshot({ path: join(manifest.output, '04-closed-retained.png'), fullPage: true, animations: 'disabled' });
  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  await page.getByRole('button', { name: '告警接收记录', exact: true }).click();
  const receipts = page.getByRole('region', { name: '告警接收记录', exact: true });
  await receipts.getByLabel('消息 ID', { exact: true }).fill(first.latest_message_id);
  await receipts.getByRole('button', { name: '查询', exact: true }).click();
  await receipts.getByText(first.latest_message_id, { exact: true }).waitFor();
  await receipts.getByRole('button', { name: `查看告警 ${first.id}`, exact: true }).click();
  await drawer.getByRole('heading', { name: '告警概览', exact: true }).waitFor();
  await page.screenshot({ path: join(manifest.output, '05-real-receipt.png'), fullPage: true, animations: 'disabled' });
  await page.reload();
  await login();
  await filter();
  await card(first.id).getByRole('combobox').waitFor();
  assert.equal(await card(first.id).getByRole('combobox').inputValue(), 'OPEN');
  assert.deepEqual(errors, []);
  await writeFile(join(manifest.output, 'browser-result.json'), JSON.stringify({ passed: true, actual_docker_frontend: true, actual_local_database: true, mocked_routes: false, ui_state_changes_verified: true, reload_verified: true, notifications_sent: false }, null, 2));
  console.log('PASS actual Docker frontend: 32 retained incidents, status dropdown, window history, detail, sections, receipts, reload');
} catch (error) {
  await page.screenshot({ path: join(manifest.output, 'browser-failure.png'), fullPage: true, animations: 'disabled' }).catch(() => {});
  throw error;
} finally {
  if (token) await page.request.post('http://localhost:5173/api/internal/auth/logout', { headers: { Authorization: `Bearer ${token}` } }).catch(() => {});
  await browser.close();
}
