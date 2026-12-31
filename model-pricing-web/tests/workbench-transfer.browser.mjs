import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

Object.assign(process.env, { VITE_MOCK_ENABLED: "false", VITE_AUTH_ENABLED: "true", VITE_API_BASE_URL: "/api" });
const server = await createServer({ server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
const people = [
  { id: 41, name: "原办理人", customer_handler: true },
  { id: 42, name: "无岗位员工", customer_handler: true },
  { id: 43, name: "测试超管", customer_handler: false },
];
const task = {
  biz_type: "CUSTOMER_MODELS", biz_id: 7, item_type: "TODO", state: "TODO",
  title: "客户模型开通", biz_object: "交接测试客户", region: "CN", priority: "MID",
  occurred_at: "2026-12-30T00:00:00Z", assignee_id: 41, assignee_name: people[0].name,
  assignee_role: "", transfer_node_id: 17, readable: false,
};
let browser;
try {
  await server.listen();
  const origin = "http://127.0.0.1:" + server.httpServer.address().port;
  browser = await chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "msedge" });
  let owner = 41;
  const writes = [];
  async function openWorkbench(userId) {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    page.setDefaultTimeout(30000);
    await page.addInitScript(user => {
      sessionStorage.setItem("model-pricing-session-v1", JSON.stringify({
        token: "fixture-session", portal: "internal", user, permissionCodes: [],
      }));
    }, { id: String(userId), staffId: userId, name: people.find(person => person.id === userId).name,
      roleCodes: userId === 43 ? ["PLATFORM_ADMIN"] : [] });
    await page.route(origin + "/api/**", async route => {
      const request = route.request();
      const url = new URL(request.url());
      let data = { list: [], total: 0 };
      if (url.pathname.endsWith("/workbench/people")) {
        data = { list: people };
      } else if (url.pathname.endsWith("/workbench/inbox")) {
        const person = Number(url.searchParams.get("assignee_id") ?? userId);
        if (person === owner && url.searchParams.get("state") === "TODO") {
          data = { list: [{ ...task, assignee_id: owner, assignee_name: people.find(p => p.id === owner).name }], total: 1 };
        }
      } else if (url.pathname.endsWith("/workbench/tasks/17/transfer")) {
        const input = request.method() === "GET" ? {
          assignee_id: Number(url.searchParams.get("assignee_id")),
          recipient_id: Number(url.searchParams.get("recipient_id")),
        } : request.postDataJSON();
        assert.equal(input.assignee_id, owner);
        const recipient = people.find(person => person.id === input.recipient_id);
        data = { assignee_id: owner, assignee_name: people.find(p => p.id === owner).name,
          recipient_name: recipient.name, items: [{ id: 99, label: "尚未确认的模型", status: "PENDING" }],
          version: "7".repeat(64) };
        if (request.method() === "POST") {
          assert.equal(input.version, data.version);
          assert.ok(request.headers()["idempotency-key"]);
          writes.push({ actor: userId, ...input });
          owner = recipient.id;
        }
      }
      await route.fulfill({ json: { code: 0, data } });
    });
    await page.goto(origin + "/#/internal/workbench", { waitUntil: "domcontentloaded" });
    return page;
  }

  async function transfer(page, action, to, excluded) {
    const row = page.getByRole("row", { name: /交接测试客户/ });
    await row.getByRole("button", { name: "详情" }).waitFor();
    await row.getByRole("button", { name: action }).click();
    const dialog = page.getByRole("dialog", { name: action });
    await dialog.locator(".el-select__wrapper").click();
    await page.getByRole("option", { name: to, exact: true }).waitFor();
    assert.equal(await page.getByRole("option", { name: "测试超管", exact: true }).count(), 0);
    assert.equal(await page.getByRole("option", { name: excluded, exact: true }).count(), 0);
    await page.getByRole("option", { name: to, exact: true }).click();
    await dialog.getByRole("button", { name: "下一步" }).click();
    await dialog.getByText("尚未确认的模型", { exact: true }).waitFor();
    await dialog.getByText(to, { exact: true }).waitFor();
    await dialog.getByRole("button", { name: "确认", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    await row.waitFor({ state: "hidden" });
  }

  const original = await openWorkbench(41);
  await transfer(original, "转派办理人", "无岗位员工", "原办理人");
  const recipient = await openWorkbench(42);
  await recipient.getByRole("row", { name: /交接测试客户/ }).getByRole("button", { name: "转派办理人" }).waitFor();
  const admin = await openWorkbench(43);
  await admin.locator(".wb-people-filter summary").click();
  await admin.getByLabel("无岗位员工", { exact: true }).check();
  await transfer(admin, "调整办理人", "原办理人", "无岗位员工");
  assert.deepEqual(writes.map(({ actor, assignee_id, recipient_id }) => [actor, assignee_id, recipient_id]),
    [[41, 41, 42], [43, 42, 41]]);
  console.log("工作台转派办理人与调整办理人浏览器回归通过");
} finally {
  await browser?.close();
  await server.close();
}
