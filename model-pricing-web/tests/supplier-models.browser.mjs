import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { createServer } from "vite";

/**
 * 供应商「模型管理」页 · 原型第二版契约（2026-10-28）。
 *
 * 盯住原型里那几条硬要求：
 *   1. 核对需求 05 展示列、列序和供货报价系数的位置；
 *      没有「调用量」「错误数」「统计时间」这些旧版元素；
 *   2. 接入状态只显示「待接入 / 已接入 / 已下架」，不再带「测试待完成」小字；
 *   3. 系数去尾零（0.6000 → 0.6）；
 *   4. 已下架整行置灰；
 *   5. 三组勾选筛选 + 搜索即时生效，筛选无结果显示「当前筛选暂无数据」；
 *   6. 价格变更按钮存在。
 */
const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || "playwright");
process.env.VITE_AUTH_ENABLED = "false";
process.env.VITE_MOCK_ENABLED = "false";
process.env.VITE_API_BASE_URL = "/api";

const entry = `import {createApp,h} from 'vue';import {createPinia} from 'pinia';import {createRouter,createWebHistory,RouterView} from 'vue-router';import ElementPlus from 'element-plus';import zhCn from 'element-plus/es/locale/lang/zh-cn';import 'element-plus/dist/index.css';import Page from '/src/views/supplier/SupplierModels.vue';import {useSessionStore} from '/src/stores/session.ts';const pinia=createPinia();const router=createRouter({history:createWebHistory(),routes:[{path:'/__supplier-models',component:Page}]});const app=createApp({render:()=>h(RouterView)});app.use(pinia).use(router).use(ElementPlus,{locale:zhCn});const session=useSessionStore(pinia);session.user={id:'71',name:'供应商甲',roleLabel:'供应商'};session.portal='supplier';router.isReady().then(()=>app.mount('#app'));`;

const plugin = {
  name: "supplier-models-page-test",
  resolveId(id) { return id === "/@supplier-models-entry" ? "\0supplier-models-entry" : null; },
  load(id) { return id === "\0supplier-models-entry" ? entry : null; },
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (new URL(req.url, "http://127.0.0.1").pathname !== "/__supplier-models") return next();
      res.setHeader("Content-Type", "text/html");
      res.end(await server.transformIndexHtml(req.url, '<html lang="zh-CN"><head><meta charset="utf-8"><style>body{margin:0;padding:24px;font-family:"Microsoft YaHei",sans-serif}*{box-sizing:border-box}</style></head><body><div id="app"></div><script type="module" src="/@supplier-models-entry"></script></body></html>'));
    });
  },
};

const row = (id, model, supplierModel, company, type, coefficient, state, extra = {}) => ({
  id, standard_model_id: id, model_name: model, official_id: `${id}-official`, company, model_type: type,
  supplier_model_id: supplierModel, region: "CN", coefficient, state, ever_admitted: state === "ADMITTED", revision: "1",
  test: { status: "COMPLETED", connectivity_tested: true, connectivity_passed: true, stress_tested: true, stress_passed: true, valid: true, connection_ms: "87.00", rps: "28.40", tps: "24500.00" },
  quote_readiness: { eligible: state === "ADMITTED", blocked_reasons: state === "ADMITTED" ? [] : ["RESOURCE_NOT_ADMITTED"] },
  ...extra,
});
const fixtures = [
  row("31", "DeepSeek-V3", "DeepSeek-V3", "DeepSeek", "TEXT", "0.7500", "ADMITTED", {
    resource_type: "专属资源",
    admission_connectivity: { passed: false, connection_ms: "0.00" },
  }),
  row("32", "GPT-4.1", "GPT-4.1", "OpenAI", "TEXT", "0.8000", "ADMITTED", {
    admission_connectivity: { passed: true, connection_ms: null },
  }),
  row("33", "图片能力模型 03", "fast/demo17-model-2", "示例多模态研究院", "IMAGE", "0.4300", "OFFLINE", { ever_admitted: true }),
];

let server, browser;
try {
  server = await createServer({ plugins: [plugin], server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
  await server.listen();
  browser = await chromium.launch({ headless: true, channel: "msedge" });
  const page = await browser.newPage({ viewport: { width: 1500, height: 1000 } });
  page.setDefaultTimeout(15000);
  page.on("pageerror", error => { throw error; });

  await page.route("**/api/supplier/**", async route => {
    const url = new URL(route.request().url());
    const send = data => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ code: 0, message: "ok", requestId: "models-test", data }) });
    if (url.pathname === "/api/supplier/models/filter-options") {
      return send({
        // 与后端一致：公司来自数据，模型类型/接入状态是固定枚举（原型四项 / 三档）。
        companies: [...new Set(fixtures.map(item => item.company))],
        model_types: ["TEXT", "IMAGE", "VIDEO", "AUDIO"],
        states: ["PENDING_ACCESS", "ADMITTED", "OFFLINE"],
      });
    }
    if (url.pathname !== "/api/supplier/models") return route.fulfill({ status: 404, contentType: "application/json", body: '{"code":404,"message":"unexpected","data":null}' });
    return send({ total: fixtures.length, hidden_total: 0, page: 1, size: 100, list: fixtures });
  });

  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/__supplier-models`);
  await page.getByText("DeepSeek-V3").first().waitFor();

  // 1. 列定义
  const headers = (await page.locator(".model-table .el-table__header th").allInnerTexts()).map(text => text.replace(/\s+/g, "")).filter(Boolean);
  assert.deepEqual(headers, ["对应标准模型", "模型公司", "模型类型", "接口模型ID", "上架平台", "资源类型",
    "连通结论", "连通耗时（ms）", "评级", "接入状态", "当前供货报价系数", "操作"]);
  const tested = page.locator(".el-table__body tr").filter({ hasText: "DeepSeek-V3" });
  await tested.getByRole("cell", { name: "未通过", exact: true }).waitFor();
  await tested.getByRole("cell", { name: "0.00", exact: true }).waitFor();
  await tested.getByRole("cell", { name: "专属资源", exact: true }).waitFor();
  await tested.getByRole("cell", { name: "未评级", exact: true }).waitFor();
  const untested = page.locator(".el-table__body tr").filter({ hasText: "fast/demo17-model-2" });
  await untested.getByRole("cell", { name: "未填写", exact: true }).waitFor();
  assert.equal(await untested.getByRole("cell", { name: "未测试", exact: true }).count(), 2);
  assert.ok(!headers.some(text => text.includes("调用量")), "不应再有「调用量」列");
  assert.ok(!headers.some(text => text.includes("错误数")), "不应再有「错误数」列");
  assert.equal(await page.getByText("统计时间").count(), 0, "不应再有「统计时间」控件");

  // The rightmost columns stay clickable on the left and meet their natural table edge on the right.
  const table = page.locator(".model-table");
  const scrollArea = table.locator(".el-table__body-wrapper .el-scrollbar__wrap");
  await scrollArea.evaluate(element => { element.scrollLeft = 0; });
  const positions = () => scrollArea.evaluate(element => {
    const table = element.querySelector("table");
    const [price, operations] = [...table.tBodies[0].rows[0].cells].slice(-2);
    return {
      viewportRight: element.getBoundingClientRect().left + element.clientWidth,
      tableRight: table.getBoundingClientRect().right,
      priceRight: price.getBoundingClientRect().right,
      operationsLeft: operations.getBoundingClientRect().left,
      operationsRight: operations.getBoundingClientRect().right,
      scrollLeft: element.scrollLeft,
    };
  });
  const left = await positions();
  assert.equal(left.scrollLeft, 0);
  assert.ok(left.tableRight > left.viewportRight + 1, "the fixture must overflow horizontally");
  assert.ok(Math.abs(left.operationsRight - left.viewportRight) <= 1, "operations should stick to the visible right edge");
  assert.ok(Math.abs(left.priceRight - left.operationsLeft) <= 1, "the price column should stick beside operations");
  // Playwright's locator.click scrolls the enclosing table even for a visible sticky cell.
  await page.locator(".supplier-model-panel .el-loading-mask:visible").first().waitFor({ state: "hidden" });
  const removeButton = await tested.getByRole("button", { name: "申请下架", exact: true }).boundingBox();
  assert.ok(removeButton);
  await page.mouse.click(removeButton.x + removeButton.width / 2, removeButton.y + removeButton.height / 2);
  const removeDialog = page.getByRole("dialog", { name: "申请下架" });
  await removeDialog.waitFor();
  assert.equal((await positions()).scrollLeft, 0, "the row action should be reachable without scrolling");
  await removeDialog.getByRole("button", { name: "取消", exact: true }).click();
  await scrollArea.evaluate(element => { element.scrollLeft = element.scrollWidth; });
  const right = await positions();
  assert.ok(right.scrollLeft > 0);
  assert.ok(Math.abs(right.operationsRight - right.tableRight) <= 1, "operations should meet their natural position at the end");
  assert.ok(Math.abs(right.priceRight - right.operationsLeft) <= 1, "the last two columns should remain adjacent");
  await scrollArea.evaluate(element => { element.scrollLeft = 0; });

  // 2. 系数去尾零 + 模型类型中文 + 状态话术
  const bodyText = await page.locator(".model-table .el-table__body").innerText();
  assert.ok(bodyText.includes("0.75") && !bodyText.includes("0.7500"), "系数应去尾零展示");
  assert.ok(bodyText.includes("文本") && bodyText.includes("图片"), "模型类型应显示中文");
  assert.equal(await page.getByText("测试待完成").count(), 0, "状态不应再带「测试待完成」小字");
  assert.ok(bodyText.includes("已下架"), "应显示「已下架」");

  // 3. 已下架整行置灰
  assert.equal(await page.locator(".el-table__body tr.row-muted").count(), 1, "已下架行应整行置灰（row-muted）");

  // 3.5 筛选项是固定枚举：模型类型四项（文本/图片/视频/音频）、接入状态三档（待接入/已接入/已下架）
  const triggers = page.locator(".filters .filter-trigger");
  const openMenu = async index => {
    await triggers.nth(index).click();
    // popover 是懒渲染 + 有展开动画：等它真正可见再读，否则拿到空数组。
    const menu = page.locator(".filter-popover:visible");
    await menu.waitFor();
    assert.equal(await menu.count(), 1, "同一时刻只应有一个筛选弹层可见");
    return menu;
  };
  // 点触发按钮自身收合，比点空白更可靠（点空白依赖 close-on-click-outside 的判定）。
  const closeMenu = async (index, menu) => {
    await triggers.nth(index).click();
    await menu.waitFor({ state: "hidden" });
  };
  const readOptions = async index => {
    const menu = await openMenu(index);
    const labels = (await menu.locator(".el-checkbox__label").allInnerTexts()).map(text => text.trim());
    await closeMenu(index, menu);
    return labels;
  };
  assert.deepEqual(await readOptions(0), ["文本", "图片", "视频", "音频"], "模型类型应固定四项");
  assert.deepEqual(await readOptions(2), ["待接入", "已接入", "已下架"], "接入状态应固定三档");

  // 4. 勾选筛选：模型类型选「图片」只剩一行
  const typeMenu = await openMenu(0);
  await typeMenu.locator(".el-checkbox__label").filter({ hasText: "图片" }).click();
  await closeMenu(0, typeMenu);
  await page.waitForTimeout(300);
  assert.equal(await table.locator(".el-table__body tr").count(), 1, "选「图片」后应只剩 1 行");

  // 5. 筛选无结果 → 空态文案
  await page.locator(".search input").fill("不存在的模型");
  await page.waitForTimeout(300);
  await page.getByText("当前筛选暂无数据").waitFor();

  // 6. 重置 + 排序
  await page.getByRole("button", { name: "重置" }).click();
  await page.waitForTimeout(300);
  assert.equal(await table.locator(".el-table__body tr").count(), 3, "重置后应恢复 3 行");
  await table.locator(".el-table__header th").filter({ hasText: "当前供货报价系数" }).click();
  await page.waitForTimeout(300);
  const firstRow = await table.locator(".el-table__body tr").first().innerText();
  assert.ok(firstRow.includes("图片能力模型 03"), `按系数升序首个应是 0.43 那条，实际：${firstRow}`);

  const priceCell = tested.getByRole("cell").nth(headers.indexOf("当前供货报价系数") + 1);
  await priceCell.getByRole("button", { name: "计费明细", exact: true }).waitFor();
  await priceCell.getByRole("button", { name: "申请改价", exact: true }).waitFor();
  await tested.getByRole("button", { name: "申请下架", exact: true }).click();
  await page.getByRole("dialog", { name: "申请下架" }).getByRole("button", { name: "取消", exact: true }).click();
  await untested.getByRole("button", { name: "申请上架", exact: true }).click();
  await page.getByRole("dialog", { name: "申请上架" }).getByRole("button", { name: "取消", exact: true }).click();
  await untested.locator(".el-checkbox__inner").click();
  await page.getByRole("button", { name: "批量上架", exact: true }).click();
  await page.getByRole("dialog", { name: "申请上架" }).waitFor();

  console.log("PASS: 模型管理展示列、价格操作、筛选排序及上下架申请入口通过验证。");
} finally {
  await browser?.close();
  await server?.close();
}
