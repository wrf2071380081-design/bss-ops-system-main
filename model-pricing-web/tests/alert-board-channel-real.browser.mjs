import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { createServer } from 'vite';

const {chromium} = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED = 'false';
process.env.VITE_MOCK_ENABLED = 'false';
const server = await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({channel:'msedge',headless:true});
  const page = await browser.newPage();
  page.setDefaultTimeout(15000);
  const errors = [];
  page.on('pageerror',error => errors.push(error.message));
  const row = {id:'77',kind:'CHANNEL_ERROR',severity:'HIGH',platform:'真实平台',channel:'真实渠道',model:'真实模型',error_type:'限流',window_seconds:180,users:['真实用户'],uid:null,owner_name:'真实运营',owner_color:'#1e40af',status:'OPEN',first_triggered_at:'2026-12-01T01:00:00Z',resolved_at:null,pending_count:3,workflow_revision:1,error_threshold:10,rpm_threshold:null,tpm_threshold:null,latest:{id:'900',observed_at:'2026-12-01T01:06:00Z',total:100,errors:20,rpm:null,tpm:null,request_id:'request-real',preview:'upstream limited'},timeline:[]};
  const empty = {total:0,items:[],next_cursor:null};
  row.assignment_reason = '自动匹配负责人';
  row.customer_links = [{ external_user_id: '001', customer_name: '客户甲', owner_name: '真实运营' }];
  const fulfill = (route,data,status=200) => route.fulfill({status,contentType:'application/json',body:JSON.stringify({code:status === 200 ? 0 : 10000,message:status === 200 ? 'ok' : '状态已变化，请刷新后重试',data})});
  const cursors = [];
  await page.route('**/api/internal/alert-board**',route => {
    assert.equal(new URL(route.request().url()).searchParams.get('kind'),'CHANNEL_ERROR');
    cursors.push(new URL(route.request().url()).searchParams.get('pinned_cursor'));
    return fulfill(route,{as_of:new Date().toISOString(),source_watermark:row.latest.observed_at,data_status:'available',platform_options:[row.platform],stats:{high:1,low:0,open:Number(row.status === 'OPEN'),handling:Number(row.status === 'HANDLING'),resolved:Number(row.status === 'RESOLVED')},pinned:row.status === 'RESOLVED' ? empty : {total:21,items:[row],next_cursor:'20'},others:empty,resolved:row.status === 'RESOLVED' ? {total:1,items:[row],next_cursor:null} : empty});
  });
  let failAction = true;
  const actions = [];
  const reassignments = [];
  await page.route('**/api/internal/ops-alert-owner-options', route => fulfill(route, { list: [{ staff_id: '8', name: '转派运营' }], customers: [] }));
  await page.route('**/api/internal/ops-alerts/**',route => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/observations')) {
      const offset = Number(new URL(route.request().url()).searchParams.get('cursor') || 0);
      return fulfill(route,{total:7,items:Array.from({length:offset ? 2 : 5},(_,index) => ({...row.latest,id:String(index + offset + 800),request_id:'history-' + (index + offset),observed_at:'2026-12-01T01:00:00Z'})),next_cursor:offset ? null : '5'});
    }
    if (path.endsWith('/timeline')) return fulfill(route,empty);
    if (path.endsWith('/reassign')) {
      const input = route.request().postDataJSON();
      assert.equal(input.expected_revision, row.workflow_revision);
      assert.equal(input.owner_staff_id, '8');
      assert.equal(input.reason, '员工交接');
      reassignments.push(input);
      row.owner_staff_id = '8'; row.owner_name = '转派运营'; row.workflow_revision++;
    }
    if (path.endsWith('/actions')) {
      const input = route.request().postDataJSON();
      actions.push(input);
      if (failAction) { failAction = false; return fulfill(route,null,409); }
      assert.equal(input.expected_revision,row.workflow_revision);
      row.status = input.action === 'RESOLVE' ? 'RESOLVED' : 'HANDLING';
      row.workflow_revision++;
      if (row.status === 'RESOLVED') { row.resolved_at = new Date().toISOString(); }
    }
    return fulfill(route,row);
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
  const board = page.locator('.alert-board');
  const group = board.locator('[data-alert-id="77"]');
  await group.getByText('真实运营',{exact:true}).waitFor();
  await group.getByText('待接入',{exact:true}).first().waitFor();
  assert.equal(await board.getByRole('button',{name:'模拟系统收到恢复通知',exact:true}).count(),0);
  await board.getByText('数量按当前加载页统计；',{exact:false}).waitFor();
  await board.getByRole('button',{name:'下一页',exact:true}).click();
  await page.waitForFunction(() => document.querySelector('.board-pagination')?.textContent.includes('第 2 页'));
  assert.ok(cursors.includes('20'));
  await group.getByRole('button',{name:/展开报错组明细/}).click();
  await group.locator('.group-observation').nth(5).waitFor();
  await group.getByRole('button',{name:'加载更多历史',exact:true}).click();
  await group.locator('.group-observation').nth(7).waitFor();
  assert.equal(await group.locator('.group-observation').count(),8);
  assert.equal(await group.getByRole('button',{name:'加载更多历史',exact:true}).count(),0);
  await group.getByRole('button',{name:'查看详情',exact:true}).click();
  const drawer = page.locator('.board-detail-drawer');
  await drawer.getByRole('heading',{name:'告警概览',exact:true}).waitFor();
  await drawer.getByText('未接入',{exact:true}).first().waitFor();
  assert.equal(await drawer.getByText('未接入',{exact:true}).count(),2);
  assert.equal(await drawer.getByText('已发送',{exact:false}).count(),0);
  assert.equal(await drawer.getByRole('heading', { name: '负责人及客户归属', exact: true }).count(), 0);
  assert.equal(await drawer.getByRole('region', { name: '变更负责人', exact: true }).count(), 0);
  await drawer.getByText('真实运营', { exact: true }).first().waitFor();
  assert.equal(reassignments.length, 0);
  await drawer.getByRole('button',{name:'关闭告警详情',exact:true}).click();
  await drawer.waitFor({state:'hidden'});
  await group.getByRole('combobox').selectOption('HANDLING');
  await page.getByText('状态已变化，请刷新后重试',{exact:false}).first().waitFor();
  assert.equal(await group.getByRole('combobox').inputValue(),'OPEN');
  await page.waitForFunction(() => !document.querySelector('.channel-group select')?.disabled);
  await group.getByRole('combobox').selectOption('HANDLING');
  await group.locator('select.state-handling').waitFor();
  await group.getByRole('combobox').selectOption('RESOLVED');
  await group.locator('select.state-resolved').waitFor();
  assert.equal(row.pending_count,3);
  assert.equal(actions.length,3);
  assert.equal(await page.getByRole('dialog').count(),0);
  const nav = board.getByRole('navigation',{name:'渠道告警分类'});
  await nav.getByRole('button',{name:/^已闭环/}).click();
  await board.getByText('暂无已闭环告警',{exact:true}).waitFor();
  row.recovery_status = 'RECOVERED';
  row.pending_count = 0;
  await board.getByRole('button',{name:'刷新',exact:true}).click();
  await board.getByRole('region',{name:'已闭环告警',exact:true}).locator('[data-alert-id="77"]').waitFor();
  assert.deepEqual(errors,[]);
  console.log('PASS: legacy API compatibility, unknown recovery stays active, no invented delivery, real actions/error rollback, source pagination, recovery from server only');
} finally { await browser?.close(); await server.close(); }
