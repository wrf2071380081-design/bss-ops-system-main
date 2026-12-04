import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';

const {chromium} = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({channel:'msedge',headless:true});
  const page = await browser.newPage();
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on('pageerror',error => errors.push(error.message));
  const row = {id:'1',kind:'CHANNEL_ERROR',severity:'HIGH',platform:'平台',channel:'渠道',model:'模型',error_type:'限流',window_seconds:180,users:['第一页客户'],uid:null,owner_name:'运营',owner_color:'#1e40af',status:'OPEN',recovery_status:'UNRECOVERED',first_triggered_at:'2026-12-01T10:00:00Z',resolved_at:null,pending_count:1,workflow_revision:1,error_threshold:10,rpm_threshold:null,tpm_threshold:null,latest:{id:'1',observed_at:'2026-12-01T10:00:00Z',total:10,errors:8,rpm:null,tpm:null,request_id:'test-only',preview:'limited'},timeline:[]};
  const states = [];
  await page.route('**/api/internal/alert-board**',route => {
    const state = new URL(route.request().url()).searchParams.get('status') || '';
    states.push(state);
    const active = state === 'HANDLING' ? {...row,id:'99',status:'HANDLING',users:['不在第一页的处理中客户']} : row;
    return route.fulfill({contentType:'application/json',body:JSON.stringify({code:0,data:{as_of:row.latest.observed_at,source_watermark:row.latest.observed_at,data_status:'available',stats:{high:61,low:105,open:135,handling:5,resolved:26},channel_stats:{active_high:37,medium_low:105,closed:24,open:30,handling:5,waiting_recovery:2},pinned:{total:state ? 5 : 37,items:[active],next_cursor:state ? null : '20'},others:{total:105,items:[{...row,id:'2',severity:'MEDIUM',recovery_status:null,pending_count:0}],next_cursor:'20'},resolved:{total:24,items:[{...row,id:'3',status:'RESOLVED',recovery_status:'RECOVERED',pending_count:0}],next_cursor:'20'}}})});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  const board = page.locator('.alert-board');
  await board.locator('.channel-group').first().waitFor();
  assert.deepEqual(await board.locator('.channel-kpi strong').allTextContents(),['30','5','2']);
  const navigation = board.getByRole('navigation',{name:'渠道告警分类'});
  assert.deepEqual(await navigation.locator('small').allTextContents(),['37','105','24']);
  assert.equal(await board.getByText('数量按当前加载页统计；',{exact:false}).count(),0);
  const handling = board.locator('.channel-kpi').filter({has:page.getByText('处理中',{exact:true})});
  await handling.click();
  await board.getByText('不在第一页的处理中客户',{exact:true}).waitFor();
  assert.ok(states.includes('HANDLING'));
  assert.deepEqual(await board.locator('.channel-kpi strong').allTextContents(),['30','5','2']);
  await navigation.getByRole('button',{name:/^中 \/ 低等级告警/}).click();
  await board.locator('.channel-section .section-count').getByText('105 条',{exact:true}).waitFor();
  assert.equal(await board.locator('.channel-low-table select').count(),0);
  await navigation.getByRole('button',{name:/^已闭环/}).click();
  await board.locator('.channel-section .section-count').getByText('24 组',{exact:true}).waitFor();
  await board.locator('.channel-group.closed').waitFor();
  await navigation.getByRole('button',{name:/^高渠道错误率告警/}).click();
  await handling.click();
  await board.getByText('第一页客户',{exact:true}).waitFor();
  assert.equal(states.at(-1),'');
  assert.deepEqual(errors,[]);
  console.log('PASS: global section totals, high-only KPIs, server-side state filtering beyond first page, ordinary/closed sections unaffected');
} finally { await browser?.close(); await server.close(); }
