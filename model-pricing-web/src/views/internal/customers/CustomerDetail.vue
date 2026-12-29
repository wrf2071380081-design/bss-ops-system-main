<script setup lang="ts">
import SubjectRegistrationFields from "../subjects/SubjectRegistrationFields.vue";
import { registrationCountryLabel } from "../../../domain/registrationCountries";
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
import { computed, reactive, ref, watch } from "vue";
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
import { customerWorkspaceApi, type CustomerApprovalRow, type CustomerQuoteRow } from "../../../api/customerWorkspace";
import { customerQuotesApi } from "../../../api/customerQuotes";
import { customerOpeningApprovalApi, type OpeningApprovalDTO } from "../../../api/customerOpeningApproval";
import { workbenchApi } from "../../../modules/workbench/api/workbench";
import { changeRequestsApi } from "../../../api/changeRequests";
import type { ChangeRequestDetailDTO } from "../../../api/changeRequests.types";
import { modelTypeLabels } from "../../../api/standardModels.contract";
import { ApiError } from "../../../domain/common";
import { formatDateTime } from "../../../domain/date";
import { formatSupplierTaxRate } from "../../../domain/supplierTax";
import { SERVICE_SPEC, serviceBlockReason } from "../../../domain/customerLinkService";
import { canConfirmOpen } from "../../../domain/customerOpeningActions";
import { PERMISSIONS } from "../../../domain/permissions";
import { usePermissionStore } from "../../../stores/permission";
import { useSessionStore } from "../../../stores/session";
import F12SubjectPanel from "../subjects/F12SubjectPanel.vue";
import SubjectPlatformAccountsCard from "../subjects/SubjectPlatformAccountsCard.vue";
import ResourceReportsPanel from "../resources/ResourceReportsPanel.vue";
import CustomerOnboardingStartForm from "./CustomerOnboardingStartForm.vue";
import CustomerContractDialog from "./CustomerContractDialog.vue";
import CustomerTransferDialog from "./CustomerTransferDialog.vue";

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

// ---------------- 客户模型开通申请（2026-12-07 恢复） ----------------
// 原型：勾选本次要开通的模型 → 「客户模型开通申请」→ 领导逐模型批准/调整办理人 → 审批后启动流程。
// 这里没有「确认开通」：审批通过 + 技术配置 + 商务齐 → 节点完成即自动写绑定、置已开通。
const openingApplyVisible = ref(false);
const openingApplySubmitting = ref(false);
const openingApplyError = ref("");
const openingApproval = ref<OpeningApprovalDTO | null>(null);
const openingApprovalLoading = ref(false);
/** 审批区：每行结论（默认全通过）+ 处理意见 + 两个办理人。 */
const openingDecisions = ref<Record<string, "APPROVED" | "REJECTED">>({});
const openingNote = ref("");
const openingOpsAssignee = ref<number | undefined>();
const openingBizAssignee = ref<number | undefined>();
const openingDecideBusy = ref(false);
const openingDecideError = ref("");
const openingStaff = ref<Array<{ id: number; name: string }>>([]);
/** 本次勾选里「可申请开通」的行（待配置来源的行才需要申请）。 */
const openingPicked = computed(() => batchSelected.value.filter(row => row.pending_config));

async function loadOpeningApproval() {
  if (!canQuoteApprove.value) { openingApproval.value = null; return; }
  openingApprovalLoading.value = true;
  try {
    const list = await customerOpeningApprovalApi.pending(customerId.value);
    const pending = list.find(item => item.status === "PENDING");
    if (!pending) { openingApproval.value = null; return; }
    const detail = await customerOpeningApprovalApi.detail(String(pending.id));
    openingApproval.value = detail;
    openingDecisions.value = Object.fromEntries(detail.rows.map(row => [row.id, "APPROVED" as const]));
    openingNote.value = "";
    // 0.4.5 PRD 3.8：后续接入默认选中当前客户责任人（若无或资格失效则由审批人主动选择）。
    openingOpsAssignee.value = profile.value?.owner_sales_operator_id ? Number(profile.value.owner_sales_operator_id) : undefined;
    openingBizAssignee.value = undefined;
    openingDecideError.value = "";
    void loadOpeningStaff();
  } catch {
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

function openOpeningApply() {
  if (!openingPicked.value.length) {
    ElMessage.warning("请先勾选要申请开通的模型（只勾「待配置来源」的行）");
    return;
  }
  openingApplyError.value = "";
  openingApplyVisible.value = true;
}

async function submitOpeningApply() {
  if (openingApplySubmitting.value) return;
  openingApplySubmitting.value = true;
  openingApplyError.value = "";
  try {
    const ids = openingPicked.value.map(row => Number(row.standard_model_id));
    await customerOpeningApprovalApi.submit(customerId.value, ids);
    openingApplyVisible.value = false;
    ElMessage.success("开通申请已提交，等待领导逐模型审批。");
    batchSelected.value = [];
    modelLoaded.value = false;
    void loadModels();
    void loadOpeningApproval();
  } catch (value) {
    openingApplyError.value = message(value);
  } finally {
    openingApplySubmitting.value = false;
  }
}

// 审批决定：默认通过，点一下切「不通过」，再点切回（需求反馈 2026-12-21）。
function toggleOpeningDecision(id: number | string) {
  openingDecisions.value[id] = openingDecisions.value[id] === "REJECTED" ? "APPROVED" : "REJECTED";
}

async function submitOpeningDecision() {
  const approval = openingApproval.value;
  if (!approval || openingDecideBusy.value) return;
  const rows = approval.rows.map(row => ({
    row_id: Number(row.id),
    result: openingDecisions.value[row.id] ?? "APPROVED",
    ...(openingDecisions.value[row.id] === "REJECTED" ? { reason: "领导审批不通过" } : {}),
  }));
  if (!openingNote.value.trim()) { openingDecideError.value = "请填写处理意见。"; return; }
  const approved = rows.filter(row => row.result === "APPROVED").length;
  if (approved > 0 && !openingOpsAssignee.value) { openingDecideError.value = "有批准的模型时必须指定技术办理人。"; return; }
  openingDecideBusy.value = true;
  openingDecideError.value = "";
  try {
    await customerOpeningApprovalApi.decide(approval.id, {
      rows,
      note: openingNote.value.trim(),
      ops_assignee_id: openingOpsAssignee.value,
      business_assignee_id: openingBizAssignee.value,
    }, crypto.randomUUID());
    ElMessage.success(approved === 0 ? "已全部驳回，不会生成开通流程。" : `已批准 ${approved} 个模型，开通流程已启动。`);
    openingApproval.value = null;
    modelLoaded.value = false;
    void loadModels();
    void loadFlow();
    void loadProfile();
  } catch (value) {
    openingDecideError.value = message(value);
  } finally {
    openingDecideBusy.value = false;
  }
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
  if (String(profile.value.owner_sales_operator_id) === me) return true;
  const current = flow.value;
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
const modelFilters = reactive({ company: "", modelType: "", keyword: "" });
const modelCompanies = computed(() => [...new Set(modelRows.value.map(row => row.company).filter(Boolean))].sort((a, b) => a.localeCompare(b, "zh-CN")));
/**
 * 关键字搜索口径与原型一致：模型名称 / 官方 ID（原型 `c4VisibleModelRows` 只搜这两个）。
 * 额外带上标准模型 ID：运维口头沟通时说的是「3 号模型」，加一列不影响原口径。
 */
const filteredModelRows = computed(() => {
  const keyword = modelFilters.keyword.trim().toLowerCase();
  return modelRows.value.filter(row => {
    if (modelFilters.company && row.company !== modelFilters.company) return false;
    if (modelFilters.modelType && row.model_type !== modelFilters.modelType) return false;
    if (!keyword) return true;
    return [row.model_name, row.official_id, row.standard_model_id]
      .some(value => Boolean(value) && String(value).toLowerCase().includes(keyword));
  });
});
function resetModelFilters() { Object.assign(modelFilters, { company: "", modelType: "", keyword: "" }); }

/**
 * 筛选/搜索变化时清空已勾选。
 *
 * `reserve-selection` 会把「被筛掉的行」留在选择集里，批量禁用它就会作用到看不见的模型上。
 * 与其让用户在弹窗里才发现多出了几条，不如在筛选那一刻就清空——同屏所见即所选。
 */
watch([() => modelFilters.company, () => modelFilters.modelType, () => modelFilters.keyword], () => {
  if (!batchSelected.value.length) return;
  modelTable.value?.clearSelection();
  batchSelected.value = [];
});

// 列排序：模板里的列都用了自定义 cell，没有 prop，所以显式给 sort-by。
// 文案类统一转小写后比较；系数/计数按数值排，避免「0.9 < 0.52」这种字典序错。
const byText = (pick: (row: CustomerModelServiceRow) => string | undefined) =>
  (row: CustomerModelServiceRow) => (pick(row) || "").toLowerCase();
const sortByName = byText(row => row.model_name);
const sortByOfficial = byText(row => row.official_id);
const sortByCompany = byText(row => row.company);
const sortByType = byText(row => row.model_type);
const sortByRegion = byText(row => row.region);
const sortByCoefficient = (row: CustomerModelServiceRow) => Number(row.coefficient) || 0;
/**
 * 「最近测试」：原型在模型行直接给一条测试结论。
 * 取该模型绑定明细里第一条带连通结果的说；都没有就显示「暂无记录」，不编造。
 */
function latestTestText(row: CustomerModelServiceRow) {
  const hit = (row.links || []).find(link => link.test_connection_ms);
  if (!hit) return "";
  const parts = [`连通 ${hit.test_connection_ms} ms`];
  if (hit.test_rps) parts.push(`RPS ${hit.test_rps}`);
  return parts.join(" · ");
}
const sortByAvailable = (row: CustomerModelServiceRow) => row.available_count ?? 0;
const sortByBound = (row: CustomerModelServiceRow) => row.bound_count ?? 0;
const sortByRisk = (row: CustomerModelServiceRow) => (row.risk_flags?.length ? 1 : 0);
// 系数按有效位展示（0.7200 → 0.72），与模型广场一致。
const coefficientText = (raw: string) => raw && raw.includes(".") ? raw.replace(/0+$/, "").replace(/\.$/, "") : raw;

/** 客户所在区域的派生币种（需求 10：不再读主体的历史 settlement_currency）。 */
const derivedCurrency = computed(() => (profile.value?.region === "OVERSEAS" ? "USD" : "CNY"));

/** 客户报价：审批快照里的价目区间，币种随客户区域（我们按单价报价，不是系数）。 */
const quotePriceText = (row: CustomerModelServiceRow) => {
  const symbol = derivedCurrency.value === "USD" ? "$" : "¥";
  const min = coefficientText(row.quote_price_min || "");
  const max = coefficientText(row.quote_price_max || "");
  if (!min) return "—";
  return min === max ? `${symbol}${min}` : `${symbol}${min} ~ ${max}`;
};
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

/**
 * 原型「接入模型」展开区的「测试与报告」：弹窗看该来源资源的历次测试。
 *
 * 这里直接复用模型广场那份 `ResourceReportsPanel`，不新写一套：
 * 测试报告只有一条证据链，两个入口各读一份必然漂移。
 * `/internal/resources/:id/test-reports` 的权限是「内部员工」，与客户管理同域，不需要额外权限点。
 */
const reportsVisible = ref(false);
const reportsTarget = ref<{ row: CustomerModelServiceRow; link: CustomerLinkDetailDTO }>();
function openResourceReports(row: CustomerModelServiceRow, link: CustomerLinkDetailDTO) {
  reportsTarget.value = { row, link };
  reportsVisible.value = true;
}

// ---------------- Tab1 批量操作（原型「配置资源 / 禁用 / 启用」） ----------------
//
// 原型这一排按钮的含义分两类，落到我们的模型上是两件事：
//   1. 配置资源 —— 给「已申请但还没配来源」的模型登记技术配置。我们的配置是**流程级节点**
//      （CONFIG 一次确认整单），没有行级配置接口，所以这里不另造一套只改界面的表单，
//      而是校验完所选模型确实在本次申请内后，直接落到「开通流程 → 完成节点 · 资源配置」。
//   2. 禁用 / 启用 —— 对已绑定的来源做状态动作。后端是两步（REQUEST → CONFIRM），
//      这里按状态机自动连做两步；每个模型独立提交，中途失败不吞掉已成功项。

const batchSelected = ref<CustomerModelServiceRow[]>([]);
const modelTable = ref<{ clearSelection: () => void }>();

/** 可批量操作的行：有可提交动作的绑定，或属于进行中的申请（待配置）。 */
function canBatchRow(row: CustomerModelServiceRow) {
  if (!canEdit.value) return false;
  if (row.pending_config) return true;
  return row.links.some(link => link.available_actions.length > 0);
}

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
interface BatchResult { model: string; result: string; detail: string; }

const batchServiceVisible = ref(false);
const batchServiceKind = ref<BatchServiceKind>("disable");
const batchServiceItems = ref<BatchServiceItem[]>([]);
const batchServiceSkipped = ref<string[]>([]);
const batchServiceReason = ref("");
const batchServiceConfirmed = ref(false);
const batchServiceBusy = ref(false);
const batchServiceError = ref("");
const batchResults = ref<BatchResult[]>([]);
const batchResultVisible = ref(false);

function openBatchService(kind: BatchServiceKind) {
  if (!canEdit.value) return;
  const spec = BATCH_SERVICE_SPEC[kind];
  if (!batchSelected.value.length) {
    ElMessage.warning("请显式勾选要批量操作的客户模型");
    return;
  }
  const items: BatchServiceItem[] = [];
  const skipped: string[] = [];
  for (const row of batchSelected.value) {
    const name = row.model_name || `标准模型 #${row.standard_model_id}`;
    // 待配置行没有来源，禁用/启用对它没有意义；跳过并在弹窗里说明。
    const links = row.links.filter(link => spec.from.includes(link.state)
      && linkServiceable(link, kind)
      && (link.available_actions.includes(spec.first) || link.available_actions.includes(spec.second)));
    if (!links.length) { skipped.push(name); continue; }
    for (const link of links) items.push({ model: name, state: link.state_label, link });
  }
  if (!items.length) {
    ElMessage.warning(`所选模型当前没有可${spec.label}的来源（只有「已接入」可停用、「已禁用」且上游可用时可恢复）`);
    return;
  }
  batchServiceKind.value = kind;
  batchServiceItems.value = items;
  batchServiceSkipped.value = skipped;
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
  const reason = batchServiceReason.value.trim();
  batchServiceBusy.value = true;
  batchServiceError.value = "";
  const results: BatchResult[] = [];
  for (const item of batchServiceItems.value) {
    try {
      await runServiceActions(item.link, kind, reason);
      results.push({ model: item.model, result: `已${spec.label}`, detail: `绑定 #${item.link.id}` });
    } catch (value) {
      // 每个模型独立登记：失败只记录这一条，继续处理后面的（原型也是逐项报告）。
      results.push({ model: item.model, result: "失败", detail: message(value) });
    }
  }
  batchServiceBusy.value = false;
  batchServiceVisible.value = false;
  batchResults.value = results;
  batchResultVisible.value = true;
  justArchivedModel.value = false;
  modelTable.value?.clearSelection();
  batchSelected.value = [];
  await loadModels(true);
  if (logLoaded.value) { logLoaded.value = false; void loadLogs(true); }
  void loadProfile();
}

/**
 * 原型「配置资源」：勾选同一申请里的待配置模型，登记技术配置完成。
 *
 * 我们的 CONFIG 是**流程级节点**，一次确认覆盖整单申请的全部模型；接口没有行级配置能力。
 * 所以这里先校验「所选模型都在当前申请内」，再打开真实的节点完成弹窗（同源、可审计），
 * 并把所选模型写进操作说明。不要在这里造一个只改状态的前端假动作。
 */
async function prepareConfigAccess() {
  if (!canEdit.value) return;
  if (!batchSelected.value.length) {
    ElMessage.warning("请先勾选要配置资源的模型");
    return;
  }
  await loadFlow();
  const current = flow.value;
  const selectedModels = batchSelected.value.map(row => ({
    standard_model_id: row.standard_model_id,
    model_name: row.model_name,
  }));
  // 对齐原型「确认开通」：审批通过时供应来源已经确定（customer_quote_item.resource_id），
  // 技术**不需要再选来源**——让他重选反而可能把客户接到另一家供应商的资源上，造成卖 A 接 B。
  // 这里只负责把流程补齐（没有就按待办责任人补建），然后直接进入「完成资源配置」确认。
  if (!current) {
    try {
      const ensured = await customerDetailApi.ensureOnboardingFlow(customerId.value);
      flow.value = ensured;
      flowMissing.value = false;
      flowLoaded.value = true;
    } catch (value) {
      ElMessage.warning(message(value) || "补建开通流程失败，请先用「手工发起开通」。");
      return;
    }
    const created = flow.value?.nodes.find(node => node.key === "CONFIG");
    if (!created) { ElMessage.warning("开通流程里没有「资源配置」节点"); return; }
    openComplete(created);
    return;
  }
  const config = current.nodes.find(node => node.key === "CONFIG");
  if (!config) {
    ElMessage.warning("当前申请没有「资源配置」节点");
    return;
  }
  if (config.status !== "IN_PROGRESS") {
    ElMessage.warning(`「资源配置」节点当前为${nodeStatusText(config.status)}，不能再往本次开通里加模型`);
    return;
  }
  openComplete(config);
}

/**
 * 行内「确认开通」（2026-12-07 恢复；a2c2271 误删过）。
 *
 * 它其实是**技术办理完成配置的入口**（原型 UI 上就叫「确认开通」，点开是
 * 勾模型 + 两个前置确认 + 操作说明的完成弹窗），不是"二次确认业务动作"。
 * 判定收在 domain/customerOpeningActions（有单测）：销售即使有 M8:E 也看不到，
 * 除非他正好是这一单 CONFIG 的办理人。
 */
const isSalesRole = computed(() => (session.user?.roleCodes || []).includes("SALES"));
function canConfirmOpenRow(row: CustomerModelServiceRow) {
  return canConfirmOpen(row, {
    canEdit: canEdit.value,
    isSales: isSalesRole.value,
    staffId: session.user?.staffId,
    nodes: flow.value?.nodes,
  });
}
/**
 * 行内「确认开通」（需求 08）：按**明细**确认一个模型。
 *
 * 与「配置资源 → 完成节点」那条链路的分工：
 *   · 节点完成是流程视角的整批操作，会把本次申请一次收口；
 *   · 这里只作用这一行：写 link(ACTIVE) + 明细改 OPENED，节点状态不动。
 * 所以不再借道 batchSelected + prepareConfigAccess（那会整批走）。
 */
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
  const link = row.links.find(item => item.state === "ACTIVE" || item.state === "DISABLED");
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

async function confirmOpenRow(row: CustomerModelServiceRow) {
  if (!row.onboarding_model_id) {
    ElMessage.error("该行缺少开通明细 id，无法确认，请刷新后重试。");
    return;
  }
  try {
    await ElMessageBox.confirm(
      `确认开通「${row.model_name || `标准模型 #${row.standard_model_id}`}」？\n只会把这一行置为已开通，不影响同批其它模型。`,
      "确认开通", { confirmButtonText: "确认开通", cancelButtonText: "取消", type: "info" },
    );
  } catch { return; }
  confirmRowBusy.value = String(row.onboarding_model_id);
  try {
    await customerDetailApi.confirmOnboardingModel(row.onboarding_model_id);
    ElMessage.success("已确认开通该模型。");
    modelLoaded.value = false;
    void loadModels(true);
    // 流程面板里的模型状态也跟着变了，标脏让它下次进入时重拉。
    flowLoaded.value = false;
    if (logLoaded.value) { logLoaded.value = false; void loadLogs(true); }
  } catch (value) {
    ElMessage.error(message(value));
  } finally {
    confirmRowBusy.value = "";
  }
}
const confirmRowBusy = ref("");

/**
 * 批量确认开通（需求 08）。
 *
 * 只处理**明确勾选且服务端 can_confirm** 的行——勾了但不能确认的（配置未登记、
 * 不是自己办理）不进请求，前端先说明，避免跑一趟拿到一堆 skipped。
 * 逐行独立事务，所以结果可能是"部分成功"，这里把 skipped 的原因原样展示。
 */
const batchConfirmBusy = ref(false);
async function batchConfirmOpen() {
  const targets = batchSelected.value.filter(row => row.can_confirm && row.onboarding_model_id);
  if (!targets.length) {
    ElMessage.warning("请先勾选可以确认开通的模型（需要生产配置已登记，且你是该流程的办理人）");
    return;
  }
  const names = targets.map(row => row.model_name || `标准模型 #${row.standard_model_id}`).join("、");
  try {
    await ElMessageBox.confirm(
      `客户：${profile.value?.legal_name || customerId.value}\n将确认开通 ${targets.length} 个模型：${names}\n\n每个模型独立处理，失败的不会影响成功的。`,
      "批量确认开通", { confirmButtonText: "确认开通", cancelButtonText: "取消", type: "info" },
    );
  } catch { return; }
  batchConfirmBusy.value = true;
  try {
    const result = await customerDetailApi.batchConfirmOnboardingModels(
      targets.map(row => row.onboarding_model_id as string),
    );
    const ok = result.succeeded.length;
    const skipped = result.skipped.length;
    if (!skipped) ElMessage.success(`已确认开通 ${ok} 个模型。`);
    else {
      const reason = result.skipped.map(item => {
        const row = targets.find(candidate => candidate.onboarding_model_id === item.onboarding_model_id);
        return `${row?.model_name || `#${item.onboarding_model_id}`}：${item.reason}`;
      }).join("；");
      ElMessage.warning(`成功 ${ok} 个，跳过 ${skipped} 个（${reason}）`);
    }
    modelLoaded.value = false;
    void loadModels(true);
    flowLoaded.value = false;
  } catch (value) {
    ElMessage.error(message(value));
  } finally {
    batchConfirmBusy.value = false;
  }
}

/** 某行是否有可执行的服务动作（停用/恢复），判据与批量完全一致。 */
function rowHasServiceState(row: CustomerModelServiceRow, kind: BatchServiceKind) {
  const spec = BATCH_SERVICE_SPEC[kind];
  return row.links.some(link => spec.from.includes(link.state)
    && linkServiceable(link, kind)
    && (link.available_actions.includes(spec.first) || link.available_actions.includes(spec.second)));
}
const canDisableRow = (row: CustomerModelServiceRow) => canEdit.value && rowHasServiceState(row, "disable");

/**
 * 操作列的空态提示（2026-12-07）：「未申请」的行原来四个条件都不满足 → 整格空白，
 * 看起来像坏了。这里按状态给一句灰字，**不新增可点按钮**（申请在上方卡片）。
 *
 * 判断「待领导审批」用页面已拉到的开通申请（超管可见）；看不到申请的账号（销售）
 * 只能拿 pending_config 判断，会显示「勾选后在上方提交」——提交后端会拦重复申请。
 */
function openingPendingFor(row: CustomerModelServiceRow) {
  return Boolean(openingApproval.value?.rows.some(item =>
    Number(item.standard_model_id) === Number(row.standard_model_id) && item.result === "PENDING"));
}
function operationHint(row: CustomerModelServiceRow): string {
  // 有按钮可点的行不给提示（避免文字和按钮堆在一起）。
  if (canDisableRow(row) || canRestoreRow(row)) return "";
  if (canEdit.value && row.onboarding_status === "PENDING") return "";
  if (openingPendingFor(row)) return "待领导审批";
  if (row.pending_config && !row.onboarding_status) return "勾选后在上方提交开通申请";
  return "展开查看来源";
}
const canRestoreRow = (row: CustomerModelServiceRow) => canEdit.value && rowHasServiceState(row, "restore");
/** 行内「禁用模型 / 启用模型」：复用批量弹窗，保证与勾选批量是同一条路径。 */
function openRowService(row: CustomerModelServiceRow, kind: BatchServiceKind) {
  batchSelected.value = [row];
  openBatchService(kind);
}


/**
 * 行内「取消办理」（15-ux §79「取消只针对未开通模型并留原因」）。
 *
 * 只对 onboarding_status=PENDING 的行开放：OPENED 撤不了（要走客户模型的停用/下架），
 * CANCELED 不必再撤。所以判据写在前端一处，后端也有同一道闸（已开通返回 409），
 * 前端这层只是别让用户点出一个必然失败的按钮。
 */
const cancelModelVisible = ref(false);
const cancelModelRow = ref<CustomerModelServiceRow>();
const cancelModelReason = ref("");
const cancelModelSubmitting = ref(false);
const cancelModelError = ref("");
/**
 * 需求 08：取消办理前的生产平台确认。
 *
 * 产品文档：「已实际配置但尚未接入的资源，取消办理前须确认生产平台相应停用或清理」。
 * 而产品文档同一段又说「TOP 记录确认结果，不将内部登记视为生产平台已执行」——
 * 也就是 TOP 没有生产平台的状态数据、系统校验不了。所以只能把"须确认"做成**硬门槛**：
 * 不勾不许提交（原型只做了填原因，这一条原型落后于文档）。
 */
const cancelModelProductionConfirmed = ref(false);

function openCancelModel(row: CustomerModelServiceRow) {
  // 服务端下发的 can_cancel 是权威判据（它已经算了明细状态与办理人），前端不再自己判。
  if (!canEdit.value || !row.can_cancel) return;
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
  if (!cancelModelProductionConfirmed.value) {
    cancelModelError.value = "请先勾选「已确认生产平台停用或已清理」——取消办理前必须确认这一点。";
    return;
  }
  if (!row.onboarding_model_id) {
    cancelModelError.value = "该行缺少开通明细 id，无法按明细取消，请刷新后重试。";
    return;
  }
  cancelModelSubmitting.value = true;
  cancelModelError.value = "";
  try {
    // 需求 08：按**明细**取消（按模型会在多资源场景误伤同一模型的其它来源）。
    await customerDetailApi.cancelOnboardingModelByDetail(row.onboarding_model_id, reason, cancelModelProductionConfirmed.value);
    cancelModelVisible.value = false;
    ElMessage.success("已取消该模型的本次办理。");
    // 行状态是投影（onboarding_status 来自开通流程明细），必须整表重拉，不能只改这一行。
    modelLoaded.value = false;
    void loadModels(true);
    if (logLoaded.value) { logLoaded.value = false; void loadLogs(true); }
  } catch (value) {
    cancelModelError.value = message(value);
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

async function loadFlow() {
  if (flowLoaded.value || flowLoading.value) return;
  flowLoading.value = true;
  flowError.value = "";
  try {
    flow.value = await customerDetailApi.onboarding(customerId.value);
    flowMissing.value = false;
    flowLoaded.value = true;
  } catch (value) {
    if (value instanceof ApiError && value.httpStatus === 404) {
      flow.value = undefined;
      flowMissing.value = true;
      flowLoaded.value = true;
    } else {
      flowError.value = message(value);
    }
  } finally {
    flowLoading.value = false;
  }
}

const startVisible = ref(false);
/**
 * 从「接入模型」的待配置行进入发起开通时，把模型范围带进来。
 *
 * 为什么需要：审批通过后模型已经出现在接入模型里，但还没有开通流程。
 * 这时候点「配置资源」，原型是直接给这个模型挑来源；我们没有独立的配源弹窗，
 * 只能复用「发起开通」，所以要把模型范围传下去，让候选来源按模型收窄，
 * 避免顺手给一个没报过价的模型开客户。
 */
const pendingPresetModels = ref<Array<{ standard_model_id: number; model_name: string }>>([]);
/** 已有进行中流程时为流程 id：表单走「追加模型」，不再新建流程。 */
const pendingFlowId = ref<number | null>(null);
function openStart(preset: Array<{ standard_model_id: number; model_name: string }> = [], flowId: number | null = null) {
  pendingPresetModels.value = preset;
  pendingFlowId.value = flowId;
  startVisible.value = true;
}
function onStarted(next: OnboardingFlowDTO) {
  flow.value = next;
  flowMissing.value = false;
  flowLoaded.value = true;
  startVisible.value = false;
  pendingPresetModels.value = [];
  pendingFlowId.value = null;
  // 开通发起后「接入模型」的行会从「已批准待配源」变成「进行中申请待配源」，
  // 两边的 region/coefficient 来源不同，必须重拉一次，不能只看流程节点变了。
  modelLoaded.value = false;
  void loadModels();
  void loadProfile();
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

/** 合同与授信办理（对齐原型弹窗）：不走"完成节点"那句说明，而是登记合同/授信后一并完成。 */
const contractVisible = ref(false);
const contractNodeId = ref<number | null>(null);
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

function openContract(node: OnboardingNodeDTO) {
  contractNodeId.value = node.id;
  contractVisible.value = true;
  // 弹窗要摆「本次开通的模型」（报价批准即出现的那批）。直接从 `?tab=onboarding` 进来时
  // 模型投影还没加载过，这里补一次，否则商务看到的是空表。
  void loadModels();
}

function onContractCompleted(next: OnboardingFlowDTO) {
  flow.value = next;
  contractVisible.value = false;
  // 合同完成后 CONFIG 会从"等待前序"变"办理中"，模型与绑定状态也可能变。
  modelLoaded.value = false;
  void loadModels();
  void loadProfile();
}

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

/** 对外倍率统一三位小数并向上取整（12-page §188）。 */
function quoteCoefficientText(value: string) {
  const amount = Number(value);
  if (!Number.isFinite(amount) || amount <= 0) return "—";
  return (Math.ceil(amount * 1000) / 1000).toFixed(3);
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
    saleBasisData.value = await customerDetailApi.saleBasis(customerId.value, row.standard_model_id);
  } catch (value) {
    saleBasisError.value = message(value);
  } finally {
    saleBasisLoading.value = false;
  }
}

const onboardingStatusText = (status?: string) =>
  ({ PENDING: "待开通", OPENED: "已开通", CANCELED: "已取消" } as Record<string, string>)[String(status || "")] || "未申请";
const onboardingStatusType = (status?: string) =>
  status === "OPENED" ? "success" : status === "CANCELED" ? "info" : status === "PENDING" ? "warning" : "info";

const nodeStatusText = (status: string) =>
  ({ IN_PROGRESS: "办理中", WAITING_PREDECESSOR: "等待前序", COMPLETED: "已完成", CANCELED: "已取消", DISABLED: "已停用" } as Record<string, string>)[status] || status;
const nodeStatusType = (status: string) =>
  status === "COMPLETED" ? "success" : status === "IN_PROGRESS" ? "warning" : "info";
const nodeKeyText = (key: string) => ({ CONTRACT: "合同与授信", CONFIG: "资源配置" } as Record<string, string>)[key] || key;

// 原型「档案与办理 → 主体资料」的维护表单。
const profileFormOpen = ref(false), profileSaving = ref(false), profileFormError = ref("");
const profileForm = reactive({ contact: "", contactTitle: "", contactPhone: "", contactEmail: "", gateway: "", remark: "", internalRemark: "", registrationCountry: "", reason: "" });
function openProfileForm() {
  profileFormOpen.value = true;
  profileFormError.value = "";
  profileForm.contact = profile.value?.contact_name || "";
  profileForm.contactTitle = profile.value?.contact_title || "";
  profileForm.contactPhone = profile.value?.contact_phone || "";
  profileForm.contactEmail = profile.value?.contact_email || "";
  profileForm.gateway = profile.value?.gateway_username || "";
  profileForm.remark = profile.value?.remark || "";
  profileForm.internalRemark = profile.value?.internal_remark || "";
  profileForm.registrationCountry = profile.value?.registration_country || "";
  profileForm.reason = "";
}
async function saveProfile() {
  if (!profileForm.reason.trim()) { profileFormError.value = "请填写操作说明。"; return; }
  if (profileSaving.value) return;
  profileSaving.value = true; profileFormError.value = "";
  try {
    profile.value = await customerDetailApi.updateProfile(customerId.value, {
      contact_name: profileForm.contact.trim(),
      contact_title: profileForm.contactTitle.trim(),
      contact_phone: profileForm.contactPhone.trim(),
      contact_email: profileForm.contactEmail.trim(),
      gateway_username: profileForm.gateway.trim(),
      remark: profileForm.remark.trim(),
      internal_remark: profileForm.internalRemark.trim(),
      registration_country: profileForm.registrationCountry || "",
      reason: profileForm.reason.trim(),
    }, crypto.randomUUID());
    profileFormOpen.value = false;
    ElMessage.success("主体资料已更新");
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
    const result = await customerWorkspaceApi.quotes({ customer_id: Number(customerId.value), page: 1, size: 200 });
    quoteRows.value = result.list;
    // 原型「该客户报价」有「报价记录 + 报价审批」两张表；审批接口不带客户维度，
    // 用本客户的报价单号反查，避免把别人的审批显示出来。
    try {
      const all = await customerWorkspaceApi.approvals();
      const ids = new Set(result.list.map(row => row.id));
      approvalRows.value = all.filter(row => ids.has(row.quote_id));
    } catch { approvalRows.value = []; }
    quoteLoaded.value = true;
  } catch (value) {
    quoteError.value = message(value);
  } finally {
    quoteLoading.value = false;
  }
}

const quoteStatusText = (status: string) =>
  ({ EFFECTIVE: "生效", DRAFT: "草稿", PENDING: "待审批", APPROVED: "已批准", EXPIRED: "已过期", REJECTED: "已驳回", FORMAL: "正式" } as Record<string, string>)[status] || status;
const quoteTypeText = (type: string) =>
  ({ APPLY: "套用价目表", CLONE: "克隆历史", TEMP: "临时报价", RESOURCE: "按资源报价", SPECIAL: "特价", CONTRACT: "合同" } as Record<string, string>)[type] || type;

/** 新建报价：跳回列表页的报价 Tab，复用那边的编辑器（本页不搬 380 行编辑器）。 */
function newQuote() {
  void router.push({ path: "/internal/customers", query: { tab: "quote", customer_id: customerId.value } });
}

/**
 * 下载一张已定稿的报价单（需求 07）。
 *
 * 后端读的是**定稿快照**：之后供应商改价、客户改名都不会影响这张单的内容。
 * 草稿没有快照，必须先「正式导出」成单（在客户报价单页点导出）。
 */
async function downloadQuote(row: CustomerQuoteRow) {
  if (downloadingQuoteId.value) return;
  downloadingQuoteId.value = String(row.id);
  try {
    const blob = await customerQuotesApi.exportXlsx(String(row.id), "xlsx");
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `${row.quote_no || `quote_${row.id}`}.xlsx`;
    link.click();
    URL.revokeObjectURL(url);
  } catch (value) {
    ElMessage.error(message(value));
  } finally {
    downloadingQuoteId.value = "";
  }
}
const downloadingQuoteId = ref("");

/** 继续编辑（原型）：带着单号去报价编辑器，编辑器会把模型与报价带出来，保存即生成新版本。 */
function editQuote(row: CustomerQuoteRow) {
  void router.push({
    path: "/internal/customers",
    query: { tab: "quote", customer_id: String(customerId.value), quote: String(row.id) },
  });
}

/*
 * 需求 07：删除「历次版本」弹窗（`quoteVersionsVisible` / `quoteVersions`）。
 * 报价单不再有"同一张单的 v1/v2/v3"——每张正式单是独立一行、有独立单号，
 * 下面的表格本身就是全部单据列表，不需要再点开看版本。
 */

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
const logChanges = computed<LogChange[]>(() => {
  const parse = (raw: string) => { try { return JSON.parse(raw || "null") as unknown; } catch { return null; } };
  const before = flattenLogValue(parse(logDetail.value?.before ?? ""));
  const after = flattenLogValue(parse(logDetail.value?.after ?? ""));
  const keys = [...new Set([...Object.keys(before), ...Object.keys(after)])];
  const changes: LogChange[] = [];
  for (const key of keys) {
    const from = before[key] ?? "—";
    const to = after[key] ?? "—";
    if (from !== to) changes.push({ field: key, from, to });
  }
  return changes;
});

// ---------------- 移交（共用弹窗） ----------------
const transferVisible = ref(false);

// ---------------- 首屏与 Tab 切换加载 ----------------
void loadProfile();
// 不在这里无条件 loadModels()：直接落在 `?tab=onboarding` 时不该打 resource-links。
// 懒加载统一由下面的 watch(immediate) 驱动 —— 初始 Tab 是 models 时它会在首帧就触发。
watch(activeTab, tab => {
  if (tab === "models") { void loadModels(); void loadFlow(); }
  if (tab === "onboarding") void loadFlow();
  if (tab === "quotes") void loadQuotes();
  if (tab === "records") void loadLogs();
}, { immediate: true });

function backToList() {
  void router.push({ path: "/internal/customers" });
}
</script>

<template>
  <section class="detail-page">
    <div class="page-head">
      <el-button link @click="backToList">← 返回客户列表</el-button>
      <div class="head-main">
        <div class="head-title">
          {{ profile?.legal_name || `客户 #${customerId}` }}
          <el-tag v-if="profile?.internal_remark" size="small" type="info" effect="plain" class="head-tag">备注名：{{ profile.internal_remark }}</el-tag>
          <el-tag v-if="profile?.registration_country" size="small" type="info" effect="plain" class="head-tag">{{ registrationCountryLabel(profile.registration_country) }}</el-tag>
          <el-tag v-if="profile" size="small" :type="profile.established ? 'success' : 'info'" :effect="profile.established ? 'light' : 'plain'" class="head-tag">{{ profile.established ? "合作" : "商机" }}</el-tag>
        </div>
        <div class="head-sub" v-if="profile">
          责任人 {{ profile.owner_sales_name || "未确定" }} · 税率 {{ profile.tax_rate ? formatSupplierTaxRate(profile.tax_rate) : "待核对" }} · 合同 {{ profile.contract_status }}
        </div>
        <div class="head-sub" v-else-if="profileLoading">加载中…</div>
      </div>
      <div class="head-actions"></div>
    </div>

    <el-alert
      v-if="flow?.status === 'PROCESSING' || openingApproval"
      type="warning"
      show-icon
      :closable="false"
      class="block-gap"
      :title="openingApproval ? '当前存在待审批的客户模型开通申请，请前往「接入模型」页签处理。' : '当前存在进行中的客户开通办理事项，请前往「档案与办理」或「接入模型」页签继续办理。'"
    />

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
    </div>

    <!-- ============ Tab 1 · 接入模型 ============ -->
    <template v-if="activeTab === 'models'">
      <!-- 原型接入模型页没有这条进度摘要：逐模型进度在「档案与办理」里看，
           这里只保留列表本身，避免同一件事在两个地方各说一遍。 -->
      <el-alert v-if="modelError" :title="modelError" type="error" show-icon :closable="false" class="block-gap" />
      <div class="model-filterbar">
        <label>模型公司<el-select v-model="modelFilters.company" clearable placeholder="全部" aria-label="模型公司" style="width:150px"><el-option v-for="company in modelCompanies" :key="company" :label="company" :value="company" /></el-select></label>
        <label>模型类型<el-select v-model="modelFilters.modelType" clearable placeholder="全部" aria-label="模型类型" style="width:130px"><el-option v-for="(name, key) in modelTypeLabels" :key="key" :label="name" :value="key" /></el-select></label>
        <el-input
          v-model="modelFilters.keyword"
          clearable
          aria-label="搜索模型名称 / 官方 ID"
          placeholder="搜索模型名称 / 官方 ID"
          style="width:230px"
        />
        <el-button @click="resetModelFilters">重置</el-button>
        <span v-if="modelRows.length" class="hint">共 {{ filteredModelRows.length }} / {{ modelRows.length }} 条</span>
      </div>
      <!-- 客户模型开通申请（2026-12-07 恢复，对齐原型 opCustomerForm）：
           销售勾模型提交 → 领导逐模型批准/调整办理人 → 审批后启动流程。
           原型里没有「确认开通」按钮；开通靠审批 + 技术配置 + 商务条件自动完成。 -->
      <section v-if="canQuoteApprove && openingApproval" v-loading="openingApprovalLoading" class="opening-card">
        <div class="opening-head">
          <h3>待审批：客户模型开通申请</h3>
          <span class="hint">逐模型给结论；被拒的模型不建流程、不建绑定。</span>
        </div>
        <el-table :data="openingApproval.rows" size="small" class="grid">
          <el-table-column label="模型" min-width="200">
            <template #default="{ row }">
              <div class="cell-main">{{ row.model_name }}</div>
              <div class="cell-sub">{{ row.official_id || "官方 ID 待补齐" }}</div>
            </template>
          </el-table-column>
          <el-table-column label="决定" width="220">
            <template #default="{ row }">
              <!-- 默认通过（绿色），点一下切不通过（红色），再点切回。
                   原先是两个 radio：默认就选中「通过」，点它没有任何变化，
                   审批人常以为没点上（2026-12-21 反馈）。 -->
              <el-tag
                :type="openingDecisions[row.id] === 'REJECTED' ? 'danger' : 'success'"
                effect="dark"
                class="decision-toggle"
                :aria-label="openingDecisions[row.id] === 'REJECTED' ? '不通过，点击改为通过' : '通过，点击改为不通过'"
                @click="toggleOpeningDecision(row.id)"
              >{{ openingDecisions[row.id] === "REJECTED" ? "不通过" : "通过" }}</el-tag>
              <span class="cell-sub decision-hint">点击切换</span>
            </template>
          </el-table-column>
        </el-table>
        <div class="opening-form">
          <label>处理意见<el-input v-model="openingNote" placeholder="必填，进审批摘要" /></label>
          <label>技术办理人<el-select v-model="openingOpsAssignee" clearable placeholder="有通过的模型时必填" style="width:180px">
            <el-option v-for="person in openingStaff" :key="person.id" :label="person.name" :value="person.id" /></el-select></label>
          <label>商务办理人<el-select v-model="openingBizAssignee" clearable placeholder="合同未归档时必填" style="width:180px">
            <el-option v-for="person in openingStaff" :key="person.id" :label="person.name" :value="person.id" /></el-select></label>
          <el-button type="primary" :loading="openingDecideBusy" @click="submitOpeningDecision">提交审批结论</el-button>
        </div>
        <el-alert v-if="openingDecideError" :title="openingDecideError" type="error" :closable="false" show-icon />
      </section>
      <section v-else-if="canEdit" class="opening-card">
        <div class="opening-head">
          <h3>客户模型开通申请</h3>
          <span class="hint">勾选本次要开通的模型后提交，领导逐模型审批通过才会启动开通流程。</span>
        </div>
        <div class="opening-form">
          <span class="hint">已勾选 {{ openingPicked.length }} 个待开通模型</span>
          <el-button type="primary" :disabled="!openingPicked.length" @click="openOpeningApply">提交开通申请</el-button>
        </div>
      </section>
      <!-- 需求 08：批量确认开通（只作用明确勾选的行）。
           未勾选时禁用；勾了但 can_confirm=false 的行会被跳过并在结果里说明。 -->
      <div class="batch-bar">
        <span class="hint">已选 {{ batchSelected.length }} 个模型</span>
        <el-button
          type="primary"
          :disabled="!batchSelected.some(row => row.can_confirm)"
          :loading="batchConfirmBusy"
          @click="batchConfirmOpen"
        >批量确认开通</el-button>
      </div>
      <el-table
        ref="modelTable"
        v-loading="modelLoading"
        :data="filteredModelRows"
        row-key="standard_model_id"
        class="grid"
        :row-class-name="({ row }: { row: CustomerModelServiceRow }) => row.service_state === '无可用来源' ? 'row-muted' : ''"
        :empty-text="modelEmptyText"
        @selection-change="(rows: CustomerModelServiceRow[]) => batchSelected = rows"
      >
        <el-table-column type="selection" width="44" :selectable="canBatchRow" reserve-selection />
        <!-- 展开区：该模型下的绑定明细 + 按状态机给出的动作（A2） -->
        <el-table-column type="expand">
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
                <el-table-column label="连通 · ms" width="100" align="right">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.test_connection_ms || "未记录" }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="RPS" width="90" align="right">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.test_rps || "未记录" }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="TPS" width="90" align="right">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.test_tps || "未记录" }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="输入缓存命中率" width="130" align="right">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.test_cache_hit_rate ? link.test_cache_hit_rate + "%" : "未记录" }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="生效时间" width="170">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <span class="mono">{{ link.activated_at ? formatDateTime(link.activated_at) : "—" }}</span>
                  </template>
                </el-table-column>
                <!-- 原型展开区有独立的「测试与报告」入口：报告是准入证据，不该只能从模型广场找。 -->
                <el-table-column label="测试与报告" width="110">
                  <template #default="{ row: link }: { row: CustomerLinkDetailDTO }">
                    <el-button size="small" link type="primary" @click="openResourceReports(row, link)">测试与报告</el-button>
                  </template>
                </el-table-column>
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
        <el-table-column label="模型 / 官方 ID" min-width="210" sortable :sort-by="sortByName">
          <template #default="{ row }">
            <div class="cell-main">
              {{ row.model_name || `标准模型 #${row.standard_model_id}` }}
              <!-- 需求 08：人工补录的绑定要能一眼看出来（它没走「技术办理 → 确认开通」这条链）。 -->
              <el-tag v-if="row.manual_entry" size="small" type="warning" disable-transitions class="manual-entry-tag">手工补录</el-tag>
            </div>
            <div class="cell-sub">{{ row.official_id || "官方 ID 待补齐" }}</div>
          </template>
        </el-table-column>
        <el-table-column label="模型公司" width="130" sortable :sort-by="sortByCompany">
          <template #default="{ row }">{{ row.company || "待补齐" }}</template>
        </el-table-column>
        <el-table-column label="模型类型" width="100" sortable :sort-by="sortByType">
          <template #default="{ row }">{{ modelTypeLabels[row.model_type] || "待补齐" }}</template>
        </el-table-column>
        <el-table-column label="上架平台" width="110" sortable :sort-by="sortByRegion">
          <template #default="{ row }">{{ row.region === "OVERSEAS" ? "海外" : row.region === "CN" ? "国内" : "—" }}</template>
        </el-table-column>
        <!-- 需求 08：报价系数列只放数字；「销售计费明细」独立成一列（原型把按钮嵌在系数格里，
             点错就是去看明细，点对才是看数字，两个意图混一个格子）。 -->
        <el-table-column label="客户报价系数" width="130" sortable :sort-by="sortByCoefficient">
          <template #default="{ row }">
            <!-- 需求 08：系数列**只放数字**（计费明细已独立成列，不再在这里放按钮）。 -->
            <span v-if="row.quote_coefficient" class="mono">{{ quoteCoefficientText(row.quote_coefficient) }}</span>
            <span v-else class="hint">待核对</span>
          </template>
        </el-table-column>
        <!-- 模型状态：开通到哪一步（待开通/已开通/已取消）。服务开关是另一个维度，
             混用会让「已取消」的模型仍显示「服务中」。 -->
        <el-table-column label="模型状态" width="120">
          <template #default="{ row }">
            <el-tag size="small" :type="onboardingStatusType(row.onboarding_status)">
              {{ onboardingStatusText(row.onboarding_status) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="销售计费明细" width="120">
          <template #default="{ row }">
            <!-- 有系数才谈得上明细；算不出来时显示「待核对」而不是 0（原型口径）。 -->
            <el-button v-if="row.quote_coefficient" link type="primary" size="small" @click="openSaleBasis(row)">明细</el-button>
            <span v-else class="hint">待核对</span>
          </template>
        </el-table-column>
        <!-- 客户报价系数＝对外倍率（12-page §188：实际对外价＝官方价×系数，三位小数向上取整）。
             采购系数是内部成本口径，不在这张客户视图里出现，避免「卖价买价混为一谈」。 -->
        <el-table-column label="操作" width="200" fixed="right">
          <template #default="{ row }">
            <!-- 文案对齐原型：这一列对「待开通」的行叫「确认开通」。
                 已取消的行不再给「确认开通」——本批次已收口，节点完成后再点必然报错，
                 按 04 §82「一份已接受报价允许先后多次部分模型申请」，应走新的申请。 -->
            <span v-if="row.onboarding_status === 'CANCELED'" class="hint">已取消，需重新申请</span>
            <template v-else>
              <!-- 2026-12-07：删掉「确认开通」——原型没有这个动作（cOpenModels 明确"无需二次开通确认"）。
                   现在开通走审批：勾模型 → 提交开通申请 → 领导批准 → 技术配置完成即自动写绑定/置已开通。 -->
              <!-- 取消办理：只给「已确认开通、还没真正开通」的行（PENDING）。已开通要走停用/下架。 -->
              <!-- 确认开通：技术办理完成配置的入口（原型就在这一列）。销售看不到（判定在 domain）。 -->
              <!-- 需求 08：两个按钮各自独立，判据用**服务端下发的 can_***（前端不按状态硬判）。
                   确认开通只作用本行；取消办理 ≠ 停用，状态不进入 DISABLED。 -->
              <el-button v-if="row.can_confirm" link type="primary" :loading="confirmRowBusy === row.onboarding_model_id" @click="confirmOpenRow(row)">确认开通</el-button>
              <el-button v-if="row.can_cancel" link type="danger" @click="openCancelModel(row)">取消办理</el-button>
              <!-- 需求 09：已接入 / 已停用的行可重新报价（can_reprice 由服务端算）。
                   有进行中改价时按钮置灰，悬停说明原因——直接隐藏会让人以为功能没了。 -->
              <el-tooltip
                v-if="row.can_reprice || row.has_pending_reprice"
                :content="row.has_pending_reprice ? '该模型已有进行中的改价审批，完成后才能再次报价' : '带入客户/模型/平台到报价编辑器（来源仍需自己选）'"
                placement="top"
              >
                <span>
                  <el-button
                    link type="primary"
                    :disabled="!row.can_reprice"
                    :loading="repriceBusyModel === row.standard_model_id"
                    @click="startReprice(row)"
                  >重新报价</el-button>
                </span>
              </el-tooltip>
              <!-- 停用 / 恢复模型：原型 v0.2.3 就在这一列（b7Form）。
                   显示条件严格照原型：已接入 → 停用模型；已禁用且上游资源可用 → 恢复模型；
                   待开通 / 已取消 / 来源已下架待处理 都不给入口。
                   087ae5f 曾以"不属于接入办理"为由移除，用户要求按原型恢复。 -->
              <el-button v-if="canDisableRow(row)" link type="danger" @click="openRowService(row, 'disable')">停用模型</el-button>
              <el-button v-if="canRestoreRow(row)" link type="primary" @click="openRowService(row, 'restore')">恢复模型</el-button>
              <span v-if="operationHint(row)" class="hint">{{ operationHint(row) }}</span>
            </template>
          </template>
        </el-table-column>
      </el-table>
    </template>

    <!-- ============ Tab 2 · 档案与办理（deeplink 落点） ============ -->
    <template v-if="activeTab === 'onboarding'">
      <el-alert v-if="flowError" :title="flowError" type="error" show-icon :closable="false" class="block-gap" />

      <div class="card">
        <div class="card-head">
          <div class="card-head-left"><h3 class="card-title">主体资料</h3></div>
          <div class="card-head-right">
            <el-button v-if="isSuperAdmin && profile" size="small" @click="openOwnerDialog">
              {{ profile.owner_sales_operator_id ? "更换责任人" : "指定责任人" }}
            </el-button>
            <el-button v-if="canEdit && profile" type="primary" plain size="small" @click="openProfileForm">维护主体资料</el-button>
          </div>
        </div>
        <el-descriptions v-if="profile" :column="3" border size="small">
          <el-descriptions-item label="客户名称">{{ profile.legal_name }}</el-descriptions-item>
          <el-descriptions-item label="内部备注名">{{ profile.internal_remark || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="客户责任人">{{ profile.owner_sales_name || "未确定" }}</el-descriptions-item>
          <el-descriptions-item label="联系人">{{ profile.contact_name || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="联系人职务">{{ profile.contact_title || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="联系电话">{{ profile.contact_phone || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="联系邮箱">{{ profile.contact_email || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="注册国家或地区">{{ registrationCountryLabel(profile.registration_country) }}</el-descriptions-item>
          <el-descriptions-item label="主体分类">
            <el-tag v-if="profile.subject_attribute" size="small" :type="profile.subject_attribute === 'OVERSEAS' ? 'warning' : 'success'">{{ profile.subject_attribute === 'OVERSEAS' ? '海外主体' : '国内主体' }}</el-tag>
            <el-tag v-else size="small" type="info" effect="plain">待核对</el-tag>
          </el-descriptions-item>
          <el-descriptions-item label="企业默认结算币种">{{ profile.settlement_currency || "待核对" }}</el-descriptions-item>
          <el-descriptions-item label="税率">{{ profile.tax_rate ? formatSupplierTaxRate(profile.tax_rate) : "待核对" }}</el-descriptions-item>
          <el-descriptions-item label="网关用户名">{{ profile.gateway_username || "未填写" }}</el-descriptions-item>
          <el-descriptions-item label="备注">{{ profile.remark || "未填写" }}</el-descriptions-item>
        </el-descriptions>
        <div v-else class="hint">加载客户档案后显示主体资料。</div>
      </div>

      <div class="card">
        <SubjectPlatformAccountsCard
          v-if="profile"
          subject-type="CUSTOMER"
          :subject-id="customerId"
          :can-manage="canEdit"
        />
        <div v-else class="hint">加载客户档案后显示生产平台关联。</div>
      </div>

      <div class="card">
        <div class="card-head">
          <div class="card-head-left">
            <h3 class="card-title">合同与授信</h3>
            <span class="hint">独立办理线：合同／授信与模型接入互不阻塞，各自推进。</span>
          </div>
        </div>
        <F12SubjectPanel
          v-if="profile"
          subject-type="CUSTOMER"
          :subject-id="customerId"
          :can-manage="canManageF12"
          @changed="loadProfile"
        />
        <div v-else class="hint">加载客户档案后显示合同与授信记录。</div>
      </div>

      <div class="card">
        <div class="card-head">
          <div class="card-head-left">
            <h3 class="card-title">开通流程（模型接入）</h3>
            <el-tag v-if="flow" size="small" :type="flow.status === 'COMPLETED' ? 'success' : 'warning'">
              {{ flow.status === "COMPLETED" ? "已完成" : "办理中" }}
            </el-tag>
            <span class="hint">按模型逐条办理，不等待合同／授信完成。</span>
          </div>
          <div class="card-head-right">
            <!-- 审批通过已经派了办理待办（合同与授信 / 客户模型开通）时，流程应该由系统补出来；
                 让商务自己去「发起开通」还得先选供应来源，那不是他的活。 -->
            <el-button v-if="canEdit && flowMissing" type="primary" :loading="ensuringFlow" @click="ensureFlow">按审批补建流程</el-button>
            <el-button v-if="canEdit && flowMissing" link type="primary" @click="openStart">手工发起开通</el-button>
          </div>
        </div>

        <div v-loading="flowLoading">
          <el-empty v-if="flowMissing" description="尚未发起开通" :image-size="64" />
          <template v-else-if="flow">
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
                  <div class="note">{{ row.note || "—" }}</div>
                </template>
              </el-table-column>
              <el-table-column label="操作" width="100" fixed="right">
                <template #default="{ row }">
                  <!-- 合同与授信走专门弹窗（上传合同/授信资料 + 确认），其余节点仍是"完成节点" -->
                  <el-button
                    v-if="canEdit && row.key === 'CONTRACT' && row.status === 'IN_PROGRESS'"
                    link
                    type="primary"
                    @click="openContract(row)"
                  >办理</el-button>
                  <el-button
                    v-else-if="canEdit && row.status === 'IN_PROGRESS'"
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
                    <el-tag size="small" type="success">已开通</el-tag>
                  </template>
                </el-table-column>
              </el-table>
            </div>
          </template>
        </div>
      </div>
    </template>

    <!-- ============ Tab 3 · 该客户报价（只读） ============ -->
    <template v-if="activeTab === 'quotes'">
      <div class="card">
        <div class="card-head">
          <div class="card-head-left"><h3 class="card-title">该客户报价</h3></div>
          <div class="card-head-right">
            <el-button type="primary" @click="canQuoteEdit ? newQuote() : ElMessage.warning('当前账号没有客户报价编辑权限，无法新建报价。')">新建报价</el-button>
          </div>
        </div>
        <el-alert v-if="quoteError" :title="quoteError" type="error" show-icon :closable="false" class="block-gap" />
        <el-table v-loading="quoteLoading" :data="quoteRows" size="small" class="grid" row-key="id" empty-text="该客户还没有报价">
          <!-- 需求 07：对外身份是「报价单号」，不再用内部 id + 版本号。 -->
          <el-table-column label="报价单号" width="180">
            <template #default="{ row }">
              <span v-if="row.quote_no" class="mono">{{ row.quote_no }}</span>
              <span v-else class="hint">草稿（未导出）</span>
            </template>
          </el-table-column>
          <el-table-column label="类型" width="130">
            <template #default="{ row }">{{ quoteTypeText(row.quote_type) }}</template>
          </el-table-column>
          <!-- 原型口径「导出即定稿」：报价单不再有审批状态，只显示版本与最后导出时间 -->
          <el-table-column label="最后导出时间" width="180">
            <template #default="{ row }">
              <span v-if="row.exported_at">{{ formatDateTime(row.exported_at) }}</span>
              <span v-else class="hint">未导出</span>
            </template>
          </el-table-column>
          <el-table-column label="价目表版本" width="110" align="right">
            <template #default="{ row }"><span class="mono">{{ row.price_book_version }}</span></template>
          </el-table-column>
          <el-table-column label="有效期至" width="180">
            <template #default="{ row }">{{ row.valid_until ? formatDateTime(row.valid_until) : "—" }}</template>
          </el-table-column>
          <el-table-column label="项数" width="90" align="right">
            <template #default="{ row }"><span class="mono">{{ row.item_count }}</span></template>
          </el-table-column>
          <el-table-column label="操作人" width="130" prop="owner_name" />
          <el-table-column label="创建时间" min-width="180">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <!-- 需求 07：草稿可继续编辑；已定稿的单内容不可变，只能下载。 -->
          <el-table-column label="操作" width="150" fixed="right">
            <template #default="{ row }">
              <el-button v-if="!row.quote_no" link type="primary" @click="editQuote(row)">继续编辑</el-button>
              <el-button v-else link type="primary" @click="downloadQuote(row)">下载</el-button>
            </template>
          </el-table-column>
        </el-table>
        <div class="hint foot">报价编辑器在「客户管理 → 客户报价单」，这里点「新建报价」会带着本客户跳过去。</div>

        <!-- 特价审批（破线）：与上面的报价审批不是同一件事，单独一块 -->
        <div class="card-head sub-block">
          <div class="card-head-left">
            <h3 class="card-title">特价审批（破线）</h3>
            <span class="hint">破线报价走 change_request[SPECIAL_PRICE]，两步：定价运营 → 财务</span>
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

    <!-- 销售计费明细（原型 d2OpenCustomerPrice，第一期：倍率 + 价格表，计价基准用官方计费占位） -->
    <el-dialog v-model="saleBasisVisible" :title="`客户销售计费明细 · ${saleBasisData?.model_name || saleBasisRow?.model_name || ''}`" width="min(880px, 96vw)">
      <div v-loading="saleBasisLoading">
        <el-alert v-if="saleBasisError" :title="saleBasisError" type="error" show-icon :closable="false" />
        <template v-else-if="saleBasisData">
          <el-alert v-if="!saleBasisData.available" type="info" show-icon :closable="false"
            :title="`这个模型暂时没有可展示的销售计费依据${saleBasisData.reason ? `（${saleBasisData.reason}）` : ''}`" />
          <template v-else>
            <h4 class="detail-title">当前销售倍率</h4>
            <p class="sale-coefficient">{{ quoteCoefficientText(saleBasisData.coefficient) }}</p>
            <p class="hint">
              来自报价单 #{{ saleBasisData.quote_id }} V{{ saleBasisData.quote_version_no }}<span v-if="saleBasisData.quote_exported_at">（已导出 {{ formatDateTime(saleBasisData.quote_exported_at) }}）</span>
              ｜{{ saleBasisData.price_source === "QUOTE_FROZEN" ? "单价为报价时冻结值" : "单价取标准模型当前官方计费（该报价单没有逐项明细）" }}
            </p>

            <h4 class="detail-title">计价依据</h4>
            <p class="hint">
              {{ saleBasisData.basis_note }}<template v-if="saleBasisData.checked_at">｜官方资料核验日期 {{ saleBasisData.checked_at }}</template>
              <span v-if="saleBasisData.currency">｜币种 {{ saleBasisData.currency }}</span>
            </p>
            <p v-if="saleBasisData.sources.length" class="sale-sources">
              <a v-for="(source, index) in saleBasisData.sources" :key="source.url" :href="source.url" target="_blank" rel="noopener noreferrer">{{ source.label || `官方来源${index + 1}` }} ↗</a>
            </p>
            <p v-else class="hint">官方来源尚未采集</p>

            <h4 class="detail-title">价格表</h4>
            <el-table :data="saleBasisData.items" size="small" row-key="usage_key" empty-text="没有可展示的计费项">
              <el-table-column label="计费项目" min-width="150"><template #default="{ row }">{{ row.label || "—" }}</template></el-table-column>
              <el-table-column label="Usage Key" min-width="200"><template #default="{ row }"><span class="mono">{{ row.usage_key }}</span></template></el-table-column>
              <el-table-column label="计量/计价基数" width="150"><template #default="{ row }">{{ row.measure || "—" }}</template></el-table-column>
              <el-table-column label="币种" width="80"><template #default="{ row }">{{ row.currency || "—" }}</template></el-table-column>
              <el-table-column label="适用规则" min-width="160"><template #default="{ row }">{{ row.condition || "—" }}</template></el-table-column>
              <el-table-column label="单价" width="130" align="right"><template #default="{ row }"><span class="mono">{{ row.unit_price }}</span></template></el-table-column>
            </el-table>
          </template>
        </template>
      </div>
    </el-dialog>

    <!-- 取消办理（只针对还没开通的模型，15-ux §79） -->
    <el-dialog v-model="cancelModelVisible" title="取消办理" width="min(560px, 94vw)" :close-on-click-modal="false">
      <p class="hint">
        模型：{{ cancelModelRow?.model_name || `标准模型 #${cancelModelRow?.standard_model_id ?? ""}` }}
        · 当前状态：待开通。取消后本次不再开通该模型，需重新申请才可再次接入。
      </p>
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
        <el-form-item>
          <el-checkbox v-model="cancelModelProductionConfirmed" aria-label="已确认生产平台停用或已清理">
            已确认生产平台停用或已清理
          </el-checkbox>
          <div class="hint">
            取消办理不会改动生产平台。系统没有生产平台的状态数据，无法替你校验，
            所以必须由人确认：该资源在生产平台已停用或已清理，否则会留下"内部已取消、外部还在跑"的账单风险。
          </div>
        </el-form-item>
      </el-form>
      <el-alert v-if="cancelModelError" :title="cancelModelError" type="error" :closable="false" />
      <template #footer>
        <el-button :disabled="cancelModelSubmitting" @click="cancelModelVisible = false">关闭</el-button>
        <el-button type="danger" :loading="cancelModelSubmitting" @click="submitCancelModel">确认取消办理</el-button>
      </template>
    </el-dialog>

    <!-- 批量禁用 / 启用（原型「禁用 / 启用」） -->
    <el-dialog v-model="batchServiceVisible" :title="`批量${BATCH_SERVICE_SPEC[batchServiceKind].label}客户模型`" width="min(680px, 94vw)" :close-on-click-modal="false">
      <p class="hint">
        客户：{{ profile?.legal_name || "—" }} · 本次 {{ batchServiceItems.length }} 个来源。
        每个来源独立登记，中途失败只影响该条，已成功项保留。
      </p>
      <el-alert v-if="batchServiceSkipped.length" type="warning" :closable="false" show-icon class="block-gap"
        :title="`以下模型已跳过（当前状态不可${BATCH_SERVICE_SPEC[batchServiceKind].label}）：${batchServiceSkipped.join('、')}`" />
      <el-table :data="batchServiceItems" size="small" class="grid">
        <el-table-column prop="model" label="模型" min-width="180" />
        <el-table-column prop="state" label="当前状态" width="120" />
        <el-table-column label="登记动作" width="110">
          <template #default>{{ BATCH_SERVICE_SPEC[batchServiceKind].label }}</template>
        </el-table-column>
      </el-table>
      <el-form label-position="top" class="batch-form">
        <el-form-item label="原因 / 依据（必填）">
          <el-input v-model="batchServiceReason" type="textarea" :rows="2" maxlength="200" aria-label="批量操作原因" placeholder="请先在外部平台完成对应操作，再在此登记；原因会写入审计" />
        </el-form-item>
      </el-form>
      <el-checkbox v-model="batchServiceConfirmed">确认上述 {{ batchServiceItems.length }} 个来源的生产平台操作均已实际完成</el-checkbox>
      <el-alert v-if="batchServiceError" :title="batchServiceError" type="error" :closable="false" class="block-gap" />
      <template #footer>
        <el-button :disabled="batchServiceBusy" @click="batchServiceVisible = false">关闭</el-button>
        <el-button type="primary" :loading="batchServiceBusy" @click="submitBatchService">逐项提交登记</el-button>
      </template>
    </el-dialog>

    <!-- 批量登记结果 -->
    <el-dialog v-model="batchResultVisible" title="批量登记结果" width="min(680px, 94vw)">
      <el-table :data="batchResults" size="small" class="grid">
        <el-table-column prop="model" label="模型" min-width="180" />
        <el-table-column label="结果" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="row.result === '失败' ? 'danger' : 'success'">{{ row.result }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="detail" label="说明" min-width="240" />
      </el-table>
      <template #footer><el-button type="primary" @click="batchResultVisible = false">知道了</el-button></template>
    </el-dialog>

    <!-- 主体资料维护 -->
    <el-dialog v-model="profileFormOpen" title="维护主体资料" width="min(620px, 94vw)" :close-on-click-modal="false">
      <el-form label-position="top" :disabled="profileSaving">
        <el-form-item label="内部备注名"><el-input v-model="profileForm.internalRemark" maxlength="128" clearable aria-label="内部备注名" placeholder="选填，仅内部查找与区分使用，可清空" /></el-form-item>
        <el-form-item label="联系人"><el-input v-model="profileForm.contact" maxlength="64" aria-label="联系人" placeholder="客户侧对接人" /></el-form-item>
        <el-form-item label="联系人职务"><el-input v-model="profileForm.contactTitle" maxlength="64" aria-label="联系人职务" placeholder="选填，例如技术负责人 / 商务经理" /></el-form-item>
        <el-form-item label="联系电话"><el-input v-model="profileForm.contactPhone" maxlength="32" aria-label="联系电话" placeholder="选填，客户联系人手机号或座机" /></el-form-item>
        <el-form-item label="联系邮箱"><el-input v-model="profileForm.contactEmail" maxlength="128" aria-label="联系邮箱" placeholder="选填，客户联系人邮箱" /></el-form-item>
        <SubjectRegistrationFields v-model="profileForm.registrationCountry" />
        <el-form-item label="网关用户名"><el-input v-model="profileForm.gateway" maxlength="128" aria-label="网关用户名" placeholder="客户调用侧账号" /></el-form-item>
        <el-form-item label="备注"><el-input v-model="profileForm.remark" type="textarea" :rows="3" maxlength="500" show-word-limit aria-label="备注" /></el-form-item>
        <el-form-item label="操作说明 *"><el-input v-model="profileForm.reason" maxlength="200" aria-label="操作说明" placeholder="说明本次资料调整原因（落审计）" /></el-form-item>
      </el-form>
      <el-alert v-if="profileFormError" :title="profileFormError" type="error" :closable="false" />
      <template #footer>
        <el-button :disabled="profileSaving" @click="profileFormOpen = false">取消</el-button>
        <el-button type="primary" :loading="profileSaving" @click="saveProfile">保存主体资料</el-button>
      </template>
    </el-dialog>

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

    <!-- 发起开通弹窗（表单与向导 Step2 共用） -->
    <el-dialog
      v-model="startVisible"
      :title="pendingFlowId ? '配置资源（逐模型选来源）' : '发起客户开通'"
      width="min(980px, 96vw)"
      :close-on-click-modal="false"
    >
      <CustomerOnboardingStartForm
        :customer-id="customerId"
        :region="profile?.region || 'CN'"
        :preset-models="pendingPresetModels"
        :flow-id="pendingFlowId ?? undefined"
        @started="onStarted"
      />
    </el-dialog>

    <!-- 合同与授信办理弹窗（原型：上传合同/授信资料 + 说明 + 确认商务完成） -->
    <CustomerContractDialog
      v-model:visible="contractVisible"
      :customer-id="customerId"
      :customer-name="profile?.legal_name || ''"
      :flow-id="flow?.id"
      :node-id="contractNodeId"
      :nodes="flow?.nodes ?? []"
      :models="modelRows"
      :currency="derivedCurrency"
      :can-manage="canEdit"
      @completed="onContractCompleted"
    />

    <!-- 客户模型开通申请（原型 opCustomerForm 文案） -->
    <el-dialog v-model="openingApplyVisible" :title="`客户模型开通申请 · ${profile?.legal_name || ''}`" width="min(560px, 94vw)" :close-on-click-modal="false">
      <p class="hint">申请人／销售：{{ session.user?.name || "当前账号" }}。领导确认或调整下一节点办理人，审批后启动流程。</p>
      <el-table :data="openingPicked" size="small" class="grid">
        <el-table-column label="本次要开通的模型" min-width="200">
          <template #default="{ row }">
            <div class="cell-main">{{ row.model_name }}</div>
            <div class="cell-sub">{{ row.official_id || "官方 ID 待补齐" }}</div>
          </template>
        </el-table-column>
        <el-table-column label="上架平台" width="100">
          <template #default="{ row }">{{ row.region === "OVERSEAS" ? "海外" : "国内" }}</template>
        </el-table-column>
      </el-table>
      <el-alert v-if="openingApplyError" :title="openingApplyError" type="error" :closable="false" show-icon class="block-gap" />
      <template #footer>
        <el-button :disabled="openingApplySubmitting" @click="openingApplyVisible = false">取消</el-button>
        <el-button type="primary" :loading="openingApplySubmitting" @click="submitOpeningApply">提交开通申请</el-button>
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
    <el-dialog v-model="logDetail" :title="logDetail ? (logDetail.action_label || logDetail.action) : '操作详情'" width="min(760px, 96vw)">
      <template v-if="logDetail">
        <el-descriptions :column="2" border>
          <el-descriptions-item label="时间">{{ formatDateTime(logDetail.created_at) }}</el-descriptions-item>
          <el-descriptions-item label="操作人">{{ logDetail.operator_name || "—" }}</el-descriptions-item>
          <el-descriptions-item label="动作码">{{ logDetail.action }}</el-descriptions-item>
          <el-descriptions-item label="对象">{{ logDetail.entity_type }} #{{ logDetail.entity_id }}</el-descriptions-item>
          <el-descriptions-item label="请求号">{{ logDetail.request_id || "—" }}</el-descriptions-item>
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

    <!-- 测试与报告：复用模型广场那份面板，同一份证据链 -->
    <el-dialog
      v-model="reportsVisible"
      :title="`${reportsTarget?.row.model_name || '模型'} · 资源 #${reportsTarget?.link.resource_id ?? ''}`"
      width="min(1120px, 96vw)"
      append-to-body
    >
      <p v-if="reportsTarget" class="hint">
        {{ reportsTarget.link.supplier_name || "来源待核对" }} · 资源 #{{ reportsTarget.link.resource_id }} · 每次测试单独留档
      </p>
      <ResourceReportsPanel
        v-if="reportsVisible && reportsTarget"
        :key="reportsTarget.link.resource_id"
        :resource-i-d="String(reportsTarget.link.resource_id)"
        :model-name="reportsTarget.row.model_name"
      />
      <template #footer><el-button @click="reportsVisible = false">关闭</el-button></template>
    </el-dialog>

    <!-- 移交客户（共用弹窗） -->
    <CustomerTransferDialog
      v-model:visible="transferVisible"
      :customer-id="customerId"
      :customer-name="profile?.legal_name || ''"
      :owner-name="profile?.owner_sales_name || ''"
      @transferred="loadProfile"
    />
  </section>
</template>

<style scoped>
.detail-page { padding: 18px 22px 32px; }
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
.opening-card { margin: 10px 0 14px; padding: 12px 14px; border: 1px solid var(--app-border); border-radius: 8px; }
.opening-head { display: flex; align-items: baseline; gap: 10px; margin-bottom: 8px; }
.opening-head h3 { margin: 0; font-size: 15px; }
.opening-form { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-top: 10px; }
.opening-form label { display: flex; align-items: center; gap: 6px; font-size: 13px; }

/* 需求 08：「手工补录」角标——贴在模型名右侧，不换行挤掉官方 ID。 */
.manual-entry-tag{margin-left:6px;vertical-align:middle}
/* 审批决定：整块可点，鼠标手型，避免"点了没反应"的误解。 */
.decision-toggle{cursor:pointer;user-select:none}
.decision-hint{margin-left:8px;font-size:12px}
</style>
