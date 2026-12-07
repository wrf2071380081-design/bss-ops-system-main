import { test } from "node:test";
import assert from "node:assert/strict";
import { canEditSubmission, canWithdrawSubmission, submissionRowActions } from "../src/domain/supplierSubmissionActions.ts";

/**
 * 供应商申报记录操作列（原型 v0.2.3）。
 *
 * 原型：查看常驻；撤回只在"待审批"；编辑重提只在"已撤回 / 不通过"。
 * 之前我们是"三个按钮常驻 + :disabled"，办理中的单也会渲染成蓝色按钮、点了没反应。
 */
const perms = { can_withdraw: true, can_edit: true };

test("待审批：可撤回、不可编辑重提", () => {
  const actions = submissionRowActions("PENDING_APPROVAL", perms);
  assert.equal(actions.withdraw, true);
  assert.equal(actions.edit, false);
});

test("等待测试补齐：可撤回、不可编辑重提", () => {
  assert.equal(canWithdrawSubmission("PENDING_TEST", perms), true);
  assert.equal(canEditSubmission("PENDING_TEST", perms), false);
});

test("已撤回 / 不通过：渲染「编辑重提」，不再给撤回", () => {
  for (const status of ["WITHDRAWN", "REJECTED"]) {
    const actions = submissionRowActions(status, perms);
    assert.equal(actions.edit, true, `edit@${status}`);
    assert.equal(actions.withdraw, false, `withdraw@${status}`);
  }
});

test("办理中 / 已通过：两个动作都不渲染（不是置灰）", () => {
  for (const status of ["PROCESSING", "APPROVED"]) {
    const actions = submissionRowActions(status, perms);
    assert.equal(actions.withdraw, false, `withdraw@${status}`);
    assert.equal(actions.edit, false, `edit@${status}`);
  }
});

test("草稿：两个动作都不渲染（门户没有草稿入口）", () => {
  const actions = submissionRowActions("DRAFT", perms);
  assert.equal(actions.withdraw, false);
  assert.equal(actions.edit, false);
});

test("后端权限位为 false 时，即使状态对也不渲染", () => {
  assert.equal(canWithdrawSubmission("PENDING_APPROVAL", { can_withdraw: false }), false);
  assert.equal(canEditSubmission("WITHDRAWN", { can_edit: false }), false);
  assert.equal(canEditSubmission("WITHDRAWN", undefined), false);
});
