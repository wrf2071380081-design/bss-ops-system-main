import { test } from "node:test";
import assert from "node:assert/strict";
import { canConfirmOpen, configNodeOf, isConfigAssignee } from "../src/domain/customerOpeningActions.ts";

/**
 * 「确认开通」按钮可见性（2026-12-07 恢复）。
 * 红线：销售不能看到；技术办理人必须能看到；已开通/已取消的行不给。
 */
const pendingRow = { pending_config: true, onboarding_status: "" };
const configNode = { key: "CONFIG", status: "IN_PROGRESS", assignee_id: 52 };

test("技术办理人（STAFF，是 CONFIG 办理人）能看到", () => {
  assert.equal(canConfirmOpen(pendingRow, {
    canEdit: true, isSales: false, staffId: 52, nodes: [configNode],
  }), true);
});

test("销售看不到（即使有 M8:E）", () => {
  assert.equal(canConfirmOpen(pendingRow, {
    canEdit: true, isSales: true, staffId: 32, nodes: [configNode],
  }), false);
});

test("销售恰好是这一单办理人时例外（他就是执行人）", () => {
  assert.equal(canConfirmOpen(pendingRow, {
    canEdit: true, isSales: true, staffId: 52, nodes: [configNode],
  }), true);
});

test("没有客户编辑权的人看不到", () => {
  assert.equal(canConfirmOpen(pendingRow, {
    canEdit: false, isSales: false, staffId: 52, nodes: [configNode],
  }), false);
});

test("已开通 / 已取消的行不给", () => {
  for (const status of ["OPENED", "CANCELED"]) {
    assert.equal(canConfirmOpen({ pending_config: true, onboarding_status: status }, {
      canEdit: true, isSales: false, staffId: 52, nodes: [configNode],
    }), false, status);
  }
});

test("CONFIG 节点已完成的流程不给", () => {
  assert.equal(canConfirmOpen(pendingRow, {
    canEdit: true, isSales: false, staffId: 52,
    nodes: [{ key: "CONFIG", status: "COMPLETED", assignee_id: 52 }],
  }), false);
});

test("不是「待配置来源」的行不给（已绑定的行走停用/恢复）", () => {
  assert.equal(canConfirmOpen({ pending_config: false, onboarding_status: "PENDING" }, {
    canEdit: true, isSales: false, staffId: 52, nodes: [configNode],
  }), false);
});

test("没有流程时可点（prepareConfigAccess 会先按待办责任人补建）", () => {
  assert.equal(canConfirmOpen(pendingRow, { canEdit: true, isSales: false, staffId: 52, nodes: [] }), true);
});

test("configNodeOf / isConfigAssignee", () => {
  assert.equal(configNodeOf([{ key: "CONTRACT", status: "IN_PROGRESS" }]), undefined);
  assert.equal(configNodeOf([configNode])?.status, "IN_PROGRESS");
  assert.equal(isConfigAssignee({ canEdit: true, isSales: false, staffId: 52, nodes: [configNode] }), true);
  assert.equal(isConfigAssignee({ canEdit: true, isSales: false, staffId: 99, nodes: [configNode] }), false);
});
