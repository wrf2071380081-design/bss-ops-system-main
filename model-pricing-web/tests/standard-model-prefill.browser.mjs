import assert from "node:assert/strict";
import { createServer } from "vite";
import { chromium } from "playwright";

Object.assign(process.env, { VITE_AUTH_ENABLED: "false", VITE_MOCK_ENABLED: "false", VITE_API_BASE_URL: "/api" });
const entry = `
import { createApp } from "vue";
import { createPinia } from "pinia";
import { createRouter, createWebHistory } from "vue-router";
import ElementPlus from "element-plus";
import "element-plus/dist/index.css";
import List from "/src/views/internal/models/StandardModelList.vue";
import Workbench from "/src/views/internal/workbench/InternalWorkbench.vue";
import { useSessionStore } from "/src/stores/session";
const router = createRouter({history: createWebHistory(),routes:[{path:"/internal/models",component: List},{path:"/internal/workbench",component:Workbench}]});
const app = createApp(location.pathname.endsWith("workbench") ? Workbench : List), pinia = createPinia();
app.use(pinia).use(router).use(ElementPlus);
const session = useSessionStore();
session.portal = "internal";
session.user = { id: "5", name: "员工" };
session.permissionCodes = ["M1:V", "M1:E"];
router.isReady().then(() => app.mount("#app"));
`;
const fixture = {
  name: "model-prefill-fixture",
  resolveId(id) { if (id === "/@prefill-test") return "\0prefill-test"; },
  load(id) { if (id === "\0prefill-test") return entry; },
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (!req.url.startsWith("/internal/")) return next();
      res.setHeader("Content-Type", "text/html; charset=utf-8");
      res.end(await server.transformIndexHtml(req.url, '<html><body><div id="app"></div><script type="module" src="/@prefill-test"></script></body></html>'));
    });
  },
};
const id = "12345678-1234-1234-1234-123456789abc";
const model = {
  company: "智谱", name: "GLM Sample", official_id: "glm-sample", model_type: "TEXT", input_modalities: ["TEXT"], output_modalities: ["TEXT"],
  capacity: [{ key: "context_window", disclosure: "DISCLOSED", value: "128000" }], api_access: [], abilities: [], lifecycle: [],
  price_items: [{ item_key: "standard_input", label: "输入", task_type: "TEXT_INPUT", amount: "2", currency: "CNY", unit_code: "TOKEN",
    unit_quantity: "1000000", condition: "标准 API 计费", dimensions: {}, source_url: "https://example.org/pricing" }],
  sources: [{ url: "https://example.org/docs", source_kind: "OFFICIAL_DOCS", label: "官网" }],
};
const stored = {
  ...model, id: "7", revision: "2", version_no: "2", maintainer_id: "5", checked_at: "2026-12-03",
  price_items: [{ ...model.price_items[0], amount: "1" }], status: "ACTIVE", verify_status: "INCOMPLETE", missing_fields: [],
  permissions: { can_edit: true, can_verify: false }, quote_readiness: { ready: false, reasons: [], standard_model_version_no: "2" },
};
const server = await createServer({ plugins: [fixture], server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: "msedge", headless: true });
  const page = await browser.newPage();
  page.setDefaultTimeout(12000);
  const errors = [], saves = [], starts = [];
  let existing = false, failed = false;
  const polls = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/internal/**", async route => {
    const req = route.request(), path = new URL(req.url()).pathname;
    let data = {};
    if (path.endsWith("/queue")) data = { protocol: "catalog-update-v1", page: 1, rows: [], total: 0, batches: [], canStart: true, canSync: true };
    if (path.includes("/workbench")) data = path.endsWith("/options") ? { actions: [], entity_types: [], operators: [] } : { list: [], total: 0, page: 1, size: 20 };
    if (path.endsWith("/prefill")) {
      starts.push(req.postDataJSON());
      data = failed ? { taskId: id, status: "FAILED", message: "官网暂不可用" } : { taskId: id, status: "QUEUED" };
    } else if (path.endsWith("/prefill/" + id)) data = polls.shift() ?? { taskId: id, status: "SUCCEEDED", model, existingModelId: existing ? "7" : undefined };
    else if (path.endsWith("/manual-completion")) { saves.push(req.postDataJSON()); data = stored; }
    else if (path.endsWith("/standard-models/7")) data = stored;
    else if (path.endsWith("/filter-options")) data = { companies: ["智谱"], suppliers: [], has_more: false };
    else if (path.endsWith("/standard-models")) data = { list: [stored], page: 1, size: 100, total: 1 };
    else if (req.method() !== "GET") errors.push(req.method() + " " + path);
    return route.fulfill({ json: { code: 0, data } });
  });
  const url = "http://127.0.0.1:" + server.httpServer.address().port + "/internal/models";
  const dialog = page.locator(".standard-model-dialog");
  const button = name => dialog.getByRole("button", { name, exact: true });
  const field = name => dialog.getByLabel(name, { exact: true });
  const nextPoll = () => page.waitForResponse(response => response.url().endsWith("/prefill/" + id));
  const waitValue = async (name, value) => {
    const deadline = Date.now() + 12000;
    while (await field(name).inputValue() !== value) {
      if (Date.now() > deadline) assert.equal(await field(name).inputValue(), value, name);
      await page.waitForTimeout(50);
    }
  };
  const nameField = field("官方标准名称"), idField = field("官方 Model ID／版本");
  const fillButton = button("智能补全");
  await page.goto(url);
  await page.getByRole("button", { name: "＋ 新增模型" }).click();
  assert.equal(await button("智能补全").isDisabled(), true);
  await dialog.locator(".prefill-trigger").hover();
  await page.getByText("请选择厂商，并填写官方标准名称或官方 Model ID／版本").waitFor();
  assert.equal(await dialog.locator(".is-required").count(), 4);
  assert.equal(await dialog.locator("textarea[placeholder]").count(), 0);
  assert.equal(await field("原厂官方资料 URL").getAttribute("placeholder"), "https://");
  await button("保存并留痕").click();
  await dialog.getByText("请填写官方标准名称", { exact: true }).waitFor();
  assert.equal(await dialog.locator(".el-form-item__error").count(), 4);
  assert.equal(saves.length, 0);
  await nameField.fill(model.name);
  assert.ok(await fillButton.isDisabled());
  await nameField.fill("   ");
  await field("厂商").click();
  await page.getByRole("option", { name: "智谱" }).click();
  assert.ok(await fillButton.isDisabled());
  await nameField.fill("  " + model.name + " ");
  assert.ok(await fillButton.isEnabled());
  polls.push({ taskId: id, status: "RUNNING", model: { ...model, official_id: "" } });
  const pending = nextPoll();
  await fillButton.click();
  await pending;
  await button("补全中…").waitFor();
  assert.equal(await dialog.locator(".prefill").count(), 0);
  assert.equal(await idField.inputValue(), "");
  assert.equal(await field("容量与规格").inputValue(), "");
  await button("撤销").waitFor();
  assert.deepEqual(starts.at(-1), { company: "智谱", name: model.name });
  assert.equal(await idField.inputValue(), model.official_id);
  assert.equal(await nameField.inputValue(), "  " + model.name + " ");
  assert.equal(await dialog.locator(".is-error").count(), 0);
  assert.match(await dialog.locator(".prefill-stats").innerText(), /已补全 4 类资料 · 1 条价格/);
  assert.equal(await dialog.locator(".prefill-details").count(), 0);
  await button("查看详情").click();
  await dialog.getByText("官方来源", { exact: true }).waitFor();
  await button("撤销").click();
  assert.equal(await idField.inputValue(), "");
  assert.equal(await field("第2项币种").inputValue(), "USD");
  await nameField.fill("");
  await idField.fill(model.official_id);
  await fillButton.click();
  await button("撤销").waitFor();
  assert.deepEqual(starts.at(-1), { company: "智谱", officialId: model.official_id });
  assert.equal(await nameField.inputValue(), model.name);
  assert.equal(await dialog.locator(".autofilled").filter({ hasText: "官方标准名称" }).count(), 1);
  await button("撤销").click();
  assert.equal(await nameField.inputValue(), "");
  polls.push({ taskId: id, status: "SUCCEEDED", model: { ...model, name: undefined } });
  await fillButton.click();
  await button("撤销").waitFor();
  assert.equal(await nameField.inputValue(), "");
  await button("查看详情").click();
  assert.match(await dialog.locator(".prefill-details").textContent(), /未取得：官方标准名称/);
  await button("保存并留痕").click();
  await dialog.getByText("请填写官方标准名称", { exact: true }).waitFor();
  assert.equal(saves.length, 0);
  await button("撤销").click();
  await nameField.fill("另一型号");
  polls.push({ taskId: id, status: "AMBIGUOUS", message: "名称和 ID 不一致，请确认型号", choices: [
    { company: model.company, name: model.name, officialId: model.official_id },
    { company: model.company, officialId: "glm-other" },
  ] });
  await fillButton.click();
  await dialog.getByText("名称和 ID 不一致，请确认型号").waitFor();
  assert.equal(await nameField.inputValue(), "另一型号");
  assert.equal(await field("第1项币种").inputValue(), "USD");
  await button("智谱 · GLM Sample · glm-sample").click();
  await button("撤销").waitFor();
  assert.equal(await nameField.inputValue(), model.name);
  assert.equal(await field("第1项币种").inputValue(), "CNY");
  await button("撤销").click();
  assert.equal(await nameField.inputValue(), "另一型号");
  assert.equal(await field("第1项币种").inputValue(), "USD");
  await field("官方标准名称").fill(model.name);
  await field("官方 Model ID／版本").fill(model.official_id);
  polls.push({ taskId: id, status: "RUNNING", model: { ...model, price_items: [], capacity: [] }, message: "已取得原厂资料" });
  await button("智能补全").click();
  await field("容量与规格").fill("上下文：32000");
  await waitValue("原厂官方资料 URL", model.sources[0].url);
  assert.equal(await field("原厂官方资料 URL").inputValue(), model.sources[0].url);
  await button("智能补全").waitFor();
  await button("撤销").waitFor();
  assert.deepEqual(starts.at(-1), { company: "智谱", name: model.name, officialId: model.official_id });
  assert.equal(await field("容量与规格").inputValue(), "上下文：32000");
  assert.equal(await field("第1项币种").inputValue(), "CNY");
  assert.equal(await field("第2项币种").count(), 0);
  assert.equal(saves.length, 0);
  await button("采用官网值").click();
  assert.match(await field("容量与规格").inputValue(), /128000/);
  await field("核心能力").fill("Thinking ✓");
  await button("撤销").click();
  assert.equal(await field("容量与规格").inputValue(), "上下文：32000");
  assert.equal(await field("核心能力").inputValue(), "Thinking ✓");
  assert.equal(await field("第2项币种").inputValue(), "USD");
  assert.equal(await field("原厂官方资料 URL").inputValue(), "");
  await button("智能补全").click();
  await field("原厂官方资料 URL").fill("https://example.org/manual");
  await page.waitForTimeout(1800);
  assert.equal(await field("第1项币种").inputValue(), "USD");
  const partial = { ...model, input_modalities: ["TEXT", "FILE"], price_items: [], sources: [] };
  const full = { ...partial, price_items: model.price_items, sources: model.sources,
    lifecycle: [{ key: "release_date", value: "", disclosure: "UNDISCLOSED" }] };
  polls.push(
    { taskId: id, status: "RUNNING", revision: 4, message: "正在检索相关型号", model: { ...model, official_id: "glm-other" } },
    { taskId: id, status: "RUNNING", revision: 1, message: "已找到规格", model: partial },
    { taskId: id, status: "RUNNING", revision: 1, message: "正在检索价格", model: partial },
    { taskId: id, status: "RUNNING", revision: 2, message: "已取得价格", model: full },
    { taskId: id, status: "SUCCEEDED", revision: 2, issues: ["访问失败：限流页面", "解析失败：时段说明"], model: full }
  );
  const firstPoll = nextPoll();
  await button("智能补全").click();
  await firstPoll;
  assert.equal(starts.at(-1).officialUrl, "https://example.org/manual");
  assert.equal(await field("第1项币种").inputValue(), "USD");
  await waitValue("输入／输出模态", "输入：文本、文件\n输出：文本");
  assert.match(await field("输入／输出模态").inputValue(), /文本、文件/);
  await field("容量与规格").fill("上下文：64000");
  await nextPoll();
  assert.equal(await field("容量与规格").inputValue(), "上下文：64000");
  await waitValue("第1项币种", "CNY");
  assert.equal(await field("第1项币种").inputValue(), "CNY");
  await button("查看详情").click();
  await dialog.getByText("访问失败：限流页面").waitFor();
  await dialog.getByText("解析失败：时段说明").waitFor();
  await dialog.getByText(/官网明确未披露：发布日期/).waitFor();
  assert.equal(await field("第2项币种").count(), 0);
  assert.equal(await field("原厂官方资料 URL").inputValue(), "https://example.org/manual");
  assert.match(await dialog.locator(".prefill-stats").textContent(), /1 条价格/);
  assert.match(await dialog.locator(".prefill-details").textContent(), /本次未取得：核心能力、API/);
  await field("API、限流与访问条件").fill("API 接口：/api");
  assert.match(await dialog.locator(".prefill-details").textContent(), /本次未取得：核心能力、API/);
  await dialog.getByText("补充计费信息", { exact: true }).click();
  assert.equal(await field("第1项上下文档位").isVisible(), true);
  assert.equal(await field("第1项分辨率").isVisible(), false);
  await button("更多计费条件").click();
  await field("第1项适用地区").fill("中国");
  await button("收起更多计费条件").click();
  assert.equal(await field("第1项适用地区").isVisible(), true);
  await field("第1项适用地区").fill("");
  await button("采用官网值").click();
  assert.match(await field("容量与规格").inputValue(), /128000/);
  await button("撤销").click();
  assert.equal(await field("容量与规格").inputValue(), "上下文：64000");
  assert.equal(await field("第1项币种").inputValue(), "USD");
  assert.equal(await field("输入／输出模态").inputValue(), "");
  assert.equal(await field("API、限流与访问条件").inputValue(), "API 接口：/api");
  assert.equal(saves.length, 0);
  await button("智能补全").click();
  await field("官方 Model ID／版本").fill("changed");
  await page.waitForTimeout(1800);
  assert.equal(await field("第1项币种").inputValue(), "USD");
  await field("官方 Model ID／版本").fill(model.official_id);
  polls.push({ taskId: id, status: "RUNNING", model });
  await fillButton.click();
  await waitValue("第1项币种", "CNY");
  await field("第1项官方单价").fill("9");
  await idField.fill("employee-id");
  await fillButton.waitFor();
  assert.equal(await idField.inputValue(), "employee-id");
  assert.equal(await field("第3项官方单价").inputValue(), "9");
  assert.equal(await field("原厂官方资料 URL").inputValue(), "https://example.org/manual");
  await button("移除第3项计费项").click();
  await idField.fill(model.official_id);
  await field("原厂官方资料 URL").fill("https://example.org/docs?token=private");
  polls.push({ taskId: id, status: "RUNNING", revision: 1, model, message: "已回填首批资料" });
  await button("智能补全").click();
  await waitValue("第1项币种", "CNY");
  assert.equal(starts.at(-1).officialUrl, undefined);
  assert.equal(await field("原厂官方资料 URL").inputValue(), "https://example.org/docs?token=private");
  await button("撤销").click();
  await page.waitForTimeout(1800);
  assert.equal(await field("第1项币种").inputValue(), "USD");
  await field("原厂官方资料 URL").fill("");
  failed = true;
  await button("智能补全").click();
  await dialog.getByText(/官网暂不可用/).waitFor();
  failed = false;
  existing = true;
  await button("重试").click();
  await button("打开已有记录").waitFor();
  assert.equal(await field("核心能力").inputValue(), "Thinking ✓");
  assert.equal(await button("保存并留痕").isEnabled(), true);
  await button("取消").click();
  await page.getByRole("button", { name: "放弃修改" }).click();
  await dialog.waitFor({ state: "hidden" });
  for (existing of [false, true]) {
    await page.goto(url + "?prefillTask=" + id);
    await dialog.locator(".prefill").waitFor();
    await page.locator(".standard-model-dialog .el-loading-mask").waitFor({ state: "hidden" });
    assert.equal(await field("官方标准名称").inputValue(), model.name);
    if (existing) {
      assert.equal(await field("第1项官方单价").inputValue(), "1");
      await button("采用官网值").click();
    }
    assert.equal(await field("第1项官方单价").inputValue(), "2");
    await button("保存并留痕").click();
    await dialog.waitFor({ state: "hidden" });
  }
  assert.equal(saves.length, 2);
  assert.equal(saves[0].expected_revision, undefined);
  assert.equal(saves[1].expected_revision, "2");
  assert.equal(saves[0].price_items[0].currency, "CNY");
  const batch = "bd09f901-079e-4ae6-a1b9-f1d9016a8783";
  const queue = page.waitForRequest(request => request.url().includes("/model-capture/queue"));
  await page.goto(url.replace("/models", "/workbench") + "?catalogReview=1&captureBatch=" + batch);
  await page.getByRole("dialog", { name: "模型抓取审核" }).waitFor();
  assert.equal(new URL((await queue).url()).searchParams.get("batchId"), batch);
  assert.deepEqual(errors, []);
  console.log("PASS 智能补全、分批回填、重复版本、可选来源、统计、计费条件、冲突采纳与撤销、过期结果、失败继续手填、DSH 新增与已有模型草稿、显式保存");
} finally { await browser?.close(); await server.close(); }
