import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { createServer } from 'vite';

const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({ server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' });
let browser;
let page;
try {
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  page = await browser.newPage();
  page.setDefaultTimeout(30000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/api/internal/alert-board**', route => route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ code: 10000, message: '测试中未接入监控', data: null }) }));
  let peopleCalls = 0;
  let customerCalls = 0;
  let failPeople = false;
  await page.route('**/api/internal/workbench/people', route => {
    peopleCalls++;
    return route.fulfill({ status: failPeople ? 500 : 200, contentType: 'application/json', body: JSON.stringify({ code: failPeople ? 10000 : 0, message: failPeople ? '系统错误' : 'ok', data: { list: [{ id: 7, name: '真实员工甲' }, { id: 8, name: '真实员工乙' }] } }) });
  });
  await page.route('**/api/internal/customers?**', route => {
    customerCalls++;
    const url = new URL(route.request().url());
    const second = url.searchParams.get('page') === '2';
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data: { list: [{ id: second ? 82 : 81, subject_id: 91, legal_name: second ? '客户第二页' : '真实客户', owner_sales_operator_id: 7, owner_sales_name: '销售甲', status: 'ACTIVE' }], total: 21, page: second ? 2 : 1, size: 20 } }) });
  });
  await page.route('**/api/internal/standard-models?**', route => route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ code: 10000, message: '模型查询暂不可用', data: null }) }));
  await page.route('**/api/internal/customers/81', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data: { id: 81, legal_name: '真实客户', gateway_username: 'gateway-demo', owner_sales_name: '销售甲' } }) }));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  await page.getByRole('button',{name:'看板工具',exact:true}).click();
  await page.locator('.alert-board .el-switch').click();
  assert.equal(peopleCalls, 0);
  await page.getByRole('button',{name:'看板工具',exact:true}).click();
  await page.getByRole('button', { name: 'BSS 档案查询', exact: true }).click();
  const panel = page.getByRole('region', { name: 'BSS 档案查询', exact: true });
  await panel.getByText('真实员工甲', { exact: true }).waitFor();
  await panel.getByLabel('档案关键词').fill('乙');
  await panel.getByRole('button', { name: '查询', exact: true }).click();
  await panel.getByText('真实员工乙', { exact: true }).waitFor();
  assert.equal(await panel.getByText('真实员工甲', { exact: true }).count(), 0);
  await page.evaluate(() => {
    const globals = document.querySelector('#app').__vue_app__.config.globalProperties;
    globals.$pinia._s.get('permission').rebuild(['M12:V', 'M8:V'], []);
  });
  await panel.getByRole('tab', { name: '客户档案' }).click();
  await panel.getByText('真实客户', { exact: true }).waitFor();
  await panel.getByText('销售甲', { exact: true }).waitFor();
  await panel.getByRole('button', { name: '查看档案' }).click();
  await panel.getByText('gateway-demo', { exact: true }).waitFor();
  await panel.getByRole('button', { name: '下一页' }).click();
  await panel.getByText('客户第二页', { exact: true }).waitFor();
  assert.equal(await panel.getByText('gateway-demo', { exact: true }).count(), 0);
  assert.equal(customerCalls, 2);
  await panel.getByRole('tab', { name: '标准模型' }).click();
  await panel.getByRole('alert').waitFor();
  await panel.getByRole('tab', { name: '员工' }).click();
  await panel.getByText('真实员工甲', { exact: true }).waitFor();
  failPeople = true;
  await panel.getByRole('button', { name: '查询', exact: true }).click();
  await panel.getByRole('alert').waitFor();
  assert.equal(await panel.getByText('真实员工甲', { exact: true }).count(), 0);
  await page.evaluate(() => {
    const globals = document.querySelector('#app').__vue_app__.config.globalProperties;
    globals.$pinia._s.get('permission').rebuild(['M12:V'], []);
  });
  await panel.getByRole('tab', { name: '客户档案' }).click();
  await panel.getByText('当前账号没有客户查看权限', { exact: true }).waitFor();
  assert.equal(customerCalls, 2);
  await page.getByText('示例预览 ·', { exact: false }).waitFor();
  assert.deepEqual(errors, []);
  console.log('PASS: lazy real records, staff search, customer paging, errors clear stale rows, customer permission, preview isolation');
} catch (error) {
  if (page) { console.error('Page:', page.url()); console.error((await page.locator('body').innerText()).slice(0, 3000)); }
  throw error;
} finally {
  await browser?.close();
  await server.close();
}
