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
  page.setDefaultTimeout(30000);
  const errors = [];
  let recordRequests = 0;
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/api/internal/alert-board**', route => route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ code: 10000, message: '测试中未接入监控', data: null }) }));
  await page.route(/\/api\/internal\/(workbench\/people|customers|standard-models)(\?|\/|$)/, route => {
    recordRequests++;
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data: { list: [], total: 0 } }) });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  const tools = page.getByRole('button', { name: '看板工具', exact: true });
  await tools.click();
  assert.equal(await page.getByRole('button', { name: 'BSS 档案查询', exact: true }).count(), 0, '看板工具不应显示 BSS 档案查询入口');
  assert.equal(await page.getByRole('region', { name: 'BSS 档案查询', exact: true }).count(), 0);
  await page.getByRole('button', { name: '用户运营归属', exact: true }).waitFor();
  await page.getByRole('button', { name: '告警接收记录', exact: true }).waitFor();
  await page.locator('.alert-board .el-switch').click();
  await page.getByText('示例预览 · 不写入数据库', { exact: true }).waitFor();
  await tools.click();
  assert.equal(await page.getByRole('button', { name: 'BSS 档案查询', exact: true }).count(), 0);
  assert.equal(await page.getByRole('region', { name: 'BSS 档案查询', exact: true }).count(), 0);
  await page.locator('.alert-board .el-switch').click();
  await tools.click();
  await page.getByRole('button', { name: '用户运营归属', exact: true }).waitFor();
  await page.getByRole('button', { name: '告警接收记录', exact: true }).waitFor();
  assert.equal(recordRequests, 0, '切换看板模式不应请求已移除面板的档案数据');
  assert.deepEqual(errors, []);
  console.log('PASS: records entry and panel removed in real/preview modes; ownership and receipts tools retained');
} finally {
  await browser?.close();
  await server.close();
}
