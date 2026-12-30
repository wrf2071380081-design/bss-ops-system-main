import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

process.env.VITE_MOCK_ENABLED = "false";
process.env.VITE_API_BASE_URL = "/api";
const entry = `
import { createApp, h } from "vue";
import { createPinia } from "pinia";
import ElementPlus from "element-plus";
import "element-plus/dist/index.css";
import Panel from "/src/views/internal/resources/ResourceReportsPanel.vue";
import Review from "/src/views/internal/suppliers/SupplierSubmissionReview.vue";
import Flow from "/src/views/internal/workbench/SubmissionFlowDialog.vue";
import { createMemoryHistory, createRouter } from "vue-router";
import { submissionFlowsApi } from "/src/api/submissionFlows";
import { workbenchApi } from "/src/modules/workbench/api/workbench";
import { useSessionStore } from "/src/stores/session";
const pinia = createPinia();
const mode = location.search;
const router = createRouter({ history: createMemoryHistory(), routes: [{ path: "/:submissionId", component: Review }] });
await router.push("/31");
workbenchApi.people = async () => [];
submissionFlowsApi.get = async () => ({
  id:"31", revision:"1", kind:"MODEL_NEW", status:"PENDING_APPROVAL", submitted_at:"2026-12-29T04:00:00Z",
  supplier_name:"示例供应商", can_approve:true, can_handle:false, nodes:[],
  rows:[{ id:"41", model_id:"5", model_name:"示例模型", coefficient:"0.5", resource_id:"",
    interface_model_id:"sample", connectivity_job_id:"21", stress_job_id:"22", test_report_id:"99", probe_status:"PASS" },
    { id:"42", model_id:"6", model_name:"无任务模型", coefficient:"0.6", resource_id:"", interface_model_id:"empty" }],
});
const app = createApp({render: () => mode === "?review" ? h(Review) : mode === "?flow" ? h(Flow, {id:"31"}) :
  h(Panel, {resourceID:"11",modelName:"示例模型"})}).use(pinia).use(ElementPlus).use(router);
const session = useSessionStore(pinia);
session.user = {id:"7",name:"示例员工"};
session.portal = "internal";
app.mount("#app");
`;
const plugin = {
  name: "inspector-report-test",
  resolveId: id => id === "/@report-test" ? "\0report-test" : null,
  load: id => id === "\0report-test" ? entry : null,
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (req.url.split("?")[0] !== "/__report-test") return next();
      res.setHeader("Content-Type", "text/html; charset=utf-8");
      res.end(await server.transformIndexHtml(req.url, '<div id="app"></div><script type="module" src="/@report-test"></script>'));
    });
  },
};

const stamp = "2026-12-29T04:00:00Z";
const row = {
  id: "21", test_job_id: "21", test_report_id: "99", resource_id: "11", status: "COMPLETED",
  source: "INTERNAL", scene: "内部测试", operator_name: "示例员工", test_item: "protocolprobe",
  created_at: stamp, tested_at: stamp, finished_at: stamp, target_matches: true,
  connectivity_passed: true, pressure_passed: null, metrics: { connection_ms: "86", rps: null, tps: null },
  cache_stats: { report_id: "21", status: "NOT_PROVIDED" }, files: [],
};
const server = await createServer({ plugins: [plugin], server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: process.env.INSPECTOR_TEST_BROWSER || "chrome" });
  const page = await browser.newPage();
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const calls = [];
  await page.route("**/*", route => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.hostname === "inspector.invalid") {
      return route.fulfill({ contentType: "text/html", body: "<p>Task " + url.searchParams.get("ticket") + "</p>" });
    }
    if (url.hostname !== "127.0.0.1") return route.abort();
    if (!url.pathname.startsWith("/api/")) return route.continue();
    const send = data => route.fulfill({ json: { code: 0, data } });
    if (url.pathname.endsWith("/uploaded-reports")) return send({ list: [] });
    if (url.pathname.endsWith("/test-reports")) return send({ page: 1, size: 10, total: 1, list: [row] });
    if (url.pathname.endsWith("/test-reports/21")) return send(row);
    if (url.pathname.endsWith("/performance-attachments")) return send({list:[]});
    calls.push(req.method() + " " + url.pathname);
    if (calls.length > 2) return route.fulfill({ status: 404, json: { code: 404, message: "not available" } });
    return send({ src: "https://inspector.invalid/embed/jobs/j_sample?ticket=" + calls.length, expires_at: new Date(Date.now() + 600000).toISOString() });
  });
  await page.goto("http://127.0.0.1:" + server.httpServer.address().port + "/__report-test");
  const view = page.getByRole("button", { name: "查看", exact: true });
  await view.waitFor();
  assert.equal(calls.length, 0);
  await view.click();
  const frame = page.frameLocator("iframe");
  await frame.getByText("Task 1").waitFor();
  await page.getByText("重新加载", { exact: true }).click();
  await frame.getByText("Task 2").waitFor();
  await page.getByText("返回历史列表").click();
  assert.equal(await page.locator("iframe").count(), 0);
  await view.click();
  await page.getByText("没有可访问的平台任务", { exact: false }).waitFor();
  await page.getByText("报告身份", { exact: true }).waitFor();
  assert.equal(await page.locator("iframe").count(), 0);
  assert.deepEqual(calls, Array(3).fill("POST /api/internal/resources/11/test-jobs/21/embed-ticket"));
  for (const mode of ["review", "flow"]) {
    calls.length = 0;
    await page.goto("http://127.0.0.1:" + server.httpServer.address().port + "/__report-test?" + mode);
    const buttons = page.getByRole("button", { name: "测试与报告", exact: true });
    await buttons.first().click();
    const reports = page.getByRole("region", { name: "申报行测试与报告" });
    await reports.getByText("连通性测试 · 原执行 #21").waitFor();
    assert.equal(calls.length, 0);
    for (const index of [0, 1]) {
      await reports.getByRole("button", { name: "查看", exact: true }).nth(index).click();
      await frame.getByText("Task " + (index + 1)).waitFor();
      await reports.getByText("返回测试列表").click();
      assert.equal(await page.locator("iframe").count(), 0);
    }
    await reports.getByRole("button", { name: "查看", exact: true }).first().click();
    await reports.getByText("没有可访问的平台任务", { exact: false }).waitFor();
    await reports.getByText("连通性：通过", { exact: true }).waitFor();
    await page.getByRole("button", { name: mode === "flow" ? "关闭测试报告" : "关闭", exact: true }).last().click();
    await reports.waitFor({ state: "hidden" });
    await buttons.nth(1).click();
    await reports.getByText("本申报行暂无关联的测试任务").waitFor();
    assert.deepEqual(calls, [21, 22, 21].map(job => "POST /api/internal/submissions/31/rows/41/test-jobs/" + job + "/embed-ticket"));
  }
  assert.deepEqual(errors, []);
  console.log("Inspector report: resource, submission review, workbench, reload, unmount and archive fallback passed");
} finally {
  await browser?.close();
  await server.close();
}
