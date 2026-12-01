// UAT22 U5/U6：报价四 Tab、供应商三模块+两处 Tab、工作台责任口径、死链与控制台错误
import { chromium } from "playwright";

const BASE = "http://127.0.0.1:5173/#";
const issues = [];
const visited = [];

function attach(page, tag) {
  page.on("pageerror", (e) => issues.push(`[${tag}] pageerror: ${e.message}`));
  page.on("console", (m) => { if (m.type() === "error") issues.push(`[${tag}] console.error: ${m.text().slice(0,160)}`); });
  page.on("response", (r) => { const s = r.status(); if (s >= 400) issues.push(`[${tag}] HTTP ${s} ${r.url().replace("http://127.0.0.1:5173","")}`); });
}
async function goto(p, path, tag) {
  await p.goto(BASE + path, { waitUntil: "networkidle", timeout: 30000 });
  visited.push(`${tag} ${path}`);
  await p.waitForTimeout(500);
}

const browser = await chromium.launch({ channel: "chrome" });
try {
  const ctx = await browser.newContext();
  const p = await ctx.newPage();
  attach(p, "internal");
  await goto(p, "/internal/login", "internal");
  await p.fill("#login-account", "smoke_admin");
  await p.fill("#login-password", "1234");
  await p.click('button[type="submit"]');
  await p.waitForURL(/workbench/, { timeout: 20000 });
  await p.waitForLoadState("networkidle");

  // 工作台：待办/已办/待阅/已阅 + 责任人列
  await goto(p, "/internal/workbench", "internal");
  const wb = await p.innerText("body");
  console.log("工作台 Tab:", ["待办","已办","待阅","已阅"].map(t => `${t}=${wb.includes(t)?"yes":"no"}`).join(", "));
  console.log("工作台责任人列:", /责任人/.test(wb) ? "有" : "无");

  // 客户报价单：四 Tab
  await goto(p, "/internal/customers", "internal");
  await p.locator('button.tab:has-text("客户报价单")').first().click();
  await p.waitForTimeout(1200);
  const four = ["报价", "报价记录", "报价审批", "报价操作日志"];
  const got = [];
  for (const t of four) {
    const loc = p.locator(`button.tab:has-text("${t}")`).first();
    const n = await loc.count();
    got.push(`${t}=${n ? "yes" : "no"}`);
    if (n) { await loc.click(); await p.waitForTimeout(700); }
  }
  console.log("报价四 Tab:", got.join(", "));
  const quoteText = await p.innerText("body");
  console.log("报价审批显示提交人:", /提交人/.test(quoteText) ? (quoteText.includes("系统管理员") ? "系统管理员" : "无匹配") : "无该列");

  // 供应商门户
  const ctx2 = await browser.newContext();
  const s = await ctx2.newPage();
  attach(s, "supplier");
  await goto(s, "/supplier/login", "supplier");
  if ((await s.locator("#supplier-mobile").count()) === 0) {
    await s.locator('button:has-text("供应商")').first().click();
    await s.waitForTimeout(400);
  }
  await s.fill("#supplier-mobile", "13800009901");
  await s.fill("#supplier-code", "1234");
  await s.locator('button:has-text("登录")').last().click();
  await s.waitForURL(/#\/supplier\//, { timeout: 20000 });
  await s.waitForLoadState("networkidle");
  await goto(s, "/supplier/home", "supplier");
  const home = await s.innerText("body");
  console.log("供应商三模块:", ["申报","模型管理","账户设置"].map(t => `${t}=${home.includes(t)?"yes":"no"}`).join(", "));
  console.log("申报页两处 Tab:", ["草稿","申报记录"].map(t => `${t}=${home.includes(t)?"yes":"no"}`).join(", "));
  await goto(s, "/supplier/models", "supplier");
  await goto(s, "/supplier/account", "supplier");
  const acc = await s.innerText("body");
  console.log("账户页两处 Tab:", ["账户资料","操作记录"].map(t => `${t}=${acc.includes(t)?"yes":"no"}`).join(", "));

  // 客户门户必须不存在
  await goto(p, "/customer/home", "customer");
  const cb = await p.innerText("body");
  console.log("客户门户:", /404|不存在|not\s*found/i.test(cb) ? "已下线" : "仍可访问");
} finally {
  await browser.close();
}

console.log("\n=== 访问页面 ===");
visited.forEach(v => console.log("  " + v));
console.log("\n=== 问题（HTTP>=400 / pageerror / console.error）===");
console.log(issues.length ? issues.map(i => "  " + i).join("\n") : "  无");
