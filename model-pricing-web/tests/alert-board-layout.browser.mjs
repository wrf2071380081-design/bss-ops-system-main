import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { createServer } from 'vite';

const {chromium} = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await mkdir('.qa/alert-board',{recursive:true});
  await server.listen();
  browser = await chromium.launch({headless:true,channel:'msedge'});
  const page = await browser.newPage({viewport:{width:1600,height:1000}});
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror',error => errors.push(error.message));
  const empty = {total:0,items:[],next_cursor:null};
  await page.route('**/api/internal/alert-board**',route => route.fulfill({contentType:'application/json',body:JSON.stringify({code:0,data:{as_of:new Date().toISOString(),source_watermark:null,data_status:'empty',stats:{high:0,low:0,open:0,handling:0,resolved:0},pinned:empty,others:empty,resolved:empty}})}));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  const board = page.locator('.alert-board');
  const logo = board.getByRole('img',{name:'中国东信',exact:true});
  await logo.waitFor();
  assert.equal(await logo.evaluate(element => element.complete && element.naturalWidth > 0),true);
  assert.equal(await board.getByRole('button',{name:'BSS 档案查询',exact:true}).isVisible(),false);
  assert.equal(await board.getByRole('textbox',{name:'搜索告警',exact:true}).isVisible(),true);
  assert.equal(await board.getByRole('button',{name:'收起筛选',exact:true}).count(),0);
  assert.equal(await board.locator('.integration-note').count(),0);
  assert.equal(await board.getByText('实时监控中',{exact:true}).count(),0);
  await board.getByText('等待监控数据接入',{exact:false}).first().waitFor();
  const header = await board.locator('.board-header').boundingBox();
  const nav = await board.getByRole('navigation',{name:'渠道告警分类'}).boundingBox();
  const panel = await board.locator('.channel-section').boundingBox();
  const search = await board.getByRole('textbox',{name:'搜索告警',exact:true}).boundingBox();
  await page.screenshot({path:'.qa/alert-board/filters-inline.png',fullPage:true});
  assert.ok(Math.abs(nav.y + nav.height / 2 - search.y - search.height / 2) <= 2,JSON.stringify({nav,search}));
  assert.ok(nav.y - header.y - header.height <= 24);
  assert.ok(panel.y - nav.y - nav.height <= 22);
  assert.equal(await board.locator('.board-header h1').evaluate(element => getComputedStyle(element).fontSize),'21px');
  assert.equal(await board.locator('.board-logo').evaluate(element => element.getBoundingClientRect().width),48);
  assert.equal(await board.locator('.channel-nav button').first().evaluate(element => getComputedStyle(element).fontWeight),'650');
  for (const width of [1440,1280]) {
    await page.setViewportSize({width,height:1000});
    const category = await board.getByRole('navigation',{name:'渠道告警分类'}).boundingBox();
    const input = await board.getByRole('textbox',{name:'搜索告警',exact:true}).boundingBox();
    assert.ok(Math.abs(category.y + category.height / 2 - input.y - input.height / 2) <= 2,`Filters must align at width ${width}`);
  }
  await page.setViewportSize({width:1600,height:1000});
  await page.screenshot({path:'.qa/alert-board/layout-real.png',fullPage:true});
  for (const label of [/^中 \/ 低等级告警/,/^已闭环/,/^告警处置闭环流程/,/^高渠道错误率告警/]) {
    await board.getByRole('navigation',{name:'渠道告警分类'}).getByRole('button',{name:label}).click();
    assert.equal(await board.getByRole('textbox',{name:'搜索告警',exact:true}).isVisible(),true);
  }
  await board.getByRole('button',{name:'看板工具',exact:true}).click();
  await board.locator('.el-switch').click();
  await board.locator('.channel-group').nth(2).waitFor();
  await board.locator('.board-tools-panel').waitFor({state:'hidden'});
  assert.match(await board.locator('.channel-group').first().innerText(),/ZHONGQI/);
  assert.deepEqual(await board.locator('.channel-kpi strong').allTextContents(),['1','1','1']);
  await board.getByRole('textbox',{name:'搜索告警',exact:true}).fill('ZHONGQI');
  await page.waitForFunction(() => document.querySelectorAll('.channel-group').length === 1);
  await board.getByRole('button',{name:'重置',exact:true}).click();
  await board.locator('.channel-group').nth(2).waitFor();
  await page.screenshot({path:'.qa/alert-board/layout-preview.png',fullPage:true});
  await page.setViewportSize({width:900,height:900});
  assert.equal(await board.getByRole('textbox',{name:'搜索告警',exact:true}).isVisible(),true);
  assert.equal(await board.locator('.channel-groups').evaluate(element => getComputedStyle(element).gridTemplateColumns.split(' ').length),1);
  assert.deepEqual(errors,[]);
  console.log('PASS: persistent inline filters across categories, search/reset, prototype styling, real empty state and narrow layout');
} finally { await browser?.close(); await server.close(); }
