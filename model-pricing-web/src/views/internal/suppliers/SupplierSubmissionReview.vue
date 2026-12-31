<script setup lang="ts">
/**
 * 供应商申报审批页（原型：工作台待办 → 供应商管理 / {供应商} / 申报与审批记录 / {类型}申请）。
 *
 * 为什么从弹窗改成整页：
 *  - 原型的审批是在一张独立页上做的，单子大时可以筛选（模型公司 / 模型类型 / 关键词）、
 *    可以把逐模型结论摆开看；弹窗里这两件事都做不了；
 *  - 待办点进来时能看清「这是谁的哪一单」，审批完还能回到同一个供应商的记录页。
 *
 * 权限由后端 `can_approve` 决定（当前审批人资格 + 单据仍是 PENDING_APPROVAL），
 * 前端只按它切换「可勾选」与「只读」两种形态，不自己推角色。
 */
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { canViewRowReports, submissionFlowsApi, type SubmissionFlowView, type SubmissionReviewDecision } from "../../../api/submissionFlows";
import { workbenchApi, type WorkbenchPersonDTO } from "../../../modules/workbench/api/workbench";
import { modelTypeLabels } from "../../../api/standardModels.contract";
import { resourcesApi } from "../../../api/resources";
import { resourceCacheDisplay, resourceMetricDisplay, resourceRegionLabels, resourceStateLabels } from "../../../api/resources.contract";
import type { ResourceRow } from "../../../api/resources.types";
import { formatDateTime } from "../../../domain/date";
import SubmissionConfigCard from "../../../components/SubmissionConfigCard.vue";
import SubmissionRowReports from "../resources/SubmissionRowReports.vue";
import SupplierPerformanceReports from "../../../components/SupplierPerformanceReports.vue";
import { submissionReportPath } from "../../../api/supplierPerformanceReports";

const route = useRoute();
const router = useRouter();
const submissionID = computed(() => String(route.params.submissionId || ""));

// 手工登记测试结果（临时通道）：测试平台未接入前，先把业务流跑通。
const manualTestOpen = ref(false);
const manualTestRow = ref<SubmissionFlowView["rows"][number]>();
const manualTestSaving = ref(false);
const manualTestError = ref("");
const manualTestForm = ref({ category: "BOTH", connection_ms: "", rps: "", tps: "", verdict: "pass", note: "测试平台未接入，按线下实测结果登记" });
function openManualTest(row: SubmissionFlowView["rows"][number]) {
  manualTestRow.value = row; manualTestError.value = "";
  manualTestForm.value = { category: "BOTH", connection_ms: "", rps: "", tps: "", verdict: "pass", note: "测试平台未接入，按线下实测结果登记" };
  manualTestOpen.value = true;
}
async function submitManualTest() {
  const row = manualTestRow.value;
  if (!row || manualTestSaving.value) return;
  manualTestSaving.value = true; manualTestError.value = "";
  try {
    await submissionFlowsApi.recordManualTest(String(row.id), { ...manualTestForm.value });
    ElMessage.success("已登记测试结果（模拟）。可以继续提交审批");
    manualTestOpen.value = false;
    await load();
  } catch (value) {
    manualTestError.value = value instanceof Error ? value.message : "登记失败，请重试。";
  } finally { manualTestSaving.value = false; }
}

// 上下架申请的「登记完成」：办理人在这里确认外部平台已操作，并留依据。
const stateChangeOpen = ref(false);
const stateChangeReason = ref("");
const stateChangeNote = ref("");
const stateChangeBusy = ref(false);
const stateChangeError = ref("");
const canCompleteStateChange = computed(() =>
  isStateChange.value && view.value?.status === "PROCESSING" && Boolean(view.value?.can_handle));
function openStateChange() {
  stateChangeReason.value = "";
  stateChangeNote.value = "";
  stateChangeError.value = "";
  stateChangeOpen.value = true;
}
async function submitStateChange() {
  const current = view.value;
  if (!current || stateChangeBusy.value) return;
  stateChangeBusy.value = true;
  stateChangeError.value = "";
  try {
    const receipt = await submissionFlowsApi.completeStateChange(current, stateChangeReason.value, stateChangeNote.value, crypto.randomUUID());
    ElMessage.success(receipt.status === "COMPLETED" ? "本批已全部登记完成。" : `已登记 ${receipt.handled} 条，剩余资源仍在办理中。`);
    stateChangeOpen.value = false;
    await load();
  } catch (value) {
    stateChangeError.value = value instanceof Error ? value.message : "登记失败，请重试。";
  } finally {
    stateChangeBusy.value = false;
  }
}

const view = ref<SubmissionFlowView>();
const people = ref<WorkbenchPersonDTO[]>([]);
const loading = ref(false);
const error = ref("");
let active = true;
let controller: AbortController | undefined;

/** 逐模型勾选（原型：勾=通过，不勾=不通过）。默认全不勾，避免"没看就全放行"。 */
const picked = ref<Record<string, boolean>>({});
const modelDecisions = ref<Partial<Record<string, SubmissionReviewDecision>>>({});
const internalHandlingNote = ref("");
const publicRejectionReason = ref("");
const test = ref("");
const contract = ref("");
const reason = ref("");
const busy = ref(false);
/** 二次确认态：第一次点只亮确认条，再点才真正提交（与原型一致）。 */
const confirmed = ref(false);
let lifecycle = crypto.randomUUID();

const reportsRowID = ref<string>();
const reportsRow = computed(() => view.value?.rows.find(row => row.id === reportsRowID.value));
const reportsVisible = ref(false);

const filters = ref({ company: "", modelType: "", keyword: "" });
const companies = computed(() => [...new Set((view.value?.rows ?? []).map(row => row.company).filter(Boolean))].sort((a, b) => String(a).localeCompare(String(b), "zh-CN")));
const filteredRows = computed(() => {
  const keyword = filters.value.keyword.trim().toLowerCase();
  return (view.value?.rows ?? []).filter(row => {
    if (filters.value.company && row.company !== filters.value.company) return false;
    if (filters.value.modelType && row.model_type !== filters.value.modelType) return false;
    if (!keyword) return true;
    return [row.model_name, row.interface_model_id].some(value => Boolean(value) && String(value).toLowerCase().includes(keyword));
  });
});
function resetFilters() { filters.value = { company: "", modelType: "", keyword: "" }; }

const kindLabel = computed(() => ({ MODEL_NEW: "模型新增", PRICE_CHANGE: "价格变更", OFFLINE: "下架", ONLINE: "上架" } as Record<string, string>)[view.value?.kind || ""] || "模型新增");
/** 上下架申请：审批只决定「同意不同意」，真正改状态由办理人登记执行（现场已完成操作）。 */
const isStateChange = computed(() => view.value?.kind === "OFFLINE" || view.value?.kind === "ONLINE");
/**
 * 价格变更单只调整采购系数，模型其余信息（接口模型 ID、测试结论、接入状态）沿用既有资源；
 * 审批页因此要把「原系数 → 新系数」并排摆出来，指标与报告取的是那份既有数据。
 */
const isPriceChange = computed(() => view.value?.kind === "PRICE_CHANGE");
const statusLabels: Record<string, string> = {
  DRAFT: "草稿", PENDING_APPROVAL: "待审批", APPROVED: "已批准", REJECTED: "已驳回",
  PROCESSING: "办理中", COMPLETED: "已完成", WITHDRAWN: "已撤回",
};
const statusLabel = computed(() => statusLabels[view.value?.status || ""] || view.value?.status || "—");
const nodeNames: Record<string, string> = { CONFIG: "测试与资源配置", CONTRACT: "合同与授信" };
/**
 * 申报行的四项指标取「该资源最近一次实际测试」，不是「当前生效报告」。
 * 两者要分开说：压力测试没过时资源没有生效报告（不能准入），但确实测过、有实测值，
 * 审批人要看的正是这个数值 + 没过这个事实。
 */
function metricText(row: SubmissionFlowView["rows"][number], key: "connection_ms" | "rps" | "tps") {
  if (row.test_status === "NOT_TESTED") return "未测试";
  const value = row[key];
  return value ? String(value) : "未记录";
}
function cacheText(row: SubmissionFlowView["rows"][number]) {
  if (row.test_status === "NOT_TESTED") return "未测试";
  if (!row.cache_available) return "未提供";
  const rate = Number(row.cache_hit_rate);
  return Number.isFinite(rate) ? `${rate.toFixed(2)}%` : "未记录";
}
/**
 * 最近一次测试的结论行：给四列数值一个可读的上下文（悬停与按钮上都能看到）。
 * 只说连通性——压测平台对压力测试不返回通过/不通过（verdict 恒空），
 * 这部分在页面上不表达，只保留实测数值。
 */
function testConclusion(row: SubmissionFlowView["rows"][number]) {
  if (!row.resource_id) return "查看本次申报模型行的测试任务";
  if (row.test_status === "NOT_TESTED" || !row.test_status) return isPriceChange.value ? "该模型还没有既有测试报告" : "本轮还没有测试报告";
  const connectivity = row.connection_passed === true ? "连通性通过"
    : row.connection_passed === false ? "连通性未通过" : "连通性未判定";
  const when = row.tested_at ? formatDateTime(row.tested_at, "—", false) : "时间未记录";
  // 价格变更不重测，摆出来的是既有资源的既有报告——说清楚，免得读成"本次又测了一遍"。
  const scope = isPriceChange.value ? "既有资源最近一次测试" : "最近一次测试";
  return `${scope} ${when} · ${connectivity} · 共 ${row.report_count ?? 0} 份报告`;
}
const hasFailedTest = (row: SubmissionFlowView["rows"][number]) => row.test_status === "FAILED";
/** 有报告但连通性没有明确结论：不当通过，也不说不通过。 */
const isIncompleteTest = (row: SubmissionFlowView["rows"][number]) => row.test_status === "INCOMPLETE";
const nodeStates: Record<string, string> = { IN_PROGRESS: "办理中", WAITING_PREDECESSOR: "等待前序办理", COMPLETED: "已完成", CANCELED: "已取消" };

const approvedCount = computed(() => (view.value?.rows ?? []).filter(row => picked.value[row.id]).length);
const rejectedCount = computed(() => (view.value?.rows.length ?? 0) - approvedCount.value);
const isModelReview = computed(() => view.value?.kind === "MODEL_NEW");
const reviewRows = computed(() => (view.value?.rows ?? [])
  .filter(row => row.status !== "CANCELED" && row.status !== "REJECTED"));
const reviewApproved = computed(() => reviewRows.value.filter(row => modelDecisions.value[row.id] === "APPROVED").length);
const reviewRejected = computed(() => reviewRows.value.filter(row => modelDecisions.value[row.id] === "REJECTED").length);
const reviewPending = computed(() => reviewRows.value.length - reviewApproved.value - reviewRejected.value);
const needsBusinessHandler = computed(() => Boolean(view.value?.needs_contract ?? view.value?.first_model));

function hasReviewDecision(row: SubmissionFlowView["rows"][number]) {
  return row.status !== "CANCELED" && row.status !== "REJECTED";
}

async function load() {
  controller?.abort();
  const current = controller = new AbortController();
  loading.value = true;
  error.value = "";
  try {
    const [detail, staff] = await Promise.all([
      submissionFlowsApi.get(submissionID.value, false, current.signal),
      workbenchApi.people(),
    ]);
    if (!active || current.signal.aborted) return;
    view.value = detail;
    people.value = staff.filter(person => person.customer_handler === true);
    if (detail.can_approve) {
      // 已决策的行保持原结论，其余默认不勾。
      picked.value = Object.fromEntries(detail.rows.map(row => [row.id, row.decision === "APPROVED"]));
    }
  } catch (value) {
    if (!active || current.signal.aborted) return;
    error.value = value instanceof Error ? value.message : "申报详情加载失败，请重试。";
  } finally {
    if (active && !current.signal.aborted) loading.value = false;
  }
}

function toggle(rowID: string, checked: boolean) {
  picked.value = { ...picked.value, [rowID]: checked };
  confirmed.value = false;
}

function backToSupplier() {
  // 从「供应商报价 · 待审批」进来的，回到那张全局列表；从供应商详情进来的，回它的申报页签。
  if (route.query.from === "quote") { void router.push({ path: "/internal/suppliers", query: { tab: "quote" } }); return; }
  const supplierID = view.value?.supplier_id;
  if (!supplierID) { void router.push({ path: "/internal/workbench" }); return; }
  void router.push({ path: `/internal/suppliers/${supplierID}/models`, query: { tab: "quotes" } });
}

async function approve() {
  const detail = view.value;
  if (!detail || busy.value) return;
  if (approvedCount.value === 0) { ElMessage.warning("未勾选任何模型：整单驳回请用「驳回申报」。"); return; }
  if (!test.value) { ElMessage.warning("请选择「测试与资源配置」办理人。"); return; }
  if ((detail.needs_contract ?? detail.first_model) && !contract.value) { ElMessage.warning("该供应商首次开通合同与授信，需要指定办理人。"); return; }
  if (rejectedCount.value > 0 && !reason.value.trim()) { ElMessage.warning("有模型不通过时必须填写审批意见（说明不通过原因）。"); return; }
  if (!confirmed.value) { confirmed.value = true; return; }
  busy.value = true;
  try {
    await submissionFlowsApi.approve(detail, test.value, contract.value, reason.value, lifecycle, picked.value);
    lifecycle = crypto.randomUUID();
    ElMessage.success(
      rejectedCount.value > 0
        ? `审批已提交：通过 ${approvedCount.value} 个，不通过 ${rejectedCount.value} 个`
        : "审批通过，已分派办理任务",
    );
    backToSupplier();
  } catch (value) {
    error.value = value instanceof Error ? value.message : "审批失败，输入已保留，请刷新后核对。";
  } finally {
    busy.value = false;
  }
}

async function completeModelReview() {
  const detail = view.value;
  if (!detail?.can_approve || busy.value || !reviewRows.value.length || reviewPending.value) return;
  if (reviewApproved.value > 0) {
    if (!test.value) { ElMessage.warning("请选择接入运营。"); return; }
    if (needsBusinessHandler.value && !contract.value) { ElMessage.warning("请选择商务办理人。"); return; }
    if (!internalHandlingNote.value.trim()) { ElMessage.warning("请填写内部办理要求。"); return; }
  }
  if (reviewRejected.value > 0 && !publicRejectionReason.value.trim()) {
    ElMessage.warning("请填写对外不通过原因。");
    return;
  }
  busy.value = true;
  error.value = "";
  try {
    await submissionFlowsApi.completeModelReview(
      detail, modelDecisions.value,
      reviewApproved.value ? internalHandlingNote.value : "",
      reviewRejected.value ? publicRejectionReason.value : "",
      reviewApproved.value ? test.value : "",
      reviewApproved.value && needsBusinessHandler.value ? contract.value : "",
      lifecycle,
    );
    lifecycle = crypto.randomUUID();
    ElMessage.success(`审批已提交：通过 ${reviewApproved.value} 行，不通过 ${reviewRejected.value} 行`);
    backToSupplier();
  } catch (value) {
    error.value = value instanceof Error ? value.message : "审批失败，输入已保留，请刷新后核对。";
  } finally {
    busy.value = false;
  }
}

async function reject() {
  const detail = view.value;
  if (!detail || busy.value) return;
  if (!reason.value.trim()) { ElMessage.warning("整单驳回必须填写原因。"); return; }
  try {
    await ElMessageBox.confirm(`驳回后供应商可修改并重新提交，本次申报全部模型都不会进入办理。`, "驳回申报", {
      confirmButtonText: "确认驳回", cancelButtonText: "取消", type: "warning",
    });
  } catch { return; }
  busy.value = true;
  try {
    await submissionFlowsApi.reject(detail, reason.value, lifecycle);
    lifecycle = crypto.randomUUID();
    ElMessage.success("已驳回，供应商可修改后重新提交");
    backToSupplier();
  } catch (value) {
    error.value = value instanceof Error ? value.message : "驳回失败，原因已保留，请刷新核对。";
  } finally {
    busy.value = false;
  }
}

function openReports(row: SubmissionFlowView["rows"][number]) {
  if (!view.value || !canViewRowReports(view.value, row)) return;
  reportsRowID.value = row.id;
  reportsVisible.value = true;
}

function configConnectivity(row: SubmissionFlowView["rows"][number]) {
  const status = row.probe_status?.toUpperCase();
  if (status === "STALE") return { text: "已失效，需重新检测", type: "warning" as const };
  const note = row.connection_ms ? `${row.connection_ms} ms` : "";
  if (status === "PASS") return { text: "通过", type: "success" as const, note };
  if (status === "FAIL") return { text: "未通过", type: "danger" as const, note };
  if (row.connection_passed === true) return { text: "通过", type: "success" as const, note };
  if (row.connection_passed === false) return { text: "未通过", type: "danger" as const, note };
  return { text: "未测试", type: "info" as const };
}
// 原型「对比」：行内展开，列平台已接入的同标准模型来源（供应商 / 系数 / 指标），
// 仅供参照，不改变本次申报——所以不跳页、也不提供任何操作。
const compareTable = ref<{ toggleRowExpansion: (row: unknown, expanded?: boolean) => void }>();
const compareRowID = ref("");
const compareRows = ref<Record<string, ResourceRow[]>>({});
const compareLoading = ref<Record<string, boolean>>({});
const compareError = ref<Record<string, string>>({});
function toggleCompare(row: SubmissionFlowView["rows"][number]) {
  const table = compareTable.value;
  if (!table) return;
  if (compareRowID.value === row.id) { table.toggleRowExpansion(row, false); compareRowID.value = ""; return; }
  const previous = (view.value?.rows ?? []).find(item => item.id === compareRowID.value);
  if (previous) table.toggleRowExpansion(previous, false);
  compareRowID.value = row.id;
  table.toggleRowExpansion(row, true);
  if (!compareRows.value[row.id] && !compareLoading.value[row.id]) void loadCompare(row);
}
async function loadCompare(row: SubmissionFlowView["rows"][number]) {
  if (!view.value) return;
  compareLoading.value = { ...compareLoading.value, [row.id]: true };
  compareError.value = { ...compareError.value, [row.id]: "" };
  try {
    const rows = await resourcesApi.allRows({
      view: "flat", page: 1, size: 100, sort_by: "coefficient", order: "asc",
      standard_model_id: row.model_id, region: view.value.region, state: "ADMITTED",
    });
    compareRows.value = { ...compareRows.value, [row.id]: rows };
  } catch (value) {
    compareError.value = { ...compareError.value, [row.id]: value instanceof Error ? value.message : "来源对比加载失败" };
  } finally {
    compareLoading.value = { ...compareLoading.value, [row.id]: false };
  }
}
const compareMetric = (row: ResourceRow, key: "connection_ms" | "rps" | "tps") =>
  resourceMetricDisplay(row.test.metrics[key], row.test.status);
const compareCache = (row: ResourceRow) => resourceCacheDisplay(row.test.cache_stats, row.test.status);
function openResource(row: SubmissionFlowView["rows"][number]) {
  if (!row.resource_id || !view.value) return;
  void router.push({ path: `/internal/model-plaza/${row.resource_id}`, query: { region: view.value.region, tab: "operations" } });
}

watch(submissionID, () => {
  reportsVisible.value = false;
  reportsRowID.value = undefined;
  confirmed.value = false;
  reason.value = "";
  modelDecisions.value = {};
  internalHandlingNote.value = "";
  publicRejectionReason.value = "";
  test.value = "";
  contract.value = "";
  void load();
}, { immediate: true });
onBeforeUnmount(() => { active = false; controller?.abort(); });
</script>

<template>
  <section class="submission-review">
    <div class="review-head">
      <el-button text @click="backToSupplier">← 返回申报与审批记录</el-button>
      <div class="crumb">业务运营 / 供应商管理 / {{ view?.supplier_name || "—" }} / 申报与审批记录 / {{ kindLabel }}申请 · {{ submissionID }}</div>
    </div>

    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false"><el-button text @click="load">重新加载</el-button></el-alert>

    <div v-loading="loading">
      <template v-if="view">
        <header class="review-title">
          <div>
            <h1>{{ view.supplier_name }} · {{ kindLabel }}申请</h1>
            <p class="muted">{{ view.region === "OVERSEAS" ? "海外" : "国内" }} · {{ view.id }}</p>
          </div>
          <div class="title-tags">
            <el-tag size="small" :type="view.status === 'PENDING_APPROVAL' ? 'warning' : view.status === 'REJECTED' ? 'danger' : 'success'">{{ statusLabel }}</el-tag>
            <el-tag v-if="view.approval_result" size="small" type="info">{{ view.approval_result }}</el-tag>
          </div>
        </header>

        <div class="card">
          <div class="card-body meta">
            <span>供应商：<strong>{{ view.supplier_name }}</strong></span>
            <span>区域：{{ view.region === "OVERSEAS" ? "海外" : "国内" }}</span>
            <span>申请类型：{{ kindLabel }}</span>
            <span>申请编号：{{ view.id }}</span>
            <span>提交人：{{ view.submitter || "未记录" }}</span>
            <span>提交时间：{{ view.submitted_at ? formatDateTime(view.submitted_at) : "未记录" }}</span>
            <SupplierPerformanceReports v-if="view.kind === 'MODEL_NEW' && view.submitted_at" history :endpoint="submissionReportPath('internal', view.id)" />
            <span v-if="view.needs_contract ?? view.first_model">需同时办理测试与资源配置、合同与授信</span>
            <span v-else>该供应商已有合同与授信，本次只需办理测试与资源配置</span>
          </div>
        </div>

        <div class="card">
          <el-alert
            v-if="isPriceChange"
            class="price-change-note"
            type="info"
            :closable="false"
            title="价格变更只调整采购系数：模型其余信息（接口模型 ID、测试结论、接入状态）沿用现有资源，不重新测试、不改测试结果。下方指标与报告即该资源的既有数据。"
          />
          <div class="filterbar">
            <label>模型公司<el-select v-model="filters.company" clearable placeholder="全部" aria-label="模型公司" style="width:150px"><el-option v-for="company in companies" :key="company" :label="company" :value="company" /></el-select></label>
            <label>模型类型<el-select v-model="filters.modelType" clearable placeholder="全部" aria-label="模型类型" style="width:140px"><el-option v-for="(name, key) in modelTypeLabels" :key="key" :label="name" :value="key" /></el-select></label>
            <el-input v-model="filters.keyword" clearable aria-label="搜索模型名称 / 接口模型 ID" placeholder="搜索模型名称 / 接口模型 ID" style="width:240px" />
            <el-button @click="resetFilters">重置</el-button>
            <span class="muted">共 {{ filteredRows.length }} / {{ view.rows.length }} 个模型</span>
          </div>

          <el-table ref="compareTable" :data="filteredRows" size="small" row-key="id" empty-text="没有匹配的模型">
            <el-table-column type="expand" width="1" class-name="compare-expand">
              <template #default="{ row }">
                <div class="compare-panel">
                  <p class="muted">平台已接入的同一标准模型供应来源；仅供对比，不更改本次申报。</p>
                  <el-alert v-if="compareError[row.id]" :title="compareError[row.id]" type="error" :closable="false" class="block-gap" />
                  <el-table v-else v-loading="compareLoading[row.id]" :data="compareRows[row.id] || []" size="small" empty-text="该模型暂无可对比的已接入来源">
                    <el-table-column label="供应商" min-width="150"><template #default="{ row: source }">{{ source.supplier_name }}</template></el-table-column>
                    <el-table-column label="接口模型 ID" min-width="150"><template #default="{ row: source }">{{ source.supplier_model_id }}</template></el-table-column>
                    <el-table-column label="部署节点" width="100"><template #default="{ row: source }">{{ resourceRegionLabels[source.region] || source.region }}</template></el-table-column>
                    <el-table-column label="采购系数" width="100" align="right"><template #default="{ row: source }"><span class="mono">{{ source.coefficient }}</span></template></el-table-column>
                    <el-table-column label="连通 · ms" width="100" align="right"><template #default="{ row: source }"><span class="mono">{{ compareMetric(source, "connection_ms") }}</span></template></el-table-column>
                    <el-table-column label="RPS" width="90" align="right"><template #default="{ row: source }"><span class="mono">{{ compareMetric(source, "rps") }}</span></template></el-table-column>
                    <el-table-column label="TPS" width="90" align="right"><template #default="{ row: source }"><span class="mono">{{ compareMetric(source, "tps") }}</span></template></el-table-column>
                    <el-table-column label="缓存命中率" width="110" align="right"><template #default="{ row: source }"><span class="mono">{{ compareCache(source) }}</span></template></el-table-column>
                    <el-table-column label="状态" width="100"><template #default="{ row: source }">{{ resourceStateLabels[source.state] || source.state }}</template></el-table-column>
                  </el-table>
                </div>
              </template>
            </el-table-column>
            <el-table-column v-if="view.can_approve && !isModelReview" label="通过" width="60">
              <template #default="{ row }">
                <input type="checkbox" :checked="!!picked[row.id]" :aria-label="`通过模型 ${row.model_name}`" :disabled="busy" @change="toggle(row.id, ($event.target as HTMLInputElement).checked)">
              </template>
            </el-table-column>
            <el-table-column label="平台标准模型" min-width="150">
              <template #default="{ row }">
                <div class="cell-main">{{ row.model_name }}</div>
                <div class="cell-sub">{{ row.company || "—" }} · {{ modelTypeLabels[row.model_type] || "未分类" }}</div>
                <div v-if="isModelReview && row.submission_config?.resource_type" class="cell-sub">{{ row.submission_config.resource_type }}</div>
              </template>
            </el-table-column>
            <el-table-column label="供应商接口模型 ID" min-width="150"><template #default="{ row }">{{ row.interface_model_id }}</template></el-table-column>
            <!-- 价格变更的核心是「从多少改到多少」，两个数必须并排；新增单只有申报值。 -->
            <el-table-column v-if="isPriceChange" label="原采购系数" width="105" align="right">
              <template #default="{ row }"><span class="mono current-coefficient">{{ row.current_coefficient || "—" }}</span></template>
            </el-table-column>
            <el-table-column v-if="isPriceChange" label="申报采购系数" width="112" align="right">
              <template #default="{ row }"><span class="mono new-coefficient">{{ row.coefficient }}</span></template>
            </el-table-column>
            <el-table-column v-else label="采购系数" width="100" align="right"><template #default="{ row }"><span class="mono">{{ row.coefficient }}</span></template></el-table-column>
            <el-table-column label="连通耗时(ms)" width="105" align="right"><template #default="{ row }"><span class="mono">{{ metricText(row, "connection_ms") }}</span></template></el-table-column>
            <el-table-column label="RPS" width="90" align="right"><template #default="{ row }"><span class="mono">{{ metricText(row, "rps") }}</span></template></el-table-column>
            <el-table-column label="TPS" width="90" align="right"><template #default="{ row }"><span class="mono">{{ metricText(row, "tps") }}</span></template></el-table-column>
            <el-table-column label="输入缓存命中率" width="115" align="right"><template #default="{ row }"><span class="mono">{{ cacheText(row) }}</span></template></el-table-column>
            <el-table-column v-if="!isModelReview || !view.can_approve" label="审批结果" width="100">
              <template #default="{ row }">
                <el-tag v-if="row.decision === 'APPROVED'" size="small" type="success">通过</el-tag>
                <el-tag v-else-if="row.decision === 'REJECTED'" size="small" type="danger">不通过</el-tag>
                <el-tag v-else size="small" type="info">待审核</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="测试与报告" width="112">
              <template #default="{ row }">
                <template v-if="canViewRowReports(view, row)">
                  <el-tooltip :content="testConclusion(row)" placement="top">
                    <el-button link :type="hasFailedTest(row) || isIncompleteTest(row) ? 'warning' : 'primary'" @click="openReports(row)">测试与报告</el-button>
                  </el-tooltip>
                  <span v-if="hasFailedTest(row)" class="test-failed">未通过</span>
                  <span v-else-if="isIncompleteTest(row)" class="test-failed">未判定</span>
                </template>
                <span v-else class="muted">未接入</span>
              </template>
            </el-table-column>
            <el-table-column label="对比" width="90">
              <template #default="{ row }"><el-button link type="primary" @click="toggleCompare(row)">{{ compareRowID === row.id ? "收起对比" : "对比" }}</el-button></template>
            </el-table-column>
            <el-table-column v-if="view.kind === 'MODEL_NEW' && view.submitted_at" label="供应商性能报告" width="130">
              <template #default="{ row }"><SupplierPerformanceReports :endpoint="submissionReportPath('internal', view.id, row.id)" /></template>
            </el-table-column>
            <!-- 待审批时这列不出现（原型只有到「测试与报告 / 对比」为止）；
                 已审批的单子才给「去办理 / 查看资源」入口。 -->
            <el-table-column v-if="view.status !== 'PENDING_APPROVAL'" label="资源" width="104">
              <template #default="{ row }"><el-button v-if="row.resource_id" link type="primary" @click="openResource(row)">{{ view.can_handle && row.status !== 'CANCELED' ? "去办理" : "查看资源" }}</el-button><span v-else class="muted">{{ view.can_approve ? "批准后生成" : "未接入" }}</span></template>
            </el-table-column>
            <el-table-column v-if="isModelReview && view.can_approve" fixed="right" label="审批决定" width="146">
              <template #default="{ row }">
                <el-select v-if="hasReviewDecision(row)" v-model="modelDecisions[row.id]" size="small"
                  :aria-label="`审批决定 ${row.model_name} ${row.submission_config?.resource_type || ''}`"
                  placeholder="待选择" :disabled="busy">
                  <el-option label="通过" value="APPROVED" />
                  <el-option label="不通过" value="REJECTED" />
                </el-select>
                <span v-else class="muted">—</span>
              </template>
            </el-table-column>
          </el-table>
        </div>

        <div v-if="view.can_approve && isModelReview" class="card approval">
          <h2>审批及办理</h2>
          <p class="decision-summary">通过 {{ reviewApproved }} 行 · 不通过 {{ reviewRejected }} 行 · 待选择 {{ reviewPending }} 行</p>
          <el-form label-position="top" :disabled="busy">
            <el-form-item v-if="reviewApproved > 0" required label="内部办理要求">
              <el-input v-model="internalHandlingNote" type="textarea" :rows="3" maxlength="500" aria-label="内部办理要求" />
            </el-form-item>
            <el-form-item v-if="reviewRejected > 0" required label="对外不通过原因">
              <el-input v-model="publicRejectionReason" type="textarea" :rows="3" maxlength="500" aria-label="对外不通过原因" />
            </el-form-item>
            <div v-if="reviewApproved > 0" class="assign-row">
              <el-form-item required label="接入运营">
                <el-select v-model="test" placeholder="请选择接入运营" aria-label="接入运营" style="width:220px">
                  <el-option v-for="person in people" :key="person.id" :value="String(person.id)" :label="person.name" />
                </el-select>
              </el-form-item>
              <el-form-item v-if="needsBusinessHandler" required label="商务办理人">
                <el-select v-model="contract" placeholder="请选择商务办理人" aria-label="商务办理人" style="width:220px">
                  <el-option v-for="person in people" :key="person.id" :value="String(person.id)" :label="person.name" />
                </el-select>
              </el-form-item>
            </div>
          </el-form>
          <div class="actions">
            <el-button type="primary" :loading="busy" :disabled="reviewPending > 0 || !reviewRows.length"
              @click="completeModelReview">完成审批</el-button>
          </div>
        </div>
        <div v-else-if="view.can_approve" class="card approval">
          <h2>审批意见</h2>
          <p class="decision-summary">通过 {{ approvedCount }} 个 · 不通过 {{ rejectedCount }} 个 · 共 {{ view.rows.length }} 个。勾选为通过，未勾选为不通过。</p>
          <el-form label-position="top" :disabled="busy">
            <el-form-item label="审批意见（有模型不通过时必填）">
              <el-input v-model="reason" type="textarea" :rows="3" maxlength="500" aria-label="审批意见" placeholder="说明本次判断依据；不通过的模型要写清原因" @input="confirmed = false" />
            </el-form-item>
            <div class="assign-row">
              <el-form-item label="测试与资源配置办理人">
                <el-select v-model="test" placeholder="选择一个办理人" aria-label="测试与资源配置办理人" style="width:220px">
                  <el-option v-for="person in people" :key="person.id" :value="String(person.id)" :label="person.name" />
                </el-select>
              </el-form-item>
              <el-form-item v-if="view.needs_contract ?? view.first_model" label="合同与授信办理人">
                <el-select v-model="contract" placeholder="该供应商首次开通需指定" aria-label="合同与授信办理人" style="width:220px">
                  <el-option v-for="person in people" :key="person.id" :value="String(person.id)" :label="person.name" />
                </el-select>
              </el-form-item>
            </div>
          </el-form>
          <div v-if="confirmed" class="confirm-bar">
            确认提交：通过 {{ approvedCount }} 个，不通过 {{ rejectedCount }} 个；仅通过的模型进入接入办理。
          </div>
          <div class="actions">
            <el-button type="danger" plain :disabled="busy" @click="reject">驳回申报</el-button>
            <el-button type="primary" :loading="busy" :disabled="approvedCount === 0" @click="approve">{{ confirmed ? "确认提交审批" : "核对并提交审批" }}</el-button>
          </div>
        </div>

        <div v-else class="card approval readonly">
          <h2>审批结论</h2>
          <p class="muted">
            {{ view.status === "PENDING_APPROVAL" ? "当前账号没有审批资格，或不是本单指定的审批人；可查看申报内容与测试证据。" : `本单已结束（${statusLabel}${view.approval_result ? " · " + view.approval_result : ""}），以下为只读记录。` }}
          </p>
          <p v-if="view.approver">审批人：{{ view.approver }}<span v-if="view.approved_at"> · {{ formatDateTime(view.approved_at) }}</span></p>
          <p v-if="view.internal_handling_note">内部办理要求：{{ view.internal_handling_note }}</p>
          <p v-if="view.public_rejection_reason">对外不通过原因：{{ view.public_rejection_reason }}</p>
        </div>

        <div v-if="canCompleteStateChange" class="card approval">
          <h2>办理登记（{{ view.kind === "OFFLINE" ? "下架" : "上架" }}）</h2>
          <p class="muted">
            供应商申请的是「{{ kindLabel }}」。请先在外部平台完成实际操作，再回来登记：
            系统会为每条已批准的资源生成一条{{' '}}{{ view.kind === "OFFLINE" ? "下架" : "上架" }}计划并当场执行，资源状态随之变化。
          </p>
          <div class="actions">
            <el-button type="primary" @click="openStateChange">登记{{ view.kind === "OFFLINE" ? "下架" : "上架" }}完成</el-button>
          </div>
        </div>

        <div v-if="view.nodes.length" class="card">
          <h2>办理进度</h2>
          <el-table :data="view.nodes" size="small">
            <el-table-column label="办理事项"><template #default="{ row }">{{ nodeNames[row.key] || row.key }}</template></el-table-column>
            <el-table-column label="办理人" width="160"><template #default="{ row }">{{ row.assignee_name || "未分派" }}</template></el-table-column>
            <el-table-column label="进度" width="140"><template #default="{ row }">{{ nodeStates[row.status] || row.status }}</template></el-table-column>
          </el-table>
        </div>

        <section v-if="view.kind === 'MODEL_NEW'" class="card">
          <h2>本次申报配置与模型关系</h2>
          <div v-if="view.rows.length" class="submission-config-cards">
            <SubmissionConfigCard
              v-for="row in view.rows"
              :key="row.id"
              :model-name="row.model_name || row.model_id"
              :row="{ ...row, ...row.submission_config }"
              :connectivity="configConnectivity(row)"
              :reports-disabled="!canViewRowReports(view, row)"
              @reports="openReports(row)"
            />
          </div>
          <p v-else class="muted">暂无模型配置。</p>
        </section>
      </template>
    </div>

    <!-- 原型是从右侧滑出的抽屉，标题在面板内部（不再套一层 dialog 标题，避免「测试与报告」出现两遍）。 -->
    <el-drawer v-model="reportsVisible" size="min(860px, 96vw)" :with-header="false" append-to-body destroy-on-close>
      <div class="report-drawer">
        <SubmissionRowReports v-if="reportsVisible && view && reportsRow" :key="reportsRow.id" :submission-id="view.id" :row="reportsRow" />
        <div class="report-drawer-foot"><el-button @click="reportsVisible = false">关闭</el-button></div>
      </div>
    </el-drawer>
  </section>

    <!-- 上下架办理登记：实际完成依据必填（与计划页的「登记完成」同口径）。 -->
    <el-dialog v-model="stateChangeOpen" :title="view?.kind === 'OFFLINE' ? '登记下架完成' : '登记上架完成'" width="min(560px, 94vw)" :close-on-click-modal="false">
      <el-form label-position="top" :disabled="stateChangeBusy">
        <el-form-item label="办理说明（必填）">
          <el-input v-model="stateChangeReason" type="textarea" :rows="2" maxlength="500" aria-label="办理说明" placeholder="说明本次办理依据" />
        </el-form-item>
        <el-form-item label="实际完成依据（必填）">
          <el-input v-model="stateChangeNote" type="textarea" :rows="2" maxlength="500" aria-label="完成依据" placeholder="如：已在生产网关下架 / 工单号 / 操作截图链接" />
        </el-form-item>
      </el-form>
      <el-alert v-if="stateChangeError" :title="stateChangeError" type="error" :closable="false" />
      <template #footer>
        <el-button :disabled="stateChangeBusy" @click="stateChangeOpen = false">取消</el-button>
        <el-button type="primary" :loading="stateChangeBusy" @click="submitStateChange">确认登记</el-button>
      </template>
    </el-dialog>

    <!-- 手工登记测试结果（临时：测试平台未接入）。产出的报告标记 MANUAL_SIMULATED，
         准入门禁据此放行；等平台接入后这条通道应退役。 -->
    <el-dialog v-model="manualTestOpen" title="登记测试结果（模拟）" width="min(520px, 94vw)">
      <el-alert type="warning" :closable="false" show-icon
        title="当前未接入 LLM 测试平台。这里登记的是一份标记为「模拟」的测试报告，仅用于跑通业务流程；接入平台后应以平台实测报告为准。" />
      <el-alert v-if="manualTestError" :title="manualTestError" type="error" :closable="false" show-icon />
      <el-form label-position="top">
        <el-form-item label="测试类别">
          <el-select v-model="manualTestForm.category" style="width: 100%">
            <el-option label="连通 + 压力" value="BOTH" />
            <el-option label="仅连通" value="CONNECTIVITY" />
            <el-option label="仅压力" value="STRESS" />
          </el-select>
        </el-form-item>
        <el-form-item label="连通耗时（ms）"><el-input v-model="manualTestForm.connection_ms" inputmode="decimal" placeholder="如 320" /></el-form-item>
        <el-form-item label="压力 · RPS"><el-input v-model="manualTestForm.rps" inputmode="decimal" placeholder="如 12.5" /></el-form-item>
        <el-form-item label="压力 · TPS"><el-input v-model="manualTestForm.tps" inputmode="decimal" placeholder="如 48" /></el-form-item>
        <el-form-item label="结论">
          <el-select v-model="manualTestForm.verdict" style="width: 100%">
            <el-option label="通过" value="pass" /><el-option label="不通过" value="fail" />
          </el-select>
        </el-form-item>
        <el-form-item label="说明（必填，会进操作记录）"><el-input v-model="manualTestForm.note" maxlength="200" /></el-form-item>
      </el-form>
      <template #footer>
        <el-button :disabled="manualTestSaving" @click="manualTestOpen = false">取消</el-button>
        <el-button type="primary" :loading="manualTestSaving" @click="submitManualTest">登记</el-button>
      </template>
    </el-dialog>
</template>

<style scoped>
.submission-review { padding: 18px 22px 32px; color: var(--app-text-primary); }
.submission-config-cards { display: grid; gap: 10px; }
.review-head { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; margin-bottom: 12px; }
.crumb { font-size: 12px; color: var(--app-text-muted); }
.review-title { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; margin-bottom: 14px; }
.review-title h1 { margin: 0; font-size: 18px; font-weight: 600; }
.title-tags { display: flex; gap: 8px; }
.card { border: 1px solid var(--el-border-color-light); border-radius: 10px; padding: 16px 18px; margin-bottom: 16px; background: var(--el-bg-color); }
.card h2 { margin: 0 0 12px; font-size: 15px; font-weight: 600; }
.meta { display: flex; flex-wrap: wrap; gap: 8px 28px; font-size: 13px; }
.filterbar { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 12px; }
.filterbar label { display: inline-flex; align-items: center; gap: 8px; font-size: 12px; white-space: nowrap; }
.decision-summary { margin: 0 0 12px; font-size: 13px; }
.assign-row { display: flex; gap: 24px; flex-wrap: wrap; }
.confirm-bar { margin: 4px 0 10px; padding: 8px 12px; border-radius: 8px; background: var(--el-color-primary-light-9); font-size: 13px; }
.actions { display: flex; justify-content: flex-end; gap: 10px; }
.readonly p { margin: 0 0 8px; }
/* 对比是「行内展开」：展开图标藏起来，由表格里的「对比 / 收起对比」按钮控制。 */
:deep(.compare-expand .el-table__expand-icon) { display: none; }
:deep(.compare-expand .cell) { padding: 0; }
.compare-panel { padding: 12px 14px; background: var(--el-fill-color-light); border-radius: 8px; }
.compare-panel .muted { margin: 0 0 8px; }
.cell-main { font-weight: 500; }
.test-failed { display: block; margin-top: 2px; font-size: 11px; color: var(--el-color-warning); }
.report-drawer { padding: 18px 20px; }
.report-drawer-foot { display: flex; justify-content: flex-end; padding-top: 14px; border-top: 1px solid var(--el-border-color-light); }
.cell-sub { font-size: 12px; color: var(--app-text-muted); }
.mono { font-variant-numeric: tabular-nums; }
.price-change-note { margin-bottom: 12px; }
/* 原系数弱化、申报值强调：一眼看出"改成了多少"。 */
.current-coefficient { color: var(--app-text-muted); }
.new-coefficient { font-weight: 600; }
.muted { color: var(--app-text-muted); font-size: 12px; }
</style>
