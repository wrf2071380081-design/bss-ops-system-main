/**
 * 供应商申报记录的操作列判定（原型 v0.2.3）。
 *
 * 原型是**按状态渲染**，不是三个按钮常驻置灰：
 *
 *   opButton(own ? '查看记录' : '查看详情')
 *   + (own && status === '待审批' ? opButton('撤回') : '')
 *   + (own && ['已撤回','不通过'].includes(status) ? opButton('编辑重提') : '')
 *
 * 之前我们按"常驻 + :disabled"实现，办理中（PENDING_APPROVAL 已进入办理、PROCESSING）
 * 的单子也会渲染成蓝色按钮，看着能点、点了没反应——用户实测反馈过。
 *
 * 注意：撤回不只看状态，还要后端给 can_withdraw（测试未补齐等情形后端会拦）；
 * 编辑重提同理看 can_edit——本模块只做"状态 + 权限位"的联合判定，不复制后端规则。
 */
export interface SubmissionPermissions {
  can_withdraw?: boolean;
  can_edit?: boolean;
}

const WITHDRAWABLE = ["PENDING_APPROVAL", "PENDING_TEST"];
const EDITABLE = ["WITHDRAWN", "REJECTED"];

/** 撤回：待审批（含等待测试补齐）且后端给 can_withdraw。 */
export function canWithdrawSubmission(status: string, permissions?: SubmissionPermissions): boolean {
  return Boolean(permissions?.can_withdraw) && WITHDRAWABLE.includes(status);
}

/**
 * 编辑重提：已撤回 / 不通过 且后端给 can_edit。
 *
 * 办理中（PENDING_APPROVAL 之后）、已通过、待补测试一律不给——即使后端误给了
 * can_edit，这里也按状态收住，避免又出现"看着能点、点了报错"的按钮。
 */
export function canEditSubmission(status: string, permissions?: SubmissionPermissions): boolean {
  return Boolean(permissions?.can_edit) && EDITABLE.includes(status);
}

/** 操作列要渲染的按钮（顺序与原型一致）。 */
export function submissionRowActions(status: string, permissions?: SubmissionPermissions) {
  return {
    view: true,
    withdraw: canWithdrawSubmission(status, permissions),
    edit: canEditSubmission(status, permissions),
  };
}
