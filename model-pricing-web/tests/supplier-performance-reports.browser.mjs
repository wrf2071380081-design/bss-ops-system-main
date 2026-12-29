import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

process.env.VITE_AUTH_ENABLED = "false";
process.env.VITE_MOCK_ENABLED = "false";
process.env.VITE_API_BASE_URL = "/api";
const entry = `
import { createApp, h } from "vue";
import { createPinia } from "pinia";
import { createRouter, createWebHistory, RouterView } from "vue-router";
import ElementPlus from "element-plus";
import Page from "/src/views/supplier/SupplierSubmissionNew.vue";
import { useSessionStore } from "/src/stores/session";
const pinia = createPinia();
const router = createRouter({ history: createWebHistory(), routes: [
  { path: "/__report-test", component: Page },
  { path: "/supplier/home", component: { render: () => h("p", {}, "申报历史") } },
] });
const app = createApp({ render: () => h(RouterView) }).use(pinia).use(router).use(ElementPlus);
const session = useSessionStore(pinia);
session.user = { id: "71", name: "供应商", roleLabel: "供应商" };
session.portal = "supplier";
router.isReady().then(() => app.mount("#app"));
`;
const entryPath = "/@performance-report-test";
const plugin = {
  name: "performance-report-test",
  resolveId: id => id === entryPath ? "\0performance-report-test" : null,
  load: id => id === "\0performance-report-test" ? entry : null,
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (!req.url?.startsWith("/__report-test")) return next();
      res.setHeader("Content-Type", "text/html");
      res.end(await server.transformIndexHtml(req.url, '<div id="app"></div><script type="module" src="' + entryPath + '"></script>'));
    });
  },
};

let server, browser;
try {
  server = await createServer({ plugins: [plugin], server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
  await server.listen();
  browser = await chromium.launch({ headless: true, channel: process.env.SUPPLIER_REPORT_BROWSER || "msedge" });
  const page = await browser.newPage({ viewport: { width: 1750, height: 1050 } });
  const row = {
    id: "33", client_row_id: "bf2a51b8-7b36-437f-9f0d-7607083fde20", interface_model_id: "model-original",
    standard_model_id: "15", standard_model_name: "标准模型 A", official_id: "model-official", coefficient: "0.600",
    resource_type: "官 Key",
    test_base_url: "https://api.example.com", test_api_key_configured: true, row_status: "PENDING",
    connectivity_status: "PASS", connectivity_tested: true, connectivity_passed: true, stress_tested: false, stress_passed: false,
  };
  let revision = 1;
  let reportsSubmitted = 0;
  let plainSubmitted = 0;
  let showDuplicate = true;
  const duplicate = {
    ...row, id: "34", client_row_id: "c3e33af7-8484-4a9e-a082-482e8b10e1a2", interface_model_id: "different-supplier-model",
  };
  const draft = () => ({
    id: "101", submission_no: "S101", region: "CN", kind: "MODEL_NEW", status: "DRAFT", revision: String(revision), reason: "",
    row_count: showDuplicate ? 2 : 1, rows: showDuplicate ? [row, duplicate] : [row],
    permissions: { can_edit: true, can_submit: true, can_withdraw: true }, submitted_at: null,
  });
  await page.route("**/api/supplier/**", async route => {
    const url = new URL(route.request().url());
    const send = (data, code = 0, status = 200, message = "ok") => route.fulfill({ status, json: { code, message, data } });
    if (url.pathname.endsWith("/model-options")) {
      return send({ list: [{ id: "15", name: row.standard_model_name, official_id: row.official_id, company: "供方" }] });
    }
    if (url.pathname.endsWith("/101")) {
      if (route.request().method() === "PUT") revision++;
      return send(draft());
    }
    if (url.pathname.endsWith("/submit-with-reports")) {
      reportsSubmitted++;
      const body = route.request().postDataBuffer().toString("utf8");
      assert.match(body, /name="file_33"; filename="run.HTML"/i);
      assert.ok(body.includes("<script>window.reportExecuted=true;</script>"));
      assert.match(body, /name="expected_revision"\r\n\r\n2/);
      return send(null, 10002, 400, "模拟报告上传失败");
    }
    if (url.pathname.endsWith("/submit")) {
      plainSubmitted++;
      return send({ id: "101", revision: String(revision + 1), status: "PENDING_APPROVAL" });
    }
    return send({}, 10004, 404);
  });

  const report = { name: "run.HTML", mimeType: "text/html", buffer: Buffer.from("<script>window.reportExecuted=true;</script>") };
  const choose = () => page.getByLabel("选择性能报告").setInputFiles(report);
  const button = count => page.getByRole("button", { name: "上传报告（" + count + "）" });
  const dialog = page.getByRole("dialog", { name: "性能报告" });
  await page.goto("http://127.0.0.1:" + server.httpServer.address().port + "/__report-test?id=101");
  const duplicateNotice = page.getByText(/第 1、2 行有重复的标准模型和资源类型/);
  await duplicateNotice.waitFor();
  const submit = page.getByRole("button", { name: "提交申报", exact: true });
  assert.equal(await submit.isDisabled(), true);
  await page.getByRole("combobox", { name: "资源类型" }).nth(1).click();
  await page.getByRole("option", { name: "官转", exact: true }).click();
  await duplicateNotice.waitFor({ state: "hidden" });
  assert.equal(await submit.isEnabled(), true);
  showDuplicate = false;
  await page.reload();
  await button(0).click();
  await choose();
  await dialog.getByText("run.HTML").waitFor();
  await page.reload();
  await button(0).click();
  await choose();
  const invalid = { name: "unexpected.exe", mimeType: "application/octet-stream", buffer: Buffer.from("ignored") };
  await page.getByLabel("选择性能报告").setInputFiles([report, invalid]);
  await dialog.getByText("请选择支持的报告格式，并使用有效文件名。").waitFor();
  assert.equal(await dialog.locator("li").count(), 1);
  await dialog.getByRole("button", { name: "预览" }).click();
  const frame = dialog.frameLocator('iframe[title="性能报告预览"]');
  await frame.getByText("<script>window.reportExecuted=true;</script>").waitFor();
  assert.equal(reportsSubmitted, 0, "选文件和预览时不应发起提交");
  await dialog.getByRole("button", { name: "Close" }).click();
  const multiplier = page.getByRole("textbox", { name: "供货报价倍率" });
  await multiplier.fill("0.625");
  await page.getByRole("button", { name: "暂存", exact: true }).click();
  await page.getByText("已暂存到当前标签页").waitFor();
  await page.reload();
  await button(1).waitFor();
  assert.equal(await multiplier.inputValue(), "0.625");
  await page.getByRole("button", { name: "提交申报", exact: true }).click();
  await page.getByText("模拟报告上传失败").waitFor();
  assert.equal(reportsSubmitted, 1);
  await page.reload();
  await button(1).click();
  await dialog.getByRole("button", { name: "删除", exact: true }).click();
  await dialog.getByRole("button", { name: "Close" }).click();
  await button(0).waitFor();
  await page.getByRole("button", { name: "提交申报", exact: true }).click();
  await page.getByText("申报历史", { exact: true }).waitFor();
  assert.equal(plainSubmitted, 1, "无附件应保留原提交接口");
  console.log("supplier-performance-reports: OK");
} finally {
  await browser?.close();
  await server?.close();
}
