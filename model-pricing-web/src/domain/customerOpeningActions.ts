/**
 * 客户「接入模型」页操作列的可见性判定（2026-12-07 恢复「确认开通」）。
 *
 * 背景：a2c2271 曾按原型 cOpenModels 的字面意思删掉了行内「确认开通」，但那个按钮
 * 实际是**技术办理完成配置的入口**（原型 UI 上有，标题「确认开通 · 客户名」）。
 * 删掉之后技术办理人从待办点进来没有任何地方能把配置做完，流程卡死——所以恢复。
 *
 * 两个红线都在这里收口：
 *   1. 销售不能看到「确认开通」（他没有生产平台配置的职责，点进去只会造成卖 A 接 B）；
 *   2. 已有「取消办理」的行仍可「确认开通」（前者取消、后者推进，互不排斥）。
 */

export interface OpeningRowLike {
  pending_config?: boolean;
  onboarding_status?: string;
}

export interface ConfigNodeLike {
  key: string;
  status: string;
  assignee_id?: number | string;
}

export interface ViewerLike {
  /** M8:E 客户编辑权。 */
  canEdit: boolean;
  /** 是否销售角色（SALES）。 */
  isSales: boolean;
  staffId?: number | string;
  /** 当前流程的节点列表（没有流程时为空）。 */
  nodes?: ConfigNodeLike[];
}

/** 当前流程里的 CONFIG（资源配置）节点；没有流程或没有该节点时 undefined。 */
export function configNodeOf(nodes?: ConfigNodeLike[]): ConfigNodeLike | undefined {
  return (nodes ?? []).find(node => node.key === "CONFIG");
}

/** 当前登录人是否这一单 CONFIG 节点的办理人。 */
export function isConfigAssignee(viewer: ViewerLike): boolean {
  const node = configNodeOf(viewer.nodes);
  const me = Number(viewer.staffId ?? 0);
  return Boolean(node && me > 0 && Number(node.assignee_id ?? 0) === me);
}

/**
 * 能不能对这一行点「确认开通」：
 * - 必须有客户编辑权（后端 /customer-nodes/:id/complete 是 M8:E）；
 * - 行必须是「待配置来源」且还没开通过、没被取消；
 * - 流程里的 CONFIG 节点必须还在办理中（已完成/未就绪就没有可推进的动作）；
 * - **销售例外**：销售也有 M8:E，但不是配置执行人——除非他恰好是这一单的办理人。
 */
export function canConfirmOpen(row: OpeningRowLike, viewer: ViewerLike): boolean {
  if (!viewer.canEdit) return false;
  if (!row.pending_config) return false;
  const status = String(row.onboarding_status ?? "").toUpperCase();
  if (status === "OPENED" || status === "CANCELED") return false;
  const node = configNodeOf(viewer.nodes);
  if (node && node.status !== "IN_PROGRESS") return false;
  if (viewer.isSales && !isConfigAssignee(viewer)) return false;
  return true;
}
