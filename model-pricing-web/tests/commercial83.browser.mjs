import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

Object.assign(process.env, { VITE_MOCK_ENABLED: "false", VITE_AUTH_ENABLED: "true", VITE_API_BASE_URL: "/api" });
const server = await createServer({ server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
const now = "2026-12-30T00:00:00Z";
const customer = { id: 7, name: "验收客户", legal_name: "验收客户", registration_country: "CN", region: "CN", tax_rate: "0.06",
  owner_sales_operator_id: 42, established: true, cooperation_stage: "合作", opened_platforms: [], contract_status: "待完成", handling_status: "办理中" };
const supplier = { id: "42", name: "验收供应商", buyer_id: "42", revision: "1", aliases_supported: false, region: "CN",
  deployment_node: "CN", settlement_currency: "CNY", registration_no: "", contact: "", phone: "", remark: "", tax_rate: null,
  established: true, status: "ACTIVE", can_edit: false, created_at: now, updated_at: now };

let browser;
try {
  await server.listen();
  const origin = "http://127.0.0.1:" + server.httpServer.address().port;
  browser = await chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "msedge" });
  const done = new Set();
  const writes = [];
  const customerFlow = () => ({
    id: 30, customer_profile_id: 7, status: "PROCESSING", current_node: "CONFIG",
    business_docs_ready: true, nodes: [{ id: 31, key: "CONTRACT", status: done.has("customer") ? "COMPLETED" : "IN_PROGRESS",
      assignee_id: 41, assignee_name: "商务验收员" }], models: [], links: [],
  });
  const supplierFlow = (admin) => ({
    id: "53", supplier_id: "42", supplier_name: supplier.name, selected_node_id: "51", flow_id: "50", flow_revision: "52",
    revision: "2", status: "PROCESSING", kind: "MODEL_NEW", region: "CN", first_model: true, can_handle: false,
    can_approve: false, can_handle_contract: !admin && !done.has("supplier"), can_complete_contract: !admin && !done.has("supplier"),
    rows: [], nodes: [{ id: "51", key: "CONTRACT", status: done.has("supplier") ? "COMPLETED" : "IN_PROGRESS",
      assignee_id: "41", assignee_name: "商务验收员" }],
  });

  async function browserPage(admin = false) {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    page.setDefaultTimeout(30000);
    await page.addInitScript(admin => {
      const staffId = admin ? 43 : 41;
      sessionStorage.setItem("model-pricing-session-v1", JSON.stringify({
        token: "fixture-session", portal: "internal", permissionCodes: ["M3:V", "M8:V"],
        user: { id: String(staffId), staffId, name: admin ? "验收超管" : "商务验收员", roleCodes: admin ? ["PLATFORM_ADMIN"] : [] },
      }));
    }, admin);
    await page.route(origin + "/api/**", async route => {
      const req = route.request();
      const url = new URL(req.url());
      const path = url.pathname.replace(/^\/api\/internal\//, "");
      const empty = { list: [], total: 0, page: 1, size: 20, current_credit: [], totals: [], unrecorded: [] };
      let data = empty;
      if (path === "workbench/inbox" && !admin && url.searchParams.get("state") === "TODO") {
        const item = (kind, id, object, deeplink) => ({
          biz_type: kind, biz_id: id, item_type: "TODO", state: "TODO", title: "合同与授信办理", biz_object: object,
          region: "CN", priority: "MID", occurred_at: now, assignee_id: 41, assignee_name: "商务验收员", assignee_role: "", deeplink,
        });
        const list = [];
        if (!done.has("customer")) list.push(item("CUSTOMER_CONTRACT", 7, customer.name, "/internal/customers/7?tab=onboarding&flow_id=30&section=contract"));
        if (!done.has("supplier")) list.push(item("SUBMISSION_CONTRACT", 51, supplier.name));
        data = { ...empty, total: list.length, list };
      } else if (path === "customers/7") data = customer;
      else if (path === "customers/7/onboarding") data = customerFlow();
      else if (path === "supplier-entities/42") data = supplier;
      else if (path === "flows/nodes/51") data = supplierFlow(admin);
      else if (path === "flows/suppliers/42/progress") data = {
        supplier_id: "42", list: [{ node_id: "51", submission_id: "53", resource_id: "60", key: "CONTRACT",
          status: done.has("supplier") ? "COMPLETED" : "IN_PROGRESS", assignee_id: "41", assignee_name: "商务验收员", row_status: "PENDING" }],
      };
      else if (path === "f12/readiness") data = {
        subject_type: "SUPPLIER", subject_id: "42", source_flow_id: "50", source_module_key: "CONTRACT", source_flow_revision: "52",
        required_items: [{ item: "CONTRACT" }, { item: "CREDIT" }], ready: true,
        contracts: [{ contract_id: "81", contract_key: "80", version: "2" }],
        credits: [{ credit_line_id: "82", version: "3", currency: "CNY", amount: "100" }], missing_reasons: [],
      };
      else if (path === "customer-nodes/31/complete") {
        writes.push([path, req.postDataJSON()]); done.add("customer"); data = customerFlow();
      } else if (path === "flows/nodes/51/complete-contract") {
        writes.push([path, req.postDataJSON()]); done.add("supplier"); data = { node_id: "51", status: "COMPLETED" };
      }
      await route.fulfill({ json: { code: 0, data } });
    });
    return page;
  }

  const staff = await browserPage();
  const finish = async (object, reason) => {
    await staff.goto(origin + "/#/internal/workbench", { waitUntil: "domcontentloaded" });
    await staff.getByRole("row", { name: new RegExp(object) }).getByRole("button", { name: "详情" }).click();
    const heading = staff.locator(".f12-subject-panel").getByRole("heading", { name: "合同与授信", exact: true });
    await heading.waitFor();
    const finishButton = staff.getByRole("button", { name: "确认商务完成", exact: true });
    await finishButton.waitFor();
    assert.equal(await finishButton.isDisabled(), true);
    await staff.getByLabel("商务完成说明").fill(reason);
    await staff.getByText("已核对合同与授信，确认商务办理完成", { exact: true }).click();
    await finishButton.click();
    await staff.getByText("商务办理已完成", { exact: true }).last().waitFor();
    await finishButton.waitFor({ state: "hidden" });
  };
  await finish(customer.name, "客户商务验收");
  await finish(supplier.name, "供应商商务验收");
  assert.match(staff.url(), /section=contract&contract_flow=51/);
  assert.deepEqual(writes, [
    ["customer-nodes/31/complete", { reason: "客户商务验收" }],
    ["flows/nodes/51/complete-contract", { expected_flow_revision: "52", reason: "供应商商务验收" }],
  ]);
  const admin = await browserPage(true);
  await admin.goto(origin + "/#/internal/suppliers/42/models?tab=profile&section=contract", { waitUntil: "domcontentloaded" });
  const docs = admin.locator(".f12-subject-panel");
  await docs.getByRole("button", { name: "新增", exact: true }).waitFor();
  assert.equal(await admin.getByRole("button", { name: "确认商务完成", exact: true }).count(), 0);
  console.log("客户和供应商商务待办跳转、确认及超管资料维护入口回归通过");
} finally {
  await browser?.close();
  await server.close();
}
