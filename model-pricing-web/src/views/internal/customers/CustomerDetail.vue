<script setup lang="ts">
import Decimal from "decimal.js";
import QuoteApprovalPanel from "./QuoteApprovalPanel.vue";
import QuoteRecordDialog from "./QuoteRecordDialog.vue";
import { quoteApprovalApi, APPROVAL_STATUS_LABELS, type QuoteApprovalSummaryDTO, type QuoteApprovalDTO } from "../../../api/customerQuoteApproval";
import { customerCountries, registrationCountryLabel, registrationNumberLabel } from "../../../domain/registrationCountries";
/**
 * 客户详情整页（B3b 第 1 项）。
 *
 * 4 个 Tab：接入模型 / 档案与办理 / 该客户报价 / 操作记录。
 * 工作台客户待办的 deeplink 是 `/internal/customers/{id}?tab=onboarding`，落点是 Tab 2。
 *
 * 设计取舍：
 *  - Tab 切换用 `router.replace`（不是 push）：否则浏览器后退会在 Tab 之间回退，回不到列表；
 *  - 每个 Tab **首次进入才请求**（`loaded` 标记），来回切换不重复拉；也不做 v-show 全量预渲染；
 *  - 报价编辑器**不搬**（380 行，见工单坑 3）：「该客户报价」Tab 只读，新建报价跳回列表页复用编辑器。
 */
import { computed, nextTick, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import {
  CUSTOMER_LINK_ACTION_LABELS,
  customerDetailApi,
  type CustomerLinkDetailDTO,
  type CustomerModelServiceRow,
  type CustomerOperationLogDTO,
  type CustomerProfileDTO,
  type OnboardingFlowDTO,
  type OnboardingNodeDTO,
  type SaleBasisDTO,
} from "../../../api/customerDetail";
import { allWorkspaceRows, customerWorkspaceApi, type CustomerApprovalRow, type CustomerQuoteRow } from "../../../api/customerWorkspace";
import { customerOpeningApprovalApi } from "../../../api/customerOpeningApproval";
import { workbenchApi } from "../../../modules/workbench/api/workbench";
import { changeRequestsApi } from "../../../api/changeRequests";
import type { ChangeRequestDetailDTO } from "../../../api/changeRequests.types";
import { modelTypeLabels } from "../../../api/standardModels.contract";
import { ApiError } from "../../../domain/common";
import { formatDateTime } from "../../../domain/date";
import { SERVICE_SPEC, serviceBlockReason } from "../../../domain/customerLinkService";
import { PERMISSIONS } from "../../../domain/permissions";
import { usePermissionStore } from "../../../stores/permission";
import { useSessionStore } from "../../../stores/session";
import F12SubjectPanel from "../subjects/F12SubjectPanel.vue";
import { platformLabelOf, type ProductionPlatform } from "../../../api/subjectPlatformAccounts";
import SubjectPlatformAccountsCard from "../subjects/SubjectPlatformAccountsCard.vue";
import CommercialCompletionForm from "../subjects/CommercialCompletionForm.vue";

const TABS = ["models", "onboarding", "quotes", "records"] as const;
type TabKey = (typeof TABS)[number];

const TAB_LABELS: Record<TabKey, string> = {
  models: "接入模型",
  onboarding: "档案与办理",
  quotes: "该客户报价",
  records: "操作记录",
};

const route = useRoute();
const router = useRouter();
const permissions = usePermissionStore();
const session = useSessionStore();

const message = (value: unknown) =>
  value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";

const customerId = computed(() => String(route.params.id ?? ""));
const canEdit = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_EDIT));
const canQuoteView = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_VIEW));
const canQuoteEdit = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT));
/** 与客户报价单页签同口径：M9:A 权限点 + 超管标记位，两者都满足才算能审。 */
const canQuoteApprove = computed(() =>
  permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_APPROVE) && session.user?.canApproveCustomerQuote === true);
/** 0.4.5 PRD 3.8：仅超级管理员（LEADER / PLATFORM_ADMIN）可在客户档案指定或更换责任人。 */
const isSuperAdmin = computed(() => {
  const roles = session.user?.roleCodes ?? [];
  return roles.includes("LEADER") || roles.includes("PLATFORM_ADMIN");
});

const openingApproval = ref<QuoteApprovalDTO | null>(null);
const openingApprovalLoading = ref(false);
const openingSubmitter = ref("");
const openingStaff = ref<Array<{ id: number; name: string }>>([]);
async function loadOpeningApproval() {
  if (route.query.flow_id || !canQuoteApprove.value) { openingApproval.value = null; return; }
  openingApprovalLoading.value = true;
  try {
    const list = await customerOpeningApprovalApi.pending(customerId.value);
    const pending = list.find(item => item.status === "PENDING" && (!route.query.approval || String(item.id) === route.query.approval));
    if (!pending) { openingApproval.value = null; return; }
    openingSubmitter.value = pending.submitted_name || "";
    openingApproval.value = await quoteApprovalApi.get(pending.id);
  } catch (error) {
    ElMessage.error(message(error));
    openingApproval.value = null;
  } finally {
    openingApprovalLoading.value = false;
  }
}

async function loadOpeningStaff() {
  if (openingStaff.value.length) return;
  try {
    const people = await workbenchApi.people();
    openingStaff.value = people.map(person => ({ id: Number(person.id), name: person.name }));
  } catch { /* 下拉取不到就不显示人，不影响提交校验（后端还会拦） */ }
}

function afterDecision(result: QuoteApprovalDTO) {
  void router.push({ path: "/internal/customers", query: { tab: "quote", view: "approvals", approval: String(result.id) } });
}

async function viewOriginal(id: number) {
  await loadQuotes();
  quoteRecord.value = requestedQuote(id);
  if (!quoteRecord.value) ElMessage.error("暂时无法读取原正式报价");
}

function resolveTab(value: unknown): TabKey {
  const text = typeof value === "string" ? value : "";
  const tab = (TABS as readonly string[]).includes(text) ? (text as TabKey) : "models";
  // 纯 M8 角色看不到「该客户报价」Tab：URL 里硬写 ?tab=quotes 也回落到首个 Tab，避免空白页。
  if (tab === "quotes" && !canQuoteView.value) return "models";
  return tab;
}

const activeTab = ref<TabKey>(resolveTab(route.query.tab));

watch(() => route.query.tab, value => {
  const next = resolveTab(value);
  if (next !== activeTab.value) activeTab.value = next;
});

/** 切 Tab 写回 URL，用 replace（push 会让后退困在 Tab 之间）。 */
function selectTab(tab: TabKey) {
  if (tab === activeTab.value) return;
  activeTab.value = tab;
  void router.replace({ path: route.path, query: { ...route.query, tab } });
}

// ---------------- 档案（页头 + Tab2 共用） ----------------
const profile = ref<CustomerProfileDTO>();
const profileLoading = ref(false);
const profileError = ref("");
/**
 * 谁能维护这一单的合同与授信（新增 / 修订 / 归档 / 授信版本）。
 *
 * 这里必须与后端 `supplypg.authorizeSubjectOwner` 的口径**逐条对齐**，否则就会出现
 * 「后端允许、前端拦截」——典型症状是商务点「上传合同资料」弹一句
 * 「当前账号没有合同与授信维护权限」，却连一个请求都没发出去。
 * 后端允许两类人（2026-11-09 ddfcf68 起）：
 *   1) 主体责任人：customer_profile.owner_sales_operator_id（客户绑定的销售，随移交而变）；
 *   2) 当前办理人：该客户 PROCESSING 流程里 CONTRACT 节点的办理人。
 * 本页此前只判了第 1 条，商务（平台部）派了单也传不了资料，合同授信永远办不完。
 */
const canManageF12 = computed(() => {
  if (!profile.value || !session.user?.staffId) return false;
  const me = String(session.user.staffId);
  if (isSuperAdmin.value || String(profile.value.owner_sales_operator_id) === me) return true;
  const current = flow.value;
  if (current?.commercial_tasks?.some(task => String(task.assignee_id) === me)) return true;
  if (!current || current.status !== "PROCESSING") return false;
  return (current.nodes || []).some(node =>
    node.key === "CONTRACT" && (node.status === "IN_PROGRESS" || node.status === "WAITING_PREDECESSOR") && String(node.assignee_id) === me);
});

async function loadProfile() {
  if (!customerId.value) return;
  profileLoading.value = true;
  profileError.value = "";
  try {
    profile.value = await customerDetailApi.profile(customerId.value);
  } catch (value) {
    profileError.value = message(value);
  } finally {
    profileLoading.value = false;
  }
}

// ---------------- Tab1 接入模型 ----------------
const modelRows = ref<CustomerModelServiceRow[]>([]);
const modelLoading = ref(false);
const modelError = ref("");
const modelLoaded = ref(false);

async function loadModels(force = false) {
  if (force) modelLoaded.value = false;
  if (modelLoaded.value || modelLoading.value) return;
  modelLoading.value = true;
  modelError.value = "";
  try {
    const result = await customerDetailApi.resourceLinks(customerId.value);
    modelRows.value = result.list;
    modelLoaded.value = true;
    // 开通申请与模型列表同屏：一起刷新，避免「批完还显示旧状态」。
    void loadOpeningApproval();
  } catch (value) {
    modelError.value = message(value);
  } finally {
    modelLoading.value = false;
  }
}

/**
 * 绑定动作（A2）。动作清单来自后端的 `available_actions`（状态机推导），
 * 这里只做三件事：收原因 → 带上 expected_revision 提交 → 成功后强制重拉投影。
 *
 * 为什么成功后必须强制重拉：`modelRows` 是**聚合投影**（服务状态/已绑定数），
 * 只把展开区那一行改掉会让外层行显示旧值，用户会以为动作没生效。
 */
const linkActionSubmitting = ref<string>("");

/**
 * 本会话内是否刚做过「归档类」动作（确认停用 / 确认禁用）。
 *
 * 为什么需要它：投影是按「未归档绑定」驱动的，确认停用会把绑定归档、该模型不再产生行，
 * 于是整行从「接入模型」里消失、表格变空。用户第一反应是「我把模型删了」，
 * 而实际上他只是停用了一个来源。
 *
 * 这里只改**空表文案**（前端表达层），不去改 `ListCustomerModels` 的投影：
 * 让「有归档绑定但无未归档」的模型也出一行，会把所有客户的历史归档模型
 * （373 就有 3 条归档）全部翻出来，回归面太大，属新需求。
 */
const justArchivedModel = ref(false);

/**
 * 会真正**归档**绑定的动作。
 *
 * 与后端 `customer.ArchivedAfter` 保持一致：只有 `OFFLINE_CONFIRM`（确认停用）会归档。
 * `DISABLE_CONFIRM`（确认禁用）只把状态改成 DISABLED、**不归档**，列表里那行仍在，
 * 所以不置位——否则一旦以后有别的路径让表格变空，会给出「已归档」的错误解释。
 */
const ARCHIVING_ACTIONS = new Set(["OFFLINE_CONFIRM"]);

// 原型「接入模型」的筛选：模型公司 / 模型类型 / 搜索模型名称·官方 ID。
const modelFilters = reactive({ company: "", modelType: "", platform: "", keyword: "" });
const modelCompanies = computed(() => [...new Set(modelRows.value.map(row => row.company).filter(Boolean))].sort((a, b) => a.localeCompare(b, "zh-CN")));
/**
 * 关键字搜索口径与原型一致：模型名称 / 官方 ID（原型 `c4VisibleModelRows` 只搜这两个）。
 * 额外带上标准模型 ID：运维口头沟通时说的是「3 号模型」，加一列不影响原口径。
 */
const filteredModelRows = computed(() => {
  const keyword = modelFilters.keyword.trim().toLowerCase();
  return modelRows.value.filter(row => {
    if (route.query.flow_id && row.onboarding_model_id && String(row.flow_id) !== route.query.flow_id) return false;
    if (modelFilters.company && row.company !== modelFilters.company) return false;
    if (modelFilters.modelType && row.model_type !== modelFilters.modelType) return false;
    if (modelFilters.platform && row.region !== modelFilters.platform) return false;
    if (!keyword) return true;
    return [row.model_name, row.official_id, row.standard_model_id]
      .some(value => Boolean(value) && String(value).toLowerCase().includes(keyword));
  });
});
function resetModelFilters() { Object.assign(modelFilters, { company: "", modelType: "", platform: "", keyword: "" }); }

// 列排序：模板里的列都用了自定义 cell，没有 prop，所以显式给 sort-by。
// 文案类统一转小写后比较；系数/计数按数值排，避免「0.9 < 0.52」这种字典序错。
const byText = (pick: (row: CustomerModelServiceRow) => string | undefined) =>
  (row: CustomerModelServiceRow) => (pick(row) || "").toLowerCase();

const sortByOfficial = byText(row => row.official_id);
const sortByCompany = byText(row => row.company);
const sortByType = byText(row => row.model_type);
const sortByRegion = byText(row => row.region);
const sortByCoefficient = (row: CustomerModelServiceRow) => Number(row.quote_coefficient) || 0;
const modelEmptyText = computed(() => {
  // 有数据但被筛没了 ≠ 客户没有模型：两种空态分开说，否则用户以为接入记录丢了。
  if (modelRows.value.length && !filteredModelRows.value.length) return "没有匹配的模型：可调整模型公司 / 类型筛选，或清空搜索关键字";
  return justArchivedModel.value
    ? "该模型来源已停用并归档，可到「操作记录」查看本次操作"
    : "该客户还没有接入任何模型";
});

/**
 * 接入模型页顶部的办理摘要（原型 3.9b 的红字块）。
 *
 * 口径：
 * - 技术 x/y：CONFIG 节点完成数 / 总数
 * - 已接入 x/y：未归档绑定覆盖的模型数 / 本次开通的模型数
 * - 已取消：取消状态的节点数（当前节点状态机没有「取消」，恒为 0，保留原型字段）
 * - 必要商务：CONTRACT 节点是否全部完成
 * 没有发起过开通时整块不显示——空块比没有更容易误读。
 */
const ONBOARDING_DONE_STATES = ["COMPLETED", "DONE"];
const onboardingSummary = computed(() => {
  const current = flow.value;
  if (!current) return undefined;
  const done = (status: string) => ONBOARDING_DONE_STATES.includes(status);
  const config = current.nodes.filter(node => node.key === "CONFIG");
  const contract = current.nodes.filter(node => node.key === "CONTRACT");
  const boundModels = new Set(current.links.filter(link => !link.archived).map(link => link.standard_model_id));
  const openingModels = new Set(current.models.map(model => model.standard_model_id));
  const pending = current.nodes.find(node => node.status === "IN_PROGRESS") || current.nodes.find(node => !done(node.status));
  return {
    id: current.id,
    techDone: config.filter(node => done(node.status)).length,
    techTotal: config.length,
    boundCount: boundModels.size,
    modelCount: openingModels.size,
    canceled: current.nodes.filter(node => node.status === "CANCELED" || node.status === "CANCELLED").length,
    contractDone: contract.length > 0 && contract.every(node => done(node.status)),
    assignee: pending?.assignee_name || "",
  };
});

function linkActionLabel(action: string) {  return CUSTOMER_LINK_ACTION_LABELS[action] ?? action;
}

function linkActionTagType(action: string): "primary" | "danger" | "warning" | "success" {
  if (action === "DISABLE_REQUEST" || action === "OFFLINE_CONFIRM" || action === "DISABLE_CONFIRM") return "danger";
  if (action === "RESTORE_CONFIRM") return "success";
  return "warning";
}

async function runLinkAction(link: CustomerLinkDetailDTO, action: string) {
  if (!canEdit.value || linkActionSubmitting.value) return;
  const label = linkActionLabel(action);
  let reason = "";
  try {
    const { value } = await ElMessageBox.prompt(
      `来源：${link.supplier_name || "—"} / 资源 #${link.resource_id}｜当前状态：${link.state_label}`,
      `${label}（必填原因）`,
      {
        inputPlaceholder: "请填写本次操作原因，会写入审计",
        inputValidator: (value: string) => Boolean(value?.trim()) || "请填写原因",
        confirmButtonText: label,
        cancelButtonText: "取消",
        type: action === "RESTORE_REQUEST" || action === "RESTORE_CONFIRM" ? "info" : "warning",
      },
    );
    reason = String(value ?? "").trim();
  } catch {
    return; // 用户取消
  }
  const key = `${link.id}:${action}`;
  linkActionSubmitting.value = key;
  try {
    await customerDetailApi.actLink(link.id, { action, reason, expected_revision: link.revision });
    ElMessage.success(`${label}成功`);
    // 归档类动作做完，该模型的行会从投影里消失（绑定已归档）；
    // 用会话内标记把空表文案换成「已停用并归档」，避免用户以为模型被删了。
    justArchivedModel.value = ARCHIVING_ACTIONS.has(action);
    await loadModels(true);
    void loadProfile();
  } catch (value) {
    // 409 = 乐观锁冲突（别人刚改过）。后端文案已是人话，直接展示并重拉最新版本。
    if (value instanceof ApiError && value.httpStatus === 409) {
      ElMessage.warning(message(value));
      await loadModels(true);
    } else {
      ElMessage.error(message(value));
    }
  } finally {
    linkActionSubmitting.value = "";
  }
}

// 一次只确认同一审批批次的明细。改价在已有模型行办理，不参与批量开通。
const openingGroups = computed(() => {
  const groups = new Map<string, CustomerModelServiceRow[]>();
  for (const row of filteredModelRows.value) {
    if (!row.can_confirm || !row.onboarding_model_id || isReprice(row)) continue;
    const key = String(row.flow_id || "");
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(row);
  }
  return [...groups.values()].filter(group => group.length > 1);
});
const serviceKey = (row: CustomerModelServiceRow) => [row.standard_model_id, row.region].join("-");
const pendingChanges = computed(() => {
  const changes = new Map<string, CustomerModelServiceRow>();
  for (const row of filteredModelRows.value) if (isReprice(row)) changes.set(serviceKey(row), row);
  return changes;
});
const displayedModels = computed(() => {
  const services = new Set(filteredModelRows.value.filter(row => !row.onboarding_model_id).map(serviceKey));
  return filteredModelRows.value.filter(row => !isReprice(row) || !services.has(serviceKey(row)));
});
function rowChange(row: CustomerModelServiceRow) {
  if (row.onboarding_model_id) return undefined;
  const change = pendingChanges.value.get(serviceKey(row));
  return change?.can_confirm && change !== changeRow.value ? change : undefined;
}
const modelRowKey = (row: CustomerModelServiceRow) => row.onboarding_model_id
  ? "onboarding-" + row.onboarding_model_id : [row.standard_model_id, row.region, row.links?.[0]?.id].join("-");
const platformName = (region?: string) => region === "CN" ? "国内平台" : region === "OVERSEAS" ? "海外平台" : "待核对";
function isReprice(row: CustomerModelServiceRow) {
  return row.onboarding_status === "PENDING" && row.links.some(link => (!link.region || row.region === link.region)
    && (link.state === "ACTIVE" || link.state === "DISABLED"));
}
const flowStatusLabel = (status?: string) => ({
  WAITING_BUSINESS: "待商务完成", OPENED: "已开通", CANCELED: "已取消", PENDING: "待技术确认",
} as Record<string, string>)[status || ""] || "待核对";
const assignedToMe = (node: OnboardingNodeDTO) => !isSuperAdmin.value && !!session.user?.staffId && String(node.assignee_id) === String(session.user.staffId);
function modelStatus(row: CustomerModelServiceRow) {
  if (row.onboarding_status === "CANCELED") return "已取消";
  if (row.technical_confirmed) return "待商务完成";
  if (row.onboarding_status === "PENDING") return isReprice(row) ? "待调整价格" : row.config_ready ? "待确认开通" : "待技术配置";
  if (row.links.some(link => link.state === "DISABLE_PENDING")) return "停用办理中";
  if (row.links.some(link => link.state === "RESTORE_PENDING")) return "恢复办理中";
  if (row.service_state === "已禁用") return "已停用";
  if (row.service_state === "服务中") return "已接入";
  if (row.pending_config) return openingPendingFor(row) ? "待审批" : "待配置资源";
  return row.service_state || (row.onboarding_status === "OPENED" ? "已接入" : "待核对");
}
const showLinkActions = computed(() => filteredModelRows.value.some(row =>
  row.links?.some(link => link.available_actions?.includes("OFFLINE_CONFIRM"))));

type BatchServiceKind = "disable" | "restore";

/**
 * 两步动作的规格：from 里的状态才允许该批量动作。
 *
 * 顺序不能省：ACTIVE --DISABLE_REQUEST--> DISABLE_PENDING --DISABLE_CONFIRM--> DISABLED，
 * 恢复同理。已经停在「待确认」的绑定直接做第二步就行，所以第二段的判据仍用 from。
 */
// 规格表落在 domain/customerLinkService（纯函数 + 单测守护），这里只做别名。
// 文案对齐原型 v0.2.3：停用 / 恢复（不要写成"禁用/启用"）。
const BATCH_SERVICE_SPEC = SERVICE_SPEC;

/**
 * 恢复模型还要多看一条：上游资源必须当前可用。
 *
 * 原型是 `c4ServiceReason` 里判 `opAvailable(r)`——供应商把资源下架后不该给"恢复"入口，
 * 否则点下去客户看到"恢复成功"，实际调用的还是已下架来源。
 * 后端状态机会把这种情况推进 SUPPLY_OFFLINE_PENDING（那时 state 已经不是 DISABLED），
 * 但事件到达前存在窗口期，所以按 resource_state 再挡一层。
 */
function linkServiceable(link: CustomerLinkDetailDTO, kind: BatchServiceKind) {
  // 「恢复」才需要上游可用；停用只要状态允许就放行（与原型一致）。
  return kind === "restore" ? serviceBlockReason(link, "restore") === "" : true;
}

interface BatchServiceItem { model: string; state: string; link: CustomerLinkDetailDTO; }


const batchServiceVisible = ref(false);
const batchServiceKind = ref<BatchServiceKind>("disable");
const batchServiceItems = ref<BatchServiceItem[]>([]);
const batchServiceReason = ref("");
const batchServiceConfirmed = ref(false);
const batchServiceBusy = ref(false);
const batchServiceError = ref("");
const actualServiceTime = ref("");
const actualServiceBy = ref("");

function openRowService(row: CustomerModelServiceRow, kind: BatchServiceKind) {
  if (!canEdit.value) return;
  const spec = BATCH_SERVICE_SPEC[kind];
  const items: BatchServiceItem[] = [];
  const name = row.model_name || row.official_id;
  for (const link of row.links) {
    if (link.region && row.region && link.region !== row.region) continue;
    if (!spec.from.includes(link.state) || !linkServiceable(link, kind)) continue;
    if (!link.available_actions.includes(spec.first) && !link.available_actions.includes(spec.second)) continue;
    items.push({ model: name, state: link.state_label, link });
  }
  if (!items.length) {
    ElMessage.warning(`所选模型当前没有可${spec.label}的来源（只有「已接入」可停用、「已禁用」且上游可用时可恢复）`);
    return;
  }
  actualServiceTime.value = "";
  actualServiceBy.value = "";
  batchServiceKind.value = kind;
  batchServiceItems.value = items;
  batchServiceReason.value = "";
  batchServiceConfirmed.value = false;
  batchServiceError.value = "";
  batchServiceVisible.value = true;
}

/** 一个绑定走完两步；第二步必须带第一步返回的 revision（乐观锁）。 */
async function runServiceActions(link: CustomerLinkDetailDTO, kind: BatchServiceKind, reason: string) {
  const spec = BATCH_SERVICE_SPEC[kind];
  let revision = link.revision;
  let state = link.state;
  if (state === spec.from[0] && link.available_actions.includes(spec.first)) {
    const next = await customerDetailApi.actLink(link.id, { action: spec.first, reason, expected_revision: revision });
    revision = next.revision;
    state = next.state;
  }
  if (spec.from.includes(state)) {
    await customerDetailApi.actLink(link.id, { action: spec.second, reason, expected_revision: revision });
  }
}

async function submitBatchService() {
  if (batchServiceBusy.value) return;
  if (!batchServiceReason.value.trim()) { batchServiceError.value = "请填写原因 / 依据（会写入审计）"; return; }
  if (!batchServiceConfirmed.value) { batchServiceError.value = "请勾选「已确认生产平台操作已完成」"; return; }
  const kind = batchServiceKind.value;
  const spec = BATCH_SERVICE_SPEC[kind];
  const reason = [batchServiceReason.value.trim(), actualServiceTime.value && "BSS 实际执行时间 " + actualServiceTime.value.replace("T", " "),
    actualServiceBy.value.trim() && "BSS 实际执行人 " + actualServiceBy.value.trim()].filter(Boolean).join(" · ");
  batchServiceBusy.value = true;
  batchServiceError.value = "";
  try {
    for (const item of batchServiceItems.value) await runServiceActions(item.link, kind, reason);
    ElMessage.success("已登记模型" + spec.label);
    batchServiceVisible.value = false;
  } catch (error) {
    batchServiceError.value = message(error);
  } finally {
    batchServiceBusy.value = false;
  }
  justArchivedModel.value = false;
  await loadModels(true);
  if (logLoaded.value) { logLoaded.value = false; void loadLogs(true); }
  void loadProfile();
}

/**
 * 重新报价（需求 09）：调上下文接口拿三要素，再跳到报价编辑器。
 *
 * 为什么先调接口而不是直接把行里的字段塞进路由：
 *   · 币种由平台派生、当前系数与旧单号要追溯，这些行上没有；
 *   · 服务端还有两道判定（行状态、进行中改价），跳过接口就绕过了它们。
 * **不会写任何东西**——接口是只读的，跳转本身也不落库。
 */
const repriceBusyModel = ref<number | null>(null);
async function startReprice(row: CustomerModelServiceRow) {
  if (!row.can_reprice || repriceBusyModel.value !== null) return;
  // 绑定 id 取该行第一个可报价状态的绑定（ACTIVE 优先）。
  const link = row.links.find(item => (!item.region || !row.region || item.region === row.region) && (item.state === "ACTIVE" || item.state === "DISABLED"));
  if (!link) {
    ElMessage.error("这一行没有可用的来源绑定，无法重新报价。");
    return;
  }
  repriceBusyModel.value = row.standard_model_id;
  try {
    const ctx = await customerWorkspaceApi.repriceContext(String(link.id));
    void router.push({
      path: "/internal/customers",
      query: {
        tab: "quote",
        customer_id: ctx.customer_id,
        // 需求 09 新增：预填模型与平台；reprice_link 只用于编辑器提示"从哪一行来的"。
        model_id: ctx.standard_model_id,
        platform: ctx.platform,
        reprice_link: String(link.id),
      },
    });
  } catch (value) {
    // 409（进行中改价 / 状态不支持 / 无历史报价）与 403（不在数据域）都走这里。
    ElMessage.error(message(value));
  } finally {
    repriceBusyModel.value = null;
  }
}

const confirmTargets = ref<CustomerModelServiceRow[]>([]);
const openingOptions = ref<CustomerModelServiceRow[]>([]);
const openingIds = ref<string[]>([]);
const openingDraftKey = computed(() => {
  const row = (openingOptions.value[0] || confirmTargets.value[0]);
  return ["customer-opening", session.user?.staffId, customerId.value, row?.flow_id, openingOptions.value.length ? "batch" : row?.onboarding_model_id].join("/");
});
function closeOpening() {
  if (confirmBusy.value) return;
  if (!confirmingPrice.value) {
    const draft = JSON.stringify({ basis: evidence.value, models: openingIds.value });
    const previous = sessionStorage.getItem(openingDraftKey.value);
    if (draft !== previous && (previous || evidence.value || openingIds.value.length)) {
      sessionStorage.setItem(openingDraftKey.value, draft);
      ElMessage.success("进度已保存，未完成技术登记");
    }
  }
  confirmVisible.value = false;
}
const confirmingPrice = computed(() => confirmTargets.value.some(isReprice));
const changeTarget = computed(() => route.query.change_model && route.query.flow_id
  ? flow.value?.models.find(m => String(m.standard_model_id) === route.query.change_model) : undefined);
const changeRow = computed(() => changeTarget.value && modelRows.value.find(row =>
  String(row.onboarding_model_id) === String(changeTarget.value?.id) && row.can_confirm && isReprice(row)));
const actualAt = ref("");
const actualBy = ref("");
const notified = ref(false);
const confirmVisible = ref(false);
const confirmed = ref(false);
const evidence = ref("");
const confirmBusy = ref(false);
const confirmError = ref("");
function openConfirmation(rows: CustomerModelServiceRow[]) {
  confirmTargets.value = rows.filter(row => row.can_confirm && row.onboarding_model_id && filteredModelRows.value.includes(row));
  if (!confirmTargets.value.length) return;
  actualAt.value = "";
  actualBy.value = "";
  notified.value = false;
  openingOptions.value = rows.length > 1 ? confirmTargets.value : [];
  openingIds.value = [];
  evidence.value = "";
  if (!confirmingPrice.value) {
    const saved = sessionStorage.getItem(openingDraftKey.value);
    if (saved) {
      try {
        const draft = JSON.parse(saved);
        evidence.value = typeof draft.basis === "string" ? draft.basis : "";
        openingIds.value = openingOptions.value.map(modelRowKey).filter(id => draft.models?.includes(id));
      } catch { sessionStorage.removeItem(openingDraftKey.value); }
    }
  }
  confirmError.value = "";
  confirmed.value = false;
  confirmVisible.value = true;
}
async function submitConfirmation() {
  const targets = openingOptions.value.length
    ? openingOptions.value.filter(row => openingIds.value.includes(modelRowKey(row))) : confirmTargets.value;
  if (!confirmed.value || !targets.length || confirmBusy.value) return;
  if (targets.some(row => !row.can_confirm || !row.onboarding_model_id || !filteredModelRows.value.includes(row))) {
    confirmError.value = "办理范围发生变化，请关闭后重新选择。";
    return;
  }
  const execution = confirmingPrice.value ? {
    actual_at: actualAt.value + ":00+08:00", actual_by: actualBy.value.trim(), adjusted: confirmed.value, notified: notified.value,
  } : undefined;
  if (execution) {
    const timestamp = Date.parse(execution.actual_at);
    if (!Number.isFinite(timestamp)) { confirmError.value = "请填写实际执行时间（北京时间）"; return; }
    if (timestamp > Date.now()) { confirmError.value = "实际执行时间不能在未来"; return; }
    if (!execution.actual_by) { confirmError.value = "请填写实际执行人员"; return; }
    if (!execution.notified) { confirmError.value = "请确认已通知客户"; return; }
    if (!evidence.value.trim()) { confirmError.value = "请填写变更原因"; return; }
  }
  confirmBusy.value = true;
  try {
    if (targets.length === 1) {
      await customerDetailApi.confirmOnboardingModel(targets[0].onboarding_model_id!, evidence.value, execution);
      ElMessage.success(execution ? "已登记销售改价" : "已登记技术确认，接入状态以实际办理结果为准。");
    } else {
      const result = await customerDetailApi.batchConfirmOnboardingModels(targets.map(row => row.onboarding_model_id!), evidence.value);
      const reasons = result.skipped.map(item => {
        const row = targets.find(target => String(target.onboarding_model_id) === String(item.onboarding_model_id));
        return (row?.official_id || item.onboarding_model_id) + "：" + item.reason;
      });
      if (reasons.length) ElMessage.warning("成功 " + result.succeeded.length + " 个，跳过 " + reasons.join("；"));
      else ElMessage.success("已确认 " + result.succeeded.length + " 个模型。");
    }
    if (!execution) sessionStorage.removeItem(openingDraftKey.value);
    confirmVisible.value = false;
    void loadModels(true);
    void loadProfile();
    flowLoaded.value = false;
    void loadFlow();
    if (logLoaded.value) void loadLogs(true);
  } catch (error) {
    confirmError.value = message(error);
  } finally {
    confirmBusy.value = false;
  }
}

/** 某行是否有可执行的服务动作（停用/恢复），判据与批量完全一致。 */
function rowHasServiceState(row: CustomerModelServiceRow, kind: BatchServiceKind) {
  const spec = BATCH_SERVICE_SPEC[kind];
  return !row.pending_config && row.links.some(link => (!link.region || !row.region || link.region === row.region) && spec.from.includes(link.state)
    && linkServiceable(link, kind)
    && (link.available_actions.includes(spec.first) || link.available_actions.includes(spec.second)));
}
const canDisableRow = (row: CustomerModelServiceRow) => canEdit.value && rowHasServiceState(row, "disable");

function openingPendingFor(row: CustomerModelServiceRow) {
  return Boolean(openingApproval.value?.rows.some(item =>
    Number(item.standard_model_id) === Number(row.standard_model_id) && item.result === "PENDING"));
}
function operationHint(row: CustomerModelServiceRow): string {
  // 审批卡片里已有的待决模型只显示状态。
  if (canDisableRow(row) || canRestoreRow(row)) return "";
  if (canEdit.value && row.onboarding_status === "PENDING") return "";
  if (openingPendingFor(row)) return "待领导审批";
  return "";
}
const canRestoreRow = (row: CustomerModelServiceRow) => canEdit.value && rowHasServiceState(row, "restore");
/**
 * 行内「取消办理」（15-ux §79「取消只针对未开通模型并留原因」）。
 *
 * 只对 onboarding_status=PENDING 的行开放：OPENED 撤不了（要走客户模型的停用/下架），
 * CANCELED 不必再撤。所以判据写在前端一处，后端也有同一道闸（已开通返回 409），
 * 前端这层只是别让用户点出一个必然失败的按钮。
 */
const cancelModelVisible = ref(false);
const cancelModelRow = ref<CustomerModelServiceRow>();
const cancelOptions = ref<CustomerModelServiceRow[]>([]);
const cancelIds = ref<string[]>([]);
function openBatchCancel() {
  const options = openingOptions.value.filter(row => row.can_cancel);
  if (!options.length) return;
  closeOpening();
  openCancelModel(options[0]);
  cancelOptions.value = options;
}
const cancelModelReason = ref("");
const cancelModelSubmitting = ref(false);
const cancelModelError = ref("");
const needsCleanup = computed(() => (cancelOptions.value.length
  ? cancelOptions.value.filter(item => cancelIds.value.includes(modelRowKey(item))) : [cancelModelRow.value])
  .some(item => item?.technical_confirmed || item?.onboarding_status === "WAITING_BUSINESS"));
const cancelModelProductionConfirmed = ref(false);

function openCancelModel(row: CustomerModelServiceRow) {
  // 服务端下发的 can_cancel 是权威判据（它已经算了明细状态与办理人），前端不再自己判。
  if (!canEdit.value || !row.can_cancel) return;
  cancelOptions.value = [];
  cancelIds.value = [];
  cancelModelRow.value = row;
  cancelModelReason.value = "";
  cancelModelProductionConfirmed.value = false;
  cancelModelError.value = "";
  cancelModelVisible.value = true;
}

async function submitCancelModel() {
  const row = cancelModelRow.value;
  if (!row || cancelModelSubmitting.value) return;
  const reason = cancelModelReason.value.trim();
  if (!reason) {
    cancelModelError.value = "请填写取消原因（会写入审计）。";
    return;
  }
  // 硬门槛：不勾不给提交。后端也会再拦一次（400），前端这层只是让人少走一趟。
  if (needsCleanup.value && !cancelModelProductionConfirmed.value) {
    cancelModelError.value = "请先勾选「已确认生产平台停用或已清理」——取消办理前必须确认这一点。";
    return;
  }
  const targets = cancelOptions.value.length ? cancelOptions.value.filter(item => cancelIds.value.includes(modelRowKey(item))) : [row];
  if (!targets.length || targets.some(item => !item.can_cancel || !item.onboarding_model_id || !filteredModelRows.value.includes(item))) {
    cancelModelError.value = "请重新选择需要取消办理的模型。";
    return;
  }
  cancelModelSubmitting.value = true;
  cancelModelError.value = "";
  try {
    const results = await Promise.allSettled(targets.map(item =>
      customerDetailApi.cancelOnboardingModelByDetail(item.onboarding_model_id!, reason, cancelModelProductionConfirmed.value)));
    const failures = results.flatMap((result, index) => result.status === "rejected"
      ? [targets[index].official_id + "：" + message(result.reason)] : []);
    if (failures.length === targets.length) {
      cancelModelError.value = failures.join("；");
      return;
    }
    if (failures.length) ElMessage.warning("部分模型未取消：" + failures.join("；"));
    else ElMessage.success("已取消所选模型的本次办理。");
    cancelModelVisible.value = false;
    flowLoaded.value = false;
    void loadFlow();
    void loadProfile();
    void loadModels(true);
    if (logLoaded.value) void loadLogs(true);
  } finally {
    cancelModelSubmitting.value = false;
  }
}

// ---------------- Tab2 开通流程 ----------------
const flow = ref<OnboardingFlowDTO>();
const flowLoading = ref(false);
const flowError = ref("");
const flowLoaded = ref(false);
/** 没有流程是正常状态（后端返回 404），单独记一个标记，避免把 404 当错误展示。 */
const flowMissing = ref(false);

let flowRequest = 0;
watch(() => route.query.flow_id, () => {
  flowLoading.value = false;
  flow.value = undefined;
  flowLoaded.value = false;
  openingApproval.value = null;
  void loadFlow();
});
async function loadFlow() {
  if (flowLoaded.value || flowLoading.value) return;
  const request = ++flowRequest;
  flowLoading.value = true;
  flowError.value = "";
  try {
    const flowID = typeof route.query.flow_id === "string" ? route.query.flow_id : undefined;
    const result = await customerDetailApi.onboarding(customerId.value, undefined, flowID);
    if (request !== flowRequest) return;
    flow.value = result;
    flowMissing.value = false;
    flowLoaded.value = true;
  } catch (value) {
    if (request !== flowRequest) return;
    if (value instanceof ApiError && value.httpStatus === 404) {
      flow.value = undefined;
      if (route.query.flow_id) { flowError.value = "原申请对应的办理批次已失效，请返回报价审批核对。"; return; }
      flowMissing.value = true;
      flowLoaded.value = true;
    } else {
      flowError.value = message(value);
    }
  } finally {
    if (request === flowRequest) flowLoading.value = false;
  }
}


// 完成节点：CONTRACT 必须填说明（作为「合同与授信已归档」的确认依据），可选填 F12 凭据。
const completeVisible = ref(false);
/** 原型「确认开通」的两个前置勾选：不勾不允许确认。 */
const completeConfirmedPlatform = ref(false);
const completeConfirmedCleanup = ref(false);
/** 本次确认开通的模型（原型：确认开通弹窗列出模型清单，默认全选）。 */
const completeModelIDs = ref<number[]>([]);
/**
 * 候选模型清单。
 *
 * 优先用流程里的模型明细；但「补建流程」的路径（EnsureFlowFromTasks）**不写模型明细**，
 * 这时 flow.models 是空的——之前弹窗因此没有清单、提交空数组，被后端当成「整批开通」，
 * 结果取消勾选也不生效（2026-12-04「故意没选 6.1-sol，两个都上了」）。
 * 兜底用列表里尚未开通的行（onboarding_status 不是 OPENED/CANCELED）。
 */
const completeCandidates = computed(() => {
  const fromFlow = flow.value?.models ?? [];
  if (fromFlow.length) {
    return fromFlow.map(item => ({
      id: item.standard_model_id,
      name: item.model_name,
      source: `${item.supplier_name || "—"} #${item.resource_id}`,
    }));
  }
  return modelRows.value
    .filter((row: any) => !["OPENED", "CANCELED"].includes(String(row.onboarding_status || "")))
    .map((row: any) => ({
      id: row.standard_model_id,
      name: row.model_name,
      source: row.region === "OVERSEAS" ? "海外" : "国内",
    }));
});
const completeNode = ref<OnboardingNodeDTO>();
const completeReason = ref("");
const completeReference = ref("");
const completeSubmitting = ref(false);
const completeError = ref("");

const businessAnchor = ref<HTMLElement>();
const businessSubmitting = ref(false);
const businessError = ref("");
const contractTask = computed(() => flow.value?.nodes.find(node => node.key === "CONTRACT"));
const commercialTasks = computed(() => flow.value?.commercial_tasks ?? []);
const pendingContract = computed(() => {
  const node = contractTask.value;
  return flow.value?.status === "PROCESSING" && node?.status === "IN_PROGRESS" && assignedToMe(node) ? node : undefined;
});

async function focusBusiness() {
  activeTab.value = "onboarding";
  await nextTick();
  businessAnchor.value?.scrollIntoView({ block: "start" });
}
watch(() => route.query.section, value => {
  if (value === "contract") void focusBusiness();
}, { immediate: true });
watch(businessAnchor, anchor => {
  if (anchor && route.query.section === "contract") anchor.scrollIntoView({ block: "start" });
});
/** 兜底补建流程：审批已派活但没流程（000063 之前的单），按待办责任人建出来。 */
const ensuringFlow = ref(false);
async function ensureFlow() {
  if (ensuringFlow.value) return;
  ensuringFlow.value = true;
  try {
    const next = await customerDetailApi.ensureOnboardingFlow(customerId.value);
    flow.value = next;
    flowMissing.value = false;
    ElMessage.success("开通流程已按审批派发的办理人补建。");
  } catch (value) {
    ElMessage.error(message(value));
  } finally {
    ensuringFlow.value = false;
  }
}

function openContract() {
  void focusBusiness();
}

function selectCommercialFlow(id: number) {
  if (!commercialTasks.value.some(task => task.flow_id === id) || businessSubmitting.value) return;
  businessError.value = "";
  void router.replace({ query: { ...route.query, tab: "onboarding", section: "contract", flow_id: String(id) } });
}

async function refreshBusinessRecords() {
  void loadProfile();
  flowLoaded.value = false;
  flowLoading.value = false;
  modelLoaded.value = false;
  void loadModels();
  await loadFlow();
}

async function confirmBusiness(reason: string) {
  const node = pendingContract.value;
  if (!node || businessSubmitting.value || !flow.value?.business_docs_ready) return;
  const currentCustomer = customerId.value;
  businessSubmitting.value = true;
  businessError.value = "";
  try {
    const next = await customerDetailApi.completeNode(node.id, { reason });
    if (currentCustomer !== customerId.value) return;
    flow.value = next;
    modelLoaded.value = false;
    recordsRevision.value++;
    void loadModels();
    void loadProfile();
    ElMessage.success("商务办理已完成");
  } catch (value) {
    if (currentCustomer === customerId.value) businessError.value = message(value);
  } finally {
    businessSubmitting.value = false;
  }
}
const recordsRevision = ref(0);

function openComplete(node: OnboardingNodeDTO) {
  completeNode.value = node;
  completeReason.value = "";
  completeReference.value = "";
  completeError.value = "";
  completeConfirmedPlatform.value = false;
  completeConfirmedCleanup.value = false;
  // 原型：确认开通弹窗列出本次要开通的模型，默认全选。
  completeModelIDs.value = completeCandidates.value.map((item: { id: number }) => item.id);
  completeVisible.value = true;
}

async function submitComplete() {
  if (!completeNode.value || completeSubmitting.value) return;
  if (completeNode.value.key === "CONFIG" && !completeModelIDs.value.length) {
    completeError.value = "请至少选择一个本次开通的模型。";
    return;
  }
  if (completeNode.value.key === "CONFIG" && (!completeConfirmedPlatform.value || !completeConfirmedCleanup.value)) {
    completeError.value = "请先确认两个前置条件后再提交。";
    return;
  }
  if (!completeReason.value.trim()) {
    completeError.value = "请填写本次操作说明（CONTRACT 节点即「合同与授信已归档」的确认依据）。";
    return;
  }
  completeSubmitting.value = true;
  completeError.value = "";
  try {
    const next = await customerDetailApi.completeNode(completeNode.value.id, {
      reason: completeReason.value.trim(),
      f12_reference: completeReference.value.trim() || undefined,
      // CONFIG 节点传本次勾选：未勾选的模型按「取消办理」处理并写取消原因。
      ...(completeNode.value.key === "CONFIG" ? { model_ids: [...completeModelIDs.value] } : {}),
    });
    flow.value = next;
    completeVisible.value = false;
    ElMessage.success("节点已完成。");
    // CONFIG 完成后会写客户来源绑定 → 接入模型 Tab 需要重新拉一次。
    modelLoaded.value = false;
    void loadModels();
  } catch (value) {
    completeError.value = message(value);
  } finally {
    completeSubmitting.value = false;
  }
}

/** 与审批详情使用相同的三位展示精度，不影响计价和导出。 */
function quoteCoefficientText(value: string) {
  return value && Number.isFinite(Number(value)) ? Number(value).toFixed(3) : "—";
}

// ---------------- 销售计费明细（原型 d2OpenCustomerPrice） ----------------
//
// 弹的是「冻结点」：倍率与逐项单价都取自那份报价，不是实时重算。
// 本期只给「倍率 + 价格表」，计价基准用官方计费占位并明确写「商业基准尚未确认」。
const saleBasisVisible = ref(false);
const saleBasisLoading = ref(false);
const saleBasisError = ref("");
const saleBasisData = ref<SaleBasisDTO>();
const saleBasisRow = ref<CustomerModelServiceRow>();

async function openSaleBasis(row: CustomerModelServiceRow) {
  saleBasisRow.value = row;
  saleBasisVisible.value = true;
  saleBasisLoading.value = true;
  saleBasisError.value = "";
  saleBasisData.value = undefined;
  try {
    saleBasisData.value = await customerDetailApi.saleBasis(customerId.value, row.standard_model_id, undefined, row.region);
  } catch (value) {
    saleBasisError.value = message(value);
  } finally {
    saleBasisLoading.value = false;
  }
}

const nodeStatusText = (status: string) =>
  ({ IN_PROGRESS: "办理中", WAITING_PREDECESSOR: "等待前序", COMPLETED: "已完成", CANCELED: "已取消", DISABLED: "已停用" } as Record<string, string>)[status] || status;
const nodeStatusType = (status: string) =>
  status === "COMPLETED" ? "success" : status === "IN_PROGRESS" ? "warning" : "info";
const nodeKeyText = (key: string) => ({ CONTRACT: "合同与授信", CONFIG: "资源配置" } as Record<string, string>)[key] || key;

// 原型「档案与办理 → 主体资料」的维护表单。
const fullRecords = ref(false);
const linkedPlatforms = ref<ProductionPlatform[]>([]);
const singlePlatform = computed(() => {
  if (linkedPlatforms.value.length !== 1) return "";
  if (linkedPlatforms.value[0] === "TOKENHUB_CN") return "CN";
  if (linkedPlatforms.value[0] === "TOKENHUB_OVERSEAS") return "OVERSEAS";
  return "";
});
const profileSaving = ref(false), profileFormError = ref("");
const profileForm = reactive({ tax: "", contact: "", contactTitle: "", contactPhone: "", contactEmail: "", gateway: "", remark: "", internalRemark: "", registrationCountry: "", reason: "" });
const moreProfile = ref(false);
watch(moreProfile, expanded => {
  if (!expanded) fullRecords.value = false;
});
const profileValues = computed(() => ({
  tax: profile.value?.registered_tax_rate ? new Decimal(profile.value.registered_tax_rate).times(100).toFixed() : "",
  contact: profile.value?.contact_name || "",
  contactTitle: profile.value?.contact_title || "",
  contactPhone: profile.value?.contact_phone || "",
  contactEmail: profile.value?.contact_email || "",
  gateway: profile.value?.gateway_username || "",
  remark: profile.value?.remark || "",
  internalRemark: profile.value?.internal_remark || "",
  registrationCountry: profile.value?.registration_country || "",
}));
const profileBaseline = ref(profileValues.value);
const profileDirty = computed(() => Object.entries(profileBaseline.value)
  .some(([key, value]) => profileForm[key as keyof typeof profileBaseline.value] !== value));
function resetProfileForm() {
  profileFormError.value = "";
  profileBaseline.value = profileValues.value;
  Object.assign(profileForm, profileBaseline.value, { reason: "" });
}
watch(profile, (next, previous) => {
  if (next?.id !== previous?.id || !profileDirty.value || profileSaving.value) resetProfileForm();
});
async function saveProfile() {
  if (!canEdit.value || !profileDirty.value) return;
  if (profileSaving.value) return;
  profileSaving.value = true; profileFormError.value = "";
  try {
    const tax = profileForm.tax.trim();
    if (tax && (!/^\d+(\.\d{1,2})?$/.test(tax) || new Decimal(tax).gt(100))) {
      profileFormError.value = "税率应为 0 至 100 之间的百分数，最多两位小数";
      return;
    }
    profile.value = await customerDetailApi.updateProfile(customerId.value, {
      ...(tax !== profileBaseline.value.tax ? { registered_tax_rate: tax ? new Decimal(tax).div(100).toFixed() : "" } : {}),
      contact_name: profileForm.contact.trim(),
      contact_title: profileForm.contactTitle.trim(),
      contact_phone: profileForm.contactPhone.trim(),
      contact_email: profileForm.contactEmail.trim(),
      gateway_username: profileForm.gateway.trim(),
      remark: profileForm.remark.trim(),
      internal_remark: profileForm.internalRemark.trim(),
      registration_country: profileForm.registrationCountry || "",
      reason: profileForm.reason.trim() || "更新客户基础资料",
    }, crypto.randomUUID());
    resetProfileForm();
    ElMessage.success("基础资料已保存");
  } catch (value) {
    profileFormError.value = message(value);
  } finally {
    profileSaving.value = false;
  }
}

// 0.4.5 PRD 3.8：仅超级管理员可在档案指定或更换客户责任人（不可清空、留痕、已分派待办不转移）。
const ownerDialogOpen = ref(false), ownerSaving = ref(false), ownerDialogError = ref("");
const ownerForm = reactive<{ staffId?: number; reason: string }>({ staffId: undefined, reason: "" });
function openOwnerDialog() {
  if (!isSuperAdmin.value || !profile.value) return;
  ownerForm.staffId = profile.value.owner_sales_operator_id ? Number(profile.value.owner_sales_operator_id) : undefined;
  ownerForm.reason = "";
  ownerDialogError.value = "";
  ownerDialogOpen.value = true;
  void loadOpeningStaff();
}
async function submitOwnerChange() {
  if (!profile.value || ownerSaving.value) return;
  if (!ownerForm.staffId) { ownerDialogError.value = "请选择新责任人（不可清空）。"; return; }
  if (ownerForm.staffId === Number(profile.value.owner_sales_operator_id || 0)) {
    ownerDialogError.value = "新责任人与当前责任人相同，请核对后再提交。";
    return;
  }
  if (!ownerForm.reason.trim()) { ownerDialogError.value = "请填写变更说明。"; return; }
  ownerSaving.value = true;
  ownerDialogError.value = "";
  try {
    const res = await customerDetailApi.changeOwner(customerId.value, {
      owner_staff_id: ownerForm.staffId,
      reason: ownerForm.reason.trim(),
    }, crypto.randomUUID());
    ownerDialogOpen.value = false;
    ElMessage.success(`客户责任人已更新为「${res.owner_name}」（已有待办仍由原办理人负责）`);
    await loadProfile();
  } catch (value) {
    ownerDialogError.value = message(value);
  } finally {
    ownerSaving.value = false;
  }
}

// ---------------- Tab3 该客户报价 ----------------
const quoteRows = ref<CustomerQuoteRow[]>([]);
const formalRows = computed(() => quoteRows.value.filter(row => row.quote_no || row.exported_at || row.status === "FORMAL"));
const quoteRecord = ref<CustomerQuoteRow>();
const applications = ref<QuoteApprovalSummaryDTO[]>([]);
const approvedGroups = computed(() => {
  const approved = applications.value.filter(row => ["APPROVED", "PARTIAL"].includes(row.status))
    .sort((a, b) => (b.decided_at || "").localeCompare(a.decided_at || ""));
  return [
    { title: "已批准接入报价", column: "接入状态", list: approved.filter(row => !row.reprice) },
    { title: "已批准销售改价", column: "销售改价进度", list: approved.filter(row => row.reprice) },
  ].filter((group, index) => index === 0 || group.list.length);
});
const otherApplications = computed(() => applications.value.filter(row => !["APPROVED", "PARTIAL"].includes(row.status)));
function handlingText(row: QuoteApprovalSummaryDTO) {
  if (row.flow_status === "CANCELED") return "已取消";
  if (row.flow_status === "COMPLETED") return row.reprice ? "已调价" : "已接入";
  if (row.flow_status === "PROCESSING") return row.reprice ? "待调整价格" : "办理中";
  return "关联办理待核对";
}
const approvedDetail = ref<QuoteApprovalDTO>();
const activeApplication = computed(() => applications.value.find(item => item.id === approvedDetail.value?.id));
const requestedQuote = (id: number) => quoteRows.value.find(row => row.id === id);
async function openApplicationFlow(result: QuoteApprovalDTO, modelId?: number) {
  approvedDetail.value = undefined;
  const tab = !modelId && result.business_assignee_id ? "onboarding" : "models";
  await router.push({ path: route.path, query: { tab, flow_id: String(result.flow_id), change_model: modelId ? String(modelId) : undefined } });
}
async function viewHandling(id: number) {
  try { approvedDetail.value = await quoteApprovalApi.get(id); }
  catch (error) { ElMessage.error(message(error)); }
}
const approvalRows = ref<CustomerApprovalRow[]>([]);
const quoteLoading = ref(false);
const quoteError = ref("");
const quoteLoaded = ref(false);

async function loadQuotes(force = false) {
  if (force) quoteLoaded.value = false;
  if (quoteLoaded.value || quoteLoading.value) return;
  quoteLoading.value = true;
  quoteError.value = "";
  try {
    const customer_id = Number(customerId.value);
    quoteRows.value = await allWorkspaceRows((page, size) => customerWorkspaceApi.quotes({ customer_id, page, size }));
    // 原型「该客户报价」有「报价记录 + 报价审批」两张表；审批接口不带客户维度，
    // 用本客户的报价单号反查，避免把别人的审批显示出来。
    try {
      const all = await customerWorkspaceApi.approvals();
      const ids = new Set(quoteRows.value.map(row => row.id));
      approvalRows.value = all.filter(row => ids.has(row.quote_id));
    } catch { approvalRows.value = []; }
    applications.value = await quoteApprovalApi.list({ customerID: customerId.value });
    quoteLoaded.value = true;
  } catch (value) {
    quoteError.value = message(value);
  } finally {
    quoteLoading.value = false;
  }
}

/** 新建报价：跳回列表页的报价 Tab，复用那边的编辑器（本页不搬 380 行编辑器）。 */
function newQuote() {
  void router.push({ path: "/internal/customers", query: { tab: "quote", customer_id: customerId.value } });
}

// ---------------- Tab3 报价审批（特价审批链，可操作） ----------------
//
// 后端这张表是 `change_request[change_type=SPECIAL_PRICE]`：报价破线时建单，
// 固定两步（PRICING_OP → FINANCE），全步通过才把 `customer_quote.special_price_status` 置 APPROVED。
// 之前这里只读，等于这条链路在界面上走不完——决策接口一直是通用的
// `POST /internal/approvals/:id/decision`，只是没人调。
//
// 前端只做「能不能点」的提示，**不要**复制一份后端规则当真相：
// 角色匹配、同单两步不能同一人、步骤已决策，最终都由服务层裁决（403/400/409 都有文案）。
const APPROVAL_ROLE_LABELS: Record<string, string> = {
  PLATFORM_ADMIN: "超级管理员", MODEL_OPS: "模型运营", PROCUREMENT: "采购",
  PRICING_OP: "定价运营", SALES: "销售", FINANCE: "财务", OPS_ADMIN: "运营管理员",
  RETRO_OP: "补录专员", AUDIT_READONLY: "审计只读", LEADER: "领导", STAFF: "员工",
};
const roleText = (code?: string | null) => (code ? APPROVAL_ROLE_LABELS[code] ?? code : "—");
const approvalStatusText = (status?: string) =>
  ({ PENDING: "待审批", CONFIRMING: "待确认", APPROVING: "审批中", APPROVED: "已批准", EFFECTIVE: "已生效", REJECTED: "已驳回" } as Record<string, string>)[status ?? ""] || status || "—";

/**
 * 后端这两列存的是 `staff:<id>`（审批人存纯 id）。
 * 前端没有员工目录接口，硬翻名字只能靠猜——所以只把它翻成能读的「员工 #id」，
 * 不假装知道是谁。真要显示姓名，得由后端 JOIN internal_staff 下发。
 */
function staffText(raw?: string | null) {
  const text = (raw ?? "").trim();
  if (!text) return "—";
  const matched = /^staff:(\d+)$/.exec(text);
  if (matched) return `员工 #${matched[1]}`;
  return /^\d+$/.test(text) ? `员工 #${text}` : text;
}

const approvalVisible = ref(false);
const approvalTarget = ref<CustomerApprovalRow>();
const approvalDetail = ref<ChangeRequestDetailDTO>();
const approvalLoading = ref(false);
const approvalError = ref("");
const approvalComment = ref("");
const approvalBusy = ref(false);

/** payload / margin_preview 在 DTO 里是 unknown：取不到就当没填，不要编数字。 */
function objectOf(raw: unknown): Record<string, unknown> {
  return raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
}
const approvalPayload = computed(() => objectOf(approvalDetail.value?.payload));
const approvalMargin = computed(() => objectOf(approvalDetail.value?.marginPreview));
const payloadText = (record: Record<string, unknown>, key: string) => {
  const value = record[key];
  return value === null || value === undefined || value === "" ? "—" : String(value);
};

const approvalPending = computed(() => approvalDetail.value?.pendingStepNo ?? null);

/** 当前账号在本单上是否还可能有权点：只排除「明显没戏」的情况，剩下交给后端。 */
const approvalBlockReason = computed(() => {
  const detail = approvalDetail.value;
  if (!detail) return "";
  if (approvalPending.value === null) return "该单没有待处理步骤（已批准或已驳回）。";
  const me = session.user?.staffId ? String(session.user.staffId) : "";
  // 同一单的两个步骤不得由同一人完成（后端 ErrSelfApproval），提前告知避免白点。
  if (me && detail.steps.some(step => step.decision && String(step.approverId ?? "") === me))
    return "同一单的两个步骤不能由同一人完成，请交给另一位审批人。";
  const roles = session.user?.roleCodes ?? [];
  if (roles.length && detail.pendingRole && !roles.includes(detail.pendingRole))
    return `本步需要「${roleText(detail.pendingRole)}」角色，当前账号无权审批。`;
  return "";
});
const approvalCanDecide = computed(() => Boolean(approvalDetail.value) && approvalPending.value !== null && !approvalBlockReason.value);

async function openApproval(row: CustomerApprovalRow) {
  approvalTarget.value = row;
  approvalVisible.value = true;
  approvalDetail.value = undefined;
  approvalError.value = "";
  approvalComment.value = "";
  approvalLoading.value = true;
  try {
    // 列表只给报价单维度，审批链与待办步骤要读变更单详情（同源，别在前端猜 step_no）。
    approvalDetail.value = await changeRequestsApi.get(String(row.id));
  } catch (value) {
    approvalError.value = message(value);
  } finally {
    approvalLoading.value = false;
  }
}

async function decideApproval(decision: "APPROVED" | "REJECTED") {
  const detail = approvalDetail.value;
  if (!detail || approvalPending.value === null || approvalBusy.value) return;
  if (decision === "REJECTED" && !approvalComment.value.trim()) {
    approvalError.value = "驳回必须写明理由（会写进审批记录）。";
    return;
  }
  const step = approvalPending.value;
  approvalBusy.value = true;
  approvalError.value = "";
  try {
    await ElMessageBox.confirm(
      decision === "APPROVED"
        ? `确认通过报价单 #${detail.id} 的第 ${step} 步（${roleText(detail.pendingRole)}）？`
        : `确认驳回报价单 #${detail.id}？驳回后本单审批立即终止。`,
      decision === "APPROVED" ? "审批通过" : "审批驳回",
      { confirmButtonText: "确认", cancelButtonText: "取消", type: decision === "APPROVED" ? "info" : "warning" },
    );
    const result = await changeRequestsApi.decide(detail.id, {
      stepNo: step, decision, comment: approvalComment.value.trim() || undefined,
    });
    ElMessage.success(`第 ${result.stepNo} 步已${decision === "APPROVED" ? "通过" : "驳回"}，单据状态：${approvalStatusText(result.finalStatus)}`);
    approvalComment.value = "";
    approvalDetail.value = await changeRequestsApi.get(detail.id);
    // 审批结果会改报价单的 special_price_status，列表必须重拉，不能只改弹窗。
    await loadQuotes(true);
    if (logLoaded.value) { logLoaded.value = false; void loadLogs(true); }
  } catch (value) {
    if (value !== "cancel" && value !== "close") approvalError.value = message(value);
  } finally {
    approvalBusy.value = false;
  }
}

// ---------------- Tab4 操作记录 ----------------
const logRows = ref<CustomerOperationLogDTO[]>([]);
const logLoading = ref(false);
const logError = ref("");
const logLoaded = ref(false);
const logTotal = ref(0);

// 原型「操作记录」筛选：操作人 / 操作类型 / 操作时间。
const logFilters = reactive({ operator: "", action: "", range: [] as string[] });
/**
 * 「对象」列：原型用一列说明这次操作落在谁身上。
 * 库里是 entity_type + entity_id，这里翻成人话（不认识的类型原样输出，不猜语义）。
 */
const LOG_OBJECT_LABELS: Record<string, string> = {
  customer_profile: "客户档案",
  onboarding_flow: "开通流程",
  onboarding_node: "开通节点",
  customer_resource_link: "客户接入绑定",
  customer_quote: "客户报价",
  quote: "报价单",
};
function logObjectText(row: CustomerOperationLogDTO) {
  const label = LOG_OBJECT_LABELS[row.entity_type] || row.entity_type || "未记录";
  return row.entity_id ? `${label} #${row.entity_id}` : label;
}

const logActionOptions = computed(() => [...new Map(logRows.value.map(row => [row.action, row.action_label || row.action])).entries()]);
const logOperatorOptions = computed(() => [...new Set(logRows.value.map(row => row.operator_name).filter(Boolean))]);
function logRangeParams() {
  const params: { from?: string; to?: string } = {};
  if (logFilters.range[0]) params.from = new Date(`${logFilters.range[0]}T00:00:00`).toISOString();
  if (logFilters.range[1]) { const end = new Date(`${logFilters.range[1]}T00:00:00`); end.setDate(end.getDate() + 1); params.to = end.toISOString(); }
  return params;
}
async function loadLogs(force = false) {
  if (!force && (logLoaded.value || logLoading.value)) return;
  logLoading.value = true;
  logError.value = "";
  try {
    const result = await customerDetailApi.operationLogs(customerId.value, 1, 100, undefined, {
      operator: logFilters.operator.trim() || undefined, action: logFilters.action || undefined, ...logRangeParams(),
    });
    logRows.value = result.list;
    logTotal.value = result.total;
    logLoaded.value = true;
  } catch (value) {
    logError.value = message(value);
  } finally {
    logLoading.value = false;
  }
}
function resetLogFilters() { logFilters.operator = ""; logFilters.action = ""; logFilters.range = []; void loadLogs(true); }

const logDetail = ref<CustomerOperationLogDTO>();
/**
 * 操作记录详情只展示「可证实的变化」，不把 before/after 原始 JSON 摊给用户看（2026-11）。
 * 原始事件仍留在后端 audit/operation log，需要时由研发查。
 *
 * 做法：把两侧对象按一层 key 展平（`data.xxx` 这种再拆一层），只比较原始值；
 * 相同的不列，缺失的一侧显示「—」。解析不了就返回空，由模板提示「未记录可证实的变化」。
 */
type LogChange = { field: string; from: string; to: string };
function flattenLogValue(value: unknown, prefix = "", out: Record<string, string> = {}) {
  if (value === null || value === undefined) return out;
  if (typeof value !== "object") { out[prefix || "值"] = String(value); return out; }
  if (Array.isArray(value)) { out[prefix || "值"] = `${value.length} 项`; return out; }
  for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (item !== null && typeof item === "object" && !Array.isArray(item) && prefix.split(".").length < 2) {
      flattenLogValue(item, path, out);
    } else if (Array.isArray(item)) {
      out[path] = `${item.length} 项`;
    } else {
      out[path] = item === null || item === undefined ? "—" : String(item);
    }
  }
  return out;
}
const logFields: Record<string, string> = {
  status: "状态", flow_status: "办理状态", cancel_reason: "取消原因", standard_model_id: "标准模型 ID",
  production_confirmed: "生产操作已确认", onboarding_model_id: "办理明细 ID", customer_id: "客户 ID",
  quote_id: "报价单 ID", previous_quote_id: "原报价单 ID", link_id: "接入绑定 ID", from: "来源",
  current_node: "当前节点", first_order: "首次办理", node_key: "办理节点", node_status: "节点状态",
  owner_sales_operator_id: "责任人 ID", legal_name: "客户名称", internal_remark: "备注名",
  region: "区域", registration_country: "注册地", tax_rate: "税率", confirmation: "办理说明",
};
const logLabels: Record<string, string> = {
  PENDING: "待办理", CANCELED: "已取消", OPENED: "已接入", COMPLETED: "已完成", PROCESSING: "办理中",
  WAITING_BUSINESS: "待商务完成", CONFIG: "资源配置", CONTRACT: "合同与授信", IN_PROGRESS: "办理中",
  true: "是", false: "否", "quote-approval": "报价审批",
};
const logChanges = computed<LogChange[]>(() => {
  const parse = (raw: string) => { try { return JSON.parse(raw || "null") as unknown; } catch { return null; } };
  const before = flattenLogValue(parse(logDetail.value?.before ?? ""));
  const after = flattenLogValue(parse(logDetail.value?.after ?? ""));
  const keys = [...new Set([...Object.keys(before), ...Object.keys(after)])];
  const changes: LogChange[] = [];
  for (const key of keys) {
    const from = before[key] ?? "—";
    const to = after[key] ?? "—";
    if (from !== to) {
      const display = (value: string) => /status|node|confirmed|first_order|from/.test(key) ? logLabels[value] || value : value;
      changes.push({ field: logFields[key] || key, from: display(from), to: display(to) });
    }
  }
  return changes;
});

// ---------------- 首屏与 Tab 切换加载 ----------------
void loadProfile();
// 不在这里无条件 loadModels()：直接落在 `?tab=onboarding` 时不该打 resource-links。
// 懒加载统一由下面的 watch(immediate) 驱动 —— 初始 Tab 是 models 时它会在首帧就触发。
watch(activeTab, tab => {
  if (tab === "models") { void loadModels(); void loadFlow(); }
  if (tab === "onboarding") { void loadFlow(); void loadOpeningStaff(); }
  if (tab === "quotes") void loadQuotes();
  if (tab === "records") void loadLogs();
}, { immediate: true });

function backToList() {
  void router.push({ path: "/internal/customers" });
}
</script>

<template>
  <section class="detail-page">
    <div class="crumb"><el-button size="small" @click="backToList">客户列表</el-button> / {{ profile?.legal_name }}</div>
    <div class="page-head">
      <div class="head-title">{{ profile?.legal_name || "加载中…" }}</div>
      <div v-if="profile" class="head-actions">
        <el-tag v-if="profile.internal_remark" size="small" type="info">备注名：{{ profile.internal_remark }}</el-tag>
        <template v-if="activeTab === 'onboarding'">
          <span v-if="!linkedPlatforms.length" class="hint">暂无</span>
          <el-tag v-for="platform in linkedPlatforms" :key="platform" size="small" type="info">{{ platformLabelOf(platform) }}</el-tag>
          <el-tag size="small" type="info">{{ profile.established ? "合作" : "潜在" }}</el-tag>
        </template>
        <template v-else>
          <el-tag v-if="profile.registration_country" size="small" type="info">{{ registrationCountryLabel(profile.registration_country) }}</el-tag>
          <el-tag size="small" type="info">{{ profile.established ? "合作" : "商机" }}</el-tag>
        </template>
        <el-tag v-if="flow?.status === 'PROCESSING' || openingApproval" size="small" type="warning">有未完成事项</el-tag>
      </div>
    </div>
    <el-alert v-if="profileError" :title="profileError" type="error" show-icon :closable="false" class="block-gap" />

    <div class="tabbar">
      <!--
        注意：这里用 v-show（不是 v-if）——Tab 按钮始终在 DOM 里，只是不可见。
        写自动化用例时必须断言**可见性**（isVisible / offsetParent），不能数元素个数，
        否则纯 M8 角色下也会数到 4 个 Tab 而误判"有权限"。
      -->
      <button
        v-for="tab in TABS"
        :key="tab"
        class="tab"
        :class="{ active: activeTab === tab }"
        v-show="tab !== 'quotes' || canQuoteView"
        @click="selectTab(tab)"
      >
        {{ TAB_LABELS[tab] }}
      </button>
      <el-button v-if="canQuoteEdit" size="small" class="new-quote" @click="newQuote">新建报价</el-button>
    </div>

    <!-- ============ Tab 1 · 接入模型 ============ -->
    <template v-if="activeTab === 'models'">
      <!-- 原型接入模型页没有这条进度摘要：逐模型进度在「档案与办理」里看，
           这里只保留列表本身，避免同一件事在两个地方各说一遍。 -->
      <el-alert v-if="route.query.flow_id && flowError" :title="flowError" type="error" :closable="false" />
      <el-alert v-if="modelError" :title="modelError" type="error" show-icon :closable="false" class="block-gap" />
      <section v-if="changeTarget" class="opening-card">
        <h3>销售改价办理</h3>
        <p>客户 {{ profile?.legal_name }} · 模型 {{ changeTarget.model_name }}</p>
        <p>正式报价 {{ flow?.quote_no }} · 申请 {{ flow?.approval_id }} · 原接入批次 {{ flow?.id }}</p>
        <p v-if="changeTarget.status === 'OPENED'">已执行 · 实际时间：{{ formatDateTime(changeTarget.actual_at) }} · 实际执行人员：{{ changeTarget.actual_by || "未记录" }} · 系统登记时间：{{ formatDateTime(changeTarget.recorded_at) }} · 登记人员：{{ changeTarget.recorded_by || "未记录" }}</p>
        <p v-else-if="changeTarget.status === 'CANCELED'">已取消</p>
        <p v-else>已批准 · 待执行 · 指定办理人 {{ flow?.nodes.find(n => n.key === "CONFIG")?.assignee_name }}</p>
        <el-button v-if="changeRow" size="small" @click="openConfirmation([changeRow])">办理销售改价</el-button>
      </section>
      <div class="model-filterbar">
        <label>模型公司<el-select v-model="modelFilters.company" clearable placeholder="全部" aria-label="模型公司" style="width:90px"><el-option v-for="company in modelCompanies" :key="company" :label="company" :value="company" /></el-select></label>
        <label>模型类型<el-select v-model="modelFilters.modelType" clearable placeholder="全部" aria-label="模型类型" style="width:90px"><el-option v-for="(name, key) in modelTypeLabels" :key="key" :label="name" :value="key" /></el-select></label>
        <label>上架平台<el-select v-model="modelFilters.platform" clearable placeholder="全部" aria-label="上架平台" style="width:108px"><el-option value="CN" label="国内平台" /><el-option value="OVERSEAS" label="海外平台" /></el-select></label>
        <el-input
          v-model="modelFilters.keyword"
          clearable
          aria-label="搜索模型名称 / 官方 ID"
          placeholder="搜索模型名称 / 官方 ID"
          style="width:320px"
        />
        <el-button @click="resetModelFilters">重置</el-button>

      </div>
      <section v-if="canQuoteApprove && openingApproval" v-loading="openingApprovalLoading" class="opening-card">
        <QuoteApprovalPanel :key="openingApproval.id" :approval="openingApproval" :submitter="openingSubmitter"
          @original="viewOriginal(openingApproval.quote_id)" @changed="afterDecision" />
      </section>
      <div v-if="openingGroups.length" class="batch-bar">
        <el-button v-for="group in openingGroups" :key="modelRowKey(group[0])" size="small" @click="openConfirmation(group)">
          批量确认开通{{ openingGroups.length > 1 ? " · " + group.map(item => item.model_name).join("、") : "" }}
        </el-button>
      </div>
      <el-table
        v-loading="modelLoading"
        :data="displayedModels"
        :row-key="modelRowKey"
        class="grid model-table"
        :row-class-name="({ row }: { row: CustomerModelServiceRow }) => modelStatus(row) === '已停用' ? 'row-muted' : row.can_confirm ? 'pending-row' : ''"
        :empty-text="modelEmptyText"
      >
        <!-- 展开区：该模型下的绑定明细 + 按状态机给出的动作（A2） -->
        <el-table-column v-if="showLinkActions" type="expand">
          <template #default="{ row }: { row: CustomerModelServiceRow }">
            <div class="link-detail">
              <el-table :data="row.links" size="small" class="grid" empty-text="该模型暂无未归档的绑定">
                <el-table-column label="供应商" min-width="160">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <div class="cell-main">{{ link.supplier_name || "—" }}</div>
                    <div class="cell-sub">部署节点 {{ link.region }}</div>
                  </template>
                </el-table-column>
                <el-table-column label="供应资源" width="150">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <div class="mono">#{{ link.resource_id }}</div>
                    <div class="cell-sub">资源状态 {{ link.resource_state || "—" }}</div>
                  </template>
                </el-table-column>
                <el-table-column label="绑定状态" width="130">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <el-tag
                      size="small"
                      :type="link.state === 'ACTIVE' ? 'success' : link.state === 'SUPPLY_OFFLINE_PENDING' ? 'danger' : 'info'"
                    >
                      {{ link.state_label }}
                    </el-tag>
                  </template>
                </el-table-column>
                <el-table-column label="生效时间" width="170">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.activated_at ? formatDateTime(link.activated_at) : "—" }}</span>
                  </template>
                </el-table-column>
                <!-- 原型展开区有独立的「测试与报告」入口：报告是准入证据，不该只能从模型广场找。 -->
                <el-table-column label="操作" width="150">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <template v-if="canEdit && link.available_actions.length">
                      <el-button
                        v-for="action in link.available_actions"
                        :key="action"
                        size="small"
                        :type="linkActionTagType(action)"
                        :loading="linkActionSubmitting === `${link.id}:${action}`"
                        :disabled="Boolean(linkActionSubmitting) && linkActionSubmitting !== `${link.id}:${action}`"
                        @click="runLinkAction(link, action)"
                      >
                        {{ linkActionLabel(action) }}
                      </el-button>
                    </template>
                    <span v-else class="hint">{{ link.available_actions.length ? "无编辑权限" : "无可用动作" }}</span>
                  </template>
                </el-table-column>
              </el-table>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="官方模型 ID" min-width="184" sortable :sort-by="sortByOfficial">
          <template #default="{ row }">
            {{ row.official_id || "官方 ID 待补齐" }}
            <el-tag v-if="row.manual_entry" size="small" type="warning">手工补录</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="模型公司" width="130" sortable :sort-by="sortByCompany">
          <template #default="{ row }">{{ row.company || "待补齐" }}</template>
        </el-table-column>
        <el-table-column label="模型类型" width="104" sortable :sort-by="sortByType">
          <template #default="{ row }">{{ modelTypeLabels[row.model_type] || "待补齐" }}</template>
        </el-table-column>
        <el-table-column label="上架平台" width="110" sortable :sort-by="sortByRegion">
          <template #default="{ row }"><el-tag type="info" size="small">{{ platformName(row.region) }}</el-tag></template>
        </el-table-column>
        <!-- 需求 08：报价系数列只放数字；「销售计费明细」独立成一列（原型把按钮嵌在系数格里，
             点错就是去看明细，点对才是看数字，两个意图混一个格子）。 -->
        <el-table-column label="客户报价系数" width="130" align="right" sortable :sort-by="sortByCoefficient">
          <template #default="{ row }">
            <!-- 需求 08：系数列**只放数字**（计费明细已独立成列，不再在这里放按钮）。 -->
            <span v-if="row.quote_coefficient" class="mono">{{ quoteCoefficientText(row.quote_coefficient) }}</span>
            <span v-else class="hint">待核对</span>
          </template>
        </el-table-column>
        <el-table-column label="模型状态" min-width="115" sortable :sort-by="modelStatus">
          <template #default="{ row }">
            <el-tag size="small" :type="modelStatus(row) === '已接入' ? 'success' : row.onboarding_status === 'PENDING' ? 'warning' : 'info'">{{ modelStatus(row) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="销售计费明细" width="124">
          <template #default="{ row }">
            <el-button v-if="row.quote_coefficient && row.onboarding_status !== 'PENDING' && row.onboarding_status !== 'CANCELED'" size="small" @click="openSaleBasis(row)">销售计费明细</el-button>
          </template>
        </el-table-column>
        <el-table-column label="模型操作" width="186" fixed="right">
          <template #default="{ row }">
            <template v-if="row.onboarding_status !== 'CANCELED'">
              <el-button v-if="row.can_confirm && row !== changeRow" type="primary" size="small" @click="openConfirmation([row])">{{ isReprice(row) ? "办理销售改价" : "确认开通" }}</el-button>
              <el-button v-if="rowChange(row)" size="small" @click="openConfirmation([rowChange(row)!])">办理销售改价</el-button>
              <el-button v-if="row.can_cancel && canEdit" size="small" @click="openCancelModel(row)">取消办理</el-button>
              <el-button v-if="canDisableRow(row)" size="small" @click="openRowService(row, 'disable')">停用模型</el-button>
              <el-button v-if="canRestoreRow(row)" size="small" @click="openRowService(row, 'restore')">恢复模型</el-button>
              <el-tooltip
                v-if="canQuoteEdit && !pendingChanges.has(serviceKey(row)) && !row.pending_config && (row.can_reprice || row.has_pending_reprice)"
                :content="row.has_pending_reprice ? '该模型已有进行中的改价审批，完成后才能再次报价' : '带入客户/模型/平台到报价编辑器（来源仍需自己选）'"
                placement="top"
              >
                <span>
                  <el-button
                    size="small"
                    :disabled="!row.can_reprice || row.has_pending_reprice"
                    :loading="repriceBusyModel === row.standard_model_id"
                    @click="startReprice(row)"
                  >重新报价</el-button>
                </span>
              </el-tooltip>
              <el-button v-if="canQuoteView && canQuoteEdit && row.pending_config && !row.onboarding_status && !openingPendingFor(row)"
                size="small" @click="selectTab('quotes')">选择报价单</el-button>
              <span v-if="operationHint(row)" class="hint">{{ operationHint(row) }}</span>
            </template>
          </template>
        </el-table-column>
      </el-table>
      <div class="table-count">共 {{ displayedModels.length }} 条</div>
    </template>

    <!-- ============ Tab 2 · 档案与办理（deeplink 落点） ============ -->
    <template v-if="activeTab === 'onboarding'">
      <el-alert v-if="flowError" :title="flowError" type="error" show-icon :closable="false" class="block-gap" />

      <div v-if="profile" class="archive-card">
        <section aria-label="基础资料">
          <header class="archive-heading">
            <h3>基础资料</h3>
            <div>
              <el-button v-if="isSuperAdmin" size="small" @click="openOwnerDialog">
                {{ profile.owner_sales_operator_id ? "更换责任人" : "指定责任人" }}
              </el-button>
              <button class="profile-toggle" :aria-expanded="moreProfile" @click="moreProfile = !moreProfile">{{ moreProfile ? "收起" : "更多资料" }}</button>
            </div>
          </header>
          <form class="archive-grid" @submit.prevent="saveProfile">
            <label>企业名称<input :value="profile.legal_name" readonly /></label>
            <label>注册国家或地区
              <select v-model="profileForm.registrationCountry" :disabled="!canEdit || profileSaving">
                <option value="">未记录</option>
                <option v-for="country in customerCountries" :key="country.code" :value="country.code">{{ country.label }}</option>
              </select>
            </label>
            <label class="registration-number">{{ registrationNumberLabel(profileForm.registrationCountry) }}<input :value="profile.uscc" readonly /></label>
            <label>联系人<input v-model="profileForm.contact" maxlength="64" :readonly="!canEdit || profileSaving" /></label>
            <label>税率 %<input v-model="profileForm.tax" inputmode="decimal" aria-label="税率 %" :placeholder="profileForm.registrationCountry ? (profileForm.registrationCountry === 'CN' ? '6%' : '0%') : '待核对'" :readonly="!canEdit || profileSaving" /></label>
            <label class="span-all">备注<input v-model="profileForm.remark" maxlength="500" :readonly="!canEdit || profileSaving" /></label>
            <template v-if="moreProfile">
              <label>主体分类<input :value="profileForm.registrationCountry ? (profileForm.registrationCountry === 'CN' ? '国内主体' : '海外主体') : '待核对'" readonly /></label>
              <label>企业默认结算币种<input :value="profileForm.registrationCountry ? (profileForm.registrationCountry === 'CN' ? 'CNY' : 'USD') : '待核对'" readonly /></label>
              <label>客户责任人<input :value="profile.owner_sales_name || '未确定'" readonly /></label>
              <label>内部备注名<input v-model="profileForm.internalRemark" maxlength="128" :readonly="!canEdit || profileSaving" /></label>
              <label>联系人职务<input v-model="profileForm.contactTitle" maxlength="64" :readonly="!canEdit || profileSaving" /></label>
              <label>联系电话<input v-model="profileForm.contactPhone" maxlength="32" :readonly="!canEdit || profileSaving" /></label>
              <label>联系邮箱<input v-model="profileForm.contactEmail" maxlength="128" :readonly="!canEdit || profileSaving" /></label>
              <label>网关用户名<input v-model="profileForm.gateway" maxlength="128" :readonly="!canEdit || profileSaving" /></label>
              <label v-if="canEdit" class="span-all">操作说明<input v-model="profileForm.reason" maxlength="200" :readonly="profileSaving" /></label>
              <div v-if="canEdit && flowMissing" class="span-all">
                <el-button size="small" :loading="ensuringFlow" @click="ensureFlow">按审批补建流程</el-button>
              </div>
            </template>
            <el-alert v-if="profileFormError" class="span-all" :title="profileFormError" type="error" :closable="false" />
            <div v-if="canEdit && profileDirty" class="span-all">
              <el-button type="primary" native-type="submit" :loading="profileSaving">保存资料</el-button>
              <el-button :disabled="profileSaving" @click="resetProfileForm">取消修改</el-button>
            </div>
          </form>
        </section>
        <SubjectPlatformAccountsCard :key="customerId" compact :expanded="moreProfile" @platforms="linkedPlatforms = $event" subject-type="CUSTOMER" :subject-id="customerId" :can-manage="canEdit" />
        <div ref="businessAnchor">
          <F12SubjectPanel :key="customerId + '-' + recordsRevision + '-' + fullRecords" :operators="openingStaff"
            :batch-platform="fullRecords ? '' : singlePlatform" :layout="fullRecords ? 'full' : 'merged'"
            subject-type="CUSTOMER" :subject-id="customerId" :can-manage="canManageF12" @changed="refreshBusinessRecords">
            <template #actions>
              <el-select v-if="commercialTasks.length > 1" :model-value="flow?.id" aria-label="商务办理批次"
                :disabled="businessSubmitting" style="width: 240px" @change="selectCommercialFlow">
                <el-option v-for="task in commercialTasks" :key="task.flow_id" :value="task.flow_id"
                  :label="`${task.platform === 'CN' ? '国内' : task.platform === 'OVERSEAS' ? '海外' : '平台待核对'} · 批次 ${task.flow_id} · ${task.assignee_name || '待分派'}`" />
              </el-select>
              <el-button v-if="moreProfile" size="small" @click="fullRecords = !fullRecords">{{ fullRecords ? "返回合同与授信" : "全部历史与维护" }}</el-button>
            </template>
          </F12SubjectPanel>
          <el-alert v-if="route.query.section === 'contract' && flowError" :title="flowError" type="error" :closable="false" />
          <p v-if="contractTask">商务办理 · {{ contractTask.status === "COMPLETED" ? "已完成" : "待完成" }} · {{ contractTask.assignee_name || "待分派" }}</p>
          <CommercialCompletionForm v-if="pendingContract" :node-id="pendingContract.id" :ready="Boolean(flow?.business_docs_ready)"
            :busy="businessSubmitting" :error="businessError" @confirm="confirmBusiness" />
        </div>
      </div>

      <div v-if="moreProfile && flow" class="card">
        <div class="card-head">
          <div class="card-head-left">
            <h3 class="card-title">开通流程（模型接入）</h3>
            <el-tag size="small" :type="flow.status === 'COMPLETED' ? 'success' : 'warning'">
              {{ flow.status === "COMPLETED" ? "已完成" : "办理中" }}
            </el-tag>
            <span class="hint">技术与商务可并行办理，必要条件齐备后接入。</span>
          </div>
        </div>

        <div v-loading="flowLoading">
          <el-table :data="flow.nodes" size="small" class="grid" row-key="id">
            <el-table-column label="节点" width="150">
              <template #default="{ row }">{{ nodeKeyText(row.key) }}</template>
            </el-table-column>
            <el-table-column label="状态" width="120">
              <template #default="{ row }">
                <el-tag size="small" :type="nodeStatusType(row.status)">{{ nodeStatusText(row.status) }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="办理人" width="140" prop="assignee_name" />
            <el-table-column label="完成时间" width="180">
              <template #default="{ row }">{{ row.completed_at ? formatDateTime(row.completed_at) : "—" }}</template>
            </el-table-column>
            <el-table-column label="说明" min-width="260">
              <template #default="{ row }">
                <div class="note">{{ row.note?.replace(/\n?F12 就绪能力待客户版 provider 就绪后启用（当前按办理人确认完成）$/, "") || "—" }}</div>
              </template>
            </el-table-column>
            <el-table-column label="操作" width="100" fixed="right">
              <template #default="{ row }">
                <!-- 合同与授信走专门弹窗（上传合同/授信资料 + 确认），其余节点仍是"完成节点" -->
                <el-button
                  v-if="assignedToMe(row) && row.key === 'CONTRACT' && row.status === 'IN_PROGRESS'"
                  link
                  type="primary"
                  @click="openContract()"
                >办理</el-button>
                <el-button
                  v-else-if="assignedToMe(row) && row.status === 'IN_PROGRESS' && flow.models.length"
                  link type="primary" @click="selectTab('models')"
                >接入模型</el-button>
                <el-button
                  v-else-if="assignedToMe(row) && row.status === 'IN_PROGRESS'"
                  link
                  type="primary"
                  @click="openComplete(row)"
                >完成节点</el-button>
              </template>
            </el-table-column>
          </el-table>

          <div class="sub-block">
            <div class="selected-title">本次开通的模型（{{ flow.models.length }}）</div>
            <el-table :data="flow.models" size="small" class="grid" empty-text="没有模型明细">
              <el-table-column label="模型" min-width="180" prop="model_name" />
              <el-table-column label="供应商" min-width="150" prop="supplier_name" />
              <el-table-column label="节点" width="90" prop="region" />
              <el-table-column label="绑定状态" width="120">
                <template #default="{ row }">
                  <el-tag size="small" :type="row.status === 'OPENED' ? 'success' : 'info'">{{ flowStatusLabel(row.status) }}</el-tag>
                </template>
              </el-table-column>
            </el-table>
          </div>
        </div>
      </div>
    </template>

    <!-- ============ Tab 3 · 该客户报价（只读） ============ -->
    <QuoteRecordDialog v-if="quoteRecord" @handling="openApplicationFlow" @approval="id => { quoteRecord = undefined; viewHandling(id); }" :row="quoteRecord" readonly @close="quoteRecord = undefined" @submitted="loadQuotes(true); loadModels(true); loadProfile()" />
    <template v-if="activeTab === 'quotes'">
      <div class="card">
        <el-alert v-if="quoteError" :title="quoteError" type="error" show-icon :closable="false" />
        <section v-for="group in approvedGroups" :key="group.title" class="quote-group">
          <h3 class="card-title">{{ group.title }}</h3>
          <el-table v-loading="quoteLoading" :data="group.list" row-key="id" empty-text="暂无已批准并进入接入的报价">
            <el-table-column label="报价单编号" min-width="190"><template #default="{ row }">{{ requestedQuote(row.quote_id)?.quote_no || "#" + row.quote_id }}</template></el-table-column>
            <el-table-column label="报价日期" min-width="120"><template #default="{ row }">{{ formatDateTime(requestedQuote(row.quote_id)?.exported_at).slice(0,10) }}</template></el-table-column>
            <el-table-column label="审批通过时间" min-width="180"><template #default="{ row }">{{ formatDateTime(row.decided_at, "—", true) }}</template></el-table-column>
            <el-table-column label="模型数量" width="100" align="right"><template #default="{ row }">{{ row.approved_count ?? row.model_count }}</template></el-table-column>
            <el-table-column :label="group.column" min-width="140"><template #default="{ row }"><el-tag type="info">{{ handlingText(row) }}</el-tag></template></el-table-column>
            <el-table-column label="操作" width="170"><template #default="{ row }"><el-button size="small" @click="viewHandling(row.id)">查看审批与办理</el-button></template></el-table-column>
          </el-table>
        </section>
        <section v-if="otherApplications.length" class="quote-group">
          <h3 class="card-title">其他报价与审批</h3>
          <el-table :data="otherApplications" row-key="id">
            <el-table-column label="报价单编号" min-width="190"><template #default="{ row }">{{ requestedQuote(row.quote_id)?.quote_no || "#" + row.quote_id }}</template></el-table-column>
            <el-table-column label="报价记录时间" min-width="165"><template #default="{ row }">{{ formatDateTime(requestedQuote(row.quote_id)?.exported_at) }}</template></el-table-column>
            <el-table-column label="提交人" prop="submitted_name" />
            <el-table-column label="模型数量" prop="model_count" align="right" />
            <el-table-column label="审批状态"><template #default="{ row }">{{ APPROVAL_STATUS_LABELS[row.status] }}</template></el-table-column>
            <el-table-column label="操作"><template #default="{ row }"><el-button size="small" @click="viewHandling(row.id)">查看详情</el-button></template></el-table-column>
          </el-table>
        </section>
        <h3 class="card-title sub-block">正式报价单</h3>
        <el-table v-loading="quoteLoading" :data="formalRows" row-key="id" empty-text="暂无正式报价单">
          <el-table-column label="报价单编号" min-width="190"><template #default="{ row }">{{ row.quote_no || "#" + row.id }}</template></el-table-column>
          <el-table-column label="正式导出时间" min-width="180"><template #default="{ row }">{{ formatDateTime(row.exported_at, "—", true) }}</template></el-table-column>
          <el-table-column label="导出人" min-width="120"><template #default="{ row }">{{ row.exported_by_name || row.owner_name || "未记录" }}</template></el-table-column>
          <el-table-column label="模型数" prop="item_count" width="100" align="right" />
          <el-table-column label="操作" width="170"><template #default="{ row }"><el-button size="small" @click="quoteRecord = row">查看报价单</el-button></template></el-table-column>
        </el-table>

        <el-dialog :model-value="!!approvedDetail" title="审批与办理" width="min(1100px,94vw)" align-center @close="approvedDetail = undefined">
          <QuoteApprovalPanel v-if="approvedDetail" :key="approvedDetail.id" :approval="approvedDetail"
            :submitter="activeApplication?.submitted_name" :reviewer="activeApplication?.decided_name"
            :quote-date="requestedQuote(approvedDetail.quote_id)?.exported_at"
            @original="viewOriginal(approvedDetail.quote_id)" @handling="openApplicationFlow" @changed="afterDecision" />
        </el-dialog>
        <template v-if="approvalRows.length">
        <!-- 特价审批（破线）：与上面的报价审批不是同一件事，单独一块 -->
        <div class="card-head sub-block">
          <div class="card-head-left">
            <h3 class="card-title">特价审批（破线）</h3>

          </div>
        </div>
        <!-- 列按原型：报价单 ID / 销售与提交时间 / 状态；申请原因是我们多出来的判断依据，保留。 -->
        <el-table :data="approvalRows" size="small" class="grid" row-key="id" empty-text="暂无特价审批（报价破线申请特价后才会产生）">
          <el-table-column label="报价单 ID" width="130">
            <template #default="{ row }">{{ row.quote_id ? `#${row.quote_id}` : `#${row.id}` }}</template>
          </el-table-column>
          <el-table-column label="销售与提交时间" min-width="240">
            <template #default="{ row }">{{ staffText(row.created_by) }} · {{ formatDateTime(row.created_at, "—", false) }}</template>
          </el-table-column>
          <el-table-column label="状态" width="110">
            <template #default="{ row }">
              <el-tag size="small" :type="row.status === 'APPROVED' ? 'success' : row.status === 'REJECTED' ? 'danger' : 'warning'">
                {{ ({ PENDING: "待审批", APPROVED: "已通过", REJECTED: "已驳回" } as Record<string, string>)[row.status] || row.status }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="申请原因" min-width="240" show-overflow-tooltip><template #default="{ row }">{{ row.reason || "—" }}</template></el-table-column>
          <el-table-column label="操作" width="100" fixed="right">
            <template #default="{ row }">
              <el-button link type="primary" @click="openApproval(row)">{{ row.status === "PENDING" ? "审批" : "查看" }}</el-button>
            </template>
          </el-table-column>
        </el-table>
        </template>
      </div>
    </template>

    <!-- ============ Tab 4 · 操作记录 ============ -->
    <template v-if="activeTab === 'records'">
      <div class="model-filterbar">
        <label>操作人<el-select v-model="logFilters.operator" clearable filterable allow-create default-first-option placeholder="全部" aria-label="操作人" style="width:150px" @change="loadLogs(true)"><el-option v-for="name in logOperatorOptions" :key="name" :label="name" :value="name" /></el-select></label>
        <label>操作类型<el-select v-model="logFilters.action" clearable placeholder="全部" aria-label="操作类型" style="width:170px" @change="loadLogs(true)"><el-option v-for="[action, label] in logActionOptions" :key="action" :label="label" :value="action" /></el-select></label>
        <label>操作时间<el-date-picker v-model="logFilters.range" type="daterange" value-format="YYYY-MM-DD" start-placeholder="开始" end-placeholder="结束" aria-label="操作时间" style="width:250px" @change="loadLogs(true)" /></label>
        <el-button @click="resetLogFilters">重置</el-button>
      </div>
      <el-alert v-if="logError" :title="logError" type="error" show-icon :closable="false" class="block-gap" />
      <el-table v-loading="logLoading" :data="logRows" size="small" class="grid" row-key="id" empty-text="暂无操作记录">
        <el-table-column label="操作" width="180">
          <template #default="{ row }">{{ row.action_label || row.action }}</template>
        </el-table-column>
        <el-table-column label="对象" width="200">
          <template #default="{ row }">{{ logObjectText(row) }}</template>
        </el-table-column>
        <el-table-column label="操作人" width="130">
          <template #default="{ row }">{{ row.operator_name || "—" }}</template>
        </el-table-column>
        <el-table-column label="时间" width="180">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column label="说明" min-width="240">
          <template #default="{ row }">{{ row.reason || "—" }}</template>
        </el-table-column>
        <el-table-column label="详情" width="90" fixed="right">
          <template #default="{ row }"><el-button link type="primary" @click="logDetail = row">查看</el-button></template>
        </el-table-column>
      </el-table>
      <div class="hint foot" v-if="logTotal > logRows.length">仅显示最近 {{ logRows.length }} 条（共 {{ logTotal }} 条）。</div>
    </template>

    <el-dialog v-model="saleBasisVisible" :title="'客户销售计费明细 · ' + (saleBasisRow?.model_name || saleBasisRow?.official_id || '')" width="min(1050px, 96vw)" align-center>
      <div v-loading="saleBasisLoading">
        <el-alert v-if="saleBasisError" :title="saleBasisError" type="error" :closable="false" />
        <template v-else-if="saleBasisData">
          <el-alert v-if="!saleBasisData.available" type="info" :title="saleBasisData.reason || '暂无销售计费依据'" :closable="false" />
          <template v-else>
            <p>当前销售倍率 {{ quoteCoefficientText(saleBasisData.coefficient) }}</p>
            <div class="hint">适用平台：{{ platformName(saleBasisRow?.region) }}</div>
            <div class="hint">适用区域：{{ saleBasisRow?.region === "CN" ? "国内" : saleBasisRow?.region === "OVERSEAS" ? "海外" : "待核对" }}</div>
            <p v-if="saleBasisData.price_source !== 'QUOTE_FROZEN'" class="hint">当前官方计费参考，原报价未留存逐项单价。</p>
            <el-table :data="saleBasisData.items" empty-text="没有可展示的计费项">
              <el-table-column label="计费项目" min-width="170"><template #default="{ row }">{{ row.label || row.usage_key || "未记录" }}</template></el-table-column>
              <el-table-column label="适用条件" min-width="175"><template #default="{ row }">{{ row.condition || "—" }}</template></el-table-column>
              <el-table-column label="销售单价" min-width="215" align="right">
                <template #default="{ row }">{{ row.unit_price || "未披露" }} {{ row.currency || saleBasisData.currency || "币种待核对" }} / {{ row.measure || "单位待核对" }}</template>
              </el-table-column>
            </el-table>
            <details v-if="saleBasisData.basis_note || saleBasisData.sources?.length" class="hint">
              <summary>计价依据</summary>
              {{ saleBasisData.basis_note }} {{ saleBasisData.checked_at }}
              <a v-for="source in saleBasisData.sources" :key="source.url" :href="source.url" target="_blank" rel="noopener noreferrer">{{ source.label || "官方来源" }} ↗</a>
            </details>
          </template>
        </template>
      </div>
      <template #footer><el-button @click="saleBasisVisible = false">关闭</el-button></template>
    </el-dialog>

    <el-dialog v-model="confirmVisible" :before-close="closeOpening" :title="confirmingPrice ? '销售改价办理 · ' + confirmTargets[0]?.model_name : '确认开通 · ' + profile?.legal_name" width="min(1050px, 96vw)" align-center :close-on-click-modal="false" :show-close="!confirmBusy" :close-on-press-escape="!confirmBusy">
      <el-form v-if="confirmingPrice" label-position="top" :disabled="confirmBusy" @submit.prevent>
        <p>客户 {{ profile?.legal_name }} · 模型 {{ confirmTargets[0]?.model_name }}</p>
        <p v-if="String(flow?.id) === String(confirmTargets[0]?.flow_id)">正式报价 {{ flow?.quote_no }} · 申请 {{ flow?.approval_id }} · 原接入批次 {{ flow?.id }}</p>
        <p>获批销售系数 {{ Number(confirmTargets[0]?.quote_coefficient).toFixed(3) }}。请登记已在生产平台实际执行的销售改价。</p>
        <el-form-item label="实际执行时间（北京时间，必填）"><el-input v-model="actualAt" type="datetime-local" /></el-form-item>
        <el-form-item label="实际执行人员（必填）"><el-input v-model="actualBy" maxlength="64" placeholder="填写实际操作人员，不默认登记人" /></el-form-item>
        <el-checkbox v-model="confirmed">已在生产平台完成价格调整</el-checkbox>
        <el-checkbox v-model="notified">已通知客户</el-checkbox>
        <el-form-item label="变更原因（必填）"><el-input v-model="evidence" maxlength="200" /></el-form-item>
      </el-form>
      <template v-else>
      <div class="handling-context">
        <div><small>客户</small>{{ profile?.legal_name }}</div>
        <div><small>指定办理人</small>{{ session.user?.name || "待核对" }}</div>
        <div><small>必要商务</small>{{ onboardingSummary?.contractDone ? "已完成" : flow?.nodes.some(n => n.key === "CONTRACT") ? "办理中" : "无需办理" }}</div>
        <div><small>接入平台</small>{{ [...new Set(confirmTargets.map(row => platformName(row.region)))].join("、") }}</div>
      </div>
      <div v-if="openingOptions.length" class="opening-options">
        <b>选择本次确认开通的模型</b>
        <el-checkbox-group v-model="openingIds" :disabled="confirmBusy">
          <el-checkbox v-for="item in openingOptions" :key="modelRowKey(item)" :value="modelRowKey(item)">{{ item.model_name || item.official_id }}</el-checkbox>
        </el-checkbox-group>
      </div>
      <p v-else><b>模型</b> · {{ confirmTargets[0]?.model_name || confirmTargets[0]?.official_id }}</p>
      <el-form label-position="top" :disabled="confirmBusy">
        <el-form-item label="生产配置完成依据">
          <el-input v-model="evidence" type="textarea" :rows="3" maxlength="200" aria-label="生产配置完成依据" />
        </el-form-item>
        <el-checkbox v-model="confirmed" class="check-line">{{ confirmTargets.length > 1 ? "所选模型已在生产平台完成配置" : "该模型已在生产平台完成配置" }}</el-checkbox>
      </el-form>
      </template>
      <el-alert v-if="confirmError" type="error" :title="confirmError" :closable="false" />
      <template #footer>
        <el-button :disabled="confirmBusy" @click="closeOpening">{{ confirmingPrice ? "取消" : "关闭" }}</el-button>
        <el-button v-if="canEdit && openingOptions.some(item => item.can_cancel)" :disabled="confirmBusy" @click="openBatchCancel">取消办理</el-button>
        <el-button type="primary" :loading="confirmBusy" :disabled="!confirmed || (!!openingOptions.length && !openingIds.length)" @click="submitConfirmation">{{ confirmingPrice ? "确认销售改价" : "确认开通" }}</el-button>
      </template>
    </el-dialog>
    <el-dialog v-model="cancelModelVisible" :title="'取消办理 · ' + profile?.legal_name" width="min(1050px, 96vw)" align-center :close-on-click-modal="false">
      <div class="handling-context">
        <div><small>客户</small>{{ profile?.legal_name }}</div>
        <div><small>指定办理人</small>{{ session.user?.name || "待核对" }}</div>
        <div><small>必要商务</small>{{ onboardingSummary?.contractDone ? "已完成" : flow?.nodes.some(n => n.key === "CONTRACT") ? "办理中" : "无需办理" }}</div>
        <div><small>接入平台</small>{{ platformName(cancelModelRow?.region) }}</div>
      </div>
      <div v-if="cancelOptions.length" class="opening-options">
        <b>选择本次取消办理的模型</b>
        <el-checkbox-group v-model="cancelIds" :disabled="cancelModelSubmitting" @change="cancelModelProductionConfirmed = false">
          <el-checkbox v-for="item in cancelOptions" :key="modelRowKey(item)" :value="modelRowKey(item)">{{ item.model_name || item.official_id }}</el-checkbox>
        </el-checkbox-group>
      </div>
      <p v-else><b>模型</b> · {{ cancelModelRow?.model_name || cancelModelRow?.official_id }}</p>
      <el-form label-position="top" :disabled="cancelModelSubmitting">
        <el-form-item label="取消原因（必填）">
          <el-input
            v-model="cancelModelReason"
            type="textarea"
            :rows="3"
            maxlength="200"
            show-word-limit
            aria-label="取消原因"
            placeholder="例如：客户暂缓该模型 / 需求变更 / 报价未达成一致（会写入操作记录与审计）"
          />
        </el-form-item>
        <el-form-item v-if="needsCleanup">
          <el-checkbox v-model="cancelModelProductionConfirmed" class="check-line" aria-label="已确认生产平台停用或已清理">
            {{ cancelModelRow && isReprice(cancelModelRow) ? "已在生产平台撤销本次调价并保留原服务" : "已在生产平台停用或清理所选已配置模型" }}
          </el-checkbox>
        </el-form-item>
      </el-form>
      <el-alert v-if="cancelModelError" :title="cancelModelError" type="error" :closable="false" />
      <template #footer>
        <el-button :disabled="cancelModelSubmitting" @click="cancelModelVisible = false">关闭</el-button>
        <el-button type="primary" :loading="cancelModelSubmitting" :disabled="(needsCleanup && !cancelModelProductionConfirmed) || !cancelModelReason.trim() || (!!cancelOptions.length && !cancelIds.length)" @click="submitCancelModel">取消办理</el-button>
      </template>
    </el-dialog>

    <!-- 批量禁用 / 启用（原型「禁用 / 启用」） -->
    <el-dialog v-model="batchServiceVisible" :title="'登记模型' + BATCH_SERVICE_SPEC[batchServiceKind].label + ' · ' + profile?.legal_name + ' / ' + batchServiceItems[0]?.model" width="min(680px, 94vw)" :close-on-click-modal="false">
      <p>本次仅登记真实生产平台已经完成的操作，不执行网关或 API。登记人 {{ session.user?.name }}，登记时间由提交时自动记录。</p>
      <p>客户 {{ customerId }} · 模型 {{ batchServiceItems[0]?.model }} · {{ batchServiceItems[0]?.link.region === "CN" ? "国内平台" : "海外平台" }}</p>
      <p>当前服务状态 {{ batchServiceKind === "disable" ? "已接入 → 已停用" : "已停用 → 已接入" }}</p>
      <el-form label-position="top">
        <el-form-item label="BSS 实际执行时间（有可信来源时填写）"><input v-model="actualServiceTime" type="datetime-local" aria-label="BSS 实际执行时间" /></el-form-item>
        <el-form-item label="BSS 实际执行人（有可信来源时填写）"><el-input v-model="actualServiceBy" maxlength="64" /></el-form-item>
        <el-form-item label="原因 / 依据（必填）"><el-input v-model="batchServiceReason" type="textarea" :rows="2" maxlength="200" aria-label="原因 / 依据" /></el-form-item>
      </el-form>
      <el-checkbox v-model="batchServiceConfirmed">确认生产平台已实际完成本次模型{{ BATCH_SERVICE_SPEC[batchServiceKind].label }}</el-checkbox>
      <el-alert v-if="batchServiceError" :title="batchServiceError" type="error" :closable="false" class="block-gap" />
      <template #footer>
        <el-button :disabled="batchServiceBusy" @click="batchServiceVisible = false">关闭</el-button>
        <el-button type="primary" :loading="batchServiceBusy" @click="submitBatchService">提交登记</el-button>
      </template>
    </el-dialog>

    <!-- 主体资料维护 -->


    <!-- 超级管理员指定/更换客户责任人（0.4.5 PRD 3.8） -->
    <el-dialog v-model="ownerDialogOpen" :title="profile?.owner_sales_operator_id ? '更换客户责任人' : '指定客户责任人'" width="min(520px, 94vw)" :close-on-click-modal="false">
      <el-alert
        type="info"
        :closable="false"
        show-icon
        title="仅更新客户长期责任人，已分派的在办任务仍由原办理人负责，不会自动转移。"
        style="margin-bottom: 12px"
      />
      <el-form label-position="top" :disabled="ownerSaving">
        <el-form-item label="当前责任人">
          <el-input :model-value="profile?.owner_sales_name || '未确定'" disabled />
        </el-form-item>
        <el-form-item label="新责任人" required>
          <el-select v-model="ownerForm.staffId" filterable placeholder="选择新责任人（不可清空）" style="width: 100%">
            <el-option v-for="person in openingStaff" :key="person.id" :label="person.name" :value="person.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="变更说明" required>
          <el-input v-model="ownerForm.reason" maxlength="200" placeholder="说明指定或更换责任人的原因（落操作记录）" />
        </el-form-item>
      </el-form>
      <el-alert v-if="ownerDialogError" :title="ownerDialogError" type="error" :closable="false" />
      <template #footer>
        <el-button :disabled="ownerSaving" @click="ownerDialogOpen = false">取消</el-button>
        <el-button type="primary" :loading="ownerSaving" @click="submitOwnerChange">确认更换</el-button>
      </template>
    </el-dialog>

    <!-- 完成节点弹窗 -->
    <el-dialog
      v-model="completeVisible"
      :title="completeNode?.key === 'CONFIG' ? `确认开通 · ${profile?.legal_name || ''}` : `完成节点 · ${completeNode ? nodeKeyText(completeNode.key) : ''}`"
      width="min(620px, 96vw)"
    >
      <el-alert
        v-if="completeNode?.key === 'CONTRACT'"
        type="info"
        show-icon
        :closable="false"
        class="block-gap"
        title="完成前请先在上方「合同与授信」归档合同、登记授信额度"
        description="对齐原型：商务完成 = 合同与授信两份资料在档。资料未齐时后端会拒绝完成。"
      />
      <el-alert
        v-if="completeNode?.key === 'CONFIG'"
        type="warning"
        show-icon
        :closable="false"
        class="block-gap"
        title="确认前请在管理平台核对：本次申请的模型已按已定供应来源完成配置"
        description="供应来源由报价审批确定，不需要在这里重选；如与生产平台不一致，请先处理再确认。"
      />
      <!-- 原型：确认开通弹窗顶部先给出任务上下文（哪条流程、技术进度、商务状态）。 -->
      <div v-if="completeNode?.key === 'CONFIG' && flow" class="complete-task muted">
        任务 #{{ flow.id }} · {{ flow.models?.[0]?.region === 'OVERSEAS' ? '海外' : '国内' }}
        · 模型 {{ flow.models?.length ?? 0 }} 个
        · 技术 {{ flow.nodes.find(n => n.key === 'CONFIG')?.status === 'COMPLETED' ? '已完成' : '待完成' }}
        · 商务 {{ flow.nodes.find(n => n.key === 'CONTRACT')?.status === 'COMPLETED' ? '已完成' : '待完成' }}
      </div>
      <el-form label-position="top" :disabled="completeSubmitting">
        <el-form-item v-if="completeNode?.key === 'CONFIG'" label="本次开通的模型">
          <el-checkbox-group v-model="completeModelIDs" class="complete-models">
            <el-checkbox v-for="item in completeCandidates" :key="item.id" :value="item.id">
              {{ item.name }} · 来源 {{ item.source }}
            </el-checkbox>
          </el-checkbox-group>
        </el-form-item>
        <el-form-item v-if="completeNode?.key === 'CONFIG'" label="完成前确认">
          <el-checkbox v-model="completeConfirmedPlatform">所选模型已在生产平台完成配置</el-checkbox>
          <el-checkbox v-model="completeConfirmedCleanup">取消已确认的办理前，已在生产平台停用或清理</el-checkbox>
        </el-form-item>
        <el-form-item label="操作说明 *">
          <el-input
            v-model="completeReason"
            type="textarea"
            :rows="3"
            maxlength="200"
            show-word-limit
            placeholder="CONTRACT：合同与授信已归档的依据；CONFIG：资源配置完成说明"
          />
        </el-form-item>
        <el-form-item label="F12 合同号 / 记录号（可选）">
          <el-input v-model="completeReference" maxlength="64" placeholder="落审计，便于日后追溯" />
        </el-form-item>
      </el-form>
      <el-alert v-if="completeError" :title="completeError" type="error" show-icon :closable="false" />
      <template #footer>
        <el-button :disabled="completeSubmitting" @click="completeVisible = false">取消</el-button>
        <el-button type="primary" :loading="completeSubmitting" @click="submitComplete">确认完成</el-button>
      </template>
    </el-dialog>

    <!-- 操作记录详情 -->
    <el-dialog :model-value="!!logDetail" align-center @close="logDetail = undefined" :title="logDetail ? (logDetail.action_label || logDetail.action) : '操作详情'" width="min(760px, 96vw)">
      <template v-if="logDetail">
        <el-descriptions :column="2" border>
          <el-descriptions-item label="时间">{{ formatDateTime(logDetail.created_at) }}</el-descriptions-item>
          <el-descriptions-item label="操作人">{{ logDetail.operator_name || "—" }}</el-descriptions-item>
          <el-descriptions-item label="对象">{{ logObjectText(logDetail) }}</el-descriptions-item>
          <el-descriptions-item label="说明">{{ logDetail.reason || "—" }}</el-descriptions-item>
        </el-descriptions>
        <div class="json-block">
          <div class="json-title">可证实的变化</div>
          <el-table v-if="logChanges.length" :data="logChanges" size="small" border>
            <el-table-column prop="field" label="字段" min-width="160" />
            <el-table-column prop="from" label="变更前" min-width="180" show-overflow-tooltip />
            <el-table-column prop="to" label="变更后" min-width="180" show-overflow-tooltip />
          </el-table>
          <p v-else class="hint">该记录没有可证实的变化（可能是状态流转或原始事件未保存），原始事件已保留在服务端。</p>
        </div>
      </template>
    </el-dialog>

    <!-- 特价审批：两步角色链（PRICING_OP → FINANCE），与上面的报价审批无关 -->
    <el-dialog v-model="approvalVisible" title="特价审批（破线）" width="min(780px, 96vw)" :close-on-click-modal="false">
      <div v-loading="approvalLoading">
        <el-alert v-if="approvalError" :title="approvalError" type="error" show-icon :closable="false" class="block-gap" />
        <template v-if="approvalDetail">
          <el-descriptions :column="2" border size="small">
            <el-descriptions-item label="报价单">{{ approvalTarget?.quote_id ? `#${approvalTarget.quote_id}` : `#${approvalDetail.id}` }}</el-descriptions-item>
            <el-descriptions-item label="单据状态">{{ approvalStatusText(approvalDetail.status) }}</el-descriptions-item>
            <el-descriptions-item label="提交人">{{ staffText(approvalTarget?.created_by || approvalDetail.createdBy) }}</el-descriptions-item>
            <el-descriptions-item label="提交时间">{{ formatDateTime(approvalDetail.createdAt, "—", false) }}</el-descriptions-item>
            <el-descriptions-item label="审批进度">
              {{ approvalDetail.stepsApproved }} / {{ approvalDetail.stepsTotal }}
              <span v-if="approvalPending !== null" class="hint">（当前第 {{ approvalPending }} 步 · {{ roleText(approvalDetail.pendingRole) }}）</span>
            </el-descriptions-item>
            <el-descriptions-item label="风险等级">{{ approvalDetail.riskLevel || "—" }}</el-descriptions-item>
          </el-descriptions>

          <div class="sub-block">
            <div class="selected-title">申请依据</div>
            <el-descriptions :column="2" border size="small">
              <el-descriptions-item label="申请原因" :span="2">{{ payloadText(approvalPayload, "reason") }}</el-descriptions-item>
              <el-descriptions-item label="当前价">{{ payloadText(approvalPayload, "current_price") }}</el-descriptions-item>
              <el-descriptions-item label="目标价">{{ payloadText(approvalPayload, "target_price") }}</el-descriptions-item>
              <el-descriptions-item label="期望毛利">{{ payloadText(approvalPayload, "expected_margin") }}</el-descriptions-item>
              <el-descriptions-item label="与底价距离">{{ payloadText(approvalMargin, "delta_gap_distance") }}</el-descriptions-item>
            </el-descriptions>
          </div>

          <div class="sub-block">
            <div class="selected-title">审批链</div>
            <el-table :data="approvalDetail.steps" size="small" class="grid" row-key="stepNo" empty-text="没有审批步骤记录">
              <el-table-column label="步骤" width="70">
                <template #default="{ row }">第 {{ row.stepNo }} 步</template>
              </el-table-column>
              <el-table-column label="需要角色" width="120">
                <template #default="{ row }">{{ roleText(row.requiredRole) }}</template>
              </el-table-column>
              <el-table-column label="结果" width="100">
                <template #default="{ row }">
                  <el-tag v-if="row.decision" size="small" :type="row.decision === 'APPROVED' ? 'success' : 'danger'">
                    {{ row.decision === "APPROVED" ? "已通过" : "已驳回" }}
                  </el-tag>
                  <el-tag v-else size="small" type="info">待处理</el-tag>
                </template>
              </el-table-column>
              <el-table-column label="审批人" width="100">
                <template #default="{ row }">{{ row.approverId ? staffText(row.approverId) : "—" }}</template>
              </el-table-column>
              <el-table-column label="意见" min-width="160" show-overflow-tooltip>
                <template #default="{ row }">{{ row.comment || "—" }}</template>
              </el-table-column>
              <el-table-column label="时间" width="170">
                <template #default="{ row }">{{ row.decidedAt ? formatDateTime(row.decidedAt, "—", false) : "—" }}</template>
              </el-table-column>
            </el-table>
          </div>

          <div v-if="approvalPending !== null" class="sub-block">
            <el-alert v-if="approvalBlockReason" :title="approvalBlockReason" type="info" show-icon :closable="false" class="block-gap" />
            <el-input
              v-model="approvalComment"
              type="textarea"
              :rows="2"
              maxlength="200"
              show-word-limit
              aria-label="审批意见"
              placeholder="审批意见（驳回必填，会写入审批记录）"
            />
          </div>
        </template>
      </div>
      <template #footer>
        <el-button @click="approvalVisible = false">关闭</el-button>
        <template v-if="approvalDetail && approvalPending !== null">
          <el-button type="danger" plain :disabled="!approvalCanDecide || approvalBusy" @click="decideApproval('REJECTED')">驳回</el-button>
          <el-button type="primary" :loading="approvalBusy" :disabled="!approvalCanDecide || approvalBusy" @click="decideApproval('APPROVED')">通过本步</el-button>
        </template>
      </template>
    </el-dialog>

  </section>
</template>

<style src="./customer.css"></style>
<style scoped>
.detail-page:has(.archive-card) { margin-inline: -6px; padding-bottom: 0; }
.detail-page:has(.archive-card) .tab { font-size: 12px; font-weight: 400; padding-inline: 9px; }
.archive-card { border: 1px solid var(--app-border); border-radius: 8px; overflow: hidden; background: var(--app-surface); }
.archive-heading { padding: 0 22px; height: 55px; display: flex; align-items: center; justify-content: space-between; border-bottom: 1px solid var(--app-border); }
.archive-heading h3 { font-size: 15px; margin: 0; }
.profile-toggle { border: 0; color: var(--app-text-secondary); background: transparent; font-size: 12px; cursor: pointer; }
.archive-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 16px; padding: 16px; }
.archive-grid label { display: flex; flex-direction: column; gap: 6px; line-height: 19.5px; }
.archive-grid :is(input,select) { width: 100%; height: 34px; border-radius: 6px; padding: 6px 10px; font: inherit; color: inherit; border: 1px solid var(--el-border-color); background: var(--app-surface); }
.archive-grid :is(input,select):focus { outline: 2px solid #728aff; outline-offset: 2px; }
.archive-grid input::placeholder { color: var(--app-text-muted); }
.archive-grid .registration-number { padding-bottom: 9px; }
.archive-grid .span-all { grid-column: 1 / -1; }
@media(max-width: 720px) { .archive-grid { grid-template-columns: minmax(0,1fr); } }
.detail-page { padding: 0 0 24px; min-width: 0; font-size: 13px; }
.crumb { display: flex; align-items: center; gap: 10px; margin: 4px 0 20px; }
.detail-page .page-head { justify-content: space-between; align-items: center; margin-bottom: 22px; }
.detail-page .head-title { font-size: 20px; }
.detail-page .tabbar { align-items: center; gap: 4px; border: 0; flex-wrap: wrap; }
.detail-page .tab { padding: 10px; font-size: 13px; }
.detail-page .new-quote { margin-left: auto; }
.detail-page .model-filterbar { padding: 10px 16px; border-bottom: 1px solid var(--el-border-color-light); margin-bottom: 16px; }
.model-filterbar label { padding-left: 10px; border: 1px solid var(--el-border-color); border-radius: 6px; background: var(--el-bg-color); }
.model-filterbar :deep(.el-select__wrapper) { box-shadow: none; font-size: 13px; }
.model-filterbar :deep(.el-select__placeholder) { text-align: right; }
.detail-page :deep(.el-table) { font-size: 13px; --el-table-header-bg-color: var(--el-fill-color-lighter); }
.model-table :deep(.cell) { padding: 0 8px; }
.model-table :deep(td.el-table__cell) { padding: 12px 0; }
.model-table :deep(.el-button) { margin: 0 4px 0 0; }
.detail-page :deep(.el-button--small) { font-size: 12px; height: 28px; padding: 0 9px; }
.detail-page :deep(.el-tag) { border: 0; }
.model-table :deep(.row-muted) { --el-table-tr-bg-color: var(--el-fill-color-lighter); }
.model-table :deep(.pending-row) { --el-table-tr-bg-color: var(--el-color-warning-light-9); }
.table-count { padding: 12px 16px; color: var(--app-text-muted); font-size: 12px; }
.opening-options { margin: 16px 0; }
.batch-bar { display: flex; align-items: center; gap: 12px; margin-bottom: 12px; }
.handling-context { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
.handling-context small { display: block; margin-bottom: 6px; font-size: 12px; color: var(--app-text-muted); }
.check-line { padding: 8px 14px; border: 1px solid var(--el-border-color); border-radius: 6px; width: 100%; height: auto; }
details { margin-top: 12px; }
summary { cursor: pointer; }
.page-head { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 14px; }
.head-main { flex: 1; min-width: 0; }
.head-title { font-size: 18px; font-weight: 600; display: flex; align-items: center; gap: 8px; }
.head-tag { margin-left: 4px; }
.head-sub { color: var(--app-text-muted); font-size: 12px; margin-top: 6px; }
.head-actions { display: flex; gap: 8px; }
.tabbar { display: flex; gap: 24px; border-bottom: 1px solid var(--el-border-color-light); margin-bottom: 16px; }
.tab { background: none; border: none; padding: 10px 2px; cursor: pointer; font-size: 14px; color: var(--app-text-secondary); border-bottom: 2px solid transparent; }
.tab.active { color: var(--el-color-primary); border-bottom-color: var(--el-color-primary); font-weight: 600; }
.grid { width: 100%; }
.sub-block{margin-top:22px}
.model-batchbar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:0 0 10px}
.batch-form{margin-top:14px}
.model-filterbar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:0 0 12px}.model-filterbar label{display:inline-flex;align-items:center;gap:8px;font-size:12px;white-space:nowrap}
.cell-main { font-weight: 600; }
.cell-sub { color: var(--app-text-muted); font-size: 12px; margin-top: 2px; }
/* 原型 3.9b 的办理摘要：红字块 + 右侧「办理原技术批次」。 */
.flow-brief{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin:0 0 12px;padding:8px 12px;border-radius:8px;border:1px solid var(--el-color-danger-light-7);background:var(--el-color-danger-light-9);color:var(--el-color-danger);font-size:12px}
.flow-brief-main{display:flex;align-items:center;gap:4px;flex-wrap:wrap}
.stack-tag { margin: 0 6px 4px 0; }
.card { border: 1px solid var(--el-border-color-light); border-radius: 10px; padding: 18px 20px; margin-bottom: 18px; background: var(--el-bg-color); }
.card-title { margin: 0; font-size: 15px; font-weight: 600; }
.card-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.card-head-left, .card-head-right { display: flex; align-items: center; gap: 8px; }
.sub-block { margin-top: 18px; }
.selected-title { font-size: 13px; font-weight: 600; margin-bottom: 8px; }
.note { white-space: pre-wrap; word-break: break-word; }
.hint { color: var(--app-text-muted); font-size: 12px; }
/* 销售计费明细弹窗：倍率是主信息，字号放大；来源链接并排 */
.sale-coefficient { margin: 4px 0 2px; font-size: 22px; font-weight: 600; font-family: var(--app-font-mono, monospace); }
.sale-basis-btn { margin-left: 4px; }
.sale-sources { display: flex; flex-wrap: wrap; gap: 12px; margin: 2px 0 8px; font-size: 12px; }
.sale-sources a { color: var(--el-color-primary); text-decoration: none; }
.detail-title { margin: 16px 0 6px; font-size: 13px; font-weight: 600; }
.foot { margin-top: 10px; }
.block-gap { margin: 8px 0; }
.json-block { margin-top: 14px; }
.json-title { font-size: 13px; font-weight: 600; margin-bottom: 6px; }
.json { margin: 0; max-height: 240px; overflow: auto; background: var(--el-fill-color-light); border-radius: 8px; padding: 10px 12px; font-size: 12px; white-space: pre-wrap; word-break: break-word; }
.mono { font-variant-numeric: tabular-nums; }
/* 展开区：与外层表格拉开层级，避免两条表线糊在一起 */
.link-detail { padding: 8px 12px 8px 48px; background: var(--el-fill-color-lighter); border-radius: 8px; overflow-x: auto; }
/* 展开区列变多（加了 连通/RPS/TPS/缓存），内层表格给个最小宽度，宁可横向滚动也不压字。 */
.link-detail :deep(.el-table) { min-width: 1040px; }
.link-detail :deep(.el-table) { background: transparent; }
:deep(.row-muted) { color: var(--app-text-muted); }
/* 开通申请卡片：轻量分隔，不抢表格的视觉层级 */
.quote-group + .quote-group { margin-top: 20px; }
.opening-card { margin: 10px 0 14px; padding: 12px 14px; border: 1px solid var(--app-border); border-radius: 8px; }
/* 需求 08：「手工补录」角标——贴在模型名右侧，不换行挤掉官方 ID。 */
.manual-entry-tag{margin-left:6px;vertical-align:middle}
</style>
