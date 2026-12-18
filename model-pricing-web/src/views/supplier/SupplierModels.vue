<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { supplierModelsApi } from "../../api/supplierModels";
import { supplierSubmissionsApi } from "../../api/supplierSubmissions";
import type { SupplierSubmissionDTO } from "../../api/supplierSubmissions.types";
import type { SupplierModelPageDTO, SupplierModelResourceDTO, SupplierProcurementBasisDTO } from "../../api/supplierModels.types";
import { resourceBlockLabels, resourceConnectivityConclusion, resourceConnectivityLatency } from "../../api/resources.contract";
import { modelTypeLabels } from "../../api/standardModels.contract";
import { ApiError } from "../../domain/common";
import { priceBatchIssue, stateApplicationIssue } from "../../domain/supplierAppliedApplication";
import SupplierFilterSelect from "./SupplierFilterSelect.vue";

/**
 * 供应商门户「模型管理」——按原型 `vPortalModels` 的最新定义对齐（2026-10-28 第二版）。
 *
 * 原型形态（不是旧版那套「统计时间 + 调用量/错误数」）：
 *   · 卡片标题「模型管理」，没有页面大标题；
 *   · 筛选：模型类型 / 模型公司 / 接入状态（多选勾选框）+ 搜索 + 重置，勾选即生效；
 *   · 一行系数口径说明；
 *   · 7 列：对应标准模型 / 接口模型 ID / 模型公司 / 模型类型 / 当前供货报价系数 /
 *     接入状态 / 操作，6 个数据列全部可排序（前端排序）；
 *   · 操作只有一个「价格变更」；`待测试` 显示成「待接入」；已下架整行置灰；
 *   · 无分页、无统计时间、无调用量/错误数。
 *
 * 可见行由后端按原型 sPortalResourceRows() 规则收敛（曾接入 / 已接入 / 已下架 /
 * 有过通过申报），所以这页只显示「进过流程」的模型；空态给出去申报页的指引。
 *
 * 唯一保留的偏差（D2 已确认）：点「对应标准模型」名字可以打开详情抽屉，
 * 看连通/压力结论与暂不可报价的原因——原型这一屏没有详情入口。
 */
const router = useRouter();
const data = ref<SupplierModelPageDTO>();
const loading = ref(false), error = ref("");
const filters = ref<{ type: string[]; company: string[]; state: string[] }>({ type: [], company: [], state: [] });
const keyword = ref("");
let request: AbortController | undefined;
let active = true;
const message = (value: unknown) => value instanceof ApiError || value instanceof Error ? value.message : "模型资料暂时无法加载，请重试。";

/** 申报类型中文名（未知值原样显示，不吞掉后端的新类型）。 */
const kindLabel = (kind: string) =>
  ({ MODEL_NEW: "模型新增", PRICE_CHANGE: "价格变更", OFFLINE: "申请下架", ONLINE: "申请上架" } as Record<string, string>)[kind] || kind;

const rows = computed(() => data.value?.list || []);
const regionLabel = (region: string) => region === "CN" ? "国内" : region === "OVERSEAS" ? "海外" : region;
const testLabel = (tested: boolean, passed: boolean) => !tested ? "未测" : passed ? "通过" : "未通过";

/** 供应商视角的接入状态只有三档（原型固定三项）；待测试与待接入合并为「待接入」。 */
// 原型话术（v0.2.3 vPortalModels）：待接入 / 已接入 / 已下架，不暴露内部「已测试」状态
const accessStatusLabels: Record<string, string> = { PENDING_ACCESS: "待接入", ADMITTED: "已接入", OFFLINE: "已下架" };
const defaultAccessStatuses = ["PENDING_ACCESS", "ADMITTED", "OFFLINE"];
/** 模型类型固定四项（原型），不随该主体实际拥有的类型增减。 */
const defaultModelTypes = ["TEXT", "IMAGE", "VIDEO", "AUDIO"];

/** 原型话术：待测试 → 待接入（不向供应商暴露"测试中"这种内部状态）。 */
function stateLabel(state: string) { return accessStatusLabels[accessStatus(state)] || state; }
/** 内部资源状态折叠成供应商可见的三档（与后端 SupplierAccessStatus 同口径）。 */
function accessStatus(state: string) {
  if (state === "ADMITTED") return "ADMITTED";
  if (state === "OFFLINE") return "OFFLINE";
  // PENDING_TEST / PENDING_ACCESS 都算「待接入」。
  return "PENDING_ACCESS";
}
function stateType(state: string): "success" | "warning" | "info" {
  if (state === "ADMITTED") return "success";
  if (state === "OFFLINE") return "info";
  return "warning";
}
/** 系数按原型去尾零展示：0.6000 → 0.6，1.0000 → 1。 */
function coefficientText(value: string) {
  const amount = Number(value);
  return Number.isFinite(amount) ? String(amount) : value;
}

// 三个筛选项的候选值来自后端 filter-options：
//   · 模型类型 / 接入状态是**固定枚举**（原型就是写死的四项 / 三项）；
//   · 模型公司来自该主体名下的实际资源（开放集合，枚举不出来）。
// 都不从当前列表推导——否则列表一空，下拉就没有选项、变成点不动的灰控件。
const options = ref<{ companies: string[]; model_types: string[]; states: string[] }>({ companies: [], model_types: [], states: [] });
const typeOptions = computed(() => (options.value.model_types.length ? options.value.model_types : defaultModelTypes)
  .map(value => ({ value, label: modelTypeLabels[value] || value })));
const companyOptions = computed(() => options.value.companies.map(value => ({ value, label: value })));
const stateOptions = computed(() => (options.value.states.length ? options.value.states : defaultAccessStatuses)
  .map(value => ({ value, label: accessStatusLabels[value] || value })));

const filtered = computed(() => {
  const text = keyword.value.trim().toLowerCase();
  return rows.value.filter(row => {
    if (filters.value.type.length && !filters.value.type.includes(row.model_type)) return false;
    if (filters.value.company.length && !filters.value.company.includes(row.company)) return false;
    if (filters.value.state.length && !filters.value.state.includes(accessStatus(row.state))) return false;
    if (!text) return true;
    return `${row.supplier_model_id} ${row.model_name}`.toLowerCase().includes(text);
  });
});
const hasFilter = computed(() => Boolean(filters.value.type.length || filters.value.company.length || filters.value.state.length || keyword.value.trim()));

function resetFilters() { filters.value = { type: [], company: [], state: [] }; keyword.value = ""; }

async function load() {
  request?.abort();
  const current = request = new AbortController();
  loading.value = true;
  error.value = "";
  try {
    const [result, filterOptions] = await Promise.all([
      supplierModelsApi.list({ page: 1, size: 100 }, current.signal),
      // 候选值失败不影响列表：退化成"没有候选项"，但控件仍然可点。
      supplierModelsApi.filterOptions(current.signal).catch(() => ({ companies: [], model_types: [], states: [] })),
    ]);
    if (!active || current.signal.aborted) return;
    data.value = result;
    options.value = filterOptions;
  } catch (value) {
    if (active && !current.signal.aborted) { data.value = undefined; error.value = message(value); }
  } finally { if (active && !current.signal.aborted) loading.value = false; }
}
/**
 * 价格变更：单行与多行走同一个页面。
 *
 * §92「同一申请可以选择多个资源」：多选时把 resource_ids 逗号串过去，页面按 id 拉
 * 「当前系数 / 节点 / 供方模型名」自己建行；单行保留老参数，外部链接不会失效。
 */
function priceChange(row: SupplierModelResourceDTO) {
  void router.push({
    path: "/supplier/submissions/new",
    query: {
      kind: "PRICE_CHANGE", resource_ids: row.id, resource_id: row.id, expected_revision: row.revision,
      model_name: row.model_name, coefficient: row.coefficient,
      standard_model_id: row.standard_model_id, supplier_model_id: row.supplier_model_id,
    },
  });
}

// ---- 多选（一次申请可选多个资源）----
const selection = ref<SupplierModelResourceDTO[]>([]);
function onSelectionChange(rowsSelected: SupplierModelResourceDTO[]) { selection.value = rowsSelected; }
/** 行能否被勾选：至少得是可发起某类申请的资源（已接入 / 已下架且曾准入）。 */
const rowSelectable = (row: SupplierModelResourceDTO) =>
  row.ever_admitted && (row.state === "ADMITTED" || row.state === "OFFLINE");
const canPriceChangeRow = (row: SupplierModelResourceDTO) => ["ADMITTED", "OFFLINE"].includes(row.state);

function batchPriceChange() {
  const picked = selection.value.filter(canPriceChangeRow);
  const issue = priceBatchIssue(picked);
  if (issue) { ElMessage.warning(issue); return; }
  void router.push({ path: "/supplier/submissions/new", query: { kind: "PRICE_CHANGE", resource_ids: picked.map(row => row.id).join(",") } });
}

/** 批量上下架：只允许同状态（已接入只能一起下架、已下架只能一起上架），混选直接拦。 */
function batchStateApply(kind: "OFFLINE" | "ONLINE") {
  const issue = stateApplicationIssue(kind, selection.value);
  if (issue) { ElMessage.warning(issue); return; }
  stateApplyKind.value = kind;
  stateApplyRows.value = [...selection.value];
  stateApplyReason.value = "";
  stateApplyError.value = "";
  stateApplyOpen.value = true;
}

// ---- 改价草稿（§92「可保存合法草稿并从模型管理操作记录续编」）----
// 只列 kind=PRICE_CHANGE 且 status=DRAFT 的单：模型新增申报没有草稿，不能混进来。
const priceDrafts = ref<SupplierSubmissionDTO[]>([]);
const priceDraftsLoading = ref(false);
async function loadPriceDrafts() {
  priceDraftsLoading.value = true;
  try {
    const page = await supplierSubmissionsApi.list({ page: 1, size: 50, kind: "PRICE_CHANGE", status: "DRAFT" });
    priceDrafts.value = page.list;
  } catch { priceDrafts.value = []; }
  finally { priceDraftsLoading.value = false; }
}
function continueDraft(draft: SupplierSubmissionDTO) {
  void router.push({ path: "/supplier/submissions/new", query: { kind: "PRICE_CHANGE", id: draft.id } });
}
// ---------------- 采购计费明细（v0.2.3：系数列里的「计费明细」按钮） ----------------
// 只读弹窗：系数取资源当前采购系数，价格表取「商业基准（有则用）或官方计费」× 系数。
const basisOpen = ref(false);
const basisLoading = ref(false);
const basisError = ref("");
const basis = ref<SupplierProcurementBasisDTO>();
const basisRow = ref<SupplierModelResourceDTO>();
let basisRequest: AbortController | undefined;

async function openBasis(row: SupplierModelResourceDTO) {
  basisRow.value = row;
  basisOpen.value = true;
  basis.value = undefined;
  basisError.value = "";
  basisLoading.value = true;
  basisRequest?.abort();
  const request = basisRequest = new AbortController();
  try {
    const result = await supplierModelsApi.procurementBasis(row.id, request.signal);
    if (request.signal.aborted) return;
    basis.value = result;
  } catch (value) {
    if (!request.signal.aborted) basisError.value = message(value);
  } finally {
    if (!request.signal.aborted) basisLoading.value = false;
  }
}

/**
 * 上下架申请（v0.2.3：资源维度「申请下架 / 申请上架」）。
 *
 * 原型规则（opOperationForm 前置校验）：只有「已接入」能申请下架、「已下架」能申请上架，
 * 原因必填；提交后进领导审批，审批时指定办理人，办理人登记实际完成才真正改状态。
 * 所以这里只负责「提交申请」，不要在前端直接改任何状态。
 */
const stateApplyOpen = ref(false);
const stateApplyKind = ref<"OFFLINE" | "ONLINE">("OFFLINE");
const stateApplyRows = ref<SupplierModelResourceDTO[]>([]);
const stateApplyReason = ref("");
const stateApplyError = ref("");
const stateApplySubmitting = ref(false);

/** 只有「已接入 / 已下架」且已准入过的资源能发起上下架申请。 */
const canApplyState = (row: SupplierModelResourceDTO) =>
  row.ever_admitted && (row.state === "ADMITTED" || row.state === "OFFLINE");

function openStateApply(row: SupplierModelResourceDTO) {
  if (!canApplyState(row)) return;
  stateApplyKind.value = row.state === "OFFLINE" ? "ONLINE" : "OFFLINE";
  stateApplyRows.value = [row];
  stateApplyReason.value = "";
  stateApplyError.value = "";
  stateApplyOpen.value = true;
}

async function submitStateApply() {
  const picked = stateApplyRows.value;
  if (!picked.length || stateApplySubmitting.value) return;
  const reason = stateApplyReason.value.trim();
  if (!reason) { stateApplyError.value = "请填写申请原因。"; return; }
  // 双保险：混状态前端先拦（后端 buildAppliedRows 也会按状态拒）。
  const stateIssue = stateApplicationIssue(stateApplyKind.value, picked);
  if (stateIssue) { stateApplyError.value = stateIssue; return; }
  stateApplySubmitting.value = true;
  stateApplyError.value = "";
  try {
    const lifecycle = crypto.randomUUID();
    const created = await supplierSubmissionsApi.create({
      kind: stateApplyKind.value,
      reason,
      rows: picked.map(row => ({ resource_id: row.id })),
    }, lifecycle);
    await supplierSubmissionsApi.submit(created.id, created.revision, reason, lifecycle);
    stateApplyOpen.value = false;
    ElMessage.success(stateApplyKind.value === "OFFLINE"
      ? `${picked.length} 个资源的下架申请已提交，等待审批。`
      : `${picked.length} 个资源的上架申请已提交，等待审批。`);
    selection.value = [];
    history.value = [];
    if (activeTab.value === "history") void loadHistory();
  } catch (value) {
    stateApplyError.value = message(value);
  } finally {
    stateApplySubmitting.value = false;
  }
}
function rowClass({ row }: { row: SupplierModelResourceDTO }) { return row.state === "OFFLINE" ? "row-muted" : ""; }
// 原型 vPortalModels：vTab('portalModels',['模型管理','申报记录'])
const activeTab = ref<"models" | "history">("models");
const history = ref<SupplierSubmissionDTO[]>([]);
const historyLoading = ref(false);
const historyError = ref("");
async function loadHistory() {
  if (historyLoading.value) return;
  historyLoading.value = true; historyError.value = "";
  try {
    const page = await supplierSubmissionsApi.list({ page: 1, size: 50 });
    // 申报记录不显示 DRAFT：模型新增没有草稿，改价草稿单独在下方「改价草稿」里续编。
    history.value = page.list.filter(item => item.status !== "DRAFT");
  } catch (value) {
    historyError.value = message(value);
  } finally { historyLoading.value = false; }
}
function onTabChange(name: string | number) {
  if (name === "history") {
    if (!history.value.length) void loadHistory();
    void loadPriceDrafts();
  }
}
onMounted(() => { void load(); });
onBeforeUnmount(() => { active = false; request?.abort(); });
</script>

<template>
  <el-tabs v-model="activeTab" class="supplier-tabs" @tab-change="onTabChange">
    <el-tab-pane label="模型管理" name="models">
  <section class="panel supplier-model-panel" v-loading="loading">
    <h2 class="card-title">模型管理</h2>

    <div class="filters">
      <SupplierFilterSelect v-model="filters.type" label="模型类型" :options="typeOptions" />
      <SupplierFilterSelect v-model="filters.company" label="模型公司" :options="companyOptions" />
      <SupplierFilterSelect v-model="filters.state" label="接入状态" :options="stateOptions" />
      <el-input v-model="keyword" class="search" placeholder="搜索模型名称 / 接口模型 ID" clearable />
      <el-button @click="resetFilters">重置</el-button>
    </div>

    <p class="sub note">当前供货报价系数沿用平台既有系数及计价口径；待审核或待执行的申报价不替代当前生效价格。</p>

    <!-- 多选批量操作（§92：同一申请可以选择多个资源） -->
    <div class="bulk-bar">
      <span class="muted">已选 {{ selection.length }} 个资源</span>
      <el-button size="small" :disabled="!selection.length" @click="batchPriceChange">批量改价</el-button>
      <el-button size="small" :disabled="!selection.length" @click="batchStateApply('OFFLINE')">批量下架</el-button>
      <el-button size="small" :disabled="!selection.length" @click="batchStateApply('ONLINE')">批量上架</el-button>
      <span class="muted">同一次申请只能选同一部署节点 / 同一状态</span>
    </div>

    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false">
      <el-button text @click="load">重新加载</el-button>
    </el-alert>

    <el-table :data="filtered" row-key="id" :row-class-name="rowClass" class="model-table" @selection-change="onSelectionChange">
      <el-table-column type="selection" width="42" :selectable="rowSelectable" />
      <el-table-column label="对应标准模型" min-width="180" sortable prop="model_name">
        <template #default="{ row }">{{ row.model_name }}</template>
      </el-table-column>
      <el-table-column label="模型公司" min-width="140" sortable prop="company" />
      <el-table-column label="模型类型" width="110" sortable prop="model_type" :formatter="(row: SupplierModelResourceDTO) => modelTypeLabels[row.model_type] || row.model_type" />
      <el-table-column label="接口模型 ID" min-width="190" sortable prop="supplier_model_id">
        <template #default="{ row }"><code>{{ row.supplier_model_id }}</code></template>
      </el-table-column>
      <el-table-column label="上架平台" width="110" sortable prop="region">
        <template #default="{ row }">{{ regionLabel(row.region) }}</template>
      </el-table-column>
      <el-table-column label="资源类型" min-width="120">
        <template #default="{ row }">{{ row.resource_type || "未填写" }}</template>
      </el-table-column>
      <el-table-column label="连通结论" width="100">
        <template #default="{ row }">{{ resourceConnectivityConclusion(row.admission_connectivity) }}</template>
      </el-table-column>
      <el-table-column label="连通耗时（ms）" width="130" align="left">
        <template #default="{ row }">{{ resourceConnectivityLatency(row.admission_connectivity) }}</template>
      </el-table-column>
      <el-table-column label="评级" width="90"><template #default>未评级</template></el-table-column>
      <el-table-column label="接入状态" width="110" sortable :sort-method="(a: SupplierModelResourceDTO, b: SupplierModelResourceDTO) => stateLabel(a.state).localeCompare(stateLabel(b.state), 'zh-CN')">
        <template #default="{ row }"><el-tag :type="stateType(row.state)">{{ stateLabel(row.state) }}</el-tag></template>
      </el-table-column>
      <!-- 系数列（v0.2.3）：数值后面直接挂「计费明细」「申请改价」两个按钮，不放在操作列。
           没有系数（刚接入未定价）显示「未填写」，两个按钮都不给——没有依据的按钮只会点出错。 -->
      <el-table-column label="当前供货报价系数" width="240" fixed="right" sortable :sort-method="(a: SupplierModelResourceDTO, b: SupplierModelResourceDTO) => Number(a.coefficient) - Number(b.coefficient)">
        <template #default="{ row }">
          <template v-if="row.coefficient">
            <span class="mono">{{ coefficientText(row.coefficient) }}</span>
            <el-button link type="primary" size="small" class="basis-btn" @click.stop="openBasis(row)">计费明细</el-button>
            <el-button link type="primary" size="small" :disabled="!['ADMITTED','OFFLINE'].includes(row.state)" @click.stop="priceChange(row)">申请改价</el-button>
          </template>
          <span v-else class="muted">未填写</span>
        </template>
      </el-table-column>
      <!-- 操作列（v0.2.3）：只有上下架，按当前状态二选一；改价已挪到系数列，也没有「详情」。 -->
      <el-table-column label="操作" width="120" align="center" fixed="right">
        <template #default="{ row }">
          <el-button v-if="row.state === 'OFFLINE'" link type="primary" @click="openStateApply(row)">申请上架</el-button>
          <el-button v-else-if="row.state === 'ADMITTED'" link type="warning" @click="openStateApply(row)">申请下架</el-button>
          <span v-else class="muted">—</span>
        </template>
      </el-table-column>

      <template #empty>
        <div v-if="hasFilter" class="empty-state">当前筛选暂无数据</div>
        <div v-else-if="data?.hidden_total" class="empty-state">
          <p>暂无已接入的模型。另有 {{ data.hidden_total }} 个模型正在接入流程中，可在申报页查看办理进度。</p>
          <el-button type="primary" plain size="small" @click="router.push('/supplier/home')">去申报页</el-button>
        </div>
        <div v-else class="empty-state">
          <p>还没有申报过模型，先发起一次模型申报吧。</p>
          <el-button type="primary" plain size="small" @click="router.push('/supplier/home')">去申报页</el-button>
        </div>
      </template>
    </el-table>
  </section>
    </el-tab-pane>

    <el-tab-pane label="申报记录" name="history">
      <section class="panel supplier-model-panel" v-loading="historyLoading">
        <el-alert v-if="historyError" :title="historyError" type="error" :show-icon="true" :closable="false">
          <el-button text @click="loadHistory">重新加载</el-button>
        </el-alert>
        <el-table :data="history" size="small" empty-text="暂无申报记录">
          <el-table-column label="申报编号" min-width="160" prop="submission_no" />
          <el-table-column label="类型" width="110">
            <template #default="{ row }">{{ kindLabel(row.kind) }}</template>
          </el-table-column>
          <el-table-column label="模型数" width="90" prop="row_count" />
          <el-table-column label="状态" width="120" prop="status" />
          <el-table-column label="提交时间" width="190" prop="created_at" />
        </el-table>
      </section>

      <!-- 改价草稿（§92「可保存合法草稿并从模型管理操作记录续编」）：
           只列 PRICE_CHANGE 的 DRAFT，模型新增没有草稿，不进这里。 -->
      <section class="panel supplier-model-panel" v-loading="priceDraftsLoading">
        <h3 class="card-title">改价草稿</h3>
        <p class="sub note">草稿只在你自己这里可见，提交后才进入审批；模型新增申报不保留草稿。</p>
        <el-table :data="priceDrafts" size="small" empty-text="没有未提交的改价草稿">
          <el-table-column label="申报编号" min-width="150" prop="submission_no" />
          <el-table-column label="资源" min-width="220">
            <template #default="{ row }">{{ (row.rows || []).map((item: any) => item.resource_id ? `资源 ${item.resource_id}` : item.standard_model_name).join("、") || "—" }}</template>
          </el-table-column>
          <el-table-column label="更新时间" width="180" prop="updated_at" />
          <el-table-column label="操作" width="110">
            <template #default="{ row }">
              <el-button link type="primary" @click="continueDraft(row)">继续编辑</el-button>
            </template>
          </el-table-column>
        </el-table>
      </section>
    </el-tab-pane>
  </el-tabs>

  <!-- 采购计费明细（原型 d2OpenResourcePrice）：三行头部 + 6 列表格，只读 -->
  <el-dialog v-model="basisOpen" :title="`采购计费明细 · ${basis?.model_name || basisRow?.model_name || ''}`" width="min(920px, 96vw)" :close-on-click-modal="false">
    <div v-loading="basisLoading" class="basis-dialog">
      <el-alert v-if="basisError" :title="basisError" type="error" :closable="false" show-icon />
      <template v-else-if="basis?.available">
        <p class="basis-head">
          <span class="mono">资源 {{ basis.resource_id }}</span>
          <span class="muted">· {{ regionLabel(basis.region) }}</span>
          <span class="muted">· 采购系数 {{ coefficientText(basis.coefficient) }}</span>
          <span class="muted" v-if="basis.supplier_model_id">· 接口模型 {{ basis.supplier_model_id }}</span>
        </p>
        <p class="basis-head muted">{{ basis.basis_label }} · {{ basis.basis_note }}</p>
        <el-table :data="basis.items" size="small" class="basis-table" max-height="380">
          <el-table-column label="计费项目" min-width="150" prop="label" />
          <el-table-column label="Usage Key" min-width="190">
            <template #default="{ row }"><span class="mono">{{ row.usage_key || "未映射" }}</span></template>
          </el-table-column>
          <el-table-column label="计量 / 计价基数" min-width="150">
            <template #default="{ row }">{{ row.measure || "—" }}</template>
          </el-table-column>
          <el-table-column label="币种" width="80" prop="currency" />
          <el-table-column label="适用规则" min-width="150">
            <template #default="{ row }">{{ row.condition || "—" }}</template>
          </el-table-column>
          <el-table-column label="单价" width="140" align="right">
            <template #default="{ row }">
              <span class="mono">{{ row.unit_price }}</span>
              <div class="muted" style="font-size:11px">基准 {{ row.basis_price }}</div>
            </template>
          </el-table-column>
        </el-table>
        <p class="muted basis-foot">单价 = 基准单价 × 采购系数；阶梯价按档位分行列出（同一计费项的不同档位是不同行）。</p>
      </template>
      <p v-else-if="!basisLoading" class="muted">{{ basis?.reason || "暂时读不到这个资源的计费依据。" }}</p>
    </div>
    <template #footer><el-button @click="basisOpen = false">关闭</el-button></template>
  </el-dialog>

  <el-dialog v-model="stateApplyOpen" :title="stateApplyKind === 'OFFLINE' ? '申请下架' : '申请上架'" width="min(640px, 94vw)" :close-on-click-modal="false">
    <p class="muted">
      本次 {{ stateApplyRows.length }} 个资源（{{ stateApplyKind === 'OFFLINE' ? '已接入 → 申请下架' : '已下架 → 申请上架' }}）。
      提交后进入领导审批，审批时指定办理人；办理人登记实际完成后状态才会变更。
    </p>
    <!-- 确认前能看到本次影响的资源清单（§94：一次申请可选多个同状态资源） -->
    <el-table :data="stateApplyRows" size="small" class="apply-table">
      <el-table-column label="模型" min-width="180" prop="model_name" />
      <el-table-column label="接口模型 ID" min-width="160" prop="supplier_model_id" />
      <el-table-column label="当前状态" width="100">
        <template #default="{ row }">{{ stateLabel(row.state) }}</template>
      </el-table-column>
    </el-table>
    <el-form label-position="top" :disabled="stateApplySubmitting">
      <el-form-item label="申请原因（必填）">
        <el-input v-model="stateApplyReason" type="textarea" :rows="3" maxlength="500" show-word-limit
          aria-label="申请原因" placeholder="例如：上游停止服务 / 带宽维护 / 恢复上线" />
      </el-form-item>
    </el-form>
    <el-alert v-if="stateApplyError" :title="stateApplyError" type="error" :closable="false" />
    <template #footer>
      <el-button :disabled="stateApplySubmitting" @click="stateApplyOpen = false">取消</el-button>
      <el-button type="primary" :loading="stateApplySubmitting" @click="submitStateApply">提交审批</el-button>
    </template>
  </el-dialog>

</template>

<style scoped>
.supplier-model-panel { padding: 20px; }
.card-title { margin: 0 0 16px; font-size: 17px; font-weight: 500; }
.filters { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 12px; }
.search { width: 300px; }
.sub { color: var(--app-text-muted); font-size: 12px; }
.note { margin: 0 0 16px; }
.model-table :deep(.row-muted) { color: var(--app-text-muted); }
.model-table :deep(.row-muted .el-button) { color: var(--app-text-muted); }
.model-table :deep(.row-muted .el-tag) { opacity: .7; }
.empty-state { padding: 24px 0; color: var(--app-text-muted); font-size: 13px; }
.empty-state p { margin: 0 0 10px; }
.muted { color: var(--app-text-muted); font-size: 12px; }
.detail-title { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 18px; }
.detail-title h3 { margin: 0 0 6px; font-size: 19px; font-weight: 500; }
.detail-alert { margin-top: 18px; }
.detail-alert ul { margin: 8px 0 0; padding-left: 18px; }
.safety-note { margin-top: 18px; }
/* 多选批量栏：默认小字提示，按钮靠左排 */
.bulk-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin: 10px 0 12px; }
.bulk-bar .muted { font-size: 12px; }
.apply-table { margin-top: 10px; }
/* 系数列里的两个小按钮：紧跟数值，不要撑太高 */
.basis-btn { margin: 0 0 0 6px; }
.basis-dialog { min-height: 120px; }
.basis-head { margin: 0 0 6px; font-size: 13px; }
.basis-table { margin: 10px 0 6px; }
.basis-foot { margin: 6px 0 0; font-size: 12px; }
</style>
