import assert from 'node:assert/strict';
import { createServer } from 'vite';
import { chromium } from 'playwright';

process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
process.env.VITE_API_BASE_URL = '/api';
const entry = `import {createApp} from 'vue';import {createPinia} from 'pinia';import ElementPlus from 'element-plus';import 'element-plus/dist/index.css';import Records from '/src/views/internal/models/StandardModelOperationRecords.vue';createApp(Records).use(createPinia()).use(ElementPlus).mount('#app');`;
const plugin = { name: 'catalog-review-fixture', resolveId(id) { if (id === '/@catalog-fixture') return '\0catalog-fixture'; },
  load(id) { if (id === '\0catalog-fixture') return entry; }, configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (!req.url.startsWith('/__catalog-fixture')) return next();
      res.setHeader('Content-Type', 'text/html');
      res.end(await server.transformIndexHtml(req.url, '<html><body><div id="app"></div><script type="module" src="/@catalog-fixture"></script></body></html>'));
    });
  } };
let server, browser;
try {
  server = await createServer({ plugins: [plugin], server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' });
  await server.listen();
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/api/internal/standard-models/operations?*',route=>route.fulfill({json:{code:0,data:{page:1,size:100,total:1,list:[
    {id:'10',entity_id:'1',entity_type:'standard_model',action:'UPDATE',model_name:'DeepSeek Flash',operator_name:'运营人员',created_at:'2026-11-24T01:00:00Z',reason:'审核采纳'}]}}}));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/__catalog-fixture?records`);
  await page.getByRole('cell',{name:'DeepSeek Flash',exact:true}).waitFor();
  const recordBounds=await page.locator('.model-records').boundingBox();
  const filterBounds=await page.locator('.record-filters .el-select').first().boundingBox();
  assert.ok(filterBounds.x-recordBounds.x>=22);
  assert.equal(await page.locator('.record-table td').first().evaluate(node=>getComputedStyle(node).paddingLeft),'22px');
  await page.getByText('操作时间',{exact:true}).waitFor();
  assert.deepEqual(errors, []);
  console.log('PASS standard model operation records layout (API fixture)');
} finally { await browser?.close(); await server?.close(); }
