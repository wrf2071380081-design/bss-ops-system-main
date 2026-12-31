// 在 model-pricing-web 下运行 node tests/customer033.browser.mjs。全部 API 由本地夹具响应。
import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

const customer = {
  id: 1, name: "星岑应用", legal_name: "星岑应用", registration_country: "CN", established: true,
  region: "CN", tax_rate: "0.06", owner_sales_operator_id: 0, cooperation_stage: "合作",
  opened_platforms: ["TOKENHUB_CN"], contract_status: "已归档", handling_status: "无未完成事项",
};
const item = {
  item_key: "input", label: "文本输入", condition: "通用输入", currency: "CNY",
  unit_quantity: "1000000", unit_code: "TOKEN", amount: "1.2", unit_cost: "0.6", unit_price: "1.0008",
};
const source = {
  model_name: "DeepSeek-V3", standard_model_id: "101", official_id: "deepseek-chat",
  model_type: "TEXT", company: "DeepSeek", region: "CN", supplier_name: "栖岭云算",
  supplier_model_id: "d2-m1", resource_id: 16, resource_type: "专线", coefficient: "0.500",
  price_items: [item],
};
const second = { ...source, standard_model_id: "102", model_name: "Qwen3-32B", resource_id: 18 };
const model = {
  ...source, standard_model_id: 101, quote_coefficient: "0.565", service_state: "服务中",
  onboarding_status: "OPENED", can_reprice: true, links: [{ id: 8, state: "ACTIVE", available_actions: [] }],
};
const pending = {
  ...model, links: [], can_reprice: false, can_confirm: true, can_cancel: true,
  config_ready: true, onboarding_status: "PENDING", onboarding_model_id: 32,
};
const quote = {
  id: 19, quote_no: "CQ-20261229-0021", status: "FORMAL", customer_id: 1,
  customer_name: customer.name, owner_name: "陈乐", exported_at: "2026-12-29T00:01:22Z", item_count: 2,
};
const fixtures = {
  "workbench/people": { list: [{ id: 7, name: "周婷", customer_handler: true }, { id: 8, name: "顾言", customer_handler: true }] },
  customers: { id: 1 },
  "customer-workspace/customers": { list: [customer], total: 1 },
  "customer-workspace/quotes": { list: [quote], total: 1 },
  "customers/1": customer,
  contracts: { list: [], total: 0, page: 1, size: 20 },
  credits: { list: [], total: 0, page: 1, size: 20, current_credit: [], totals: [] },
  "customers/1/onboarding": { nodes: [], links: [], models: [] },
  "customers/1/resource-links": { list: [model] },
  "resource-links/8/reprice-context": {
    customer_id: "1", customer_name: customer.name, standard_model_id: "101", model_name: source.model_name, platform: "CN",
  },
  "quote-candidates": { total: 2, list: [source, second] },
  "customer-quotes/19": { ...quote, has_snapshot: true, lines: [
    { ...source, standard_model_id: 101, quotation_coefficient: "0.834", approval_busy: true,
      pricing_mode: "AMOUNT", amount_input: "1.000000", amount_base_key: "input",
      price_items: [{ ...item, purchase_price: "0.6", gross_margin: "40.05" }] },
    { ...second, standard_model_id: 102, quotation_coefficient: "0.65" },
  ] },
  "customer-quotes/resource": { id: 42, customer_id: 1, owner_sales_operator_id: 1 },
  "customer-onboarding/batch-confirm": { succeeded: [{}, {}], skipped: [] },
};

Object.assign(process.env, { VITE_MOCK_ENABLED: "false", VITE_AUTH_ENABLED: "false", VITE_API_BASE_URL: "/api" });
const server = await createServer({ server: { host: "127.0.0.1", port: 0 }, logLevel: "error" });
let browser;
try {
  await server.listen();
  const origin = "http://127.0.0.1:" + server.httpServer.address().port;
  browser = await chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "msedge" });
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(12000);
  page.setDefaultNavigationTimeout(45000);
  const errors = [], writes = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.route(origin + "/api/**", route => {
    const req = route.request(), url = new URL(req.url());
    const path = url.pathname.split("/api/internal/")[1];
    if (req.method() !== "GET") writes.push([path, req.postDataJSON()]);
    if (path === "customer-quotes/19/export" && url.searchParams.get("format") === "detail") {
      return route.fulfill({ contentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", body: "fixture" });
    }
    const data = fixtures[path] || { list: [], total: 0, entity_types: [], actions: [], operators: [] };
    return route.fulfill({ json: { code: 0, data } });
  });
  const click = (text, index = 0) => page.getByText(text, { exact: true }).nth(index).click();
  const pick = async (field, name) => {
    await page.locator(field + " .el-select__wrapper").first().click();
    await page.locator(".el-select-dropdown__item:visible").filter({ hasText: name }).first().click();
  };
  async function enterAs(identity) {
    await page.goto(origin);
    await page.locator(".app-topbar__actions .el-select__wrapper").nth(1).click();
    await page.getByRole("option", { name: identity, exact: true }).click();
    await page.goto(origin + "/#/internal/customers");
    await page.getByText(customer.name, { exact: true }).first().waitFor();
    await click("详情", 1);
    await page.locator(".model-table").getByText(source.official_id, { exact: true }).first().waitFor();
  }
  const waitForPost = path => page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith(path));
  await enterAs("周婷 · 定价运营");
  assert.equal(await page.locator(".model-table th").getByText("模型名称", { exact: true }).count(), 0);
  await click("重新报价");
  await click("＋ 添加 / 选择模型");
  await click(second.model_name);
  await click("确认选择");
  await pick(".price-grid td:nth-child(3)", "栖岭");
  await pick(".price-grid td:nth-child(8)", "基准金额报价");
  await pick(".amount-expand", "文本输入");
  await page.getByLabel("基准销售单价", { exact: true }).first().fill("1");
  await click("计费明细");
  assert.match(await page.locator(".item-detail-inline").innerText(), /1\.0008/);
  await click("移除", 1);
  await page.getByLabel("我方公司", { exact: true }).first().fill("测试");
  await Promise.all([waitForPost("/customer-quotes/resource"), click("保存草稿")]);
  const draft = writes[0][1];
  assert.equal(draft.items.length, 1);
  assert.equal(draft.items[0].coefficient, "0.834");
  assert.equal(draft.items[0].unit_price, "1.0008");
  await click("报价记录");
  await click("查看");
  const sheet = page.locator(".quote-sheet");
  await sheet.getByText("该报价单尚无审批申请。").waitFor();
  await sheet.locator("summary").first().click();
  const snapshot = sheet.locator(".billing-snapshot").first();
  await snapshot.getByText(/实际基准单价 1.0008.*取整差异 0.0008/).waitFor();
  const recorded = await snapshot.innerText();
  assert.match(recorded, /40\.05%/);
  assert.ok(await snapshot.locator(".scroll").evaluate(el => el.scrollWidth <= el.clientWidth));
  const [download] = await Promise.all([page.waitForEvent("download"), click("保存报价详单")]);
  assert.equal(download.suggestedFilename(), quote.quote_no + "_detail.xlsx");
  assert.equal(writes.length, 1);
  // 同一正式单中，历史已生效或正在办理的模型不可再选，全选只送审其他模型。
  assert.equal(await page.locator(".quote-sheet tbody input[type=checkbox]:disabled").count(), 1);
  await page.locator(".quote-sheet .el-checkbox").first().click();
  await page.getByText("已选 1 个模型", { exact: true }).waitFor();
  await Promise.all([waitForPost("/19/submit-approval"), click("提交审批")]);
  assert.deepEqual(writes.at(-1)[1].model_ids, [102]);
  await page.getByText("待审批", { exact: true }).first().waitFor();
  await click("审批记录");
  await page.getByText("处理时间", { exact: true }).first().waitFor();

  // 工作台、直接刷新和报价审批列表共用该地址。多次报价时只能打开原审批的办理批次。
  fixtures["customer-quote-approvals/31"] = {
    id: 31, quote_id: quote.id, quote_no: quote.quote_no, customer_id: 1, customer_name: customer.name,
    submitted_by: 7, submitted_name: "周婷", submitted_at: quote.exported_at, exported_at: quote.exported_at,
    status: "APPROVED", decided_name: "顾言", decided_at: quote.exported_at, note: "通过验收",
    business_assignee_id: 7, flow_id: 370,
    rows: [{ id: 61, standard_model_id: 101, model_name: source.model_name, official_id: source.official_id, result: "APPROVED" }],
  };
  await page.goto(origin + "/#/internal/customers?tab=quote&view=approvals&approval=31");
  const panel = page.locator(".approval-page .approval-panel");
  await panel.getByText("查看办理", { exact: true }).waitFor();
  assert.match(await panel.innerText(), /审批结论 全部批准 · 顾言/);
  assert.match(await panel.innerText(), /处理意见 通过验收/);
  await click("查看计费明细");
  assert.match(await panel.innerText(), /估算供货来源 栖岭云算/);
  assert.equal(await panel.locator(".billing-snapshot").innerText(), recorded);
  await click("收起计费明细");
  await click("查看原正式报价");
  await page.locator(".el-dialog:visible").getByText("关闭", { exact: true }).click();
  const batch = page.waitForRequest(req => req.url().includes("/customers/1/onboarding?flow_id=370"));
  await click("查看办理");
  await batch;
  assert.match(page.url(), /customers\/1\?tab=onboarding&flow_id=370/);
  fixtures["customers/2"] = { ...customer, id: 2, legal_name: "另一个客户", name: "另一个客户" };
  fixtures["customers/2/onboarding"] = { nodes: [], links: [], models: [] };
  await page.goto(origin + "/#/internal/customers/2?tab=onboarding&flow_id=370");
  await page.getByText("另一个客户", { exact: true }).first().waitFor();
  await page.goBack();
  await page.getByText(customer.name, { exact: true }).first().waitFor();
  await page.goBack();
  await click("返回报价审批");
  await page.getByText("审批记录", { exact: true }).waitFor();
  assert.equal(await panel.count(), 0);

  fixtures["customers/1/resource-links"].list = [
    pending, { ...pending, standard_model_id: 103, official_id: "test-b", onboarding_model_id: 35 },
  ];
  await enterAs("顾言 · 系统管理员");
  for (const action of ["确认开通", "取消办理"]) {
    await click(action);
    const dialog = page.locator(".el-dialog:visible");
    if (action === "取消办理") assert.equal(await dialog.locator(".check-line").count(), 0);
    await dialog.getByRole("button", { name: "关闭", exact: true }).last().click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(writes.length, 2);
  }
  await click("批量确认开通");
  const choices = page.locator(".el-dialog:visible .opening-options .el-checkbox");
  await choices.first().click();
  await page.getByLabel("生产配置完成依据").fill("本地验收");
  await click("关闭");
  await page.locator(".el-dialog:visible").waitFor({ state: "hidden" });
  await click("批量确认开通");
  assert.equal(await page.getByLabel("生产配置完成依据").inputValue(), "本地验收");
  assert.ok(await choices.first().locator("input").isChecked());
  await choices.last().click();
  await click("所选模型已在生产平台完成配置");
  await Promise.all([
    waitForPost("/customer-onboarding/batch-confirm"),
    page.locator(".el-dialog:visible").getByRole("button", { name: "确认开通", exact: true }).click(),
  ]);
  assert.deepEqual(writes.at(-1)[1].onboarding_model_ids, [32, 35]);
  await page.goto(origin + "/#/internal/customers");
  await click("新增商机");
  const form = page.locator(".opportunity");
  await form.waitFor();
  assert.deepEqual(await form.locator("label").allInnerTexts(),
    ["客户名称 *", "注册国家或地区", "企业注册编号", "联系人", "销售负责人", "备注"]);
  const country = form.getByLabel("注册国家或地区"), owner = form.getByLabel("销售负责人");
  await owner.locator("option:checked").waitFor({ state: "attached" });
  assert.equal(await owner.inputValue(), "8");
  assert.equal(await country.locator("option:checked").innerText(), "未记录");
  const [nameBox, countryBox, regBox, contactBox, ownerBox, remarkBox] =
    await form.locator("input,select,textarea").evaluateAll(fields => fields.map(field => field.getBoundingClientRect().toJSON()));
  assert.equal(nameBox.y, countryBox.y);
  assert.equal(regBox.y, contactBox.y);
  assert.equal(regBox.x, ownerBox.x);
  assert.equal(countryBox.x - nameBox.right, 16);
  assert.equal(remarkBox.width, nameBox.width + countryBox.width + 16);
  assert.equal(remarkBox.height, 75);
  await click("保存并查看");
  await page.getByText("客户名称必填", { exact: true }).waitFor();
  await country.selectOption("CN");
  const registration = form.getByLabel("企业注册编号（统一社会信用代码）");
  await registration.fill("123");
  await form.getByText("格式提醒：统一社会信用代码通常为 18 位。").waitFor();
  await country.selectOption("SG");
  assert.equal(await form.getByRole("status").innerText(), "");
  await form.getByLabel("企业注册编号（当地企业注册编号）").fill("20261234A");
  await owner.selectOption("7");
  await form.getByLabel("客户名称 *").fill(" 测试商机 ");
  await form.getByLabel("联系人").fill(" 林经理 ");
  await form.getByLabel("备注").fill(" 来自咨询 ");
  await Promise.all([waitForPost("/customers"), click("保存并查看")]);
  await page.waitForURL("**/#/internal/customers/1");
  assert.deepEqual(writes.filter(([path]) => path === "customers"), [["customers", {
    legal_name: "测试商机", subject_type: "COMPANY", registration_country: "SG", uscc: "20261234A",
    owner_sales_operator_id: 7, contact_name: "林经理", remark: "来自咨询", reason: "新增商机",
  }]]);
  await click("档案与办理");
  const archive = page.locator(".archive-card");
  await archive.locator(".documents").waitFor();
  assert.deepEqual(await archive.locator(".archive-grid label").evaluateAll(labels => labels.map(l => l.firstChild.textContent.trim())),
    ["企业名称", "注册国家或地区", "企业注册编号（统一社会信用代码）", "联系人", "税率 %", "备注"]);
  assert.equal(await archive.getByText("保存资料", { exact: true }).count(), 0);
  await archive.getByLabel("联系人", { exact: true }).fill("测试");
  await archive.getByText("保存资料", { exact: true }).waitFor();
  await click("取消修改");
  assert.equal(await archive.getByLabel("联系人", { exact: true }).inputValue(), "");
  assert.deepEqual(await archive.locator(".platform-summary strong").allTextContents(), ["国内平台", "海外平台"]);
  assert.deepEqual(await archive.locator(".platform-state .el-tag").allInnerTexts(), ["未关联", "未关联"]);
  assert.equal(await archive.locator(".platform-summary details").count(), 0);
  async function checkArchiveEnd() {
    const contents = await page.locator(".detail-page").innerText();
    assert.doesNotMatch(contents, /管理关联|查看关联|全部历史与维护|按审批补建流程|手工发起开通|尚未发起开通|开通流程（模型接入）/);
    assert.deepEqual(await archive.locator(".customer-documents .heading-actions button").allInnerTexts(), ["新增"]);
    assert.equal(await archive.locator(".document-count").innerText(), "共 0 条");
    const bottomGap = await archive.evaluate(el => el.getBoundingClientRect().bottom - el.querySelector(".document-count").getBoundingClientRect().bottom);
    assert.ok(bottomGap >= 0 && bottomGap <= 2);
  }
  await checkArchiveEnd();
  await click("更多资料");
  await archive.getByLabel("内部备注名").waitFor();
  await archive.getByText("新增关联", { exact: true }).waitFor();
  await click("全部历史与维护");
  await archive.getByText("返回合同与授信", { exact: true }).waitFor();
  await click("收起");
  await archive.locator(".documents").waitFor();
  await checkArchiveEnd();
  assert.deepEqual(await archive.locator(".documents th").evaluateAll(ths => ths.map(th => th.innerText.replace("↕", "").trim())),
    ["类型 / 名称", "资料编号", "金额 / 币种", "时间", "操作人", "备注", "附件", "操作"]);
  await archive.getByText("当前筛选暂无数据").waitFor();
  await archive.getByText("新增", { exact: true }).click();
  await page.getByText(/当前账号没有合同与授信维护权限/).waitFor();
  assert.equal(await page.locator("#customer-document-form").count(), 0);
  fixtures["customers/1/platform-accounts"] = { list: [{
    id: "58", subject_type: "CUSTOMER", subject_id: "1", platform: "TOKENHUB_CN",
    identifier: "archive-test-1", verification_status: "UNVERIFIED",
  }] };
  await click("接入模型");
  await click("档案与办理");
  await click("关联标识与核验依据");
  assert.match(await archive.locator(".platform-account").innerText(), /archive-test-1/);
  assert.match(await archive.locator(".platform-account").innerText(), /未核验/);
  await checkArchiveEnd();
  await enterAs("周婷 · 定价运营");
  await click("新建报价");
  fixtures["quote-candidates"] = { total: 1, list: [{
    ...source, region: "OVERSEAS", rating: "A", price_items: [{ ...item, currency: "USD", unit_cost: "0.970776" }],
  }] };
  await page.locator(".form-grid .field").filter({ hasText: "业务平台" }).locator(".el-select__wrapper").click();
  await page.locator(".el-select-dropdown__item:visible").filter({ hasText: "海外" }).first().click();
  await click("＋ 添加 / 选择模型");
  await click("全选当前筛选");
  await click("确认选择");
  await pick(".price-grid td:nth-child(3)", "栖岭");
  await pick(".price-grid td:nth-child(8)", "基准金额报价");
  await pick(".amount-expand", "文本输入");
  await page.getByLabel("基准销售单价", { exact: true }).first().fill("1");
  await click("计费明细");
  const itemsText = await page.locator(".item-detail-inline").innerText();
  for (const expected of ["USD", "1.0008", "0.970776", "3.00%"]) assert.ok(itemsText.includes(expected), itemsText);
  assert.match(await page.locator(".price-grid").innerText(), /毛利率 ≤ 3%/);

  // 在另一个会话完成操作后，旧页提交审批、保存草稿或撤回都会收到 409。
  const approved = fixtures["customer-quote-approvals/31"];
  const application = "customer-quote-approvals/32";
  const openPending = async (reviewer) => {
    fixtures[application] = {
      ...approved, id: 32, status: "PENDING", flow_id: null, note: "", decided_at: null,
      rows: approved.rows.map(row => ({ ...row, result: "PENDING" })),
    };
    await page.evaluate(async isReviewer => {
      const { useSessionStore } = await import("/src/stores/session.ts");
      const user = useSessionStore().user;
      user.staffId = isReviewer ? 8 : 7;
      user.canApproveCustomerQuote = isReviewer;
    }, reviewer);
    await page.goto(origin + "/#/internal/customers?tab=quote&view=approvals&approval=32");
    await panel.locator(".heading").getByText("待审批").waitFor();
  };
  await page.route(origin + "/api/internal/" + application + "/*", route =>
    route.fulfill({ status: 409, json: { code: 10005, message: "该审批单已结束，不能重复处理" } }));
  for (const action of ["提交逐模型审批", "保存进度"]) {
    await openPending(true);
    await panel.getByLabel("运营", { exact: true }).selectOption("7");
    await panel.getByLabel("处理意见").fill("同意");
    fixtures[application] = { ...fixtures[application], status: "WITHDRAWN", withdraw_reason: "客户要求复核" };
    await click(action);
    await panel.getByText("已撤回", { exact: true }).waitFor();
    await panel.getByText("撤回原因 客户要求复核").waitFor();
    assert.equal(await panel.locator(".opening-form, .review-table select").count(), 0);
    assert.equal(await panel.getByText("查看办理").count(), 0);
    await click("返回报价审批");
    await panel.waitFor({ state: "detached" });
  }
  await openPending(false);
  await click("撤回申请");
  const withdrawal = page.getByRole("dialog", { name: "撤回客户接入申请" });
  const sendWithdrawal = withdrawal.getByRole("button", { name: "提交撤回" });
  assert.ok(await sendWithdrawal.isDisabled());
  await withdrawal.getByLabel("撤回原因").fill("客户要求复核");
  fixtures[application] = { ...approved, id: 32 };
  await sendWithdrawal.click();
  await withdrawal.waitFor({ state: "hidden" });
  await panel.getByText("已分派", { exact: true }).waitFor();
  await panel.getByText("查看办理").waitFor();
  assert.equal(await panel.getByText("撤回申请", { exact: true }).count(), 0);
  assert.match(page.url(), /[?&]approval=32(?:&|$)/);
  assert.deepEqual(errors, []);
  console.log("客户侧新增商机、档案与办理、报价、详单下载、送审、审批结果与原批次办理回归通过");
} finally {
  await browser?.close();
  await server.close();
}
