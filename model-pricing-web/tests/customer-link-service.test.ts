import { test } from "node:test";
import assert from "node:assert/strict";
import { rowSupportsService, serviceBlockReason } from "../src/domain/customerLinkService.ts";

/**
 * 「停用模型 / 恢复模型」的显示条件（对应提示词验收 1–3）。
 *
 * 原型 c4ServiceReason：已接入 → 停用；已禁用且上游可用 → 恢复；
 * 待开通 / 已取消 / 来源已下架待处理 都不给入口。
 */
const link = (state: string, actions: string[], resourceState = "ADMITTED") => ({
  state, available_actions: actions, resource_state: resourceState,
});

test("已接入：显示「停用模型」", () => {
  assert.equal(serviceBlockReason(link("ACTIVE", ["DISABLE_REQUEST"]), "disable"), "");
  assert.equal(rowSupportsService([link("ACTIVE", ["DISABLE_REQUEST"])], "disable"), true);
});

test("已禁用且上游可用：显示「恢复模型」", () => {
  assert.equal(serviceBlockReason(link("DISABLED", ["RESTORE_REQUEST"]), "restore"), "");
});

test("已禁用但上游已下架：不显示「恢复模型」（原型 !opAvailable）", () => {
  const offline = link("DISABLED", ["RESTORE_REQUEST"], "OFFLINE");
  assert.equal(serviceBlockReason(offline, "restore"), "上游来源已下架");
  assert.equal(rowSupportsService([offline], "restore"), false);
});

test("来源已下架待处理 / 待开通 / 已取消：两个按钮都不显示", () => {
  for (const state of ["SUPPLY_OFFLINE_PENDING", "", "CANCELED"]) {
    const facts = link(state, []);
    assert.equal(rowSupportsService([facts], "disable"), false, `disable@${state}`);
    assert.equal(rowSupportsService([facts], "restore"), false, `restore@${state}`);
  }
});

test("状态机不给动作时即便状态看起来对也不显示", () => {
  assert.equal(serviceBlockReason(link("ACTIVE", []), "disable"), "状态机不允许");
});

test("已归档绑定不可操作", () => {
  const archived = { ...link("ACTIVE", ["DISABLE_REQUEST"]), archived: true };
  assert.equal(serviceBlockReason(archived, "disable"), "绑定已归档");
});

test("多来源行：任一来源可停用即显示按钮", () => {
  const links = [link("DISABLED", ["RESTORE_REQUEST"]), link("ACTIVE", ["DISABLE_REQUEST"])];
  assert.equal(rowSupportsService(links, "disable"), true);
  assert.equal(rowSupportsService(links, "restore"), true);
});
