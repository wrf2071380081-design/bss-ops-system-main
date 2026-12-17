<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import Decimal from "decimal.js";
import { ElMessage } from "element-plus";
import { supplierEntitiesApi } from "../../../api/supplierEntities";
import type { SupplierEntityDTO, SupplierEntityForm } from "../../../api/supplierEntities.contract";
import { ApiError } from "../../../domain/common";
import SupplierProfileForm from "./SupplierProfileForm.vue";
import SupplierMergePreviewDialog from "./SupplierMergePreviewDialog.vue";
import F12SubjectPanel from "../subjects/F12SubjectPanel.vue";
import SubjectDuplicateDialog from "../../../components/SubjectDuplicateDialog.vue";
import { subjectConflictsFrom, type SubjectConflict } from "../../../domain/subjectConflict";
import { useSessionStore } from "../../../stores/session";
import { workbenchApi, type WorkbenchPersonDTO } from "../../../modules/workbench/api/workbench";

const regionLabels = { CN: "国内", OVERSEAS: "海外" } as const;
const subjectAttributeLabels = { DOMESTIC: "国内主体", OVERSEAS: "海外主体" } as const;
const route = useRoute(), router = useRouter();
const routeValue = (value: unknown) => typeof value === "string" ? value : Array.isArray(value) && typeof value[0] === "string" ? value[0] : "";
const rows = ref<SupplierEntityDTO[]>([]), loading = ref(false), error = ref("");
const aliasesSupported = ref<boolean>();
const filters = reactive({
  keyword: routeValue(route.query.keyword),
  region: routeValue(route.query.region),
  pendingClaim: routeValue(route.query.pending_claim) === "1",
});
const page = ref(1), size = ref(20), total = ref(0);

/**
 * 表格列宽预算（v2 任务 07 收尾）。
 *
 * 九列最小宽度合计 1400（操作列已收到 200、主体状态 130、归属采购人 150），
 * 但实际容器宽 = 视口 − 350（侧边栏 + 页面留白）：1600→1250、1440→1090、1280→930。
 * 硬塞不可能，因此按视口隐藏「扫一眼就够、档案详情里仍有」的列，
 * 而不是牺牲「归属采购人 / 主体状态 / 税率」这些决定要不要动手的关键列：
 *
 *   ≥1750（容器 ≥1400）：九列全显
 *   <1750：隐藏「联系人」「更新时间」      → 1070，够 1600(1250) / 1440(1090)
 *   <1400：再隐藏「税率 / 结算币种」       → 900，够 1280(930)
 *
 * 三个断点的实测 scrollWidth / clientWidth 见交付报告。
 */
const viewport = ref(typeof window === "undefined" ? 1600 : window.innerWidth);
const showContact = computed(() => viewport.value >= 1750);
const showTax = computed(() => viewport.value >= 1400);
// 列增减必须让 el-table 重建，否则 Element Plus 的列注册不会跟着变（只挂 v-if 会失效）。
const tableKey = computed(() => `cols-${showContact.value ? 1 : 0}${showTax.value ? 1 : 0}`);
function syncViewport() { viewport.value = window.innerWidth; }
const dialogOpen = ref(false), saving = ref(false), reloadingConflict = ref(false), saveError = ref(""), saveConflict = ref(false), profileReloadKey = ref(0), current = ref<SupplierEntityDTO>();
const mergePreviewOpen = ref(false), mergePreviewSource = ref<SupplierEntityDTO>();
const f12Open = ref(false), f12Supplier = ref<SupplierEntityDTO>();
// 查重命中（后端 400 + data.candidates）时的出口；候选由后端给，前端不预判。
const duplicateOpen = ref(false), duplicateCandidates = ref<SubjectConflict[]>([]), duplicateMessage = ref("");

// 归属采购人变更（v2 任务 06）：后端只允许 PLATFORM_ADMIN，前端同口径，
// 非超管看到按钮是禁用的，点了也只会 403。
const session = useSessionStore();
const canChangeBuyer = computed(() => session.user?.roleCodes?.includes("PLATFORM_ADMIN") === true);
const buyerOpen = ref(false), buyerSaving = ref(false), buyerError = ref(""), buyerTarget = ref<SupplierEntityDTO>();
const buyerForm = reactive({ staffId: "", reason: "" });

// 税率独立维护（需求 10 §4.3）：留空=未登记、填 0=明确零税率，表单必须能表达这两种。
const taxOpen = ref(false), taxSaving = ref(false), taxError = ref(""), taxTarget = ref<SupplierEntityDTO>();
const taxForm = reactive({ percent: "", note: "" });
const buyerPeople = ref<WorkbenchPersonDTO[]>([]), buyerPeopleLoading = ref(false);
const buyerName = computed(() => buyerPeople.value.find(p => String(p.id) === buyerForm.staffId)?.name || "");

async function loadBuyerPeople() {
  if (buyerPeople.value.length || buyerPeopleLoading.value) return;
  buyerPeopleLoading.value = true;
  try { buyerPeople.value = await workbenchApi.people(); }
  catch (value) { buyerError.value = message(value); }
  finally { buyerPeopleLoading.value = false; }
}
function openBuyerDialog(row: SupplierEntityDTO) {
  if (!canChangeBuyer.value) return;
  buyerTarget.value = row;
  buyerForm.staffId = row.buyer_id || "";
  buyerForm.reason = "";
  buyerError.value = "";
  buyerOpen.value = true;
  void loadBuyerPeople();
}
async function submitBuyerChange() {
  const row = buyerTarget.value;
  if (!row || buyerSaving.value) return;
  if (!buyerForm.staffId) { buyerError.value = "请选择归属采购人。"; return; }
  if (!buyerForm.reason.trim()) { buyerError.value = "请填写变更原因。"; return; }
  buyerSaving.value = true; buyerError.value = "";
  try {
    await supplierEntitiesApi.changeBuyer(row.id, buyerForm.staffId, buyerForm.reason, crypto.randomUUID());
    buyerOpen.value = false;
    // 变更后当前账号可能不再是归属人（can_edit 会变 false），必须重新拉列表，不能缓存旧权限。
    await load();
  } catch (value) {
    buyerError.value = message(value);
  } finally { buyerSaving.value = false; }
}
const message = (value: unknown) => value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";
let listRequest: AbortController | undefined;
let active = true;

/** 需求 11 组合列的两个排序键（服务端排序：本列表分页，前端只能排当前页）。 */
const comboSortKey = ref<"" | "region" | "subject_attribute">("");
const comboSortOrder = ref<"asc" | "desc">("asc");
function sortByComboKey(key: "region" | "subject_attribute") {
  if (comboSortKey.value === key) comboSortOrder.value = comboSortOrder.value === "asc" ? "desc" : "asc";
  else { comboSortKey.value = key; comboSortOrder.value = "asc"; }
  query();
}

async function load() {
  listRequest?.abort();
  const request = listRequest = new AbortController();
  loading.value = true; error.value = "";
  try {
    const result = await supplierEntitiesApi.list({
      page: page.value, size: size.value, keyword: filters.keyword.trim() || undefined,
      region: filters.region || undefined, pendingClaim: filters.pendingClaim,
      sortBy: comboSortKey.value || undefined, sortOrder: comboSortKey.value ? comboSortOrder.value : undefined,
    }, request.signal);
    if (!active || request.signal.aborted) return;
    if (page.value > 1 && result.list.length === 0 && result.total > 0) {
      page.value = Math.ceil(result.total / size.value);
      await load(); return;
    }
    rows.value = result.list; total.value = result.total; aliasesSupported.value = result.aliases_supported;
  } catch (value) { if (active && !request.signal.aborted) { rows.value = []; total.value = 0; aliasesSupported.value = undefined; error.value = message(value); } }
  finally { if (active && !request.signal.aborted) loading.value = false; }
}
function query() { page.value = 1; void load(); }
function reset() { Object.assign(filters, { keyword: "", region: "", pendingClaim: false }); query(); }
function backToSupplierWorkspace() {
  const query: Record<string, string> = {};
  const mappings: Record<string, string> = { keyword: "return_keyword", region: "return_region", contract: "return_contract", stage: "return_stage", handling: "return_handling", page: "return_page", size: "return_size", sort_by: "return_sort_by", sort_order: "return_sort_order" };
  for (const [target, source] of Object.entries(mappings)) {
    const value = routeValue(route.query[source]);
    if (value) query[target] = value;
  }
  void router.push({ path: "/internal/suppliers", query });
}
function resetForm(profile?: SupplierEntityDTO) {
  if (saving.value || reloadingConflict.value || (profile && !profile.can_edit)) return;
  current.value = profile;
  saveError.value = ""; saveConflict.value = false; dialogOpen.value = true;
}
function openMergePreview(profile: SupplierEntityDTO) { mergePreviewSource.value = profile; mergePreviewOpen.value = true; }
/** ⋯ 下拉的分发：低频操作都从这儿进，命令值见模板里的 command。 */
function onRowCommand(command: string, row: SupplierEntityDTO) {
  if (command === "buyer") { openBuyerDialog(row); return; }
  if (command === "merge") { openMergePreview(row); return; }
  if (command === "tax") { openTaxDialog(row); }
}

/**
 * 打开「维护税率」弹窗（需求 10 §4.3）。
 *
 * 为什么单独一个入口而不是直接在档案表单里改：档案表单是整表单保存，
 * 「留空=未登记」与「填 0=明确零税率」在整表单里表达不出来，也不会留维护说明。
 */
function openTaxDialog(row: SupplierEntityDTO) {
  if (taxSaving.value || !row.can_edit) return;
  taxTarget.value = row;
  // 库里是比率（0.06），表单按百分数显示（6）；null/空串都显示为空 = 未登记。
  taxForm.percent = row.tax_rate === null || row.tax_rate === undefined || row.tax_rate === "" ? "" : String(Number(row.tax_rate) * 100);
  taxForm.note = "";
  taxError.value = "";
  taxOpen.value = true;
}

async function submitTax() {
  const row = taxTarget.value;
  if (!row || taxSaving.value) return;
  const note = taxForm.note.trim();
  if (!note) { taxError.value = "请填写修改说明。"; return; }
  const percent = taxForm.percent.trim();
  // 空 = 未登记（传 null）；填了必须是 0~100 的百分数，最多两位小数。
  let rate: string | null = null;
  if (percent) {
    let parsed: Decimal;
    try { parsed = new Decimal(percent); } catch { taxError.value = "税率需填写 0～100 之间的百分比。"; return; }
    if (!parsed.isFinite() || parsed.isNegative() || parsed.greaterThan(100)) { taxError.value = "税率需填写 0～100 之间的百分比。"; return; }
    if (parsed.decimalPlaces() > 2) { taxError.value = "当前数据库最多支持 0.01 个百分点精度。"; return; }
    // 库里是 numeric(6,4) 的比率：上送 4 位小数，与档案保存同一口径。
    rate = parsed.div(100).toFixed(4);
  }
  taxSaving.value = true; taxError.value = "";
  try {
    const result = await supplierEntitiesApi.updateTaxRate(row.id, { taxRate: rate, note, expectedRevision: row.revision }, crypto.randomUUID());
    taxOpen.value = false;
    await load();
    ElMessage.success(`税率已更新为 ${result.tax_rate ? `${new Decimal(result.tax_rate).mul(100).toFixed(2)}%` : "未登记"}（${result.tax_meta.by || "—"}）`);
  } catch (value) {
    taxError.value = message(value) || "税率更新失败，请重试。";
  } finally {
    taxSaving.value = false;
  }
}
/** 打开候选档案：落到该主体的「档案与办理」（F12 合同授信面板所在页签）。 */
function openDuplicateArchive(candidate: SubjectConflict) {
  duplicateOpen.value = false;
  dialogOpen.value = false;
  void router.push({ path: `/internal/suppliers/${candidate.id}/models`, query: { tab: "profile" } });
}
async function save(form: SupplierEntityForm, saveReason: string) {
  if (saving.value || reloadingConflict.value || saveConflict.value) return;
  saving.value = true; saveError.value = ""; saveConflict.value = false;
  try {
    await supplierEntitiesApi.save(form, saveReason, crypto.randomUUID(), current.value);
    if (!active) return;
    dialogOpen.value = false; await load();
  } catch (value) {
    if (!active) return;
    // 查重命中：后端已经用 400 + candidates 说明撞了哪条，这里只换出口，不改判据。
    const candidates = subjectConflictsFrom(value);
    if (candidates.length) {
      duplicateCandidates.value = candidates;
      duplicateMessage.value = message(value);
      duplicateOpen.value = true;
      saveConflict.value = false;
      return;
    }
    saveError.value = message(value);
    saveConflict.value = value instanceof ApiError && value.httpStatus === 409;
  }
  finally { if (active) saving.value = false; }
}
async function reloadConflictProfile() {
  if (!current.value || reloadingConflict.value || saving.value) return;
  const id = current.value.id;
  reloadingConflict.value = true;
  try {
    const latest = await supplierEntitiesApi.get(id);
    if (!active || current.value?.id !== id) return;
    if (latest.id !== id) throw new Error("刷新结果与当前供应商不匹配。");
    current.value = latest;
    if (!latest.can_edit) { dialogOpen.value = false; await load(); return; }
    profileReloadKey.value += 1;
    saveError.value = ""; saveConflict.value = false;
    await load();
  } catch (value) { saveError.value = message(value); }
  finally { reloadingConflict.value = false; }
}
function formatTax(rate: string | null) { return rate === null ? "未填写" : `${new Decimal(rate).mul(100).toFixed(2)}%`; }
function regionLabel(value: SupplierEntityDTO["region"]) { return regionLabels[value]; }
/** 主体属性缺失（历史档案未登记）返回空串，模板据此显示灰色「待核对」，不阻断其它操作。 */
function subjectAttributeLabel(value: SupplierEntityDTO["subject_attribute"]) { return value ? subjectAttributeLabels[value] : ""; }
function formatDate(value: string) { return new Date(value).toLocaleString("zh-CN", { hour12: false }); }
function changePage(value: number) { page.value = value; void load(); }
function openF12(profile: SupplierEntityDTO) { f12Supplier.value = profile; f12Open.value = true; }
onMounted(async () => {
  window.addEventListener("resize", syncViewport);
  await load();
  // 从供应商管理点「新建供应商」过来：直接打开新建表单，省一次点击。
  if (route.query.create === "1") {
    resetForm();
    const next = { ...route.query } as Record<string, string>;
    delete next.create;
    void router.replace({ path: route.path, query: next });
  }
});
onBeforeUnmount(() => { active = false; listRequest?.abort(); window.removeEventListener("resize", syncViewport); });
</script>

<template>
  <section class="page-heading">
    <div><div class="eyebrow">SUPPLIER SUBJECTS</div><h1>供应商主体</h1><p>维护供应商企业主体资料及归属采购人；新建主体默认归属当前登录员工。</p></div>
    <div class="heading-actions">
      <el-button v-if="routeValue(route.query.return_to) === 'suppliers'" @click="backToSupplierWorkspace">← 返回供应商管理</el-button>
      <el-button :loading="loading" @click="load">刷新</el-button><el-button type="primary" @click="resetForm()">新增供应商</el-button>
    </div>
  </section>

  <section class="panel supplier-entity-panel">
    <div class="section-title"><h2>主体档案 <span>{{ total }}</span></h2><span class="muted">版本与归属由服务端管理</span></div>
    <form class="entity-filters" @submit.prevent="query">
      <el-input v-model="filters.keyword" clearable aria-label="主体名称搜索" :placeholder="aliasesSupported === true ? '搜索供应商名称 / 曾用名' : '搜索供应商名称'" @keyup.enter="query" />
      <el-select v-model="filters.region" clearable aria-label="主体区域筛选" placeholder="全部区域"><el-option label="国内" value="CN" /><el-option label="海外" value="OVERSEAS" /></el-select>
      <!-- 2026-12-03：「待认领」概念取消（文档与原型均无此流程），不再提供筛选。 -->
      <el-button type="primary" native-type="submit">查询</el-button><el-button @click="reset">重置</el-button>
    </form>
    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false"><el-button text @click="load">重新加载</el-button></el-alert>
    <el-alert v-if="!error && aliasesSupported === false" title="当前数据库未提供供应商曾用名结构；名称修改和曾用名搜索暂不可用，其他主体资料可继续维护。" type="warning" show-icon :closable="false" />
    <div v-loading="loading" class="supplier-entity-table">
      <el-empty v-if="!rows.length && !loading && !error" description="暂无供应商主体" />
      <el-table v-else :key="tableKey" :data="rows" row-key="id">
        <el-table-column label="供应商主体" min-width="210"><template #default="{ row }"><strong>{{ row.name }}</strong><div v-if="row.aliases.length" class="muted">曾用名：{{ row.aliases.join("、") }}</div><div class="muted mono">ID {{ row.id }} · 修订 {{ row.revision }}</div></template></el-table-column>
        <!-- 需求 11：注册地 + 主体分类合成一列（一格两行），两个表头分别排序。 -->
        <el-table-column width="150">
          <template #header>
            <span class="combo-head">
              <button type="button" class="combo-head-btn" :class="{ active: comboSortKey === 'region' }" @click="sortByComboKey('region')">注册地{{ comboSortKey === 'region' ? (comboSortOrder === 'asc' ? ' ▲' : ' ▼') : '' }}</button>
              <button type="button" class="combo-head-btn" :class="{ active: comboSortKey === 'subject_attribute' }" @click="sortByComboKey('subject_attribute')">主体分类{{ comboSortKey === 'subject_attribute' ? (comboSortOrder === 'asc' ? ' ▲' : ' ▼') : '' }}</button>
            </span>
          </template>
          <template #default="{ row }">
            <div class="combo-cell">
              <span :class="{ muted: !row.region }">{{ row.region ? regionLabel(row.region) : "未记录" }}</span>
              <span class="muted">{{ row.subject_attribute ? subjectAttributeLabel(row.subject_attribute) : "未知" }}</span>
            </div>
          </template>
        </el-table-column>
        <!-- 需求 10：结算币种不再进列表（它已不是业务依据），这一列只留税率。 -->
        <el-table-column v-if="showTax" label="税率" min-width="110"><template #default="{ row }">{{ formatTax(row.tax_rate) }}</template></el-table-column>
        <el-table-column v-if="showContact" label="联系人" min-width="170"><template #default="{ row }">{{ row.contact || "未填写" }}<div class="muted">{{ row.phone || "未填写电话" }}</div></template></el-table-column>
        <el-table-column label="主体状态" width="130"><template #default="{ row }"><el-tag :type="row.status === 'FROZEN' ? 'danger' : 'success'">{{ row.status === 'FROZEN' ? '已冻结' : '正常' }}</el-tag><div class="muted entity-state">{{ row.established ? "已完成首次接入" : "尚未完成首次接入" }}</div></template></el-table-column>
        <el-table-column label="归属采购人" min-width="150"><template #default="{ row }">
          <el-tooltip :content="row.buyer_id ? `员工 ID ${row.buyer_id}` : '还没有任何归属流水'" placement="top">
            <span :class="{ muted: !row.buyer_name }">{{ row.buyer_name || "未分配" }}</span>
          </el-tooltip>

          <div class="muted">{{ row.can_edit ? "当前账号可维护" : "只读" }}</div>
        </template></el-table-column>
        <el-table-column v-if="showContact" label="更新时间" min-width="160"><template #default="{ row }">{{ formatDate(row.updated_at) }}</template></el-table-column>
        <!-- 操作列收口（v2 任务 07）：高频入口留成文字按钮，低频收进 ⋯。
             上个版本 4 个按钮要 330px，整表超出容器、必须横向滚动才看得见。 -->
        <el-table-column label="操作" width="200"><template #default="{ row }">
          <el-button link type="primary" size="small" @click="openF12(row)">合同 / 授信</el-button>
          <el-button link type="primary" size="small" :disabled="!row.can_edit" @click="resetForm(row)">维护</el-button>
          <el-dropdown trigger="click" @command="(command: string) => onRowCommand(command, row)">
            <el-button link type="primary" size="small" aria-label="更多操作">⋯</el-button>
            <template #dropdown>
              <el-dropdown-menu>
                <!-- 「变更归属」只有 PLATFORM_ADMIN 能用；收进下拉也要保留权限判断，别把 403 提前变成可点。 -->
                <el-dropdown-item command="buyer" :disabled="!canChangeBuyer">变更归属采购人</el-dropdown-item>
                <el-dropdown-item command="merge">合并预览</el-dropdown-item>
                <!-- 需求 10：税率独立维护（留空=未登记、0=明确零税率，单独留痕）。 -->
                <el-dropdown-item command="tax" :disabled="!row.can_edit">维护税率</el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </template></el-table-column>
      </el-table>
    </div>
    <div class="catalog-pagination"><el-pagination :current-page="page" :page-size="size" :total="total" layout="total, prev, pager, next" @current-change="changePage" /></div>
  </section>

  <SupplierProfileForm v-model="dialogOpen" :profile="current" :aliases-supported="aliasesSupported" :saving="saving" :reloading="reloadingConflict" :reload-key="profileReloadKey" :conflict="saveConflict" :error="saveError" @save="save" @reload="reloadConflictProfile" />
  <SupplierMergePreviewDialog v-model="mergePreviewOpen" :source="mergePreviewSource" />
  <SubjectDuplicateDialog v-model="duplicateOpen" pool="SUPPLIER" :message="duplicateMessage" :candidates="duplicateCandidates" @open="openDuplicateArchive" />

  <!-- 变更归属采购人（v2 任务 06）：只追加流水，不覆盖历史 -->
  <el-dialog v-model="buyerOpen" :title="`变更归属采购人 · ${buyerTarget?.name || ''}`" width="min(520px, 94vw)" :close-on-click-modal="false">
    <el-alert v-if="buyerError" :title="buyerError" type="error" :closable="false" show-icon />
    <el-form label-position="top" :disabled="buyerSaving">
      <el-form-item label="归属采购人" required>
        <el-select v-model="buyerForm.staffId" filterable :loading="buyerPeopleLoading" placeholder="选择启用中的内部员工" style="width: 100%">
          <el-option v-for="person in buyerPeople" :key="person.id" :label="person.name" :value="String(person.id)" />
        </el-select>
        <small class="muted">当前：{{ buyerTarget?.buyer_name || "未分配" }}</small>
      </el-form-item>
      <el-form-item label="变更原因" required>
        <el-input v-model="buyerForm.reason" type="textarea" :rows="3" maxlength="500" placeholder="例如：原采购人离职，转交 林舟 跟进" />
      </el-form-item>
    </el-form>
    <p class="muted">变更会追加一条归属流水并推进修订号；合同/授信随之对新的归属人可写。</p>
    <template #footer>
      <el-button :disabled="buyerSaving" @click="buyerOpen = false">取消</el-button>
      <el-button type="primary" :loading="buyerSaving" @click="submitBuyerChange">确认变更{{ buyerName ? `为 ${buyerName}` : "" }}</el-button>
    </template>
  </el-dialog>

  <!-- 税率独立维护（需求 10 §4.3）：留空与 0 是两件事，说明必填，成功后带维护人。 -->
  <el-dialog v-model="taxOpen" :title="`维护税率 · ${taxTarget?.name || ''}`" width="min(460px, 94vw)" :close-on-click-modal="false">
    <el-alert v-if="taxError" :title="taxError" type="error" :closable="false" show-icon />
    <el-form label-position="top" :disabled="taxSaving">
      <el-form-item label="税率（百分比）">
        <el-input v-model="taxForm.percent" inputmode="decimal" placeholder="留空 = 未登记；填 0 表示明确零税率" />
        <small class="muted">当前：{{ formatTax(taxTarget?.tax_rate ?? null) }}。留空与 0 保存结果不同：留空是「没登记」，0 是「确认不征税」。</small>
      </el-form-item>
      <el-form-item label="修改说明" required>
        <el-input v-model="taxForm.note" type="textarea" :rows="2" maxlength="200" show-word-limit placeholder="例如：按合同约定确认零税率 / 待对方确认，先清空" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="taxSaving" @click="taxOpen = false">取消</el-button>
      <el-button type="primary" :loading="taxSaving" @click="submitTax">保存</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="f12Open" :title="`${f12Supplier?.name || '供应商'} · 合同与授信`" width="min(900px, 96vw)" destroy-on-close>
    <F12SubjectPanel v-if="f12Supplier" subject-type="SUPPLIER" :subject-id="f12Supplier.id" :can-manage="f12Supplier.can_edit" :currency="f12Supplier.region === 'OVERSEAS' ? 'USD' : 'CNY'" @changed="load" />
  </el-dialog>
</template>

<style scoped>
.supplier-entity-panel{padding:22px}.heading-actions{display:flex;gap:10px}.entity-filters{display:flex;gap:10px;max-width:700px;margin:18px 0}.entity-filters>.el-input{max-width:350px}.entity-filters>.el-select{width:160px}.supplier-entity-table{min-height:280px}.entity-state{margin-top:5px}.entity-form-grid{display:grid;grid-template-columns:1fr 1fr;column-gap:18px}.entity-form-grid :deep(.el-select){width:100%}.catalog-pagination{display:flex;justify-content:flex-end;padding-top:16px}.muted{color:#8a9099;font-size:12px;margin-top:5px}.mono{font-family:ui-monospace,SFMono-Regular,Consolas,monospace}@media(max-width:700px){.entity-filters{display:grid;grid-template-columns:1fr}.entity-filters>.el-input,.entity-filters>.el-select{max-width:none;width:100%}.entity-form-grid{grid-template-columns:1fr}.heading-actions{flex-wrap:wrap}}

/* 需求 11：组合列（一格两行 + 两个可点表头），与客户侧同式。 */
.combo-head{display:flex;flex-direction:column;align-items:flex-start;line-height:1.35}
.combo-head-btn{padding:0;border:0;background:none;font:inherit;color:var(--app-text-muted);cursor:pointer}
.combo-head-btn:hover{color:var(--el-color-primary)}
.combo-head-btn.active{color:var(--el-color-primary);font-weight:600}
.combo-cell{display:flex;flex-direction:column;line-height:1.35}
</style>
