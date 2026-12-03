import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { createServer } from 'vite';
const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
process.env.VITE_AUTH_ENABLED='false';process.env.VITE_MOCK_ENABLED='false';
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
 await server.listen();browser=await chromium.launch({channel:'msedge',headless:true});
 const page=await browser.newPage();
 const errors=[];page.on('pageerror',error=>errors.push(error.message));
 const row={id:'1',kind:'CHANNEL_ERROR',severity:'HIGH',platform:'平台',channel:'渠道',model:'模型',error_type:'限流',window_seconds:180,users:['用户'],uid:null,owner_name:'运营',owner_color:'#0e7490',status:'OPEN',first_triggered_at:'2026-11-30T10:00:00Z',resolved_at:null,pending_count:1,workflow_revision:1,error_threshold:10,rpm_threshold:null,tpm_threshold:null,latest:{id:'1',observed_at:'2026-11-30T10:00:00Z',total:10,errors:8,rpm:null,tpm:null,request_id:'demo',preview:'redacted'},timeline:[]};
 const empty={total:0,items:[],next_cursor:null};
 const fulfill=(route,data,status=200)=>route.fulfill({status,contentType:'application/json',body:JSON.stringify({code:status===200?0:10000,message:'ok',data})});
 await page.route('**/api/internal/ops-alert-owner-options',route=>fulfill(route,{list:[{staff_id:'8',name:'运营'}],customers:[]}));
 await page.route('**/api/internal/alert-board**',route=>fulfill(route,{as_of:'2026-11-30T10:00:00Z',source_watermark:null,data_status:'available',platform_options:['平台'],stats:{high:1,low:0,open:1,handling:0,resolved:0},pinned:{total:1,items:[row],next_cursor:null},others:empty,resolved:empty}));
 let failNext=true;
 await page.route('**/api/internal/ops-alerts/**',route=>{
  const url=new URL(route.request().url());
  if(url.pathname.endsWith('/observations'))return fulfill(route,empty);
  if(!url.pathname.endsWith('/timeline'))return fulfill(route,row);
  const offset=Number(url.searchParams.get('cursor')||0);
  if(offset===50&&failNext){failNext=false;return fulfill(route,null,503)}
  const end=offset===0?50:75;
  return fulfill(route,{total:75,items:Array.from({length:end-offset},(_,index)=>({id:String(index+offset+1),at:'2026-11-30T10:00:00Z',actor:'测试员工',action:`办理记录 ${index+offset+1}`})),next_cursor:end===50?'50':null});
 });
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/#/internal/alert-board`);
 await page.locator('.channel-group').first().getByRole('button',{name:'查看详情',exact:true}).click();
 const drawer=page.locator('.board-detail-drawer');
 await drawer.getByText('测试员工 · 办理记录 50',{exact:true}).waitFor();
 await drawer.getByRole('button',{name:'加载更多时间线',exact:true}).click();
 await drawer.getByRole('button',{name:'重试加载时间线',exact:true}).waitFor();
 assert.equal(await drawer.getByText('测试员工 · 办理记录 1',{exact:true}).count(),1);
 await drawer.getByRole('button',{name:'重试加载时间线',exact:true}).click();
 await drawer.getByText('测试员工 · 办理记录 75',{exact:true}).waitFor();
 assert.equal(await drawer.getByText('测试员工 · 办理记录 50',{exact:true}).count(),1);
 assert.equal(await drawer.getByRole('button',{name:'加载更多时间线',exact:true}).count(),0);
 assert.deepEqual(errors,[]);
 console.log('PASS: timeline beyond 50, retry preserves earlier records, no duplication, end of pagination');
} finally {await browser?.close();await server.close()}
