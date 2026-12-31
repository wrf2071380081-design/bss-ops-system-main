import { apiRequest } from "./http";
import { assertContractId } from "../domain/contractId";
import { resourcesApi } from "./resources";

/**
 * 客户详情页（B3b 第 1 项）与建客户向导（第 2 项）用到的接口。
 *
 * 字段风格与 `customerWorkspace.ts` 保持一致：**后端 JSON 直接透传 snake_case，不做 mapper**。
 * 理由：这几个接口的字段集合还在演进（B1/B2 刚加过字段），中间加一层 mapper 只会让
 * "后端加了字段、前端忘了映射"变成常态；类型声明写全即可。
 */

const basePath = "/internal/customers";

function customerIdParam(value: string) {
  assertContractId(value);
  const parsed = Number(value);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) throw new Error("客户 ID 超出前端安全范围或非法，请刷新后重试。");
  return parsed;
}

function idParam(value: string | number, label: string) {
  const text = String(value);
  assertContractId(text);
  const parsed = Number(text);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) throw new Error(`${label}超出前端安全范围或非法，请刷新后重试。`);
  return parsed;
}

/** 客户基础档案（GET /internal/customers/:id）。 */
export interface CustomerProfileDTO {
  id: number;
  subject_id: number;
  legal_name: string;
  uscc: string;
  subject_type: string;
  region: string;
  /** 商务主体属性；历史数据后端已按 region 回退，两者都空才是空串（前端显示「待核对」）。 */
  registration_country?: string;
  subject_attribute: "" | "DOMESTIC" | "OVERSEAS";
  settlement_currency: string;
  /** settlement_currency 的同值别名（v2 契约名）。 */
  settle_currency?: string;
  /** 未填写时后端返回空串（不是 null）。税率是比率（0.06 = 6%）。 */
  tax_rate: string;
  registered_tax_rate?: string;
  /** 原型「主体资料」：联系人 / 职务 / 电话 / 邮箱 / 网关用户名 / 备注，空串表示未填写。 */
  contact_name: string;
  contact_title?: string;
  contact_phone?: string;
  contact_email?: string;
  gateway_username: string;
  remark: string;
  /** 内部备注名（0.4.5 需求 3.2）：仅内部可见与搜索，允许重复与清空。 */
  internal_remark: string;
  contract_status: string;
  owner_sales_operator_id: number;
  owner_sales_name: string;
  owner_assigned_by_admin?: boolean;
  payment_type: string;
  billing_cycle: number;
  credit_limit: string;
  credit_used: string;
  status: string;
  established?: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * 客户「销售计费明细」（GET /internal/customers/:id/models/:modelId/sale-basis）。
 *
 * 弹窗回答的是「当时按什么定的」：倍率取自最新一条报价明细，
 * 逐项单价优先用报价时的冻结值（price_source=QUOTE_FROZEN），
 * 没有冻结明细时退回官方计费（price_source=OFFICIAL），前端不得自行猜测来源。
 */
export interface SaleBasisItemDTO {
  label: string;
  usage_key: string;
  /** 计量/计价基数，例如 "1000000 TOKEN"。 */
  measure: string;
  currency: string;
  condition: string;
  unit_price: string;
}
export interface SaleBasisDTO {
  /** false 时前端不显示「销售计费明细」按钮（原型：没有有效价格依据就不给入口）。 */
  available: boolean;
  reason?: string;
  standard_model_id: string;
  model_name: string;
  coefficient: string;
  /** 本期恒为 OFFICIAL；商业基准上线后加 COMMERCIAL。 */
  basis_kind: string;
  /** 给人看的基准说明，已包含「商业基准尚未确认」。 */
  basis_note: string;
  /** QUOTE_FROZEN（报价冻结值）/ OFFICIAL（标准模型当前官方价）。 */
  price_source: string;
  currency: string;
  checked_at: string;
  sources: Array<{ label: string; url: string }>;
  items: SaleBasisItemDTO[];
  quote_id: string;
  quote_version_no: number;
  quote_exported_at: string;
}

/**
 * 接入模型投影行（GET /internal/customers/:id/resource-links）。
 *
 * `service_state` 取值：服务中 / 已禁用 / 来源待处理 / 无可用来源。
 * 后端本轮**不会**产出「接入中」（那要等开通流程投影），前端不要为它写特判。
 */
export interface CustomerModelServiceRow {
  standard_model_id: number;
  model_name: string;
  /** 原型「接入模型」列：官方模型 ID / 模型公司 / 模型类型 / 采购系数（取 ACTIVE 优先的绑定资源）。 */
  official_id: string;
  company: string;
  model_type: string;
  coefficient: string;
  region: string;
  service_state: string;
  /** 开通状态：PENDING 待开通 / OPENED 已开通 / CANCELED 已取消 / 空 = 未进入开通。与 service_state（服务开关）是两件事。 */
  onboarding_status?: string;
  /** 客户报价系数（对外倍率）：实际对外价＝官方价×系数，三位小数向上取整。 */
  quote_coefficient?: string;
  /**
   * 该行来自「进行中的开通申请」：已申请、还没有绑定来源。
   *
   * 这类行没有 links，`service_state` 是「待配置资源」；
   * 批量「配置资源」把它们指回开通流程的 CONFIG 节点，不参与禁用/启用。
   */
  pending_config?: boolean;
  /** 需求 08：待开通明细 id（customer_onboarding_model.id）。确认/取消按它定位。 */
  onboarding_model_id?: string;
  /** 需求 08：明细所属流程 id（追溯用）。 */
  flow_id?: string;
  /** 需求 08：这条待开通会用哪个来源（仅展示；确认请求不传，服务端按明细反查）。 */
  resource_id?: string;
  /** 需求 08：生产配置是否已登记（决定能不能确认开通）。 */
  config_ready?: boolean;
  technical_confirmed?: boolean;
  /** 需求 08：这条绑定是人工补录建的（POST /resource-links），列表打角标。 */
  manual_entry?: boolean;
  /** 需求 08：服务端算好的按钮权限，前端只读，不要自己按状态判。 */
  can_confirm?: boolean;
  can_cancel?: boolean;
  can_reprice?: boolean;
  /** 需求 09：该客户该模型已有进行中的改价审批——按钮置灰并提示，而不是当作没这功能。 */
  has_pending_reprice?: boolean;
  /**
   * 客户报价区间：只有「已批准、待配置」的行才有值（来源是审批通过时的价目快照）。
   * 原型这里显示「客户报价系数」，我们是按单价报价，所以给的是价格区间而不是编一个系数。
   */
  quote_price_min?: string;
  quote_price_max?: string;
  bound_count: number;
  available_count: number;
  risk_flags: string[];
  /**
   * 该模型下的**未归档绑定明细**（A2，2026-11-03）。
   *
   * 只依赖绑定表：库里可能存在「没有开通流程」的历史绑定，
   * 所以展开区不能用 `GET /customers/:id/onboarding` 的 links 兜底（没流程时那接口 404）。
   * 后端保证是数组（无绑定时为空数组），前端不必判空。
   */
  links: CustomerLinkDetailDTO[];
}

/**
 * 绑定明细（「接入模型」展开区一行）。
 *
 * `available_actions` 由后端按状态机（`linkTransitions`）推导，**前端不要自己按 state 硬编码**：
 * 状态机是唯一真相来源，前端复制一份必然漂移。空数组 = 该状态没有可提交的动作
 * （例如 SUPPLY_OFFLINE / 已归档），此时只展示不可操作。
 */
export interface CustomerLinkDetailDTO {
  id: number;
  standard_model_id: number;
  resource_id: number;
  supplier_id: number;
  supplier_name: string;
  region: string;
  /** 资源当前状态（ADMITTED / OFFLINE / …），用于展示「来源已下架」。 */
  resource_state: string;
  state: string;
  /** 服务端翻译好的中文状态名，前端直接用。 */
  state_label: string;
  revision: number;
  /** 来源最近一次测试结果；没有报告时缺省（展示「未记录」）。 */
  test_connection_ms?: string;
  test_rps?: string;
  test_tps?: string;
  test_cache_hit_rate?: string;
  test_cache_status?: string;
  activated_at?: string;
  created_at: string;
  updated_at: string;
  available_actions: string[];
}

/**
 * 绑定动作的返回体（后端的 ResourceLink 子集）。
 *
 * 批量禁用/启用要连做两步（REQUEST → CONFIRM），第二步必须带**第一次动作后**的 revision，
 * 所以这里必须把 revision 读回来，不能沿用传入的那份。
 */
export interface CustomerLinkActionDTO {
  id: number;
  state: string;
  revision: number;
}

/**
 * 绑定动作的中文名。与后端 `LinkActionLabel` 同词表（后端也会回 label，
 * 这里只是给按钮取名字，避免为了一个按钮文案多打一次请求）。
 */
export const CUSTOMER_LINK_ACTION_LABELS: Record<string, string> = {
  DISABLE_REQUEST: "禁用",
  DISABLE_CONFIRM: "确认停用",
  RESTORE_REQUEST: "恢复",
  RESTORE_CONFIRM: "确认恢复",
  OFFLINE_CONFIRM: "确认停用",
};

export interface OnboardingNodeDTO {
  id: number;
  key: string;
  status: string;
  assignee_id: number;
  assignee_name: string;
  completed_at?: string;
  note?: string;
}

export interface RepriceExecution {
  actual_at: string;
  actual_by: string;
  adjusted: boolean;
  notified: boolean;
}

export interface OnboardingModelRowDTO {
  actual_at?: string;
  actual_by?: string;
  recorded_at?: string;
  recorded_by?: string;
  id?: string;
  status?: string;
  standard_model_id: number;
  model_name: string;
  resource_id: number;
  supplier_name: string;
  region: string;
}

export interface OnboardingLinkDTO {
  id: number;
  standard_model_id: number;
  resource_id: number;
  state: string;
  archived: boolean;
  activation_note?: string;
  activated_at?: string;
}

/** 配置资源时的生产侧操作登记（三项都选填；填了会写进流程节点说明与审计）。 */
export interface OnboardingOperationRecord {
  /** 实际操作时间（北京时间，原样留痕，后端不解析）。 */
  executed_at?: string;
  /** 实际操作人员，可以与登录人不同。 */
  executed_by?: string;
  /** 完成依据：工单号 / 变更单号 / 操作截图链接。 */
  evidence?: string;
}

export interface OnboardingFlowDTO {
  business_docs_ready?: boolean;
  commercial_tasks?: Array<{ flow_id: number; assignee_id: number; assignee_name: string; platform: string }>;
  quote_no?: string;
  approval_id?: number;
  id: number;
  customer_profile_id: number;
  status: string;
  current_node: string;
  created_at: string;
  updated_at: string;
  nodes: OnboardingNodeDTO[];
  models: OnboardingModelRowDTO[];
  links: OnboardingLinkDTO[];
  /** 后端已拼好的跳转链接（本页自己就是落点，B3b 不用它拼路由，但保留字段以便其它端复用）。 */
  deeplink: string;
}

export interface CustomerOperationLogDTO {
  id: number;
  action: string;
  /** 服务端已翻译好的中文文案，前端直接用，不要自建映射。 */
  action_label: string;
  entity_type: string;
  entity_id: number;
  operator_name: string;
  reason: string;
  /** jsonb 取出后的 **JSON 字符串**（不是对象）；解析失败按原样展示。 */
  before: string;
  after: string;
  request_id: string;
  created_at: string;
}

export interface CreateCustomerPayload {
  legal_name: string;
  subject_type?: string;
  uscc?: string;
  /**
   * @deprecated 需求 10 起主体分类由注册地区派生，后端不再采信手填值。
   * 传了与 region 不一致的值会被 400 拒绝；新代码不要传。
   */
  subject_attribute?: "DOMESTIC" | "OVERSEAS";
  /** 首次业务区域：客户第一次接触/落地区域。一次性事实，与注册地区语义不同。 */
  first_region?: "CN" | "OVERSEAS";
  registration_country?: string;
  /**
   * 注册地区（CN / OVERSEAS）：兼容旧调用方；新商机优先传 registration_country（ISO 两位码）。
   */
  region?: "CN" | "OVERSEAS" | string;
  /**
   * @deprecated 需求 10 起结算币种由 region 派生，后端不再采信。
   * 保留字段只为兼容尚未改造的调用方；新代码不要传。
   */
  settlement_currency?: string;
  /** 字符串小数（如 "0.06"）；不要传 number。 */
  tax_rate?: string;
  /** 0.4.5 需求 3.1：新增商机无需指定责任人（可不传）。 */
  owner_sales_operator_id?: number;
  /** 内部备注名（选填，可重复、可清空）。 */
  internal_remark?: string;
  /** 联系人 / 备注：原型「新增潜在客户」表单字段（规则 38/48 的新增客户入口）。 */
  contact_name?: string;
  remark?: string;
  payment_type?: string;
  /** 不填就不传（传 0 会被后端判 400）。 */
  billing_cycle?: number;
  reason?: string;
}

export interface OnboardingModelInput {
  standard_model_id: number;
  resource_id: number;
}

export interface StartOnboardingPayload {
  first_order: boolean;
  contract_assignee_id?: number;
  config_assignee_id: number;
  models: OnboardingModelInput[];
  reason?: string;
}

export interface CompleteNodePayload {
  /** 必填：CONTRACT 节点是「合同与授信已归档」的确认依据，CONFIG 是资源配置说明。 */
  reason: string;
  /** 本次确认开通的模型（标准模型 id）。空 = 整批；非空时未列出者按取消办理。 */
  model_ids?: number[];
  /** 可选：合同号 / F12 记录号，落审计。 */
  f12_reference?: string;
}

/** 发起开通时可选的「标准模型 × 供应资源」候选。 */
export interface OnboardingCandidate {
  standard_model_id: number;
  model_name: string;
  resource_id: number;
  supplier_name: string;
  region: string;
  coefficient: string;
}

export const customerDetailApi = {
  profile: (customerId: string) =>
    apiRequest<CustomerProfileDTO>({ url: `${basePath}/${customerIdParam(customerId)}`, method: "GET" }),

  /** 主体资料维护（联系人 / 职务 / 电话 / 邮箱 / 网关用户名 / 内部备注名 / 备注 / 注册国家或地区）。 */
  updateProfile: (customerId: string, body: { registered_tax_rate?: string; contact_name: string; contact_title?: string; contact_phone?: string; contact_email?: string; gateway_username: string; remark: string; internal_remark?: string; reason: string; registration_country?: string }, lifecycle: string) =>
    apiRequest<CustomerProfileDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/profile`, method: "PUT", data: body,
      idempotency: { scope: `customer:profile:${customerId}`, payload: body, lifecycle },
    }),

  /** 0.4.5 PRD 3.8：仅超级管理员可在客户档案指定或更换长期责任人（不转移已有待办）。 */
  changeOwner: (customerId: string, body: { owner_staff_id: number; reason: string }, lifecycle: string) =>
    apiRequest<{ owner_staff_id: number; owner_name: string; changed_by: string; changed_at: string }>({
      url: `${basePath}/${customerIdParam(customerId)}/owner`, method: "PUT", data: body,
      idempotency: { scope: `customer:owner:${customerId}`, payload: body, lifecycle },
    }),

  resourceLinks: (customerId: string, signal?: AbortSignal) =>
    apiRequest<{ list: CustomerModelServiceRow[] }>({
      url: `${basePath}/${customerIdParam(customerId)}/resource-links`, method: "GET", signal,
    }).then(data => ({ list: data?.list ?? [] })),

  /** 客户销售计费明细（原型 d2OpenCustomerPrice）：倍率 + 冻结单价表。 */
  saleBasis: (customerId: string, modelId: string | number, signal?: AbortSignal, platform?: string) =>
    apiRequest<SaleBasisDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/models/${encodeURIComponent(String(modelId))}/sale-basis${platform ? "?platform=" + encodeURIComponent(platform) : ""}`,
      method: "GET", signal,
    }),

  /** 没有流程时后端返回 404（不是空对象），调用方按「尚未发起开通」处理。 */
  onboarding: (customerId: string, signal?: AbortSignal, flowID?: string) =>
    apiRequest<OnboardingFlowDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/onboarding`, method: "GET", params: flowID ? { flow_id: flowID } : undefined, signal,
    }),

  /** filters 与原型「操作记录」的三个筛选一致：操作人 / 操作类型 / 时间区间（左闭右开）。 */
  operationLogs: (customerId: string, page = 1, size = 20, signal?: AbortSignal,
    filters?: { operator?: string; action?: string; from?: string; to?: string }) =>
    apiRequest<{ list: CustomerOperationLogDTO[]; total: number; page: number; size: number }>({
      url: `${basePath}/${customerIdParam(customerId)}/operation-logs`, method: "GET",
      params: { page, size, ...(filters?.operator ? { operator: filters.operator } : {}), ...(filters?.action ? { action: filters.action } : {}), ...(filters?.from ? { from: filters.from } : {}), ...(filters?.to ? { to: filters.to } : {}) }, signal,
    }),

  /**
   * 客户绑定动作（A2）：禁用 / 确认停用 / 恢复 / 确认恢复 / 下架后确认停用。
   *
   * `expected_revision` 是乐观锁，**必须**带上；冲突时后端返回 409 且文案已是人话
   * （「客户绑定已被其他人修改，请刷新后重试」），调用方直接展示即可，不要拼 SQL 错误。
   * `reason` 后端按必填校验（会落审计），调用方必须先收齐再调。
   */
  actLink: (linkId: number, payload: { action: string; reason: string; expected_revision: number }) =>
    apiRequest<CustomerLinkActionDTO>({
      url: `/internal/resource-links/${idParam(linkId, "绑定 ID ")}/actions`, method: "POST", data: payload,
      idempotency: { scope: `customer:link:${linkId}:${payload.action}`, payload },
    }),

  createCustomer: (payload: CreateCustomerPayload) =>
    apiRequest<CustomerProfileDTO>({
      url: basePath, method: "POST", data: payload,
      idempotency: { scope: "customer:create", payload },
    }),

  startOnboarding: (customerId: string, payload: StartOnboardingPayload) =>
    apiRequest<OnboardingFlowDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/onboarding`, method: "POST", data: payload,
      idempotency: { scope: `customer:onboarding:${customerId}`, payload },
    }),

  /**
   * 兜底补建开通流程：审批已经派了「客户模型开通 / 合同与授信」待办，
   * 但客户名下还没有进行中的流程时，由后端按待办责任人把流程补出来（不写模型明细）。
   * 已有流程时幂等返回，不会重复建。
   */
  ensureOnboardingFlow: (customerId: string) =>
    apiRequest<OnboardingFlowDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/onboarding/ensure`, method: "POST", data: {},
      idempotency: { scope: `customer:onboarding:${customerId}:ensure`, payload: {} },
    }),

  /**
   * 给进行中的开通流程追加「模型 × 资源」（原型行内「配置资源」的增量路径）。
   * 只要本次开通的 CONFIG 还没完成，就能一个个模型补来源。
   *
   * `operation` 是可选的生产侧操作登记（对齐原型「配置资源」弹窗的那三个字段）：
   * 实际操作时间 / 实际操作人员 / 完成依据。BSS 自己写绑定，但生产平台上动手的
   * 可能是别人、在别的时间，所以这三项只做留痕（写进节点说明与审计），不参与校验。
   */
  addOnboardingModels: (
    customerId: string,
    models: Array<{ standard_model_id: number; resource_id: number }>,
    operation?: OnboardingOperationRecord,
  ) =>
    apiRequest<OnboardingFlowDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/onboarding/models`, method: "POST",
      data: { models, operation },
      idempotency: { scope: `customer:onboarding:${customerId}:models`, payload: { models, operation } },
    }),

  completeNode: (nodeId: string | number, payload: CompleteNodePayload) =>
    apiRequest<OnboardingFlowDTO>({
      url: `/internal/customer-nodes/${idParam(nodeId, "节点 ID ")}/complete`, method: "POST", data: payload,
      idempotency: { scope: `customer:node:${nodeId}:complete`, payload },
    }),

  /**
   * 取消办理（15-ux §79）：把本次开通里某个**还没开通**的模型置为 CANCELED 并留原因。
   *
   * 与「确认开通时少勾选」那条路径的区别：那条要等下一次提交才生效，这里当场就能撤。
   * 后端只在 PENDING 上放行；已开通的模型返回 409「该模型已开通或已取消，不能再取消办理」，
   * 调用方直接展示即可（已开通要走客户模型的停用，不是撤单）。
   */
  cancelOnboardingModel: (customerId: string, standardModelId: number, reason: string) =>
    apiRequest<OnboardingFlowDTO>({
      url: `${basePath}/${customerIdParam(customerId)}/onboarding/models/${idParam(standardModelId, "标准模型 ID ")}/cancel`,
      method: "POST", data: { reason },
      idempotency: { scope: `customer:onboarding:${customerId}:cancel:${standardModelId}`, payload: { reason } },
    }),

  /**
   * 需求 08：确认开通**一个**明细（单模型确认）。
   *
   * 路径参数是明细 id（onboarding_model_id），不是标准模型 id：
   * 同一流程里同一标准模型可以有多条明细（选了不同来源），按模型定位会误伤。
   * 后端会校验办理人/流程/明细状态/资源自洽/区域一致，前端不需要再传资源。
   */
  confirmOnboardingModel: (onboardingModelId: string, note = "", execution?: RepriceExecution) =>
    apiRequest<{ onboarding_model_id: string; link_id?: string }>({
      url: `/internal/customer-onboarding/models/${idParam(onboardingModelId, "开通明细 ID ")}/confirm`,
      method: "POST", data: note.trim() || execution ? { note: note.trim(), execution } : {},
      idempotency: { scope: `customer:onboarding:confirm:${onboardingModelId}`, payload: { note: note.trim(), execution } },
    }),

  /**
   * 需求 08：按明细取消办理。
   *
   * `productionConfirmed` 是硬门槛：产品要求「取消前须确认生产平台相应停用或已清理」，
   * 而 TOP 没有生产平台状态数据、系统校验不了，只能由人勾选。不勾后端直接 400。
   */
  cancelOnboardingModelByDetail: (onboardingModelId: string, reason: string, productionConfirmed: boolean) =>
    apiRequest<{ onboarding_model_id: string }>({
      url: `/internal/customer-onboarding/models/${idParam(onboardingModelId, "开通明细 ID ")}/cancel`,
      method: "POST", data: { reason: reason.trim(), production_confirmed: productionConfirmed },
      idempotency: { scope: `customer:onboarding:cancel:${onboardingModelId}`, payload: { reason: reason.trim(), production_confirmed: productionConfirmed } },
    }),

  /**
   * 需求 08：批量确认开通。逐行独立事务，返回 succeeded / skipped（skipped 带可读原因）。
   */
  batchConfirmOnboardingModels: (onboardingModelIds: string[], note = "") =>
    apiRequest<{ succeeded: Array<{ onboarding_model_id: string; link_id?: string }>; skipped: Array<{ onboarding_model_id: string; reason: string }> }>({
      url: `/internal/customer-onboarding/batch-confirm`,
      method: "POST", data: { onboarding_model_ids: onboardingModelIds.map(id => Number(id)), note: note.trim() || undefined },
      idempotency: { scope: `customer:onboarding:batch-confirm`, payload: { ids: onboardingModelIds, note: note.trim() } },
    }),

  /**
   * 发起开通的候选来源：**已准入（ADMITTED）且与客户同部署节点**的资源。
   *
   * 数据源刻意用 `GET /internal/resources`（供应域只要求「内部员工」，不挂功能权限点），
   * 而不是 `/internal/quote-candidates`：
   *   - 后者要求 M9:V，且只返回「可报价」的资源（比 ADMITTED 更严），
   *     用它会让「已准入但尚未配正式配置」的资源选不到，反而卡住开通；
   *   - 前者字段里有 `standard_model_id`，正好是开通接口需要的；`quote-candidates` 没有这个字段。
   * 过滤在后端做（`state=ADMITTED` + `region`），前端只做展示。
   */
  async onboardingCandidates(region: string, keyword = "", page = 1, size = 20, signal?: AbortSignal) {
    const result = await resourcesApi.rows({
      view: "flat", page, size, sort_by: "coefficient", order: "asc",
      region: region || undefined, state: "ADMITTED", keyword: keyword || undefined,
    }, signal);
    return {
      list: result.list.map((row): OnboardingCandidate => ({
        standard_model_id: Number(row.standard_model_id),
        model_name: row.model_name,
        resource_id: Number(row.id),
        supplier_name: row.supplier_name,
        region: row.region,
        coefficient: row.coefficient,
      })),
      total: result.total,
      page: result.page,
      size: result.size,
    };
  },

  /**
   * 按**单个标准模型**取开通候选来源。
   *
   * 从「接入模型」的待配置行进来时用：原型只允许给已批准的模型配来源，
   * 所以候选必须按模型收窄，不能把该区域所有已准入资源都摆出来
   * （那等于允许给一个从没报过价的模型开客户）。
   */
  async onboardingCandidatesForModel(region: string, standardModelId: number, keyword = "", page = 1, size = 20, signal?: AbortSignal) {
    const result = await resourcesApi.rows({
      view: "flat", page, size, sort_by: "coefficient", order: "asc",
      region: region || undefined, state: "ADMITTED", keyword: keyword || undefined,
      standard_model_id: String(standardModelId),
    }, signal);
    return {
      list: result.list.map((row): OnboardingCandidate => ({
        standard_model_id: Number(row.standard_model_id),
        model_name: row.model_name,
        resource_id: Number(row.id),
        supplier_name: row.supplier_name,
        region: row.region,
        coefficient: row.coefficient,
      })),
      total: result.total,
      page: result.page,
      size: result.size,
    };
  },
};
