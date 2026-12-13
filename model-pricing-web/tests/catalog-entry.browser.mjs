import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {chromium} from 'playwright';
process.env.VITE_AUTH_ENABLED='false';process.env.VITE_MOCK_ENABLED='false';process.env.VITE_API_BASE_URL='/api';
const unified = process.env.VITE_BSS_MODEL_CAPTURE_ENABLED !== 'false';
process.env.VITE_BSS_MODEL_CAPTURE_ENABLED = String(unified);
const capturePrefix = '/api/internal/' + (unified ? 'model-capture' : 'agent-catalog') + '/';
const entry=`import {createApp} from 'vue';import {createPinia} from 'pinia';import ElementPlus from 'element-plus';import 'element-plus/dist/index.css';import Card from '/src/views/internal/models/CatalogReviewCard.vue';import List from '/src/views/internal/models/StandardModelList.vue';import {useSessionStore} from '/src/stores/session';const pinia=createPinia(),app=createApp(location.search.includes('standalone') ? Card : List);app.use(pinia);const session=useSessionStore();session.user={id:'5',name:'测试员工',roleLabel:'模型运营'};session.permissionCodes=location.search.includes('standalone')?[]:location.search.includes('readonly')?['M1:V']:['M1:V','M1:E'];sessionStorage.setItem('bss-catalog-crawl:5',JSON.stringify({requestId:'old-request',vendors:['deepseek'],sessionId:'old-task'}));app.use(ElementPlus).mount('#app');`;
const plugin={name:'catalog-entry-fixture',resolveId(id){if(id==='/@entry-fixture')return '\0entry-fixture'},load(id){if(id==='\0entry-fixture')return entry},configureServer(server){server.middlewares.use(async(req,res,next)=>{if(!req.url.startsWith('/__entry-fixture'))return next();res.setHeader('Content-Type','text/html');res.end(await server.transformIndexHtml(req.url,'<html><body><div id="app"></div><script type="module" src="/@entry-fixture"></script></body></html>'))})}};

const protocol = 'catalog-update-v1';
const model = {
  id: '7', maintainer_id: '5', revision: '2', version_no: '2', company: 'DeepSeek', name: '示例模型',
  official_id: 'ds-example', model_type: 'TEXT', input_modalities: ['TEXT'], output_modalities: ['TEXT'],
  capacity: [], price_items: [], abilities: [], api_access: [], lifecycle: [], sources: [], checked_at: '2026-11-01',
  status: 'ACTIVE', verify_status: 'INCOMPLETE', permissions: { can_edit: true, can_verify: false },
  missing_fields: [], quote_readiness: { ready: false, reasons: [], standard_model_version_no: '2' },
};
const field = { id: 'ctx', label: '上下文长度', group: '技术规格', status: 'pending', canAdopt: true, editor: { kind: 'tokens', value: '256K' },
  current: { value: '128K', sourceUrl: 'https://example.org/previous', scope: '标准版' },
  candidate: { value: '256K', sourceUrl: 'https://example.org/current', scope: '标准版', quote: 'Up to 256K' } };
const price = { ...field, id: 'price', label: '输入价格', group: '官方计费', editor: {kind:'amount',value:'2'},
  current: { value: '3 元', scope: '百万 Tokens' }, candidate: { value: '2 元', scope: '百万 Tokens' } };
const event = {
  id: 'evt-1', createdAt: '2026-12-10T02:00:00Z', modelName: model.name, officialId: model.official_id,
  contextFields: [
    { id: 'maxout', path: 'capacity.max_output', group: '规格', label: '最大输出', kind: 'unchanged', status: 'reference',
      canAdopt: false, current: { value: '384K' }, candidate: { value: '384K' } },
    { id: 'usd', path: 'price_items.usd', group: '计费', label: '空闲时段 · 输出', kind: 'missing', status: 'reference',
      canAdopt: false, current: { value: '1.98 USD / 1000000 TOKEN', scope: 'period=OFF_PEAK' }, candidate: { value: '' } },
    { id: 'api', path: 'api_access.concurrency_limit', group: 'API', label: 'concurrency_limit', kind: 'evidence', status: 'reference',
      canAdopt: false, current: { value: '500' }, candidate: { value: '500' } },
    { id: 'fim', group: '能力', label: '代码补全（测试版）', kind: 'incompatible', status: 'reference',
      canAdopt: false, candidate: { value: '仅非思考模式' }, reason: '正式模型库无法完整记录条件支持' },
  ],
  source: 'manual', vendor: 'deepseek', batchId: 'task-1', summary: '规格和计费变化', fields: [field, price],
  pending: true, status: 'pending', syncStatus: 'none', version: '3',
};
const identity = { ...event, id: 'evt-2', batchId: 'task-2', source: 'scheduled', vendor: 'openai', modelName: '候选模型',
  baseline: 'new',
  ...(unified ? { assistFieldIds: ['identity'] } : {}),
  summary: '官方 ID 未确认', fields: [{ ...field, id: 'identity', label: '模型身份', canAdopt: false, reason: '证据不足' }, price] };
const approved = { ...event, id: 'evt-3', modelName: '已审模型', pending: false, status: 'approved', syncStatus: 'pending',
  fields: [{ ...field, status: 'approved', reviewer: '王敏' }] };
const rows = [event, identity, approved];
const history = { id: '1', entity_id: '7', model_name: '历史资料', action: 'UPDATE', operator_name: '运营',
  reason: '修改资料', created_at: '2026-12-09T01:00:00Z' };
let server, browser;
try {
  server = await createServer({ plugins: [plugin], server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' });
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
  page.setDefaultTimeout(8000);
  const errors = [], writes = [], agentReads = [], otherCaptureRequests = [];
  let legacy = false, conflict = false, running = false, captureUnavailable = false, showActiveProgress = false;
  let checkPartialSync = false;
  let assistAttempts = 0;
  page.on('pageerror', e => { errors.push(e.message); console.error(e.message); });
  await page.route('**/api/internal/**', async route => {
    const req = route.request(), { pathname, searchParams } = new URL(req.url());
    const isCapture = pathname.startsWith(capturePrefix);
    if (!isCapture && /\/(model-capture|agent-catalog)\//.test(pathname)) {
      otherCaptureRequests.push(pathname);
      return route.fulfill({ status: 501 });
    }
    if (isCapture && captureUnavailable) return route.fulfill({ status: 503 });
    let data;
    if (req.method() === 'POST') {
      assert.ok(isCapture, 'unexpected POST outside the capture routes ' + pathname);
      const body = req.postDataJSON();
      writes.push(body);
      if (conflict) return route.fulfill({ status: 409 });
      if (pathname.endsWith('/tasks')) data = { protocol, requestId: body.requestId, taskId: 'task-1' };
      else if (pathname.endsWith('/assist')) {
        assert.deepEqual(body, { id: identity.id, version: identity.version, fieldId: 'identity' });
        if (++assistAttempts === 1) return route.fulfill({ status: 503, json: { code: 56003, message: '辅助核对暂不可用' } });
        data = { fieldId: 'identity', condition: '文档只说明了系列别名', questions: ['是否有独立版本 ID？'],
          references: [{ id: 'candidate', quote: 'Series alias', sourceUrl: 'https://example.org/current' }] };
        identity.assistance = [data];
      }
      else if (pathname.endsWith('/sync')) {
        if (unified) assert.equal(await req.headerValue('idempotency-key'), body.requestId);
        const partial = checkPartialSync && body.id === event.id;
        if (partial) Object.assign(event, {status:'partial', syncStatus:'synced', version:'5', syncReady:false,
          fields:[{...field, status:'synced'}, price]});
        data = { id: body.id, ok: true, message: partial ? '已通过字段已入库，其余字段继续待审核' : '正式同步完成' };
      }
      else if (pathname.endsWith('/decisions')) data = { results: body.items.map(({ id }, index) =>
        ({ id, ok: !index, syncVersion: !index && body.decision==='approve' && (checkPartialSync || body.items[0].fieldIds.length===2) ? '4' : undefined, message: index ? '记录已被处理，请刷新。' : '处理完成' })) };
      else throw Error('Unexpected write ' + pathname);
    } else if (isCapture) {
      agentReads.push(req.url());
      assert.ok(pathname.endsWith('/queue'));
      if (legacy) data = { pendingModelIds: [] };
      else if (searchParams.has('id')) data = { protocol, event: rows.find(r => r.id === searchParams.get('id')) };
      else {
        const filtered = rows.filter(r => (searchParams.get('status') !== 'pending' || r.pending) &&
          ['source', 'batchId', 'vendor'].every(k => !searchParams.get(k) || r[k] === searchParams.get(k)));
        data = { protocol, rows: filtered.slice(0, Number(searchParams.get('size'))).map(r => ({ ...r,
          fields: r.fields.map(f => ({ ...f, candidate: { value: f.candidate.value } })) })), total: filtered.length,
          page: 1, pendingCount: filtered.filter(r => r.pending).length, canStart: !page.url().includes('?standalone'),
          canSync: !page.url().includes('?standalone'), running: running || (unified && showActiveProgress),
          vendors: [{ id: 'deepseek', label: 'DeepSeek' }, { id: 'openai', label: 'OpenAI' }, { id: 'anthropic', label: 'Anthropic' }],
          batches: (page.url().includes('?standalone') ? [identity, event] : [event, identity]).map(r => ({
            id: r.batchId, source: r.source, createdAt: r.createdAt,
            status: unified && showActiveProgress && r === event ? 'running' : 'completed', summary: '已完成抓取',
            ...(unified ? { vendorRuns: r === event && showActiveProgress ? [
              { vendor: 'deepseek', status: 'SUCCEEDED', summary: '已取得 12 条模型资料' },
              { vendor: 'openai', status: 'FAILED', summary: '官网访问超时' },
              { vendor: 'anthropic', status: 'QUEUED', summary: '' },
            ] : [{ vendor: r.vendor, status: 'SUCCEEDED', summary: '已取得 2 条模型资料' }] } : {}),
          })) };
      }
    } else if (pathname.endsWith('/operations')) data = { list: [history], page: 1, size: 100, total: 1 };
    else if (pathname.endsWith('/operations/1')) data = { ...history, before: null, after: null };
    else if (pathname.endsWith('/filter-options')) data = { companies: ['DeepSeek'], suppliers: [], has_more: false };
    else if (pathname.endsWith('/7')) data = model;
    else if (pathname.endsWith('/standard-models')) {
      const pageNo = Number(searchParams.get('page'));
      const list = pageNo === 1 ? [model] : [{ ...model, id: '25', name: '第二页模型', official_id: 'other-25' }];
      data = { list, total: 2, page: pageNo, size: 100 };
    } else data = { current: null, history: [] };
    await route.fulfill({ json: { code: 0, data } });
  });
  const capture = async name => {
    await page.locator('.el-message').first().waitFor({ state: 'detached' });
    await page.screenshot({ path: '.qa/catalog-update/' + name + '.png', animations: 'disabled' });
  };
  const base = 'http://127.0.0.1:' + server.httpServer.address().port + '/__entry-fixture';
  const button = (name, root = page) => root.getByRole('button', { name, exact: true });
  const dialog = name => page.getByRole('dialog', { name, exact: true });
  const records = () => page.getByRole('tab', { name: '操作记录', exact: true }).click();
  const update = dialog('手动更新');
  const openRow = (name, action = '审查') => button(action, page.getByRole('row').filter({ hasText: name })).click();
  await page.goto(base);
  await page.getByText('第二页模型', { exact: true }).waitFor();
  await page.locator('.review-card').getByText(/上次抓取.*手动.*已完成/).waitFor();
  assert.ok(agentReads.length === 1 && agentReads[0].includes('size=1'));
  assert.equal(await page.locator('.official-table th').count(), 11);
  assert.equal(await page.getByText('定时抓取').count(), 0);
  await capture('models');
  await button('手动更新').click();
  await update.getByText('全部厂商', { exact: true }).waitFor();
  await capture('scope');
  await button('开始更新').click();
  await update.waitFor({ state: 'hidden' });
  assert.deepEqual(writes[0].scope, { kind: 'vendors', vendors: ['deepseek', 'openai', 'anthropic'] });
  assert.equal(writes[0].action, 'standard-model-update');
  await button('手动更新').click();
  await update.getByText('指定厂商', { exact: true }).click();
  assert.ok(await button('开始更新').isDisabled());
  await update.getByText('选择一个或多个厂商', { exact: true }).click();
  await page.getByRole('option', { name: 'DeepSeek', exact: true }).click();
  await page.getByRole('option', { name: 'OpenAI', exact: true }).click();
  await update.getByText('更新范围', { exact: true }).click();
  await button('开始更新').click();
  await update.waitFor({ state: 'hidden' });
  assert.deepEqual(writes[1].scope, { kind: 'vendors', vendors: ['deepseek', 'openai'] });
  await button('手动更新').click();
  await update.getByText('全部在库模型', { exact: true }).click();
  await button('开始更新').click();
  await update.waitFor({ state: 'hidden' });
  assert.deepEqual(writes[2].scope, { kind: 'all' });
  await button('手动更新').click();
  await update.getByText('指定模型', { exact: true }).click();
  await update.locator('.el-select').click();
  await update.getByRole('combobox', { name: '模型' }).fill('other-25');
  await page.getByRole('option', { name: /第二页模型/ }).click();
  await button('开始更新').click();
  await update.waitFor({ state: 'hidden' });
  assert.deepEqual(writes[3].scope, { kind: 'model', modelId: '25' });
  await button('详情').first().click();
  await button('手动更新', page.locator('.standard-model-dialog')).click();
  await update.getByText('示例模型 · ds-example', { exact: true }).waitFor();
  await button('开始更新').click();
  await update.waitFor({ state: 'hidden' });
  assert.deepEqual(writes[4].scope, { kind: 'model', modelId: '7' });
  await button('关闭', page.locator('.standard-model-dialog')).click();
  const requestsBeforeRecords = agentReads.length;
  await records();
  const review = dialog('模型变更核对');
  const row = name => page.locator('.queue .el-table__body tr').filter({ hasText: name });
  const closeResult = async () => { await button('完成').click(); await page.locator('.review').waitFor({ state: 'hidden' }); };
  await page.getByText('历史资料').waitFor();
  assert.equal(await page.locator('.queue').count(), 0);
  assert.equal(await page.getByText('模型抓取审核', { exact: true }).count(), 0);
  assert.equal(agentReads.length, requestsBeforeRecords);
  assert.equal(await button('手动更新').count(), 0);
  await capture('records');
  await openRow('历史资料', '查看');
  await page.getByText('该历史记录未保存可用的资料快照。').waitFor();
  await button('关闭').click();
  await page.getByRole('tab', { name: '标准模型', exact: true }).click();
  showActiveProgress = true;
  await button('模型抓取审核').click();
  await row('示例模型').waitFor();
  assert.equal(await page.locator('.queue tr.changed').count(), 2);
  assert.equal(page.url(),base);
  assert.deepEqual(await row('示例模型').getByRole('button').allTextContents(), ['审查']);
  const progress = page.locator('.batch-progress');
  await progress.getByText('查看批次进度', { exact: true }).click();
  if (unified) {
    await progress.getByText('抓取中', { exact: true }).waitFor();
    await progress.getByRole('progressbar', { name: '厂商处理进度' }).waitFor();
    assert.equal(await progress.locator('progress').getAttribute('value'), '2');
    assert.equal(await progress.locator('progress').getAttribute('max'), '3');
    await progress.getByText('官网访问超时', { exact: true }).waitFor();
    await progress.getByText('排队中', { exact: true }).waitFor();
  } else await progress.getByText('已完成抓取', { exact: true }).waitFor();
  await capture('batch-progress');
  await progress.getByText('收起批次进度', { exact: true }).click();
  showActiveProgress = false;
  await capture('card-queue');
  await row('已审模型').waitFor({ state: 'detached' });
  if (unified) {
    await page.locator('.queue .el-select').nth(1).click();
    await Promise.all([page.waitForResponse(r => r.url().includes('vendor=openai')), page.getByRole('option', {name: 'OpenAI', exact: true}).click()]);
    await row('示例模型').waitFor({ state: 'detached' });
    await row('候选模型').waitFor();
  }
  await page.locator('.queue .el-select').first().click();
  await page.getByRole('option', {name: '平台定时抓取'}).click();
  await row('示例模型').waitFor({ state: 'detached' });
  await page.locator('.queue .el-select').last().click();
  await Promise.all([page.waitForResponse(r => r.url().includes('batchId=task-2')), page.getByRole('option', {name: /task-2/}).click()]);
  await openRow('候选模型');
  await review.getByText('证据不足').waitFor();
  assert.ok(await review.getByRole('checkbox', {name:'模型身份'}).isDisabled());
  if (unified) {
    assert.equal(assistAttempts, 0);
    await button('辅助核对', review).click();
    await review.getByText('辅助核对暂不可用', { exact: true }).waitFor();
    assert.ok(await button('关闭', review).isEnabled());
    await button('辅助核对', review).click();
    await review.getByText('文档只说明了系列别名').waitFor();
    await review.getByText('是否有独立版本 ID？').waitFor();
    await button('关闭', review).click();
    await openRow('候选模型');
    await review.getByText('文档只说明了系列别名').waitFor();
    assert.equal(assistAttempts, 2);
  }
  await review.getByText('重新采集', { exact: true }).click();
  if (unified) await review.getByText(/将重新采集该厂商/).waitFor();
  assert.equal(await review.getByRole('checkbox').count(), 0);
  await button('发起重新采集').click();
  await closeResult();
  assert.equal(writes.at(-1).decision, 'recollect');
  await page.goto(base + '?standalone');
  await page.locator('.review-card').getByText(/上次抓取.*定时.*已完成/).waitFor();
  await button('模型抓取审核').click();
  await row('示例模型').waitFor();
  await page.locator('.queue').getByText('全部', { exact: true }).click();
  await openRow('已审模型');
  await review.getByText(/王敏/).waitFor();
  assert.equal(await button('同步已通过项').count(), 0);
  await button('关闭', review).click();
  await openRow('示例模型');
  await review.getByText('256K', { exact: true }).waitFor();
  await review.getByText('最大输出', { exact: true }).waitFor();
  await review.getByText('并发上限', { exact: true }).waitFor();
  await review.getByText('已取得候选值，缺少能核对到该型号及字段的官方原文。', { exact: true }).waitFor();
  await review.getByText('仅供参考', { exact: true }).waitFor();
  await review.getByText('正式模型库无法完整记录条件支持', { exact: true }).waitFor();
  await review.getByText('1.98 USD / 百万 Token', { exact: true }).waitFor();
  await review.getByText('空闲时段', { exact: true }).waitFor();
  assert.equal(await review.getByRole('checkbox').count(), 2);
  if (unified) {
    assert.equal(await button('确认所选项', review).isDisabled(), true);
    await button('全选当前可采纳项', review).click();
  }
  await button('缺少证据', review).click();
  assert.equal(await review.getByRole('checkbox').count(), 0);
  assert.equal(await review.getByText('最大输出', { exact: true }).count(), 0);
  await review.getByText(/筛选隐藏了 2 个已选项/).waitFor();
  const beforeCheck = writes.length;
  await button('核对全部已选项', review).click();
  assert.equal(writes.length, beforeCheck);
  assert.equal(await review.getByRole('checkbox').count(), 2);
  await button('全部字段', review).click();
  await button('清空选择', review).click();
  assert.equal(await button('确认所选项', review).isDisabled(), true);
  await button('全选当前可采纳项', review).click();
  assert.equal(await review.getByRole('checkbox', { checked: true }).count(), 2);
  assert.equal(await review.getByText('重新采集', { exact: true }).count(), 0);
  await capture('review');
  await page.setViewportSize({ width: 390, height: 844 });
  const bounds = await review.boundingBox();
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390 && bounds.height <= 844);
  await page.setViewportSize({ width: 1440, height: 960 });
  await button('编辑',review).click();
  await review.getByRole('textbox',{name:'修订上下文长度'}).fill('192K');
  await review.getByText('256K', {exact:true}).waitFor();
  await capture('field-edit');
  await review.getByText('输入价格', {exact:true}).click();
  await button('确认所选项').click();
  await closeResult();
  assert.equal(writes.at(-1).decision, 'approve');
  assert.deepEqual(writes.at(-1).items, [{ id: event.id, version: event.version, fieldIds:['ctx'], edits:[{fieldId:'ctx',value:'192K'}] }]);
  await openRow('候选模型');
  await review.getByText('拒绝', { exact: true }).click();
  await button('拒绝所选项', review).waitFor();
  assert.equal(await review.locator('textarea').count(), 0);
  assert.ok(await button('拒绝所选项', review).isEnabled());
  await button('拒绝所选项').click();
  await closeResult();
  assert.equal(writes.at(-1).decision, 'reject');
  assert.ok(!('reason' in writes.at(-1)));
  assert.deepEqual(writes.at(-1).items[0].fieldIds, ['identity', 'price']);
  await page.locator('.queue th .el-checkbox').first().click();
  await button('批量确认 (2)').click();
  const batch = dialog('批量确认');
  await batch.getByText(/含计费 2 项/).waitFor();
  await batch.getByText('证据不足').waitFor();
  await batch.getByText('Up to 256K').first().waitFor();
  await capture('batch');
  await button('确认所选项', batch).click();
  await batch.getByText('记录已被处理，请刷新。').waitFor();
  assert.deepEqual(writes.at(-1).items.map(i => i.fieldIds), [['ctx','price'],['price']]);
  await closeResult();
  await page.goto(base + '?readonly');
  await page.getByText('第二页模型', { exact: true }).waitFor();
  assert.equal(await button('手动更新').count(), 0);
  await button('模型抓取审核').click();
  await openRow('示例模型');
  conflict = true;
  if (unified) await review.getByText('上下文长度', { exact: true }).click();
  await button('确认所选项', review).click();
  await review.getByText(/已发生变化|冲突|刷新/).first().waitFor();
  await button('关闭', review).click();
  conflict = false;
  await page.goto(base);
  await button('模型抓取审核').click();
  await openRow('示例模型');
  checkPartialSync = unified;
  if (unified) await review.getByText('上下文长度', { exact: true }).click();
  await button('确认所选项',review).click();
  if (unified) assert.deepEqual(writes.at(-1).items[0].fieldIds, ['ctx']);
  await button('确认入库',review).click();
  await button('确认入库',page.locator('.el-message-box')).click();
  await review.getByText(unified ? '已通过字段已入库，其余字段继续待审核' : '正式同步完成').waitFor();
  assert.equal(writes.at(-1).version,'4');
  await closeResult();
  if (unified) {
    await row('示例模型').getByText('已入库部分字段 · 仍待审').waitFor();
    await openRow('示例模型');
    await review.getByText(/已入库/).first().waitFor();
    assert.deepEqual(await review.getByRole('checkbox').count(), 1);
    await button('关闭', review).click();
  }
  await page.locator('.queue').getByText('全部', {exact:true}).click();
  await openRow('已审模型');
  await button('同步已通过项').click();
  await button('确认同步').click();
  await closeResult();
  assert.deepEqual(Object.keys(writes.at(-1)).sort(), ['id','requestId','version']);
  legacy = true;
  await page.goto(base);
  await button('手动更新').click();
  await page.getByText(/手动更新服务尚未接入/).waitFor();
  assert.ok(await button('开始更新').isDisabled());
  await button('取消').click();
  await records();
  await page.getByText('历史资料').waitFor();
  assert.equal(await page.locator('.queue').count(), 0);
  await page.getByRole('tab', { name: '标准模型', exact: true }).click();
  await button('模型抓取审核').click();
  await page.getByText(/采集记录暂时不可用/).waitFor();
  // An unavailable capture server leaves the standard-model list and manual-add dialog reachable.
  captureUnavailable = true;
  await page.goto(base);
  await page.locator('.review-card').getByText('抓取记录暂不可用').waitFor();
  await page.getByText('第二页模型', { exact: true }).waitFor();
  await button('＋ 新增模型').click();
  await dialog('手动补全').waitFor();
  await dialog('手动补全').getByText('官方 Model ID', { exact: true }).waitFor();
  assert.deepEqual(otherCaptureRequests, []);
  assert.deepEqual(errors, []);
  console.log('PASS ' + capturePrefix + ' card, latest manual/scheduled run, modal, edits, scope, employee review, filters, partial, rejection, recollection, bulk, sync, conflicts, outage isolation');
} finally { await browser?.close(); await server?.close(); }
