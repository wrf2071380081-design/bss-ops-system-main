import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { createServer } from 'vite';

const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({
  server: { host: '127.0.0.1', port: 0 }, logLevel: 'error',
  plugins: [{
    name: 'ownership-test-entry',
    resolveId(source) { if (source === '/ownership-test-entry.js') return '\0ownership-test-entry'; },
    load(id) {
      if (id !== '\0ownership-test-entry') return;
      return `import { createApp } from 'vue';
        import { createPinia } from 'pinia';
        import ElementPlus from 'element-plus';
        import 'element-plus/dist/index.css';
        import Owners from '/src/views/internal/alerts/AlertBoardOwners.vue';
        import { useSessionStore } from '/src/stores/session';
        const app = createApp(Owners); const pinia = createPinia(); app.use(pinia); app.use(ElementPlus);
        const session = useSessionStore(); session.portal = 'internal'; session.token = 'staff-token';
        session.user = { id: 'viewer', name: '普通员工', roleCodes: ['STAFF'] };
        app.mount('#app');`;
    },
  }],
});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  const page = await browser.newPage({ viewport: { width: 1500, height: 1100 } });
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const contactIdentityWrites = [];
  page.on('request', request => {
    if (request.method() !== 'GET' && /\/api\//.test(request.url()) && !/\/ops-owner-bindings(?:\/|$)/.test(new URL(request.url()).pathname)) contactIdentityWrites.push(request.url());
  });
  const fulfill = (route, data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ code: status === 200 ? 0 : 10000, message: '保存冲突', data }) });
  const records = [
    { id: 'record-one', platform_id: 'source-platform', username: 'Exact_User', external_user_id: 'username:Exact_User', ops_staff_id: 'staff-a', owner_name: '运营甲', customer_name: '文本客户', customer_tag: '重点', remark: '原备注', customer_profile_id: 'archive-hidden', ownership_customer_id: 'customer-stable', owner_phone: '旧电话', wecom_account: 'old.wecom', customer_responsibles: [{ staff_id: 'staff-a', name: '运营甲', phone: '旧电话', wecom_account: 'old.wecom' }, { staff_id: 'staff-b', name: '运营乙', phone: '共享电话', wecom_account: 'shared.wecom' }], revision: 7 },
    { id: 'legacy-record', platform_id: 'legacy-platform', username: null, external_user_id: '000123', ops_staff_id: 'staff-a', owner_name: '运营甲', customer_name: '旧客户', customer_tag: '', remark: '', customer_profile_id: null, revision: 3 },
  ];
  const writes = [], queries = [], deletes = [], exports = [];
  let emptyOptions = false, failSave = false, failDelete = false, failPreview = false;
  const previewRow = { row_no: 2, platform_id: 'source-platform', username: 'Exact_User', ops_staff_id: 'staff-b', owner_name: '运营乙', owner_phone: '导入电话', wecom_account: 'import.wecom', customer_name: '文本客户', customer_tag: '导入标签', remark: '导入备注', action: 'CREATE', errors: [] };
  const preview = applied => ({ rows: [{ ...previewRow, errors: failPreview ? ['请检查员工姓名'] : [] }], total: 1, valid_count: Number(!failPreview), error_count: Number(failPreview), create_count: 1, update_count: 0, unchanged_count: 0, applied });
  await page.route('**/ownership-test', route => route.fulfill({ contentType: 'text/html', body: '<div id="app"></div><script type="module" src="/ownership-test-entry.js"></script>' }));
  await page.route('**/api/internal/ops-alert-owner-options', route => fulfill(route, {
    list: emptyOptions ? [] : [{ staff_id: 'staff-a', name: '运营甲' }, { staff_id: 'staff-b', name: '运营乙' }],
    customers: [{ customer_profile_id: 'archive-hidden', name: '不应显示的档案' }],
    platforms: emptyOptions ? [] : [{ platform_id: 'source-platform', platform_name: '来源平台' }],
  }));
  await page.route('**/api/internal/ops-owner-bindings**', route => {
    const request = route.request(), url = new URL(request.url());
    assert.equal(request.headers().authorization, 'Bearer staff-token');
    if (request.method() === 'GET' && url.searchParams.has('username')) assert.notEqual(url.searchParams.get('username'), '', 'empty username filters must be omitted for the real API');
    if (url.pathname.endsWith('/export') || url.pathname.endsWith('/template')) {
      exports.push(url);
      return route.fulfill({ contentType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', body: Buffer.from('fixture') });
    }
    if (url.pathname.endsWith('/preview')) {
      assert.match(request.headers()['content-type'], /multipart\/form-data/);
      return fulfill(route, preview(false));
    }
    if (url.pathname.endsWith('/confirm')) {
      assert.ok(request.headers()['idempotency-key']);
      assert.deepEqual(request.postDataJSON(), { rows: [previewRow] });
      records.push({ ...previewRow, id: 'imported', revision: 1 });
      return fulfill(route, preview(true));
    }
    if (request.method() === 'DELETE') {
      assert.equal(request.postData(), null);
      assert.ok(request.headers()['idempotency-key']);
      const id = decodeURIComponent(url.pathname.split('/').at(-1));
      deletes.push(id);
      if (failDelete) return fulfill(route, null, 409);
      records.splice(records.findIndex(item => item.id === id), 1);
      return fulfill(route, { id, deleted: true });
    }
    if (request.method() === 'POST') {
      assert.ok(request.headers()['idempotency-key']);
      const input = request.postDataJSON(); writes.push(input);
      if (failSave) return fulfill(route, null, 409);
      const saved = { ...input, id: input.id || `new-${writes.length}`, owner_name: input.ops_staff_id === 'staff-a' ? '运营甲' : input.ops_staff_id === 'staff-b' ? '运营乙' : '', revision: (input.expected_revision || 0) + 1 };
      const index = records.findIndex(item => item.id === input.id);
      if (index < 0) records.push(saved); else records[index] = saved;
      return fulfill(route, saved);
    }
    queries.push(Object.fromEntries(url.searchParams));
    return fulfill(route, { items: records, total: records.length, next_cursor: null });
  });
  const base = `http://127.0.0.1:${server.httpServer.address().port}/ownership-test`;
  await page.goto(base, { timeout: 60000 });
  const panel = page.getByRole('region', { name: '用户运营归属', exact: true });
  const editor = page.getByRole('form', { name: '归属编辑', exact: true });
  const filters = panel.getByRole('form', { name: '归属筛选', exact: true });
  await filters.waitFor();
  assert.deepEqual(await filters.locator('label').evaluateAll(labels => labels.slice(0, 2).map(label => label.firstChild.textContent)), ['用户名称', '客户名称']);
  assert.equal(await editor.isVisible(), false, 'query view must not display an editable create form');
  const startNew = async () => {
    await editor.waitFor({ state: 'hidden' });
    await panel.getByRole('button', { name: '新增归属', exact: true }).click();
    await page.getByRole('dialog', { name: '新增归属', exact: true }).waitFor();
  };
  await startNew();
  await editor.waitFor();
  assert.deepEqual(await editor.locator('label').evaluateAll(labels => labels.map(label => label.firstChild.textContent)), ['用户名称', '客户名称', '归属平台', '责任人', '责任人电话', '企业微信账号', '客户标签', '备注']);
  assert.doesNotMatch(await panel.innerText(), /staff-a|staff-b|archive-hidden|版本号|BSS 客户/);
  await editor.getByLabel('用户名称', { exact: true }).fill('不应保存的草稿');
  await editor.getByRole('button', { name: '取消', exact: true }).click();
  await editor.waitFor({ state: 'hidden' });
  assert.equal(writes.length, 0, 'cancelling the create dialog must not submit');
  const choosePlatform = async (form, value, option) => {
    const select = form.getByRole('combobox', { name: '归属平台', exact: true });
    await select.fill(value);
    await page.getByRole('option', { name: option || value, exact: true }).click();
  };
  await filters.getByLabel('客户名称', { exact: true }).fill('筛选客户');
  await filters.getByLabel('用户名称', { exact: true }).fill('Search_User');
  await choosePlatform(filters, '来源', '来源平台');
  await filters.getByLabel('责任人', { exact: true }).selectOption('staff-b');
  await filters.getByLabel('客户标签', { exact: true }).fill('筛选标签');
  await filters.getByLabel('关键词', { exact: true }).fill('关键字');
  await filters.getByRole('button', { name: '查询归属', exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll('.owner-table:not(.preview-table) tbody tr').length === 2);
  assert.deepEqual(queries.at(-1), { customer_name: '筛选客户', username: 'Search_User', platform_id: 'source-platform', ops_staff_id: 'staff-b', customer_tag: '筛选标签', q: '关键字', cursor: '', size: '20' });
  assert.equal(await editor.isVisible(), false, 'querying must not open the editor');
  const table = panel.locator('.owner-table:not(.preview-table)');
  assert.deepEqual(await table.locator('th').allTextContents(), ['用户名称', '客户名称', '归属平台', '责任人', '责任人电话', '企业微信账号', '客户标签', '备注', '操作']);
  await table.getByText('shared.wecom', { exact: false }).waitFor();
  await table.getByText('运营乙：共享电话', { exact: false }).waitFor();
  const record = text => table.getByRole('row').filter({ hasText: text });
  await record('Exact_User').getByRole('button', { name: '编辑', exact: true }).click();
  await page.getByRole('dialog', { name: '编辑归属', exact: true }).waitFor();
  await editor.getByLabel('客户名称', { exact: true }).fill('改后客户');
  assert.equal(await editor.getByLabel('责任人电话', { exact: true }).inputValue(), '旧电话');
  assert.equal(await editor.getByLabel('企业微信账号', { exact: true }).inputValue(), 'old.wecom');
  await editor.getByLabel('责任人电话', { exact: true }).fill(' 0086-13800138000 ');
  await editor.getByLabel('企业微信账号', { exact: true }).fill(' mapping.wecom ');
  await editor.getByLabel('用户名称', { exact: true }).fill('Changed_User');
  await choosePlatform(editor, 'new-platform');
  await editor.getByLabel('责任人', { exact: true }).selectOption('staff-b');
  await editor.getByLabel('客户标签', { exact: true }).fill('改后标签');
  await editor.getByLabel('备注', { exact: true }).fill('改后备注');
  failSave = true;
  await editor.getByRole('button', { name: '保存修改' }).click();
  await editor.getByRole('alert').getByText('保存冲突', { exact: true }).waitFor();
  assert.equal(await editor.getByLabel('用户名称', { exact: true }).inputValue(), 'Changed_User');
  failSave = false;
  await editor.getByRole('button', { name: '保存修改' }).click();
  await record('Changed_User').waitFor();
  assert.deepEqual(writes.at(-1), { id: 'record-one', platform_id: 'new-platform', username: 'Changed_User', ops_staff_id: 'staff-b', customer_name: '改后客户', customer_tag: '改后标签', remark: '改后备注', expected_revision: 7, ownership_customer_id: 'customer-stable', owner_phone: '0086-13800138000', wecom_account: 'mapping.wecom' });
  assert.equal(queries.at(-1).username, 'Search_User');
  await startNew();
  assert.equal(await editor.getByLabel('客户名称', { exact: true }).inputValue(), '', 'create dialog must not retain previous edit fields');
  await editor.getByLabel('用户名称', { exact: true }).fill('Changed_User');
  await choosePlatform(editor, 'new-platform');
  await editor.getByLabel('责任人', { exact: true }).selectOption('staff-a');
  await editor.getByRole('button', { name: '新增归属', exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll('.owner-table:not(.preview-table) tbody tr').length === 3);
  assert.equal(writes.at(-1).id, undefined);
  assert.equal(writes.at(-1).external_user_id, undefined);
  assert.equal(writes.at(-1).customer_profile_id, undefined);
  await editor.waitFor({ state: 'hidden' });
  await record('000123').getByRole('button', { name: '编辑', exact: true }).click();
  await editor.getByLabel('备注', { exact: true }).fill('旧记录仍可改');
  await editor.getByRole('button', { name: '保存修改' }).click();
  await record('旧记录仍可改').waitFor();
  assert.equal(writes.at(-1).external_user_id, '000123');
  assert.equal(writes.at(-1).username, undefined);
  assert.equal(writes.at(-1).expected_revision, 3);
  await editor.waitFor({ state: 'hidden' });
  failDelete = true;
  await record('000123').getByRole('button', { name: '删除', exact: true }).click();
  await page.getByRole('button', { name: '确认删除', exact: true }).click();
  await panel.getByRole('alert').getByText('保存冲突', { exact: true }).waitFor();
  assert.equal(await record('000123').count(), 1);
  failDelete = false;
  await record('000123').getByRole('button', { name: '删除', exact: true }).click();
  await page.getByRole('button', { name: '确认删除', exact: true }).click();
  await record('000123').waitFor({ state: 'detached' });
  assert.deepEqual(deletes, ['legacy-record', 'legacy-record']);
  for (const name of ['下载 Excel 模板', '导出现有归属']) {
    const download = page.waitForEvent('download');
    await panel.getByRole('button', { name, exact: true }).click();
    await download;
  }
  assert.equal(exports[1].searchParams.get('username'), 'Search_User');
  const file = { name: 'bindings.xlsx', mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', buffer: Buffer.from('fixture') };
  failPreview = true;
  await panel.getByLabel('选择归属 Excel').setInputFiles(file);
  const imported = panel.getByRole('region', { name: 'Excel 导入预览' });
  await imported.getByText('请检查员工姓名', { exact: true }).waitFor();
  assert.equal(await imported.getByRole('button', { name: '确认导入' }).isDisabled(), true);
  failPreview = false;
  await panel.getByLabel('选择归属 Excel').setInputFiles(file);
  await imported.getByRole('button', { name: '确认导入' }).waitFor();
  await page.waitForFunction(() => !document.querySelector('.import-preview button')?.disabled);
  assert.doesNotMatch(await imported.innerText(), /staff-b/);
  assert.deepEqual(await imported.locator('th').allTextContents(), ['用户名称', '客户名称', '归属平台', '责任人', '责任人电话', '企业微信账号', '客户标签', '备注', 'Excel 行', '校验结果']);
  await imported.getByText('导入电话', { exact: true }).waitFor();
  await imported.getByText('import.wecom', { exact: true }).waitFor();
  await imported.getByText('导入标签', { exact: true }).waitFor();
  await imported.getByText('导入备注', { exact: true }).waitFor();
  await imported.getByRole('button', { name: '确认导入' }).click();
  await imported.getByText('导入完成', { exact: true }).waitFor();
  await record('导入备注').waitFor();
  assert.equal(await table.locator('tbody tr').count(), 3);
  for (const role of ['LEADER', 'OPS_ADMIN', 'STAFF', 'AUDIT_READONLY', 'PLATFORM_ADMIN']) {
    await page.evaluate(role => {
      const session = document.querySelector('#app').__vue_app__.config.globalProperties.$pinia._s.get('session');
      session.user = { ...session.user, roleCodes: [role] };
    }, role);
    await startNew();
    await editor.getByLabel('用户名称', { exact: true }).fill(`role-${role}`);
    await choosePlatform(editor, 'new-platform');
    await editor.getByLabel('责任人', { exact: true }).selectOption('staff-a');
    await editor.getByRole('button', { name: '新增归属', exact: true }).click();
    await record(`role-${role}`).waitFor();
    await editor.waitFor({ state: 'hidden' });
    const id = records.find(item => item.username === `role-${role}`).id;
    await record(`role-${role}`).getByRole('button', { name: '编辑', exact: true }).click();
    await editor.getByLabel('备注', { exact: true }).fill(`edited-${role}`);
    await editor.getByRole('button', { name: '保存修改', exact: true }).click();
    await record(`edited-${role}`).waitFor();
    assert.equal(writes.at(-1).id, id);
    await editor.waitFor({ state: 'hidden' });
    await record(`role-${role}`).getByRole('button', { name: '删除', exact: true }).click();
    await page.getByRole('button', { name: '取消', exact: true }).click();
    assert.equal(await record(`role-${role}`).count(), 1);
    await record(`role-${role}`).getByRole('button', { name: '删除', exact: true }).click();
    await page.getByRole('button', { name: '确认删除', exact: true }).click();
    await record(`role-${role}`).waitFor({ state: 'detached' });
  }
  emptyOptions = true;
  records.push({ id: 'nullable-account', platform_id: 'source-platform', username: '继承账号', external_user_id: null, ops_staff_id: null, ownership_customer_id: 'customer-stable', customer_name: '文本客户', revision: 2, customer_responsibles: [{ staff_id: 'staff-a', name: '运营甲', phone: '', wecom_account: 'customer.shared' }, { staff_id: 'staff-b', name: '运营乙', phone: '共享电话', wecom_account: '' }] });
  records.push({ id: 'nullable-draft', username: null, external_user_id: null, ops_staff_id: null, remark: '空值草稿', revision: 4 });
  await page.reload();
  await record('导入备注').waitFor();
  await record('继承账号').getByText('客户全部责任人：运营甲、运营乙', { exact: true }).waitFor();
  await record('继承账号').getByText('客户共享：运营甲：未填写、运营乙：共享电话', { exact: true }).waitFor();
  await record('继承账号').getByText('客户共享：运营甲：customer.shared、运营乙：未填写', { exact: true }).waitFor();
  await record('继承账号').getByRole('button', { name: '编辑', exact: true }).click();
  assert.equal(await editor.getByLabel('责任人', { exact: true }).inputValue(), '');
  await editor.getByRole('button', { name: '保存修改', exact: true }).click();
  await editor.waitFor({ state: 'hidden' });
  assert.equal(writes.at(-1).ownership_customer_id, 'customer-stable');
  assert.equal(writes.at(-1).expected_revision, 2);
  assert.equal(Object.hasOwn(writes.at(-1), 'revision'), false);
  assert.equal(writes.at(-1).ops_staff_id, '');
  assert.doesNotMatch(await record('空值草稿').innerText(), /旧 UID/);
  await record('空值草稿').getByRole('button', { name: '编辑', exact: true }).click();
  await editor.getByRole('button', { name: '保存修改', exact: true }).click();
  await editor.waitFor({ state: 'hidden' });
  assert.equal(writes.at(-1).username, '');
  assert.equal(writes.at(-1).ops_staff_id, '');
  assert.equal(writes.at(-1).external_user_id, undefined);
  await startNew();
  assert.equal(await editor.getByRole('button', { name: '新增归属' }).isDisabled(), false, 'empty employee options must not prevent saving incomplete ownership');
  assert.equal(await editor.locator('[required]').count(), 0, 'all mapping fields are optional');
  await editor.getByRole('button', { name: '新增归属', exact: true }).click();
  await editor.waitFor({ state: 'hidden' });
  assert.deepEqual(writes.at(-1), { platform_id: '', username: '', ops_staff_id: '', customer_name: '', owner_phone: '', wecom_account: '', customer_tag: '', remark: '' });
  await startNew();
  await editor.getByLabel('客户名称', { exact: true }).fill('仅客户草稿');
  await editor.getByRole('button', { name: '新增归属', exact: true }).click();
  await record('仅客户草稿').waitFor();
  assert.equal(writes.at(-1).ops_staff_id, '');
  assert.equal(writes.at(-1).platform_id, '');
  await editor.waitFor({ state: 'hidden' });
  await startNew();
  await choosePlatform(editor, 'raw-platform-id');
  await editor.getByLabel('用户名称', { exact: true }).fill('仅账号草稿');
  await editor.getByRole('button', { name: '新增归属', exact: true }).click();
  await record('仅账号草稿').waitFor();
  assert.equal(writes.at(-1).ops_staff_id, '');
  assert.deepEqual(contactIdentityWrites, [], 'mapping contacts must not update employee mobile/login identity APIs');
  assert.deepEqual(errors, []);
  console.log('PASS ownership maintenance: eight optional fields, customer-level inherited contacts, independent filters, ID edits, multi-staff create, legacy UID, delete, incremental import, exports, empty options; internal STAFF without board permission');
} finally {
  if (browser) await browser.close();
  await server.close();
}
