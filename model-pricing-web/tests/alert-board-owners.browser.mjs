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
  const page = await browser.newPage({ viewport: { width: 1500, height: 1050 } });
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const fulfill = (route, data) => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data }) });
  const bindings = [];
  const empty = { total: 0, items: [], next_cursor: null };
  const row = { row_no: 2, platform_id: 'platform', external_user_id: '000123', ops_staff_id: '7', owner_name: '运营甲', customer_profile_id: '81', ownership_customer_id: 'customer-81', customer_name: '客户甲', expected_revision: 0, action: 'CREATE', errors: [] };
  let previewFails = true;
  let confirmed = 0;
  const saved = [];
  await page.route('**/api/internal/alert-board?**', route => fulfill(route, { as_of: new Date().toISOString(), source_watermark: null, data_status: 'empty', stats: { high: 0, low: 0, open: 0, handling: 0, resolved: 0 }, pinned: empty, others: empty, resolved: empty }));
  await page.route('**/api/internal/ops-alert-owner-options', route => fulfill(route, { list: [{ staff_id: '7', name: '运营甲' }], customers: [{ customer_profile_id: '81', name: '客户甲' }] }));
  await page.route('**/api/internal/ops-owner-bindings**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/template') || path.endsWith('/export')) return route.fulfill({ contentType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', body: Buffer.from('workbook-download-fixture') });
    if (path.endsWith('/preview')) {
      assert.match(route.request().headers()['content-type'], /multipart\/form-data; boundary=/);
      assert.match(route.request().postDataBuffer().toString(), /filename="bindings.xlsx"/);
      return fulfill(route, { rows: [{ ...row, errors: previewFails ? ['运营员工不存在或已停用'] : [] }], total: 1, valid_count: Number(!previewFails), error_count: Number(previewFails), create_count: Number(!previewFails), update_count: 0, unchanged_count: 0, applied: false });
    }
    if (path.endsWith('/confirm')) {
      confirmed++;
      assert.equal(route.request().postDataJSON().rows[0].external_user_id, '000123');
      assert.ok(route.request().headers()['idempotency-key']);
      bindings.push({ id: '1', ...row, revision: 1 });
      return fulfill(route, { rows: [row], total: 1, valid_count: 1, error_count: 0, create_count: 1, update_count: 0, unchanged_count: 0, applied: true });
    }
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON();
      saved.push(input);
      assert.equal(input.ownership_customer_id, input.id ? 'customer-81' : undefined);
      assert.equal(input.customer_name, '客户甲');
      assert.equal(input.ops_staff_id, '7');
      return fulfill(route, { id: '2', ...input, revision: 1 });
    }
    return fulfill(route, { total: bindings.length, items: bindings, next_cursor: null });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  await page.getByRole('button', { name: '看板工具', exact: true }).waitFor();
  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  await page.getByRole('button', { name: '用户运营归属', exact: true }).click();
  const panel = page.getByRole('region', { name: '用户运营归属', exact: true });
  await panel.getByRole('button', { name: '新增归属', exact: true }).waitFor();
  await panel.getByRole('button', { name: '导入 Excel', exact: true }).waitFor();
  const editor = page.getByRole('form', { name: '归属编辑', exact: true });
  assert.equal(await editor.isVisible(), false);
  await panel.getByRole('button', { name: '新增归属', exact: true }).click();
  await editor.getByLabel('责任人', { exact: true }).locator('option').nth(1).waitFor({ state: 'attached' });
  await editor.getByRole('combobox', { name: '归属平台', exact: true }).fill('platform');
  await page.getByRole('option', { name: 'platform', exact: true }).click();
  await editor.getByLabel('用户名称', { exact: true }).fill(' CaiH_ShuJiao ');
  await editor.getByLabel('责任人', { exact: true }).selectOption('7');
  await editor.getByLabel('客户名称', { exact: true }).fill('客户甲');
  const usernameSaved = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/ops-owner-bindings'));
  await editor.getByRole('button', { name: '新增归属', exact: true }).click();
  assert.equal((await usernameSaved).status(), 200);
  assert.equal(saved[0].username, 'CaiH_ShuJiao');
  assert.equal(saved[0].external_user_id, undefined);
  await editor.waitFor({ state: 'hidden' });
  const downloading = page.waitForEvent('download');
  await panel.getByRole('button', { name: '下载 Excel 模板', exact: true }).click();
  assert.equal((await downloading).suggestedFilename(), '用户运营归属模板.xlsx');
  const file = { name: 'bindings.xlsx', mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', buffer: Buffer.from('upload-fixture') };
  await panel.getByLabel('选择归属 Excel').setInputFiles(file);
  const preview = panel.getByRole('region', { name: 'Excel 导入预览', exact: true });
  await preview.getByText('运营员工不存在或已停用', { exact: true }).waitFor();
  assert.equal(await preview.getByRole('button', { name: '确认导入' }).isDisabled(), true);
  assert.equal(confirmed, 0);
  previewFails = false;
  await panel.getByLabel('选择归属 Excel').setInputFiles(file);
  await preview.getByText('导入预览（尚未保存）', { exact: true }).waitFor();
  await page.waitForFunction(() => !document.querySelector('.import-preview button')?.disabled);
  assert.equal(confirmed, 0);
  await preview.getByRole('button', { name: '确认导入' }).click();
  await preview.getByText('导入完成', { exact: true }).waitFor();
  assert.equal(confirmed, 1);
  await panel.locator('.owner-table:not(.preview-table) td').getByText('000123（旧 UID）', { exact: true }).waitFor();
  await panel.locator('.owner-table:not(.preview-table)').getByText('客户甲', { exact: true }).waitFor();
  await panel.getByRole('button', { name: '编辑', exact: true }).click();
  await editor.getByLabel('备注', { exact: true }).fill('保留旧 UID');
  const uidSaved = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/ops-owner-bindings'));
  await editor.getByRole('button', { name: '保存修改', exact: true }).click();
  assert.equal((await uidSaved).status(), 200);
  assert.equal(saved[1].external_user_id, '000123');
  assert.equal(saved[1].id, '1');
  assert.equal(saved[1].expected_revision, 1);
  assert.equal(Object.hasOwn(saved[1], 'revision'), false);
  await editor.waitFor({ state: 'hidden' });
  for (const role of ['LEADER', 'OPS_ADMIN', 'STAFF', 'AUDIT_READONLY', 'PLATFORM_ADMIN']) {
    await page.evaluate(role => {
      const session = document.querySelector('#app').__vue_app__.config.globalProperties.$pinia._s.get('session');
      session.user = { ...session.user, roleCodes: [role] };
    }, role);
    assert.equal(await panel.getByRole('button', { name: '新增归属', exact: true }).isVisible(), true);
    assert.equal(await panel.getByRole('button', { name: '编辑', exact: true }).isVisible(), true);
    assert.equal(await panel.getByRole('button', { name: '删除', exact: true }).isVisible(), true);
    assert.equal(await panel.getByRole('button', { name: '导入 Excel', exact: true }).isVisible(), true);
  }
  assert.deepEqual(errors, []);
  console.log('PASS owners: board tool entry; all employee roles retain CRUD/import controls; Excel validation, free-text customer and legacy UID edits preserved');
} finally {
  if (browser) await browser.close();
  await server.close();
}
