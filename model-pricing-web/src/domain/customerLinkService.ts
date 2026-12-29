/**
 * 客户「停用模型 / 恢复模型」的可操作性判定（原型 v0.2.3 的 `c4ServiceReason`）。
 *
 * 抽成纯函数而不是写在组件里，是因为这组条件有三道：
 *   ① 绑定状态是否在可迁移的起点（ACTIVE → 停用；DISABLED → 恢复）
 *   ② 后端状态机允不允许（available_actions 是唯一真相，前端不另写一份状态表）
 *   ③ 恢复还要求上游资源当前可用（原型 `opAvailable(r)`）——
 *      供应商已下架的资源不给"恢复"入口，否则客户看到"恢复成功"但实际来源不可用。
 * 这三道任何一条不满足都必须不给按钮，所以值得有单测守着。
 */
export interface LinkServiceFacts {
  /** 绑定状态：ACTIVE / DISABLE_PENDING / DISABLED / RESTORE_PENDING / SUPPLY_OFFLINE_PENDING … */
  state: string;
  /** 上游资源状态：ADMITTED 才算可用（OFFLINE = 供应商已下架）。 */
  resource_state: string;
  /** 后端状态机给出的可提交动作，唯一真相来源。 */
  available_actions: string[];
  /** 绑定是否已归档（归档后什么都不能做）。 */
  archived?: boolean;
}

export type ServiceKind = "disable" | "restore";

export interface ServiceSpec {
  first: string;
  second: string;
  /** 允许发起该动作的起始状态（第二步沿用同一判据）。 */
  from: string[];
  /** 界面文案：对齐原型「停用 / 恢复」，不要写成"禁用 / 启用"。 */
  label: string;
  /** 按钮文案。 */
  button: string;
}

export const SERVICE_SPEC: Record<ServiceKind, ServiceSpec> = {
  disable: { first: "DISABLE_REQUEST", second: "DISABLE_CONFIRM", from: ["ACTIVE", "DISABLE_PENDING"], label: "停用", button: "停用模型" },
  restore: { first: "RESTORE_REQUEST", second: "RESTORE_CONFIRM", from: ["DISABLED", "RESTORE_PENDING"], label: "恢复", button: "恢复模型" },
};

/** 上游资源是否可用：只有 ADMITTED 才算"没被供应商下架"。 */
export function linkResourceAvailable(link: LinkServiceFacts) {
  return link.resource_state === "UNBOUND" || link.resource_state === "ADMITTED";
}

/**
 * 某条绑定在当前状态下能否执行该动作；不能执行时返回原因（给提示用），能执行返回空串。
 */
export function serviceBlockReason(link: LinkServiceFacts, kind: ServiceKind): string {
  const spec = SERVICE_SPEC[kind];
  if (link.archived) return "绑定已归档";
  if (!spec.from.includes(link.state)) return "当前状态不支持";
  if (kind === "restore" && !linkResourceAvailable(link)) return "上游来源已下架";
  if (!link.available_actions.includes(spec.first) && !link.available_actions.includes(spec.second)) {
    return "状态机不允许";
  }
  return "";
}

/** 行级判据：任一绑定可执行即显示按钮（多来源时逐个登记）。 */
export function rowSupportsService(links: LinkServiceFacts[], kind: ServiceKind) {
  return links.some(link => serviceBlockReason(link, kind) === "");
}
