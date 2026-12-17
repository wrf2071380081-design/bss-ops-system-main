import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {chromium} from 'playwright';
process.env.VITE_AUTH_ENABLED='false';process.env.VITE_MOCK_ENABLED='false';process.env.VITE_API_BASE_URL='/api';
const entry=`import {createApp,h} from 'vue';import {createPinia} from 'pinia';import ElementPlus from 'element-plus';import 'element-plus/dist/index.css';import List from '/src/views/internal/models/StandardModelList.vue';import {useSessionStore} from '/src/stores/session';const pinia=createPinia(),app=createApp({render:()=>h(List)});app.use(pinia);const session=useSessionStore();session.user={id:'5',name:'测试员工',roleLabel:'模型运营'};session.permissionCodes=['M1:V','M1:E'];app.use(ElementPlus).mount('#app');`;
const plugin={name:'profile-fixture',resolveId(id){if(id==='/@profile')return '\0profile'},load(id){if(id==='\0profile')return entry},configureServer(server){server.middlewares.use(async(req,res,next)=>{if(!req.url.startsWith('/__profile'))return next();res.setHeader('Content-Type','text/html');res.end(await server.transformIndexHtml(req.url,'<html><body><div id="app"></div><script type="module" src="/@profile"></script></body></html>'))})}};
const capacity={key:'max_output_scope',label:'最大输出',value:'8192',disclosure:'DISCLOSED',unit:'TOKEN',semantics:'SHARED_WINDOW',condition:'标准模式',source_url:'https://example.com/limits',quote:'Max output: 8192'};
const price={item_key:'input_cn',label:'输入',task_type:'TEXT_INPUT',amount:'1',currency:'USD',unit_code:'TOKEN',unit_quantity:'1000000',condition:'标准 API 计费',dimensions:{region:'中国内地',context_tier:'0-128K',valid_from:'2026-01-01'},source_url:'https://example.com/pricing'};
const model={id:'1',maintainer_id:'3',revision:'1',version_no:'1',company:'DeepSeek',name:'展示名称',official_id:'fixture-model',model_type:'TEXT',input_modalities:['TEXT'],output_modalities:['TEXT'],capacity:[capacity],price_items:[price,{...price,item_key:'input_overseas',amount:'2',dimensions:{region:'海外',context_tier:'0-128K'}}],abilities:[{key:'vision',state:'UNVERIFIED',description:'待核实'}],api_access:[],lifecycle:[],sources:[],checked_at:'2026-11-01',status:'ACTIVE',verify_status:'INCOMPLETE',permissions:{can_edit:true,can_verify:false},missing_fields:[],quote_readiness:{ready:false,reasons:[],standard_model_version_no:'1'}};
let server,browser;
try{
 server=await createServer({plugins:[plugin],server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();
 browser=await chromium.launch({channel:'msedge',headless:true});const page=await browser.newPage({viewport:{width:1600,height:1000}});page.setDefaultTimeout(12000);const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.route('**/api/internal/**',async route=>{const url=new URL(route.request().url());let data;
  if(url.pathname.endsWith('/filter-options'))data={companies:['DeepSeek'],suppliers:[],has_more:false};
  else if(url.pathname.endsWith('/queue'))data={protocol:'catalog-update-v1',rows:[],pendingCount:0,total:0,batches:[],vendors:[]};
  else data={list:[model],total:1,page:1,size:100};
  await route.fulfill({json:{code:0,data}});
 });
 const base=`http://127.0.0.1:${server.httpServer.address().port}/__profile`;
 await page.goto(base);await page.getByText('展示名称',{exact:true}).waitFor();
 const text=await page.locator('body').innerText();assert.match(text,/8,192 Token.*共享窗口.*标准模式/);assert.match(text,/中国内地/);assert.match(text,/海外/);assert.doesNotMatch(text,/max_output_scope|SHARED_WINDOW/);
 assert.deepEqual(errors,[]);
 console.log('PASS scoped specification and regional prices (mock API)');
}finally{await browser?.close();await server?.close()}
