<script setup lang="ts">
import { priceUnitText, quoteApprovalApi, APPROVAL_STATUS_LABELS, APPROVAL_STATUS_TYPES, type QuoteApprovalSummaryDTO, type QuoteApprovalDTO } from "../../../api/customerQuoteApproval";
import { modelTypeLabels } from "../../../api/standardModels.contract";
import QuoteApprovalPanel from "./QuoteApprovalPanel.vue";
import QuoteRecordDialog from "./QuoteRecordDialog.vue";
import SubjectCreditSummary from "../subjects/SubjectCreditSummary.vue";
import { customerCountries, registrationCountryLabel, registrationNumberLabel } from "../../../domain/registrationCountries";
import { computed, onMounted, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { allWorkspaceRows, customerWorkspaceApi, type CustomerQuoteRow, type CustomerWorkspaceRow } from "../../../api/customerWorkspace";
import { customerDetailApi } from "../../../api/customerDetail";
import { customerQuotesApi, type QuoteForEditLineDTO } from "../../../api/customerQuotes";
import { listQuoteSources, type ResourceQuoteCandidate } from "../../../api/quoteCandidates";
import { resourceConnectivityConclusion, resourceConnectivityLatency } from "../../../api/resources.contract";
import { ApiError } from "../../../domain/common";
import { formatDateTime } from "../../../domain/date";
import { isDecimalAmount } from "../../../domain/money";
import { formatSupplierTaxRate } from "../../../domain/supplierTax";
import Decimal from "decimal.js";
import { PERMISSIONS } from "../../../domain/permissions";
import { usePermissionStore } from "../../../stores/permission";
import { useSessionStore } from "../../../stores/session";
import { workbenchApi, type WorkbenchPersonDTO } from "../../../modules/workbench/api/workbench";
import { platformLabelOf } from "../../../api/subjectPlatformAccounts";
import { subjectConflictsFrom, type SubjectConflict } from "../../../domain/subjectConflict";
// 需求 06：金额反算（BigInt 精确十进制，与后端 quote_calc 同口径）。
import { computeAmountReprice } from "../../../domain/quoteAmount";

const route = useRoute();
const router = useRouter();
const permissions = usePermissionStore();
const session = useSessionStore();
const canCreateCustomer = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_EDIT));
const canQuoteView = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_VIEW));
const canQuote = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT));

// 「看全开、改按责任」：客户对所有人可见，但报价只能由
// 主体责任人（客户归属销售）/ 领导 / 运营 修改与导出（2026-12-11 产品口径）。
// 当前办理人（运营/商务派单）后端放行；前端拿不到派单信息，这里按角色覆盖最常见的运营场景。
const quoteOwnerID = computed(() => {
  if (!form.customerId) return 0;
  const row = rows.value.find(item => String(item.id) === String(form.customerId));
  return Number(row?.owner_sales_operator_id || 0);
});
const canWriteAnyQuote = computed(() => {
  const roles = session.user?.roleCodes ?? [];
  return roles.includes("LEADER") || roles.includes("OPS");
});
const canEditQuote = computed(() => {
  if (!canQuote.value) return false;
  // 未选客户时可准备报价，提交前校验具体客户及归属。
  if (!form.customerId) return true;
  if (!rows.value.some(row => String(row.id) === form.customerId)) return false;
  if (canWriteAnyQuote.value) return true;
  return !quoteOwnerID.value || Number(session.user?.staffId) === quoteOwnerID.value;
});

const message = (value: unknown) => value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";
const positiveId = (value: string) => /^[1-9]\d*$/.test(value.trim()) && Number.isSafeInteger(Number(value));

const activeTab = ref<"list" | "quote">("list");
const quoteView = ref<"edit" | "records" | "approvals" | "logs">("edit");

function unique(values: string[]) {
  return Array.from(new Set(values.filter(Boolean)));
}
// 需求 11：注册地区可为空（商机可以没有地区）→ 显示「未记录」，绝不落到「国内」。
const regionText = (region: string) => region === "OVERSEAS" ? "海外" : region === "CN" ? "国内" : "未记录";
// 主体分类由 region 派生，缺失时显示「未知」（与「未记录」是两种不同表述，别都写成「—」）。
const subjectAttributeText = (value?: string) => value === "DOMESTIC" ? "国内主体" : value === "OVERSEAS" ? "海外主体" : "待核对";

/**
 * 组合列「注册地 / 主体分类」的两个排序键（需求 11 §6.1）。
 *
 * 为什么不用 el-table 的 sortable：它是**列级**绑定，一列只能挂一个排序键；
 * 而这一格要"点注册地按地区排、点分类按分类排"。所以自己维护 key+order，
 * 表头两个 span 分别点击，表格数据走 sortedRows。客户列表是一次取满 200 条
 * 在前端过滤的，所以排序在全集上生效（不是只排当前页）。
 */
const listTable = ref<{ clearSort: () => void }>();
const comboSort = reactive({ key: "" as "" | "region" | "subject", order: "asc" as "asc" | "desc" });
function toggleComboSort(key: "region" | "subject") {
  listTable.value?.clearSort();
  if (comboSort.key === key) comboSort.order = comboSort.order === "asc" ? "desc" : "asc";
  else { comboSort.key = key; comboSort.order = "asc"; }
}
const currencyText = (currency: string) => currency === "USD" ? "美元 USD" : "人民币 CNY";


// ---------------- 客户列表 ----------------
const rows = ref<CustomerWorkspaceRow[]>([]);
const loading = ref(false);
const loadError = ref("");

/**
 * 列表筛选（B3b 坑 2）：做成独立详情路由后，从详情返回列表会重新 onMounted，
 * 纯内存态会让 7 个筛选条件全部丢失，用户会当 bug 报。
 * 这里落 sessionStorage（不用 query：避免 URL 变脏、分享链接语义变化；不用全局 store：页面级状态不该跨页面共享）。
 */
const FILTERS_STORAGE_KEY = "customer-workspace:filters";
type CustomerFilters = {
  /** 0.4.5 需求 3.2：按客户正式名称或内部备注名匹配（曾用名已退出搜索）。 */
  keyword: string;
  owners: string[]; platforms: string[]; contracts: string[]; stages: string[]; handlings: string[];
};
const emptyFilters = (): CustomerFilters => ({
  keyword: "", owners: [], platforms: [], contracts: [], stages: [], handlings: [],
});
function readFilters(): CustomerFilters {
  const base = emptyFilters();
  try {
    const raw = sessionStorage.getItem(FILTERS_STORAGE_KEY);
    if (!raw) return base;
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return base;
    for (const key of Object.keys(base) as (keyof CustomerFilters)[]) {
      const value = (parsed as Record<string, unknown>)[key];
      if (key === "keyword") {
        if (typeof value === "string") base.keyword = value;
        continue;
      }
      if (Array.isArray(value)) base[key] = value.filter((item): item is string => typeof item === "string");
    }
  } catch {
    // 存储损坏就当没存过：筛选丢失比整页报错好。
  }
  return base;
}
const filters = reactive<CustomerFilters>(readFilters());
// 持久化只由这个 watch 负责（resetFilters 不再单独 removeItem）：
// 全部为空时**移除** key 而不是写回 `{"names":[],...}`——
// 否则「重置」之后 storage 里仍有一条"看起来有筛选"的空记录，排查时会被误判成没清干净。
watch(filters, value => {
  const empty = Object.entries(value).every(([key, item]) => key === "keyword" ? item === "" : item.length === 0);
  try {
    if (empty) {
      sessionStorage.removeItem(FILTERS_STORAGE_KEY);
    } else {
      sessionStorage.setItem(FILTERS_STORAGE_KEY, JSON.stringify(value));
    }
  } catch {
    // 隐私模式/配额满：静默忽略，不影响筛选本身可用。
  }
}, { deep: true });

function ownerDisplay(row: CustomerWorkspaceRow): string {
  return row.owner_name || "未确定";
}
function accessPlatformLabels(row: CustomerWorkspaceRow): string[] {
  const known = (row.opened_platforms ?? []).map(platformLabelOf);
  if (row.has_unrecorded_platform) known.push("待核对");
  return known.length ? known : ["未接入"];
}

const options = computed(() => ({
  owners: unique(rows.value.map(ownerDisplay)),
  platforms: unique([
    "TokenHub 国内", "TokenHub 国外", "TokenMall", "SuperToken", "未接入", "待核对",
    ...rows.value.flatMap(accessPlatformLabels),
  ]),
  contracts: unique(rows.value.map(row => row.contract_status)),
  stages: unique(rows.value.map(row => row.cooperation_stage)),
  handlings: unique(rows.value.map(row => row.handling_status)),
}));

const filteredRows = computed(() => rows.value.filter(row => {
  const keyword = filters.keyword.trim().toLowerCase();
  if (keyword && !row.name.toLowerCase().includes(keyword) && !(row.internal_remark || "").toLowerCase().includes(keyword)) return false;
  if (filters.owners.length && !filters.owners.includes(ownerDisplay(row))) return false;
  if (filters.platforms.length) {
    const labels = accessPlatformLabels(row);
    if (!filters.platforms.some(selected => labels.includes(selected))) return false;
  }
  if (filters.contracts.length && !filters.contracts.includes(row.contract_status)) return false;
  if (filters.stages.length && !filters.stages.includes(row.cooperation_stage)) return false;
  if (filters.handlings.length && !filters.handlings.includes(row.handling_status)) return false;
  return true;
}));

const sortedRows = computed(() => {
  if (!comboSort.key) return filteredRows.value;
  const read = (row: CustomerWorkspaceRow) => comboSort.key === "region" ? registrationCountryLabel(row.registration_country) : subjectAttributeText(row.subject_attribute);
  const factor = comboSort.order === "asc" ? 1 : -1;
  return [...filteredRows.value].sort((left, right) => read(left).localeCompare(read(right), "zh-Hans-CN") * factor);
});

async function loadCustomers() {
  loading.value = true;
  loadError.value = "";
  try {
    rows.value = await allWorkspaceRows((page, size) => customerWorkspaceApi.customers({ page, size }));
  } catch (error) {
    rows.value = [];
    loadError.value = message(error);
  } finally {
    loading.value = false;
  }
}
// 分币种比较，不把不同币种相加。
function compareCredits(a: CustomerWorkspaceRow, b: CustomerWorkspaceRow) {
  const totals = (row: CustomerWorkspaceRow) => new Map(row.credit_totals?.map(item => [item.currency, item.amount]));
  const left = totals(a), right = totals(b);
  for (const currency of [...new Set([...left.keys(), ...right.keys()])].sort()) {
    const order = new Decimal(left.get(currency) ?? "-1").cmp(right.get(currency) ?? "-1");
    if (order) return order;
  }
  return 0;
}
function resetFilters() {
  listTable.value?.clearSort();
  comboSort.key = "";
  // 只清内存态：storage 的清理由上面的 watch 统一负责（全空即 removeItem），
  // 两处都写会出现"先 remove 再被 watch 回写"的竞态——QA 实测过这个现象。
  Object.assign(filters, emptyFilters());
}

// ---------------- 报价单 ----------------
const quoteRows = ref<CustomerQuoteRow[]>([]);
const quoteLoading = ref(false);
const quoteError = ref("");
const approvalRows = ref<QuoteApprovalSummaryDTO[]>([]);

const form = reactive({
  customerId: "",
  customerName: "",
  /** 我方签约主体：原型是可填的空输入框（不锁死成系统默认主体）。 */
  ourCompany: "",
  // 原型：区域不选就点「添加模型」会拦。默认留空，逼一次显式选择。
  region: "",
  currency: "CNY",
  remark: "",
});

// 报价行按「模型」口径（对齐原型）：一行 = 一个模型 + 一个供应来源。
// 采购系数与报价系数都是"对官方价的倍数"，与具体价项无关，
// 所以一个模型一行就能覆盖它的全部价项（输入/输出…），提交时再逐项换算单价。
interface QuoteItem { key: string; label: string; amount: string; unitCost: string; currency: string; condition: string; unit: string }
interface QuoteLine {
  /** 模型分组键：官方 ID + 模型公司，用于同模型多来源之间切换与去重。 */
  modelKey: string;
  /** 当前选中的供应来源（一个 resource 就是"某供应商的某模型"）。 */
  resourceId: string;
  modelName: string;
  company: string;
  supplierName: string;
  region: string;
  coefficient: string;
  /** 来源最近一次测试结果，随候选一起带过来（原型报价行要展示）。 */
  connectionMS: string;
  rps: string;
  tps: string;
  cacheHitRate: string;
  currency: string;
  /** 该来源的全部官方价项；提交时按报价系数逐项换算单价。 */
  items: QuoteItem[];
  /** 目标毛利率（百分数，15 表示 15%）。 */
  margin: string;
  /** 报价系数 = 报价单价 ÷ 官方价 = 采购系数 ÷ (1 − 毛利率)。 */
  quoteCoefficient: string;
  /**
   * 计价方式（需求 06，**逐行独立**）：
   *   COEFFICIENT 原倍率报价（填毛利率/系数，沿用 6 位口径）
   *   AMOUNT      基准金额报价（填销售金额，反算 3 位系数）
   */
  pricingMode: "COEFFICIENT" | "AMOUNT";
  /** 金额模式填的销售金额原值（系数模式为空串）。 */
  amountInput: string;
  /** 金额模式基于哪个价项反算（默认该行第一个有官方价的价项）。 */
  amountBaseKey: string;
}

const lines = ref<QuoteLine[]>([]);
/** 模型 → 该模型全部可用来源（行内换供应商、对比来源都用它）。 */
const sourcesByModel = ref(new Map<string, ResourceQuoteCandidate[]>());
/**
 * 毛利不再设红线（后端 min_gross_margin=0，只保「不低于采购成本」这条成本底线）。
 * 只剩一条提示线：毛利率 ≤ 3% 时提交前弹「严重报价提示」，销售点「已知悉」才继续——
 * 与原型一致：平台只提示风险，把关交给审批人。
 */
const ALERT_MARGIN = 3;
const DEFAULT_MARGIN = "";
// 需求 10：授信/报价的币种不再取主体的历史 settlement_currency，一律按业务区域派生。
const customerOptions = computed(() => rows.value.map(row => ({
  id: String(row.id), name: row.name, region: row.region, owner: row.owner_name, tax: row.tax_rate, platforms: accessPlatformLabels(row),
})));
// 需求 11：报价单「关联客户」不再提供「+ 新建客户」。
// 建档入口统一收到客户管理页的「新增商机」（原型 :21888 也只有那一个入口）；
// 在这里顺手建客户会绕过 established=false 的商机语义，也绕过销售归属的默认值。

/** 结算币种跟业务区域走：国内=人民币、海外=美元（需求 10 起不再读主体的历史 settlement_currency）。 */
const selectedCustomer = computed(() => customerOptions.value.find(item => item.id === form.customerId));
const currencyOfRegion = (region: string) => region === "OVERSEAS" ? "USD" : "CNY";
// 业务区域一变，之前选的模型可能来自另一个区域（海外客户买国内节点这种组合不成立），
// 统一清空并明确告知，避免带着混区明细继续提交。
function clearLinesOnRegionChange(next: string) {
  const prev = form.region;
  form.region = next;
  if (prev !== next && lines.value.length) {
    if (repriceHint.value) clearRepriceParams();
    const count = lines.value.length;
    resetLines();
    ElMessage.warning(`业务区域已切换为${regionText(next)}，已清空 ${count} 个${regionText(prev)}模型，请重新选择对应区域的资源。`);
  }
}

function onRegionChange(region: string) {
  clearLinesOnRegionChange(region);
  form.currency = currencyOfRegion(region);
}

const draftKey = () => "customer-quote-draft/" + session.user?.staffId;
function onCustomerChange(customerId = "") {
  if (customerId === "new") customerId = "";
  if (form.customerId !== customerId) {
    resetLines();
    editingQuote.value = null;
    form.customerId = customerId;
    form.remark = "";
    form.region = "";
    form.ourCompany = "";
  }
  if (repriceHint.value) clearRepriceParams();
  const option = customerOptions.value.find(item => item.id === customerId);
  if (!option) {
    form.customerName = "";
    return;
  }
  form.customerName = option.name;
  if (!form.region && option.region) onRegionChange(option.region);
}

// 关联客户变化时不再重算基准价——资源口径的基准价来自候选资源的采购成本。

/**
 * 需求 09：重新报价上下文（从客户接入列表点「重新报价」进来时带的路由参数）。
 *
 * 只做三件事：预填客户 / 平台（币种跟着平台）/ 给一条提示条。
 * **不预填报价系数**（预填会让人以为"不改也能提交"），
 * **不预选采购参考来源**（需求明确要人自己选），也不往库里写任何东西。
 */
const repriceHint = ref(false);
const prefillBusy = ref(false);
function clearRepriceParams() {
  repriceHint.value = false;
  const { model_id, platform, reprice_link, ...query } = route.query;
  void router.replace({ path: route.path, query });
}
function resetLines() {
  lines.value = [];
  sourcesByModel.value = new Map();
  expandedModels.value = [];
  billingModels.value = [];
}
async function applyRepricePrefill(params: { customerID: string; modelID: string; platform: string; linkID: string }) {
  prefillBusy.value = true;
  try {
    const ctx = await customerWorkspaceApi.repriceContext(params.linkID);
    if (ctx.customer_id !== params.customerID || ctx.standard_model_id !== params.modelID || ctx.platform !== params.platform || ctx.has_pending_reprice) {
      throw new Error("重新报价的模型、平台或办理状态已变化，请返回客户详情核对。");
    }
    form.customerId = ctx.customer_id;
    form.customerName = ctx.customer_name;
    onRegionChange(ctx.platform);
    repriceHint.value = true;
    const result = await listQuoteSources(ctx.model_name, ctx.platform);
    const sources = result.filter(row => row.standard_model_id === ctx.standard_model_id && row.region === ctx.platform).sort(byCost);
    const key = ctx.standard_model_id;
    sourcesByModel.value.set(key, sources);
    lines.value = [unpricedLine(key, ctx.model_name, sources[0]?.company || "")];
    if (!sources.length) ElMessage.warning("该模型在本平台暂无可报价的供应资源。");
  } catch (error) {
    ElMessage.error(message(error));
  } finally {
    prefillBusy.value = false;
  }
}

function startNewQuote(row?: CustomerWorkspaceRow) {
  activeTab.value = "quote";
  quoteView.value = "edit";
  // 手动新建/继续编辑一律退出「关联重报」上下文，避免把上一张单的驳回范围带到新单上。
  editingQuote.value = null;
  // 需求 09：同理，手动新建也要退出「重新报价」上下文（否则提示条会一直挂着）。
  if (repriceHint.value) clearRepriceParams();
  form.customerId = row ? String(row.id) : "";
  form.customerName = row?.name || "";
  form.region = row?.region || "";
  form.currency = currencyOfRegion(form.region);
  form.remark = "";
  form.ourCompany = "";
  resetLines();
  if (row) onCustomerChange(String(row.id));
}

// 采购系数、报价系数都是"对官方价的倍数"，所以一个模型一个系数就能覆盖它全部价项：
//   报价系数 = 采购系数 ÷ (1 − 毛利率)；毛利率 = 1 − 采购系数 ÷ 报价系数。
// 服务端 floor 是"成本 ÷ (1 − 最低毛利)"，与这套换算是同一口径，填出来的价不会天然破线。
function decimal(text: string) {
  return /^\d+(\.\d+)?$/.test(text) ? new Decimal(text) : null;
}
function coefficientFromMargin(cost: string, percent: string) {
  const margin = decimal(percent);
  if (!margin || margin.gte(100) || !decimal(cost)?.isPositive()) return "";
  return new Decimal(cost).times(100).div(new Decimal(100).minus(margin)).toDecimalPlaces(6, Decimal.ROUND_CEIL).toFixed();
}
function marginOf(cost: string, sale: string) {
  const purchase = decimal(cost), price = decimal(sale);
  return purchase && price?.gt(0) ? price.minus(purchase).times(100).div(price) : null;
}
function marginFromCoefficient(cost: string, sale: string) {
  return marginOf(cost, sale)?.toFixed(2) ?? "";
}
function onMarginChange(line: QuoteLine) {
  line.quoteCoefficient = coefficientFromMargin(line.coefficient, line.margin);
}
function onQuoteCoefficientChange(line: QuoteLine) {
  line.margin = marginFromCoefficient(line.coefficient, line.quoteCoefficient);
}
function sourcesOf(key: string) {
  return sourcesByModel.value.get(key) ?? [];
}
function selectedSource(line: QuoteLine) {
  return sourcesOf(line.modelKey).find(source => String(source.resource_id) === line.resourceId);
}
function sourceLabel(source: ResourceQuoteCandidate) {
  return [source.supplier_name, source.resource_type, source.supplier_model_id, source.coefficient].filter(Boolean).join(" · ");
}
function onSupplierChange(line: QuoteLine, id: string) {
  const source = sourcesOf(line.modelKey).find(item => String(item.resource_id) === id);
  if (!source) return;
  const next = buildLine(line.modelKey, source);
  next.pricingMode = line.pricingMode;
  if (next.pricingMode === "COEFFICIENT") {
    next.quoteCoefficient = line.quoteCoefficient;
    onQuoteCoefficientChange(next);
  }
  Object.assign(line, next);
}
const expandedModels = ref<string[]>([]);
const billingModels = ref<string[]>([]);
const openKeys = computed(() => [...new Set([...expandedModels.value, ...billingModels.value,
  ...lines.value.filter(line => line.pricingMode === "AMOUNT").map(line => line.modelKey)])]);
function toggleRow(keys: string[], key: string) {
  const index = keys.indexOf(key);
  if (index < 0) keys.push(key);
  else keys.splice(index, 1);
}
const pricingMode = ref<"margin" | "coefficient" | "increment">("margin");
const pricingValue = ref("");
const PRICING_MODES = [
  { value: "margin", label: "统一毛利率 %" },
  { value: "coefficient", label: "统一报价系数" },
  { value: "increment", label: "采购系数＋小数增量" },
] as const;
function applyPricing() {
  const value = decimal(pricingValue.value);
  if (!value?.gt(0) || (pricingMode.value === "margin" && value.gte(100))) return ElMessage.error("请填写有效的统一定价值");
  const targets = lines.value.filter(line => line.resourceId && line.pricingMode === "COEFFICIENT");
  if (!targets.length) return ElMessage.warning("请先为原倍率报价的模型选择供应资源");
  for (const line of targets) {
    if (pricingMode.value === "margin") {
      line.margin = pricingValue.value;
      onMarginChange(line);
    } else {
      line.quoteCoefficient = pricingMode.value === "increment" ? value.plus(line.coefficient).toFixed() : value.toFixed();
      onQuoteCoefficientChange(line);
    }
  }
  ElMessage.success(`已统一 ${targets.length} 个模型，金额报价和未选源的行保持不变`);
}
function priceFor(item: QuoteItem, line: QuoteLine) {
  const price = decimal(item.amount), ratio = decimal(line.quoteCoefficient);
  return price && ratio?.gt(0) ? price.times(ratio).toDecimalPlaces(8).toFixed() : "";
}
function amountBaseOf(line: QuoteLine) {
  return line.items.find(item => item.key === line.amountBaseKey);
}
function amountRepriceOf(line: QuoteLine) {
  const base = amountBaseOf(line);
  return line.pricingMode === "AMOUNT" && base ? computeAmountReprice(line.amountInput, base.amount) : null;
}
function onAmountInput(line: QuoteLine) {
  line.quoteCoefficient = amountRepriceOf(line)?.coefficient ?? "";
  onQuoteCoefficientChange(line);
}
function onPricingModeChangePerLine(line: QuoteLine) {
  if (line.pricingMode === "AMOUNT") onAmountInput(line);
}
function itemRowsOf(line: QuoteLine) {
  return line.items.map(item => {
    const official = decimal(item.amount);
    const purchase = decimal(item.unitCost)?.toFixed() ?? "";
    const sale = priceFor(item, line);
    return { ...item, official: official?.toFixed() ?? "未披露", purchase, sale, margin: marginOf(purchase, sale) };
  });
}
const marginText = (value: Decimal | null) => value ? value.toFixed(2) + "%" : "待核对";
function minimumMargin(line: QuoteLine) {
  const margins = itemRowsOf(line).flatMap(row => row.margin ? [row.margin] : []);
  return margins.length ? Decimal.min(...margins) : null;
}
function lineHint(line: QuoteLine) {
  if (!line.resourceId) return "";
  if (!decimal(line.quoteCoefficient)?.gt(0)) return line.pricingMode === "AMOUNT" ? "" : "待填报价系数";
  const margin = minimumMargin(line);
  if (!margin) return "毛利率待核对";
  if (margin.lt(0)) return "低于采购成本";
  return margin.lte(ALERT_MARGIN) ? "毛利率 ≤ 3%" : "";
}
function severeLines() {
  return lines.value.flatMap(line => {
    const margin = minimumMargin(line);
    return margin?.lte(ALERT_MARGIN) ? [{ modelName: line.modelName, margin: margin.toFixed(2) }] : [];
  });
}
function removeLine(key: string) {
  lines.value = lines.value.filter(line => line.modelKey !== key);
  expandedModels.value = expandedModels.value.filter(item => item !== key);
  billingModels.value = billingModels.value.filter(item => item !== key);
}
const byCost = (a: ResourceQuoteCandidate, b: ResourceQuoteCandidate) => new Decimal(a.coefficient).cmp(b.coefficient);
const unitText = (item: { unit_code: string; unit_quantity: string }) =>
  priceUnitText({ ...item, key: "", price: "", currency: "" }) || "待核对";
const comparisonLine = ref<QuoteLine>();
const pickerVisible = ref(false);
const pickerKeyword = ref("");
const pickerLoading = ref(false);
const pickerError = ref("");
const pickerRows = ref<ResourceQuoteCandidate[]>([]);
// 按标准模型选择，选取供应来源后带出该来源的全部价项。
const pickerSelected = reactive(new Set<string>());
let pickerSequence = 0;

/** 模型分组键：标准模型 ID 优先，旧数据按官方 ID，缺官方 ID 时退回模型名；再带上模型公司，避免同名不同厂。 */
function modelKeyOf(candidate: ResourceQuoteCandidate) {
  return candidate.standard_model_id || `${candidate.official_id || candidate.model_name}::${candidate.company || ""}`;
}
/** 弹窗里一行 = 一个模型，来源（供应商）在报价行里选，与原型一致。 */
interface PickerGroup {
  key: string; modelName: string; company: string; modelType: string; sources: ResourceQuoteCandidate[];
}
const pickerGroups = computed<PickerGroup[]>(() => {
  const groups = new Map<string, PickerGroup>();
  for (const row of pickerRows.value) {
    const key = modelKeyOf(row);
    let group = groups.get(key);
    if (!group) {
      group = { key, modelName: row.model_name, company: row.company || "—", modelType: row.model_type || "—", sources: [] };
      groups.set(key, group);
    }
    group.sources.push(row);
  }
  // 表头写的就是「供应商（采购系数升序）」：来源一律按系数从低到高排。
  groups.forEach(group => group.sources.sort(byCost));
  return [...groups.values()];
});
// 原型「选择报价模型」的四个筛选：供应商公司名称 / 模型公司 / 模型类型 / 部署节点。
// 候选集本来就是按客户区域拉全量，这里直接在前端筛，不再打接口。
const pickerFilter = reactive({ supplier: "", company: "", modelType: "", region: "" });
const pickerFilterOptions = computed(() => {
  const supplier = new Set<string>(), company = new Set<string>(), modelType = new Set<string>(), region = new Set<string>();
  for (const row of pickerRows.value) {
    if (row.supplier_name) supplier.add(row.supplier_name);
    if (row.company) company.add(row.company);
    if (row.model_type) modelType.add(row.model_type);
    if (row.region) region.add(row.region);
  }
  return { supplier: [...supplier].sort(), company: [...company].sort(), modelType: [...modelType].sort(), region: [...region].sort() };
});
/** 一个模型只要有任意来源命中「供应商 / 部署节点」，整行就保留（模型级展示、来源级筛选）。 */
const pickerVisibleGroups = computed(() => pickerGroups.value.filter(group => {
  const query = pickerKeyword.value.trim().toLowerCase();
  if (query && !group.sources.some(source => [source.model_name, source.official_id].some(value => value.toLowerCase().includes(query)))) return false;
  if (pickerFilter.company && group.company !== pickerFilter.company) return false;
  if (pickerFilter.modelType && group.modelType !== pickerFilter.modelType) return false;
  if (pickerFilter.supplier && !group.sources.some(source => source.supplier_name === pickerFilter.supplier)) return false;
  if (pickerFilter.region && !group.sources.some(source => source.region === pickerFilter.region)) return false;
  return true;
}));
function resetPickerFilter() {
  pickerKeyword.value = "";
  pickerFilter.supplier = "";
  pickerFilter.company = "";
  pickerFilter.modelType = "";
  pickerFilter.region = "";
}
/** 反选：只对当前筛选结果取反，不影响筛选之外的勾选（原型同口径）。 */
function invertPickerSelection() {
  for (const group of pickerVisibleGroups.value) {
    if (pickerSelected.has(group.key)) pickerSelected.delete(group.key); else pickerSelected.add(group.key);
  }
}

function coefficientRange(group: PickerGroup) {
  if (!group.sources.length) return "—";
  const values = group.sources.map(source => source.coefficient);
  return values.length === 1 ? values[0] : `${values[0]} – ${values[values.length - 1]}`;
}
async function openPicker() {
  if (!form.region) { ElMessage.error("请先选择客户业务区域"); return; }
  pickerVisible.value = true;
  pickerKeyword.value = "";
  resetPickerFilter();
  pickerSelected.clear();
  lines.value.forEach(line => pickerSelected.add(line.modelKey));
  pickerRows.value = [];
  const sequence = ++pickerSequence;
  pickerLoading.value = true;
  pickerError.value = "";
  try {
    const sources = await listQuoteSources("", form.region);
    if (sequence === pickerSequence) pickerRows.value = sources;
  } catch (error) {
    if (sequence === pickerSequence) pickerError.value = message(error);
  } finally {
    if (sequence === pickerSequence) pickerLoading.value = false;
  }
}
function togglePick(modelKey: string) {
  if (pickerSelected.has(modelKey)) pickerSelected.delete(modelKey); else pickerSelected.add(modelKey);
}
function selectAllGroups() {
  pickerVisibleGroups.value.forEach(group => pickerSelected.add(group.key));
}
/** 采购成本 = 官方价 × 采购系数（行内展示「成本」，与候选口径一致）。 */
function lineFromEdit(dto: QuoteForEditLineDTO): QuoteLine {
  const coefficient = dto.coefficient || "";
  const items = dto.price_items.map(item => ({
    key: item.item_key, label: item.label || item.item_key, amount: item.amount, unitCost: item.purchase_price || "",
    currency: item.currency, condition: item.condition || "—", unit: unitText(item),
  }));
  const quoteCoefficient = dto.quotation_coefficient || "";
  const margin = marginFromCoefficient(coefficient, quoteCoefficient);
  return {
    modelKey: String(dto.standard_model_id || "") || `${dto.official_id || dto.model_name}::${dto.company || ""}`,
    resourceId: String(dto.resource_id),
    modelName: dto.model_name,
    company: dto.company || "",
    supplierName: dto.supplier_name,
    region: dto.region,
    coefficient,
    // 实测指标随明细一起带回来：只填模型不给指标，销售会以为这个来源没跑过测试。
    connectionMS: dto.test_connection_ms || "",
    rps: dto.test_rps || "",
    tps: dto.test_tps || "",
    cacheHitRate: dto.test_cache_hit_rate || "",
    currency: items[0]?.currency || form.currency,
    items,
    margin,
    quoteCoefficient,
    // 需求 06：老单没有 pricing_mode（列默认 COEFFICIENT），amount_input 为空——
    // 切到金额模式时要提示「原单未记录金额」，不要凭空编一个。
    pricingMode: dto.pricing_mode === "AMOUNT" ? "AMOUNT" : "COEFFICIENT",
    amountInput: dto.amount_input || "",
    amountBaseKey: dto.amount_base_key || "",
  };
}

/** 一个来源 → 一条报价行；定价由经办人填写。 */
function buildLine(modelKey: string, source: ResourceQuoteCandidate): QuoteLine {
  return {
    modelKey,
    resourceId: String(source.resource_id),
    modelName: source.model_name,
    company: source.company || "",
    supplierName: source.supplier_name,
    region: source.region,
    coefficient: source.coefficient,
    connectionMS: source.test_connection_ms || "",
    rps: source.test_rps || "",
    tps: source.test_tps || "",
    cacheHitRate: source.test_cache_hit_rate || "",
    currency: source.price_items[0]?.currency || form.currency,
    items: source.price_items.map(item => ({ key: item.item_key, label: item.label, amount: item.amount, unitCost: item.unit_cost, currency: item.currency, condition: item.condition || "—", unit: unitText(item) })),
    margin: DEFAULT_MARGIN,
    quoteCoefficient: coefficientFromMargin(source.coefficient, DEFAULT_MARGIN),
    // 需求 06：新建行默认「原倍率」，金额模式由用户在该行显式切换。
    pricingMode: "COEFFICIENT",
    amountInput: "",
    amountBaseKey: "",
  };
}
function unpricedLine(modelKey: string, modelName: string, company: string): QuoteLine {
  return { modelKey, modelName, company, region: form.region, currency: form.currency, resourceId: "", supplierName: "",
    coefficient: "", connectionMS: "", rps: "", tps: "", cacheHitRate: "", items: [], margin: "", quoteCoefficient: "",
    pricingMode: "COEFFICIENT", amountInput: "", amountBaseKey: "" };
}
function confirmPicker() {
  for (const line of lines.value) if (!pickerSelected.has(line.modelKey)) removeLine(line.modelKey);
  for (const group of pickerGroups.value) {
    if (!pickerSelected.has(group.key)) continue;
    sourcesByModel.value.set(group.key, group.sources);
    if (!lines.value.some(line => line.modelKey === group.key)) {
      lines.value.push(unpricedLine(group.key, group.modelName, group.company));
    }
  }
  pickerVisible.value = false;
}
const missingBasis = computed(() => lines.value.some(line =>
  !line.resourceId || !line.items.length || line.items.some(item => !decimal(item.amount) || item.currency !== form.currency)
  || (line.pricingMode === "AMOUNT" && !amountRepriceOf(line))));
function validateBeforeSubmit() {
  if (!form.region) return "请先选择客户业务区域";
  if (!positiveId(form.customerId) && (!canCreateCustomer.value || !form.customerName.trim())) return "请先选择关联客户或填写新客户名称。";
  if (!form.ourCompany.trim()) return "请填写我方公司。";
  if (!lines.value.length) return "请至少添加一个模型。";
  if (missingBasis.value) return "请核对供应资源、计价币种和基准计费项。";
  const bad = lines.value.find(line => !positiveId(line.resourceId) || !isDecimalAmount(line.quoteCoefficient) || Number(line.quoteCoefficient) <= 0);
  if (bad) return `${bad.modelName} 的报价系数必须是大于 0 的普通十进制字符串。`;
  const over = lines.value.find(line => Number(line.margin) >= 100);
  if (over) return `${over.modelName} 的毛利率必须低于 100%。`;
  // 红线没了，但「卖得比采购成本还低」服务端仍会拒（floor = 采购成本），这里先拦一次给出人话。
  const under = lines.value.find(line => minimumMargin(line)?.lt(0));
  if (under) return `${under.modelName} 的报价低于采购成本，需走特价审批，不能直接提交。`;
  const unpriced = lines.value.find(line => line.items.some(item => !isDecimalAmount(priceFor(item, line), decimal(item.amount)?.isZero() === true)));
  if (unpriced) return `${unpriced.modelName} 有价项缺少官方价，无法换算报价单价。`;
  return "";
}

const submitting = ref(false);
// 新增沿用 0.3.3 的六项表单，主体分类、税率和结算币种在档案中展示。
const customerDialog = ref(false);
const creatingCustomer = ref(false);
const customerFormError = ref("");
const customerOwners = ref<WorkbenchPersonDTO[]>([]);
const duplicateCandidates = ref<SubjectConflict[]>([]);
function clearCreateFeedback() {
  customerFormError.value = "";
  duplicateCandidates.value = [];
}
function initialCustomerForm() {
  return {
    legalName: "", registrationCountry: "", uscc: "", contactName: "",
    ownerID: Number(session.user?.staffId || 0), remark: "",
  };
}
const customerForm = reactive(initialCustomerForm());

const registrationNotice = computed(() => {
  const code = customerForm.uscc.trim().toUpperCase();
  if (customerForm.registrationCountry !== "CN" || !code) return "";
  if (code.length !== 18) return "格式提醒：统一社会信用代码通常为 18 位。";
  // GB 32100 的字符集和校验权重，仅作输入提示，提交仍由建档接口校验。
  const alphabet = "0123456789ABCDEFGHJKLMNPQRTUWXY";
  if ([...code].some(char => !alphabet.includes(char))) return "格式提醒：统一社会信用代码含非常用字符。";
  const weights = [1, 3, 9, 27, 19, 26, 16, 17, 20, 29, 25, 13, 8, 24, 10, 30, 28];
  const sum = weights.reduce((total, weight, i) => total + weight * alphabet.indexOf(code.charAt(i)), 0);
  return alphabet[(31 - sum % 31) % 31] === code[17] ? "" : "格式提醒：请核对统一社会信用代码校验位。";
});

async function openCreateCustomerDialog() {
  Object.assign(customerForm, initialCustomerForm());
  clearCreateFeedback();
  const current = { id: customerForm.ownerID, name: session.user?.name || "" };
  customerOwners.value = current.id ? [current] : [];
  customerDialog.value = true;
  try {
    const people = await workbenchApi.people();
    if (!current.id && !customerForm.ownerID) {
      // 本地开发身份没有 staffId，仅在姓名唯一匹配时回填。
      const matches = people.filter(person => person.name === current.name);
      if (matches.length === 1) customerForm.ownerID = matches[0].id;
    }
    customerOwners.value = current.id && !people.some(person => person.id === current.id)
      ? [current, ...people] : people;
  } catch {
    ElMessage.warning("内部成员列表加载失败，请重新打开新增商机重试。");
  }
}

async function submitCreateCustomer() {
  if (creatingCustomer.value) return;
  clearCreateFeedback();
  const legalName = customerForm.legalName.trim();
  if (!legalName) { ElMessage.error("客户名称必填"); return; }
  if (!customerForm.ownerID) { ElMessage.error("销售负责人须为当前合法内部成员"); return; }
  creatingCustomer.value = true;
  try {
    const profile = await customerDetailApi.createCustomer({
      legal_name: legalName,
      subject_type: "COMPANY",
      contact_name: customerForm.contactName.trim() || undefined,
      owner_sales_operator_id: customerForm.ownerID,
      remark: customerForm.remark.trim() || undefined,
      registration_country: customerForm.registrationCountry || undefined,
      uscc: customerForm.uscc.trim() || undefined,
      reason: "新增商机",
    });
    customerDialog.value = false;
    await router.push(`/internal/customers/${profile.id}`);
  } catch (value) {
    duplicateCandidates.value = subjectConflictsFrom(value);
    customerFormError.value = message(value) || "客户创建失败，请重试。";
  } finally {
    creatingCustomer.value = false;
  }
}

function openDuplicateArchive(candidate: SubjectConflict) {
  customerDialog.value = false;
  void router.push(`/internal/customers/${candidate.id}`);
}

/**
 * 提交/保存/导出的统一入口：先做「严重报价提示」拦截。
 * 平台不设毛利红线，只有毛利率 ≤ 3% 时要销售明确知悉一次（点「已知悉」）才继续，与原型一致。
 */
const severeVisible = ref(false);
const severeRows = ref<Array<{ modelName: string; margin: string }>>([]);
let severeNext: null | (() => void) = null;
function requestSave(exportAfter: boolean, exportFormat: "xlsx" | "detail" = "xlsx") {
  // 先做基础校验：客户没选、系数没填这类硬问题不该被"严重报价提示"挡在前面。
  const invalid = validateBeforeSubmit();
  if (invalid) { ElMessage.error(invalid); return; }
  const risky = severeLines();
  if (risky.length) {
    severeRows.value = risky;
    severeNext = () => void saveDraft(exportAfter, exportFormat);
    severeVisible.value = true;
    return;
  }
  severeNext = null;
  void saveDraft(exportAfter, exportFormat);
}
function acknowledgeSevere() {
  const action = severeNext;
  severeNext = null;
  severeVisible.value = false;
  action?.();
}
async function saveDraft(exportAfter: boolean, exportFormat: "xlsx" | "detail" = "xlsx") {
  const invalid = validateBeforeSubmit();
  if (invalid) { ElMessage.error(invalid); return; }
  if (submitting.value) return;
  submitting.value = true;
  try {
    const customerId = form.customerId;
    if (!customerId && !exportAfter) {
      sessionStorage.setItem(draftKey(), JSON.stringify({ form, lines: lines.value, savedAt: new Date().toISOString() }));
      ElMessage.success("新客户草稿已保存在本次浏览器会话中。");
      return;
    }
    const validTo = new Date(Date.now() + 30 * 24 * 3600 * 1000).toISOString();
    // 一条报价行（模型 + 来源）展开成该来源的全部价项：单价 = 官方价 × 报价系数。
    // 系数一并提交——它是主数据，导出按系数出，不能事后从单价倒推。
    // 需求 06：金额模式只把「金额 + 计价方式」挂在**基准价项**那一行上；
    // 同一模型的其他价项仍按系数口径提交（它们的单价 = 官方价 × 同一个系数）。
    // 服务端对 AMOUNT 行会按金额重算并比对，对其他行沿用 1% 自洽容差。
    const items = lines.value.flatMap(line => line.items.map(item => {
      const isAmountBase = line.pricingMode === "AMOUNT"
        && line.amountBaseKey === item.key
        && line.amountInput.trim() !== "";
      return {
        resourceId: line.resourceId,
        priceItemKey: item.key,
        unitPrice: priceFor(item, line),
        coefficient: line.quoteCoefficient,
        ...(isAmountBase ? { pricingMode: "AMOUNT" as const, amountInput: line.amountInput.trim() } : {}),
      };
    }));
    const result = await customerQuotesApi.generateResource({ customerId, customerName: form.customerName.trim(), formal: exportAfter, exportSource: exportAfter, validTo, commercialTerms: form.remark.trim(), platform: form.region, ourCompany: form.ourCompany.trim(), items });
    if (exportAfter) {
      if (!customerId) {
        form.customerId = result.customerId;
        sessionStorage.removeItem(draftKey());
        await loadCustomers();
      }
      const created = { quote_id: result.id, quote_no: result.quoteNo };
      const blob = await customerQuotesApi.exportXlsx(created.quote_id, exportFormat);
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = `${created.quote_no}${exportFormat === "detail" ? "_detail" : ""}.xlsx`;
      link.click();
      URL.revokeObjectURL(url);
      ElMessage.success(`已生成正式报价单 ${created.quote_no}。`);
    } else {
      ElMessage.success(`报价草稿 #${result.id} 已保存。`);
    }
    // 已经落成新版本，「正在编辑 #x」的提示到此为止，避免下次误以为还在改那张旧单。
    editingQuote.value = null;
    // 需求 09：重新报价的上下文也用完了（这张单已经建出来），清参数免得下次进来还挂着提示。
    if (repriceHint.value) clearRepriceParams();
    await loadQuotes();
  } catch (error) {
    ElMessage.error(message(error));
  } finally {
    submitting.value = false;
  }
}

async function loadQuotes() {
  quoteLoading.value = true;
  quoteError.value = "";
  try {
    quoteRows.value = await allWorkspaceRows((page, size) => customerWorkspaceApi.quotes({ page, size }));
    await loadApprovals();
  } catch (error) {
    quoteRows.value = [];
    quoteError.value = message(error);
  } finally {
    quoteLoading.value = false;
  }
}

// 「报价记录」= 全部报价单（原型 3.10 第三步：新单在最上面，靠「当前状态」区分阶段）。
const isFormal = (row: CustomerQuoteRow) => Boolean(row.quote_no || row.exported_at || row.status === "FORMAL");
const record = ref<CustomerQuoteRow>();
const draftsOpen = ref(false);
const sessionDraft = ref<{ form: typeof form; lines: QuoteLine[]; savedAt: string }>();
function continueNewDraft() {
  const draft = sessionDraft.value;
  if (!draft || !canCreateCustomer.value) return;
  draftsOpen.value = false;
  resetLines();
  if (repriceHint.value) clearRepriceParams();
  editingQuote.value = null;
  Object.assign(form, draft.form, { customerId: "" });
  lines.value = draft.lines;
  void hydrateSourcePool(lines.value);
}
const drafts = computed(() => quoteRows.value.filter(row => !isFormal(row) && row.status === "DRAFT"));
function showDrafts() {
  const saved = canCreateCustomer.value && sessionStorage.getItem(draftKey());
  sessionDraft.value = saved ? JSON.parse(saved) : undefined;
  draftsOpen.value = true;
  void loadQuotes();
}
const pendingOnly = ref(true);
const quoteFilters = reactive({ operator: "", kind: "", range: null as string[] | null });
function resetQuoteFilters() {
  Object.assign(quoteFilters, { operator: "", kind: "", range: null });
}
function matches(operator: string, date: string, kind = "") {
  const range = quoteFilters.range;
  const day = formatDateTime(date, "", false).slice(0, 10);
  return (!quoteFilters.operator || operator === quoteFilters.operator) && (!quoteFilters.kind || quoteFilters.kind === kind)
    && (!range?.length || (day >= range[0] && day <= range[1]));
}
const exportedBy = (row: CustomerQuoteRow) => row.exported_by_name || row.owner_name || "未记录";
const recordRows = computed(() => quoteRows.value.filter(row => isFormal(row) && matches(exportedBy(row), row.exported_at || "")));
const byQuoteID = computed(() => new Map(quoteRows.value.map(row => [row.id, row])));
const quoteLabel = (id: number) => byQuoteID.value.get(id)?.quote_no || "#" + id;
const approvalError = ref("");
async function loadApprovals() {
  approvalError.value = "";
  try {
    approvalRows.value = await quoteApprovalApi.list(session.user?.canApproveCustomerQuote ? {} : { submittedBy: session.user?.staffId });
  } catch (error) {
    approvalRows.value = [];
    approvalError.value = message(error);
  }
}
const filteredApprovals = computed(() => approvalRows.value.filter(row =>
  (row.status === "PENDING") === pendingOnly.value && matches(row.submitted_name, pendingOnly.value ? row.submitted_at : row.decided_at || "", row.status))
  .sort((a, b) => pendingOnly.value ? 0 : (b.decided_at || "").localeCompare(a.decided_at || "")));
const logEvents = computed(() => {
  const events = quoteRows.value.filter(row => isFormal(row) || row.status === "DRAFT").map(row => ({
    event: isFormal(row) ? "导出报价单" : "保存草稿", operator: isFormal(row) ? exportedBy(row) : row.created_by_name || row.owner_name,
    at: row.exported_at || row.created_at, customer: row.customer_name, quoteID: row.id,
  }));
  for (const item of approvalRows.value) {
    const info = { customer: item.customer_name, quoteID: item.quote_id };
    events.push({ ...info, event: "提交报价审批", operator: item.submitted_name, at: item.submitted_at });
    if (item.decided_at) events.push({ ...info, event: APPROVAL_STATUS_LABELS[item.status] || item.status, operator: item.decided_name, at: item.decided_at });
  }
  return events.sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
});
const filteredLogs = computed(() => logEvents.value.filter(row => matches(row.operator, row.at, row.event)));
const operators = computed(() => unique(quoteView.value === "records" ? quoteRows.value.filter(isFormal).map(exportedBy)
  : quoteView.value === "approvals" ? approvalRows.value.map(item => item.submitted_name) : logEvents.value.map(item => item.operator)));
function switchQuoteView(view: typeof quoteView.value) {
  if (approvalDetail.value || route.query.approval) {
    approvalDetail.value = undefined;
    void router.replace({ path: route.path, query: { tab: "quote", view } });
  }
  resetQuoteFilters();
  quoteView.value = view;
  if (view !== "edit") void loadQuotes();
}
const approvalDetail = ref<QuoteApprovalDTO>();
const activeApplication = computed(() => approvalRows.value.find(item => item.id === approvalDetail.value?.id));
const approvalLoading = ref(false);
const fromRecords = computed(() => route.query.from === "records");
function openApproval(id: number, fromRecord = false) {
  record.value = undefined;
  void router.push({ path: route.path, query: { tab: "quote", view: "approvals", approval: String(id), ...(fromRecord ? { from: "records" } : {}) } });
}
async function showApproval(id: string) {
  activeTab.value = "quote";
  quoteView.value = "approvals";
  approvalDetail.value = undefined;
  approvalLoading.value = true;
  try {
    const detail = await quoteApprovalApi.get(id);
    if (route.query.approval !== id) return;
    approvalDetail.value = detail;
    pendingOnly.value = detail.status === "PENDING";
    window.scrollTo(0, 0);
  } catch (error) {
    if (route.query.approval === id) ElMessage.error(message(error));
  } finally {
    if (route.query.approval === id) approvalLoading.value = false;
  }
}
watch(() => route.query.approval, id => {
  if (canQuoteView.value && typeof id === "string" && positiveId(id)) void showApproval(id);
  else { approvalDetail.value = undefined; approvalLoading.value = false; }
}, { immediate: true });
function closeApproval() {
  const original = fromRecords.value && approvalDetail.value ? byQuoteID.value.get(approvalDetail.value.quote_id) : undefined;
  switchQuoteView(fromRecords.value ? "records" : "approvals");
  if (original) record.value = original;
}
function showDecision(result: QuoteApprovalDTO) {
  if (approvalDetail.value?.id !== result.id) return;
  approvalDetail.value = result;
  pendingOnly.value = false;
  void loadQuotes();
  void loadCustomers();
  window.scrollTo(0, 0);
}
function openApplicationFlow(result: QuoteApprovalDTO, modelId?: number) {
  void router.push({
    path: "/internal/customers/" + result.customer_id,
    query: { tab: !modelId && result.business_assignee_id ? "onboarding" : "models", flow_id: String(result.flow_id), change_model: modelId ? String(modelId) : undefined },
  });
}
function showOriginal(id: number) {
  record.value = byQuoteID.value.get(id);
  if (!record.value) ElMessage.error("暂时无法读取原正式报价");
}
function switchWorkspace(tab: "list" | "quote") {
  activeTab.value = tab;
  if (approvalDetail.value || route.query.approval) {
    approvalDetail.value = undefined;
    void router.replace({ path: route.path, query: tab === "quote" ? { tab: "quote", view: "approvals" } : {} });
  }
}

/**
 * 回填后补「来源池」：行内的「换供应商 / 对比来源」读的是它。
 *
 * 只补池里还没有的模型，且**必须包含当前行已在用的来源**才写入——
 * 否则当前资源已经下架（候选里查不到）时，下拉会显示空白，反而像是来源丢了。
 * 拉不到就静默放弃，保持「单来源摆文本」的既有表现，不打断回填。
 */
async function hydrateSourcePool(rows: QuoteLine[]) {
  const pool = sourcesByModel.value;
  await Promise.all(rows.map(async line => {
    if (pool.has(line.modelKey)) return;
    try {
      // 按该行自己的区域拉来源（回填的历史单可能跨区域），缺失时回落到表单区域。
      const result = await listQuoteSources(line.modelName, line.region || form.region);
      const grouped = new Map<string, ResourceQuoteCandidate[]>();
      for (const row of result) {
        const key = modelKeyOf(row);
        const list = grouped.get(key) ?? [];
        list.push(row);
        grouped.set(key, list);
      }
      const sources = grouped.get(line.modelKey);
      if (!sources?.some(source => String(source.resource_id) === line.resourceId)) return;
      pool.set(line.modelKey, sources);
    } catch {
      // 候选拉不到不影响回填：模型、价格、指标都已经在了。
    }
  }));

}

/** 当前正在编辑哪张已存在的单（新建报价时为 null）。只用于顶部提示，不参与提交。 */
const editingQuote = ref<{ id: number; versionNo: number; status: string } | null>(null);
const editLoading = ref(false);

/**
 * 继续编辑一张报价单：把它的模型、来源、已报价全部带回编辑器。
 *
 * 之前这里只填了客户就 `lines = []`，于是「继续编辑」实际是开一张空白单——
 * 销售看到的「模型 0 个」就是这么来的。现在按后端回填的明细重建报价行。
 */
async function openRowQuote(row: CustomerQuoteRow) {
  if (isFormal(row) || row.status !== "DRAFT") { record.value = row; return; }
  resetLines();
  activeTab.value = "quote";
  quoteView.value = "edit";
  form.customerId = String(row.customer_id);
  form.customerName = row.customer_name;
  // 我方公司随单存过就带出来；老单没存过则留空让销售补。
  form.ourCompany = row.our_company || "";
  lines.value = [];
  editingQuote.value = { id: Number(row.id), versionNo: row.version_no, status: row.status };
  editLoading.value = true;
  try {
    const detail = await customerQuotesApi.getForEdit(row.id);
    form.customerId = String(detail.customer_id);
    form.customerName = detail.customer_name || row.customer_name;
    form.ourCompany = detail.our_company || form.ourCompany;
    form.remark = detail.commercial_terms || "";
    onRegionChange(detail.lines[0]?.region || "");
    lines.value = detail.lines.map(lineFromEdit);
    // 来源池异步补，不阻塞回填（慢一步也不影响先看到模型与价格）。
    void hydrateSourcePool(lines.value);
    if (detail.skipped_items > 0) {
      ElMessage.warning(`这张单还有 ${detail.skipped_items} 条价目表口径的老明细带不过来，本次只带出 ${detail.lines.length} 个模型。`);
    }
  } catch (error) {
    ElMessage.error(message(error));
  } finally {
    editLoading.value = false;
  }
}

// ---------------- 详情与移交 ----------------
// 详情已改成独立路由页（B3b 第 1 项）：这里只负责跳转，原弹窗与 F12 面板都搬到详情页。
function openDetail(row: CustomerWorkspaceRow, tab: "models" | "onboarding" = "models") {
  void router.push({ path: `/internal/customers/${row.id}`, query: { tab } });
}

onMounted(async () => {
  await loadCustomers();
  const quotesReady = canQuoteView.value ? loadQuotes() : Promise.resolve();
  // 详情页「新建报价」会带 ?tab=quote&customer_id= 过来：预选关联客户，
  // 复用本页的编辑器（不把 380 行编辑器搬进详情页）。
  const preset = typeof route.query.customer_id === "string" ? route.query.customer_id : "";
  if (canQuoteView.value && route.query.tab === "quote") {
    activeTab.value = "quote";
    if (route.query.approval || route.query.view === "approvals") { quoteView.value = "approvals"; return; }
    if (route.query.view === "records" || route.query.view === "logs") { quoteView.value = route.query.view; return; }
    quoteView.value = "edit";
    if (positiveId(preset)) {
      const row = rows.value.find(item => String(item.id) === preset);
      startNewQuote(row);
    }
    // 需求 09：客户接入列表「重新报价」带 model_id + platform + reprice_link 过来。
    // 三者齐了才预填（缺一个都按普通新建处理，避免半截参数造出错单）。
    const modelID = typeof route.query.model_id === "string" ? route.query.model_id : "";
    const platform = typeof route.query.platform === "string" ? route.query.platform : "";
    const linkID = typeof route.query.reprice_link === "string" ? route.query.reprice_link : "";
    if (positiveId(preset) && positiveId(modelID) && linkID) {
      await applyRepricePrefill({ customerID: preset, modelID, platform, linkID });
    }
    // 客户详情「继续编辑」带 ?quote= 过来：把那张单的模型与报价带进编辑器。
    const quoteID = Number(route.query.quote);
    if (Number.isSafeInteger(quoteID) && quoteID > 0) {
      await quotesReady;
      const target = quoteRows.value.find(item => Number(item.id) === quoteID);
      if (target) void openRowQuote(target);
      else ElMessage.warning("要编辑的报价单不在当前列表里，可能已被清理。");
    }
  }
});
</script>

<template>
  <section class="customer-page">
    <div class="tabbar" :class="{ compact: activeTab === 'quote' }">
      <div class="tabbar-left">
        <button class="tab" :class="{ active: activeTab === 'list' }" @click="switchWorkspace('list')">客户列表</button>
        <button v-if="canQuoteView" class="tab" :class="{ active: activeTab === 'quote' }" @click="switchWorkspace('quote')">客户报价单</button>
      </div>
      <el-button v-if="activeTab === 'list' && canCreateCustomer" type="primary" :loading="creatingCustomer" @click="openCreateCustomerDialog">新增商机</el-button>
    </div>

    <!-- ================= 客户列表 ================= -->
    <div v-if="activeTab === 'list'" class="panel">
      <div class="filterbar">
        <el-select v-model="filters.owners" multiple filterable clearable collapse-tags placeholder="责任人  全部" class="flt">
          <el-option v-for="item in options.owners" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.platforms" multiple filterable clearable collapse-tags placeholder="接入平台  全部" class="flt">
          <el-option v-for="item in options.platforms" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.contracts" multiple filterable clearable collapse-tags placeholder="合同状态  全部" class="flt">
          <el-option v-for="item in options.contracts" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.stages" multiple filterable clearable collapse-tags placeholder="合作状态  全部" class="flt">
          <el-option v-for="item in options.stages" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.handlings" multiple filterable clearable collapse-tags placeholder="办理状态  全部" class="flt">
          <el-option v-for="item in options.handlings" :key="item" :label="item" :value="item" />
        </el-select>
        <el-input v-model="filters.keyword" class="flt keyword" placeholder="搜索客户名称或备注名" clearable aria-label="搜索客户名称或备注名" />
        <el-button @click="resetFilters">重置</el-button>
      </div>

      <el-alert v-if="loadError" :title="loadError" type="error" show-icon :closable="false">
        <el-button text @click="loadCustomers">重新加载</el-button>
      </el-alert>

      <el-table v-loading="loading" :data="sortedRows" row-key="id" class="grid customer-list" ref="listTable" @sort-change="comboSort.key = ''">
        <el-table-column label="客户名称" prop="name" sortable min-width="120">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name }}</div>
            <div v-if="row.internal_remark" class="muted">备注名：{{ row.internal_remark }}</div>
          </template>
        </el-table-column>
        <el-table-column label="责任人" prop="owner_name" sortable width="78">
          <template #default="{ row }">
            <span :class="{ muted: !row.owner_name }">{{ row.owner_name || "未确定" }}</span>
          </template>
        </el-table-column>
        <el-table-column min-width="142">
          <template #header>
            <div class="combo-head">
              <button v-for="key in (['region', 'subject'] as const)" :key="key" class="combo-head-btn" :class="{ active: comboSort.key === key }" @click="toggleComboSort(key)">
                {{ key === 'region' ? "注册地" : "/ 主体分类" }} {{ comboSort.key !== key ? "↕" : comboSort.order === 'asc' ? "↑" : "↓" }}
              </button>
            </div>
          </template>
          <template #default="{ row }">
            <div>{{ registrationCountryLabel(row.registration_country) }}</div>
            <el-tag size="small" type="info">{{ subjectAttributeText(row.subject_attribute) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="接入平台" sortable :sort-by="(row: CustomerWorkspaceRow) => accessPlatformLabels(row).join()" min-width="110">
          <template #default="{ row }">
            <el-tag v-for="label in accessPlatformLabels(row)" :key="label" type="info" size="small">{{ label }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="已开通模型数" sortable prop="opened_model_count" width="114" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.opened_model_count }}</span>
          </template>
        </el-table-column>
        <!-- 需求 10：credit_limit 是历史的单值字段，只作留档展示；真实授信以 credit_line 为准（见主体详情的授信凭证区）。 -->
        <el-table-column label="授信额度" width="124" align="right" sortable :sort-method="compareCredits">
          <template #default="{ row }">
            <SubjectCreditSummary :totals="row.credit_totals" :unrecorded="row.credit_unrecorded" :needs-review="row.credit_needs_review" />
          </template>
        </el-table-column>
        <el-table-column label="合同状态" prop="contract_status" sortable width="94">
          <template #default="{ row }">
            <el-tag size="small" :type="row.contract_status === '已归档' ? 'success' : row.contract_status === '办理中' ? 'warning' : 'info'">{{ row.contract_status }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="税率" align="right" sortable :sort-by="(row: CustomerWorkspaceRow) => Number(row.tax_rate || -1)" width="72">
          <template #default="{ row }">{{ row.tax_rate ? formatSupplierTaxRate(row.tax_rate) : "待核对" }}</template>
        </el-table-column>
        <el-table-column label="合作状态" prop="cooperation_stage" sortable width="94">
          <template #default="{ row }"><el-tag size="small" type="info">{{ row.cooperation_stage }}</el-tag></template>
        </el-table-column>
        <el-table-column label="办理状态" prop="handling_status" sortable width="116">
          <template #default="{ row }">
            <el-button size="small" @click="openDetail(row, 'onboarding')">{{ row.handling_status }}</el-button>
          </template>
        </el-table-column>
        <!-- 行操作：详情（独立页）。 -->
        <el-table-column label="详情" width="64" fixed="right">
          <template #default="{ row }">
            <el-button size="small" @click="openDetail(row)">详情</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="没有符合条件的客户" :image-size="64" /></template>
      </el-table>
      <div class="table-count">共 {{ sortedRows.length }} 条</div>
    </div>

    <!-- ================= 客户报价单 ================= -->
    <template v-else>
      <div class="subtabbar">
        <div class="tabbar-left">
          <button class="tab" :class="{ active: quoteView === 'edit' }" @click="switchQuoteView('edit')">报价</button>
          <button class="tab" :class="{ active: quoteView === 'records' }" @click="switchQuoteView('records')">报价记录</button>
          <button class="tab" :class="{ active: quoteView === 'approvals' }" @click="switchQuoteView('approvals')">报价审批</button>
          <button class="tab" :class="{ active: quoteView === 'logs' }" @click="switchQuoteView('logs')">报价操作日志</button>
        </div>
        <el-button v-if="quoteView === 'edit' && canQuote && (editingQuote || lines.length)" size="small" @click="startNewQuote()">新建报价单</el-button>
      </div>

      <template v-if="quoteView === 'edit'">
        <el-alert v-if="editingQuote" type="info" :closable="false" :title="'正在编辑草稿 #' + editingQuote.id" />
        <div v-loading="prefillBusy || editLoading" class="card">
          <div class="form-grid">
            <div class="field">
              <label>关联客户</label>
              <el-select :model-value="form.customerId || (form.customerName ? 'new' : '')" filterable clearable placeholder="搜索客户名称" @change="onCustomerChange">
                <el-option v-if="canCreateCustomer" value="new" label="新客户" />
                <el-option v-for="item in customerOptions" :key="item.id" :value="item.id" :label="[item.name, ...item.platforms].join(' · ')" />
              </el-select>
            </div>
            <div class="field"><label>客户名称</label><el-input v-model="form.customerName" aria-label="客户名称" maxlength="128" :disabled="!!form.customerId || !canCreateCustomer" /></div>
            <div class="field"><label>我方公司</label><el-input v-model="form.ourCompany" maxlength="128" aria-label="我方公司" /></div>
            <div class="field">
              <label>业务平台</label>
              <el-select :model-value="form.region" placeholder="请选择" aria-label="业务平台" @change="onRegionChange">
                <el-option value="CN" label="国内" /><el-option value="OVERSEAS" label="海外" />
              </el-select>
            </div>
            <div class="field"><label>模型计价币种</label>{{ form.region ? currencyText(form.currency) : "待核对" }}</div>
            <div class="field"><label>税率</label>{{ selectedCustomer?.tax ? formatSupplierTaxRate(selectedCustomer.tax) : "待核对" }}</div>
            <div class="field field-wide"><label>商业条件</label><el-input v-model="form.remark" type="textarea" :rows="3" maxlength="200" aria-label="商业条件" /></div>
          </div>
        </div>

        <div v-loading="prefillBusy || editLoading" class="card quote-card">
          <h3 class="card-title">报价模型</h3>
          <div class="card-head">
            <div class="card-head-left">
              <el-button type="primary" :disabled="!canEditQuote" @click="openPicker">＋ 添加 / 选择模型</el-button>
              <span class="muted">已选 {{ lines.length }} 个</span>
              <span v-if="canQuote && !canEditQuote" class="hint">该客户由其他销售负责，仅可查看</span>
            </div>
            <div class="card-head-right">
              <!-- 需求 06：计价方式改为**逐行独立**。这里保留的只是"批量填充系数/毛利"的便捷入口，
                   不再是全局计价方式；金额模式只能在行内选。 -->
              <el-select v-model="pricingMode" style="width: 210px" aria-label="批量填充方式" @change="pricingValue = ''">
                <el-option v-for="mode in PRICING_MODES" :key="mode.value" :value="mode.value" :label="mode.label" />
              </el-select>
              <el-input v-model="pricingValue" class="margin-input" aria-label="统一定价值" />
              <el-button @click="applyPricing">统一当前全部模型</el-button>
            </div>
          </div>

          <el-table v-if="lines.length" :data="lines" row-key="modelKey" :expand-row-keys="openKeys" class="grid price-grid">
            <el-table-column type="expand" width="1" class-name="compare-expand">
              <template #default="{ row: line }">
                <div class="line-panels">
                  <div v-if="line.pricingMode === 'AMOUNT'" class="amount-expand">
                    <label>精确基准计费项
                      <el-select v-model="line.amountBaseKey" placeholder="请选择计费项及条件" aria-label="精确基准计费项" @change="onAmountInput(line)">
                        <el-option v-for="item in line.items" :key="item.key" :value="item.key"
                          :disabled="!decimal(item.amount)?.gt(0) || item.unit === '待核对'"
                          :label="[item.label || item.key, item.condition, regionText(line.region), item.amount + ' ' + item.currency + ' / ' + item.unit].join(' · ')" />
                      </el-select>
                    </label>
                    <label>基准销售单价（{{ amountBaseOf(line)?.currency || "币种待选" }} / {{ amountBaseOf(line)?.unit || "单位待选" }}）
                      <el-input v-model="line.amountInput" inputmode="decimal" aria-label="基准销售单价" @input="onAmountInput(line)" />
                    </label>
                    <div v-if="amountRepriceOf(line)" class="amount-calc">
                      未取整倍率 {{ decimal(line.amountInput)?.div(amountBaseOf(line)!.amount).toDecimalPlaces(12).toFixed() }} ·
                      最终倍率 {{ line.quoteCoefficient }} · 实际基准单价 {{ amountRepriceOf(line)!.salePrice }} ·
                      取整差异 {{ amountRepriceOf(line)!.roundingDiff }} · 实际毛利率 {{ marginText(minimumMargin(line)) }}
                    </div>
                    <span v-else class="warn">{{ !line.resourceId ? "请选择供应资源" : !line.amountBaseKey ? "请选择精确基准计费项" : "请填写有效的基准销售单价" }}</span>
                  </div>
                  <div v-if="billingModels.includes(line.modelKey)" class="item-detail-inline">
                    <el-table :data="itemRowsOf(line)" size="small" row-key="key" empty-text="请选择供应资源">
                      <el-table-column label="计费项目" min-width="120"><template #default="{ row }">{{ row.label || row.key }}</template></el-table-column>
                      <el-table-column prop="condition" label="适用条件" min-width="140" />
                      <el-table-column prop="unit" label="计价单位" min-width="108" />
                      <el-table-column prop="currency" label="币种" width="65" />
                      <el-table-column prop="official" label="官方基准单价" min-width="110" align="right" />
                      <el-table-column label="采购单价" min-width="100" align="right"><template #default="{ row }">{{ row.purchase || "待核对" }}</template></el-table-column>
                      <el-table-column label="销售单价" min-width="100" align="right"><template #default="{ row }">{{ row.sale || "待核对" }}</template></el-table-column>
                      <el-table-column label="毛利率" width="96" align="right"><template #default="{ row }"><span :class="{ warn: row.margin?.lte(ALERT_MARGIN) }">{{ marginText(row.margin) }}</span></template></el-table-column>
                    </el-table>
                  </div>
                  <div v-if="expandedModels.includes(line.modelKey)" class="source-compare">
                    <el-table :data="sourcesOf(line.modelKey)" size="small">
                      <el-table-column prop="supplier_name" label="供应商名称" sortable min-width="155" />
                      <el-table-column label="部署节点" prop="region" sortable width="110"><template #default="{ row }">{{ regionText(row.region) }}</template></el-table-column>
                      <el-table-column label="采购系数" sortable :sort-method="byCost" min-width="160" align="right">
                        <template #default="{ row }">{{ row.coefficient }} <el-button size="small" @click="comparisonLine = buildLine(line.modelKey, row)">计费明细</el-button></template>
                      </el-table-column>
                      <el-table-column label="连通结论" sortable :sort-by="(source: ResourceQuoteCandidate) => resourceConnectivityConclusion(source.connectivity)" width="112"><template #default="{ row }"><el-tag size="small" :type="row.connectivity?.passed ? 'success' : 'info'">{{ resourceConnectivityConclusion(row.connectivity) }}</el-tag></template></el-table-column>
                      <el-table-column label="连通耗时（ms）" sortable :sort-by="(source: ResourceQuoteCandidate) => Number(source.connectivity?.connection_ms ?? -1)" min-width="138" align="right"><template #default="{ row }">{{ resourceConnectivityLatency(row.connectivity) }}</template></el-table-column>
                      <el-table-column label="评级" width="85"><template #default="{ row }">{{ row.rating || "未评级" }}</template></el-table-column>
                      <el-table-column label="操作" width="80"><template #default="{ row }"><el-button size="small" :disabled="String(row.resource_id) === line.resourceId" @click="onSupplierChange(line, String(row.resource_id))">{{ String(row.resource_id) === line.resourceId ? "当前" : "选用" }}</el-button></template></el-table-column>
                    </el-table>
                    <div class="table-count">共 {{ sourcesOf(line.modelKey).length }} 条</div>
                  </div>
                </div>
              </template>
            </el-table-column>
            <el-table-column label="模型" prop="modelName" sortable min-width="176"><template #default="{ row }"><b>{{ row.modelName }}</b></template></el-table-column>
            <el-table-column label="供应资源（按采购系数升序）" width="354" class-name="supplier-cell">
              <template #default="{ row }">
                <el-select :model-value="row.resourceId" placeholder="请选择供应资源" aria-label="供应资源" @change="onSupplierChange(row, $event)">
                  <el-option v-for="source in sourcesOf(row.modelKey)" :key="source.resource_id" :value="String(source.resource_id)" :label="sourceLabel(source)" />
                </el-select>
                <el-button v-if="sourcesOf(row.modelKey).length > 1" size="small" @click="toggleRow(expandedModels, row.modelKey)">对比来源（{{ sourcesOf(row.modelKey).length }}）</el-button>
              </template>
            </el-table-column>
            <el-table-column label="采购系数" sortable :sort-by="(line: QuoteLine) => Number(line.coefficient)" width="102" align="right"><template #default="{ row }">{{ row.coefficient || "—" }}</template></el-table-column>
            <el-table-column label="连通结论" sortable :sort-by="(line: QuoteLine) => resourceConnectivityConclusion(selectedSource(line)?.connectivity)" width="100"><template #default="{ row }"><el-tag v-if="row.resourceId" size="small" :type="selectedSource(row)?.connectivity?.passed ? 'success' : 'info'">{{ resourceConnectivityConclusion(selectedSource(row)?.connectivity) }}</el-tag><span v-else>—</span></template></el-table-column>
            <el-table-column label="连通耗时（ms）" sortable :sort-by="(line: QuoteLine) => Number(selectedSource(line)?.connectivity?.connection_ms ?? -1)" width="130" align="right"><template #default="{ row }">{{ row.resourceId ? resourceConnectivityLatency(selectedSource(row)?.connectivity) : "—" }}</template></el-table-column>
            <el-table-column label="评级" width="82"><template #default="{ row }">{{ row.resourceId ? sourcesOf(row.modelKey).find(item => String(item.resource_id) === row.resourceId)?.rating || "未评级" : "—" }}</template></el-table-column>
            <el-table-column label="定价方式" width="190">
              <template #default="{ row }">
                <el-select v-model="row.pricingMode" aria-label="定价方式" @change="onPricingModeChangePerLine(row)">
                  <el-option value="COEFFICIENT" label="原倍率报价" /><el-option value="AMOUNT" label="基准金额报价" />
                </el-select>
              </template>
            </el-table-column>
            <el-table-column v-if="lines.some(line => line.pricingMode !== 'AMOUNT')" label="毛利率 %" width="132" align="right">
              <template #default="{ row }"><el-input v-if="row.pricingMode !== 'AMOUNT'" v-model="row.margin" aria-label="毛利率" @input="onMarginChange(row)" /></template>
            </el-table-column>
            <el-table-column v-if="lines.some(line => line.pricingMode !== 'AMOUNT')" label="报价系数" width="130" align="right">
              <template #default="{ row }"><el-input v-if="row.pricingMode !== 'AMOUNT'" v-model="row.quoteCoefficient" aria-label="报价系数" @input="onQuoteCoefficientChange(row)" /></template>
            </el-table-column>
            <el-table-column label="提示" width="134"><template #default="{ row }"><span class="warn">{{ lineHint(row) }}</span></template></el-table-column>
            <el-table-column label="操作" width="200">
              <template #default="{ row }">
                <el-button size="small" @click="toggleRow(billingModels, row.modelKey)">{{ billingModels.includes(row.modelKey) ? "收起计费明细" : "计费明细" }}</el-button>
                <el-button size="small" @click="removeLine(row.modelKey)">移除</el-button>
              </template>
            </el-table-column>
          </el-table>
          <div v-else class="empty-hint">点击添加模型，在弹窗中搜索并勾选</div>

          <div v-if="lines.length" class="table-count">共 {{ lines.length }} 条</div>

          <div class="card-foot">
            <div class="foot-actions">
              <el-button :loading="submitting" :disabled="!canEditQuote" @click="requestSave(false)">保存草稿</el-button>
              <el-button :disabled="!canQuote" @click="showDrafts">查看草稿</el-button>
              <el-button type="primary" :loading="submitting" :disabled="!canEditQuote || missingBasis" @click="requestSave(true)">导出正式报价 Excel</el-button>
            </div>
          </div>
        </div>
      </template>

      <div v-else-if="quoteView === 'approvals' && (approvalDetail || approvalLoading)" v-loading="approvalLoading" class="approval-page">
        <el-button size="small" @click="closeApproval">{{ fromRecords ? "返回报价记录" : "返回报价审批" }}</el-button>
        <QuoteApprovalPanel v-if="approvalDetail" :key="approvalDetail.id + '-' + approvalDetail.status" :approval="approvalDetail"
          :submitter="activeApplication?.submitted_name" :reviewer="activeApplication?.decided_name"
          :quote-date="byQuoteID.get(approvalDetail.quote_id)?.exported_at"
          @original="showOriginal(approvalDetail.quote_id)" @handling="openApplicationFlow" @changed="showDecision" />
      </div>
      <div v-else class="panel">
        <div v-if="quoteView === 'approvals'" class="subtabs">
          <button v-for="stage in [true, false]" :key="String(stage)" class="tab" :class="{ active: pendingOnly === stage }" @click="pendingOnly = stage; resetQuoteFilters()">{{ stage ? "待审批" : "审批记录" }}</button>
        </div>
        <div class="filterbar">
          <label>{{ quoteView === "records" ? "报价经办人" : quoteView === "logs" ? "操作人" : "提交人" }}
            <el-select v-model="quoteFilters.operator" clearable filterable placeholder="全部"><el-option v-for="name in operators" :key="name" :value="name" /></el-select>
          </label>
          <label v-if="quoteView === 'approvals'">状态
            <el-select v-model="quoteFilters.kind" clearable placeholder="全部"><el-option v-for="(label, key) in APPROVAL_STATUS_LABELS" :key="key" :label="label" :value="key" /></el-select>
          </label>
          <label v-if="quoteView === 'logs'">操作类型
            <el-select v-model="quoteFilters.kind" clearable placeholder="全部"><el-option v-for="event in unique(logEvents.map(item => item.event))" :key="event" :value="event" /></el-select>
          </label>
          <label>{{ quoteView === "records" ? "记录时间" : quoteView === "logs" ? "操作时间" : pendingOnly ? "审批提交时间" : "处理时间" }}
            <el-date-picker v-model="quoteFilters.range" type="daterange" value-format="YYYY-MM-DD" start-placeholder="开始" end-placeholder="结束" />
          </label>
          <el-button @click="quoteFilters.range = null">清空</el-button><el-button @click="resetQuoteFilters">重置</el-button>
        </div>
        <el-alert v-if="quoteError || (quoteView !== 'records' && approvalError)" :title="quoteError || approvalError" type="error" :closable="false" />
        <el-table v-if="quoteView !== 'logs'" :key="quoteView" v-loading="quoteLoading" :data="quoteView === 'records' ? recordRows : filteredApprovals" row-key="id" empty-text="当前筛选暂无数据">
          <el-table-column label="报价单 ID" sortable min-width="200" :prop="quoteView === 'records' ? 'quote_no' : 'quote_id'">
            <template #default="{ row }">{{ quoteLabel(row.quote_id || row.id) }}</template>
          </el-table-column>
          <el-table-column label="客户" prop="customer_name" sortable min-width="160" />
          <el-table-column :label="quoteView === 'records' ? '经办人' : '提交人'" :prop="quoteView === 'records' ? 'exported_by_name' : 'submitted_name'" sortable min-width="110">
            <template #default="{ row }">{{ row.submitted_name || exportedBy(row) }}</template>
          </el-table-column>
          <el-table-column :label="quoteView === 'records' ? '正式导出时间' : pendingOnly ? '审批提交时间' : '处理时间'" sortable :prop="quoteView === 'records' ? 'exported_at' : pendingOnly ? 'submitted_at' : 'decided_at'" min-width="180">
            <template #default="{ row }">{{ formatDateTime(quoteView === "records" ? row.exported_at : pendingOnly ? row.submitted_at : row.decided_at, "—", true) }}</template>
          </el-table-column>
          <el-table-column label="模型数" :prop="quoteView === 'records' ? 'item_count' : 'model_count'" width="105" align="right" sortable />
          <el-table-column v-if="quoteView === 'approvals'" label="状态" sortable prop="status" width="112">
            <template #default="{ row }"><el-tag :type="APPROVAL_STATUS_TYPES[row.status]" size="small">{{ APPROVAL_STATUS_LABELS[row.status] || row.status }}</el-tag></template>
          </el-table-column>
          <el-table-column label="操作" width="90"><template #default="{ row }"><el-button size="small" @click="quoteView === 'records' ? record = row : openApproval(row.id)">查看</el-button></template></el-table-column>
        </el-table>
        <el-table v-else :data="filteredLogs" v-loading="quoteLoading" empty-text="当前筛选暂无数据">
          <el-table-column label="操作" prop="event" sortable />
          <el-table-column label="时间" prop="at" sortable min-width="180"><template #default="{ row }">{{ formatDateTime(row.at) }}</template></el-table-column>
          <el-table-column label="操作人" prop="operator" sortable />
          <el-table-column label="报价单 ID" prop="quoteID" sortable min-width="175"><template #default="{ row }">{{ quoteLabel(row.quoteID) }}</template></el-table-column>
          <el-table-column label="客户" prop="customer" sortable />
          <el-table-column label="操作" width="90"><template #default="{ row }"><el-button size="small" :disabled="!byQuoteID.has(row.quoteID)" @click="openRowQuote(byQuoteID.get(row.quoteID)!)">查看</el-button></template></el-table-column>
        </el-table>
        <div class="table-count">共 {{ quoteView === "records" ? recordRows.length : quoteView === "logs" ? filteredLogs.length : filteredApprovals.length }} 条</div>
      </div>
    </template>
    <QuoteRecordDialog v-if="record" @handling="openApplicationFlow" @approval="openApproval($event, true)" :row="record" :readonly="!!approvalDetail || quoteView !== 'records'" @close="record = undefined" @submitted="pendingOnly = true; switchQuoteView('approvals')" />
    <el-dialog v-model="draftsOpen" title="报价草稿" width="min(920px,94vw)" align-center>
      <el-alert v-if="quoteError" :title="quoteError" type="error" />
      <p v-if="sessionDraft">
        {{ sessionDraft.form.customerName }} · {{ session.user?.name }} · {{ formatDateTime(sessionDraft.savedAt) }} · {{ sessionDraft.lines.length }} 个模型
        <el-button size="small" @click="continueNewDraft">继续编辑</el-button>
      </p>
      <el-table v-if="!sessionDraft || drafts.length" v-loading="quoteLoading" :data="drafts" empty-text="暂无报价草稿" max-height="480">
        <el-table-column label="客户" prop="customer_name" />
        <el-table-column label="经办人" prop="owner_name" />
        <el-table-column label="保存时间" min-width="165"><template #default="{ row }">{{ formatDateTime(row.created_at) }}</template></el-table-column>
        <el-table-column label="模型数" prop="item_count" align="right" />
        <el-table-column label="操作"><template #default="{ row }"><el-button size="small" @click="draftsOpen = false; openRowQuote(row)">继续编辑</el-button></template></el-table-column>
      </el-table>
    </el-dialog>

    <!-- 选择报价模型（对齐原型：按模型勾选，供应商在报价行里选）。
         标题写明区域，让销售一眼知道「这里只可能出现该区域的货源」。 -->
    <el-dialog v-model="pickerVisible" title="选择报价模型" width="min(1160px, 96vw)" align-center>
      <div class="picker-filters">
        <label>供应商公司名称
          <el-select v-model="pickerFilter.supplier" clearable placeholder="全部">
            <el-option v-for="item in pickerFilterOptions.supplier" :key="item" :label="item" :value="item" />
          </el-select>
        </label>
        <label>模型公司
          <el-select v-model="pickerFilter.company" clearable placeholder="全部">
            <el-option v-for="item in pickerFilterOptions.company" :key="item" :label="item" :value="item" />
          </el-select>
        </label>
        <label>模型类型
          <el-select v-model="pickerFilter.modelType" clearable placeholder="全部">
            <el-option v-for="item in pickerFilterOptions.modelType" :key="item" :label="modelTypeLabels[item] || item" :value="item" />
          </el-select>
        </label>
        <label>部署节点
          <el-select v-model="pickerFilter.region" clearable placeholder="全部">
            <el-option v-for="item in pickerFilterOptions.region" :key="item" :label="regionText(item)" :value="item" />
          </el-select>
        </label>
        <el-input v-model="pickerKeyword" class="picker-keyword" placeholder="搜索模型名称 / 官方 ID" clearable  />
        <el-button @click="resetPickerFilter">重置</el-button>
      </div>
      <div class="picker-bar">
        <el-button size="small" @click="selectAllGroups">全选当前筛选</el-button>
        <el-button size="small" @click="pickerVisibleGroups.forEach(group => pickerSelected.delete(group.key))">取消当前筛选选择</el-button>
        <el-button size="small" @click="invertPickerSelection">反选当前筛选</el-button>
        <span class="muted">已选 {{ pickerSelected.size }} 个模型</span>
      </div>
      <el-alert v-if="pickerError" :title="pickerError" type="error" show-icon :closable="false" />
      <div v-loading="pickerLoading" class="picker-results">
        <label v-for="group in pickerVisibleGroups" :key="group.key" :class="{ picked: pickerSelected.has(group.key) }">
          <input type="checkbox" :checked="pickerSelected.has(group.key)" @change="togglePick(group.key)" />
          <span><b>{{ group.modelName }}</b><small>{{ group.company }} · {{ modelTypeLabels[group.modelType] || group.modelType }}</small>
            <small>采购系数 {{ coefficientRange(group) }}</small></span>
        </label>
        <p v-if="!pickerLoading && !pickerVisibleGroups.length" class="empty-hint">没有可报价的模型</p>
      </div>
      <p class="picker-note">只展示对应区域已成功接入的可用资源；在报价表中手动选择具体供应商。</p>
      <template #footer>
        <el-button @click="pickerVisible = false">取消</el-button>
        <el-button type="primary" @click="confirmPicker">确认选择</el-button>
      </template>
    </el-dialog>

    <!-- 报价明细（原型：模型行点「报价明细」展开一张明细表） -->
    <el-dialog :model-value="Boolean(comparisonLine)" :title="'计费明细 · ' + comparisonLine?.supplierName" width="min(980px,94vw)" align-center @close="comparisonLine = undefined">
      <el-table v-if="comparisonLine" :data="itemRowsOf(comparisonLine)">
        <el-table-column label="计费项目" prop="label" /><el-table-column label="适用条件" prop="condition" />
        <el-table-column label="计价单位" prop="unit" /><el-table-column label="币种" prop="currency" />
        <el-table-column label="官方基准单价" prop="official" align="right" /><el-table-column label="采购单价" prop="purchase" align="right" />
      </el-table>
    </el-dialog>
    <el-dialog v-model="severeVisible" title="严重报价提示" width="min(520px, 94vw)" append-to-body>
      <p class="severe-lead">
        以下模型的毛利率不高于 {{ ALERT_MARGIN }}%，属于严重低价。平台不会拦截，但提交后审批人会重点核。
      </p>
      <el-table :data="severeRows" size="small">
        <el-table-column prop="modelName" label="模型" min-width="160" />
        <el-table-column label="毛利率" width="110" align="right">
          <template #default="{ row }"><span class="mono warn">{{ row.margin }}%</span></template>
        </el-table-column>
      </el-table>
      <p class="severe-tip">确认无误请点「已知悉」继续；要改价请点「返回修改」。</p>
      <template #footer>
        <el-button @click="severeVisible = false">返回修改</el-button>
        <el-button type="primary" @click="acknowledgeSevere">已知悉</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="customerDialog" class="opportunity-dialog" title="新增商机" width="min(880px, 94vw)"
      align-center :close-on-click-modal="false" :close-on-press-escape="!creatingCustomer" :show-close="!creatingCustomer">
      <form id="opportunity-form" class="opportunity" @submit.prevent="submitCreateCustomer" @input="clearCreateFeedback">
        <div class="field">
          <label for="opportunity-name">客户名称 *</label>
          <input id="opportunity-name" v-model="customerForm.legalName" aria-required="true" maxlength="128" :disabled="creatingCustomer" />
        </div>
        <div class="field">
          <label for="opportunity-country">注册国家或地区</label>
          <select id="opportunity-country" v-model="customerForm.registrationCountry" :disabled="creatingCustomer">
            <option value="">未记录</option>
            <option v-for="country in customerCountries" :key="country.code" :value="country.code">{{ country.label }}</option>
          </select>
        </div>
        <div class="field">
          <label for="opportunity-registration">{{ registrationNumberLabel(customerForm.registrationCountry) }}</label>
          <input id="opportunity-registration" v-model="customerForm.uscc" aria-describedby="registration-notice" :disabled="creatingCustomer" />
          <span id="registration-notice" role="status">{{ registrationNotice }}</span>
        </div>
        <div class="field">
          <label for="opportunity-contact">联系人</label>
          <input id="opportunity-contact" v-model="customerForm.contactName" maxlength="64" :disabled="creatingCustomer" />
        </div>
        <div class="field">
          <label for="opportunity-owner">销售负责人</label>
          <select id="opportunity-owner" v-model="customerForm.ownerID" :disabled="creatingCustomer">
            <option v-for="person in customerOwners" :key="person.id" :value="person.id">{{ person.name }}</option>
          </select>
        </div>
        <div class="field field-wide">
          <label for="opportunity-remark">备注</label>
          <textarea id="opportunity-remark" v-model="customerForm.remark" maxlength="500" :disabled="creatingCustomer"></textarea>
        </div>
      </form>
      <div v-if="customerFormError" role="status" class="opportunity-feedback">
        <p>{{ customerFormError }}</p>
        <div v-for="candidate in duplicateCandidates" :key="candidate.id">
          <span>{{ candidate.name }} · {{ candidate.registration_no || "未记录" }}</span>
          <el-button size="small" @click="openDuplicateArchive(candidate)">查看已有客户档案</el-button>
        </div>
      </div>
      <template #footer>
        <el-button type="primary" size="small" native-type="submit" form="opportunity-form" :loading="creatingCustomer">保存并查看</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style src="./customer.css"></style>
<style scoped>
.approval-page { min-height: 200px; }
.approval-page > .el-button { height: 28px; }
.customer-page { padding: 0 0 24px; font-size: 13px; min-width: 0; }
.panel { border: 1px solid var(--el-border-color-light); border-radius: 8px; overflow: hidden; background: var(--el-bg-color); }
.compact { border: none; }
.tabbar.compact { border: none; }
.compact .tab { border: none; padding: 6px 10px; }
.compact .tab.active { border-radius: 5px; background: var(--el-color-primary-light-9); font-weight: 400; }
.subtabbar { padding-left: 16px; }
.customer-page :deep(.opportunity-dialog) { border: 1px solid var(--app-border); border-radius: 11px; overflow: hidden; box-shadow: 0 12px 48px rgb(25 35 51 / 15%); }
.customer-page :deep(.opportunity-dialog .el-dialog__header) { display: flex; align-items: center; padding: 16px 20px; min-height: 66.5px; }
.customer-page :deep(.opportunity-dialog .el-dialog__headerbtn) { top: 16px; width: 35px; }
.customer-page :deep(.opportunity-dialog .el-dialog__close) { font-size: 12px; color: var(--app-text-primary); }
.customer-page :deep(.opportunity-dialog .el-dialog__footer) { background: color-mix(in srgb, var(--app-bg) 35%, var(--app-surface)); }
.customer-page :deep(.opportunity-dialog .el-dialog__footer .el-button) { padding: 0 9px; font-weight: 600; }
.opportunity-feedback { font-size: 13px; }
.opportunity-feedback p { color: var(--app-danger); }
.opportunity-feedback > div { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.opportunity { display: grid; grid-template-columns: repeat(2, minmax(0,1fr)); gap: 16px; }
.opportunity .field label, #registration-notice { color: light-dark(#737983, var(--app-text-muted)); font-size: 12px; line-height: 18px; }
#registration-notice { margin-top: 3px; }
.opportunity :is(input, select, textarea) {
  box-sizing: border-box;
  width: 100%;
  height: 34px;
  padding: 6px 10px;
  font-family: inherit;
  font-size: 13px;
  line-height: 20px;
  color: light-dark(#32363e, var(--app-text-primary));
  background: var(--app-surface);
  border: 1px solid light-dark(#e1e4e9, var(--app-border));
  border-radius: 6px;
}
.opportunity textarea { min-height: 75px; line-height: 1.6; resize: vertical; }
.opportunity :is(input, select, textarea):focus { outline: 2px solid #728aff; outline-offset: 2px; }
.customer-page :deep(.el-form-item__label) { font-size: 12px; }
.customer-page :deep(.el-table) { font-size: 13px; --el-table-header-bg-color: var(--el-fill-color-lighter); }
.customer-page :deep(.el-table .cell) { padding: 0 8px; }
.customer-page :deep(.el-table th.el-table__cell) { padding: 7px 0; }
.customer-page :deep(.el-tag) { margin: 2px 4px 2px 0; border: none; }
.customer-page :deep(.el-button) { margin-left: 0; font-size: 13px; padding: 0 10px; }
.customer-page :deep(.el-button--small) { height: 28px; font-size: 12px; }
.customer-page :deep(.el-input__inner), .customer-page :deep(.el-select__wrapper) { font-size: 13px; }
.customer-page :deep(.el-select__wrapper) { min-height: 34px; padding: 4px 8px; gap: 3px; }
.filterbar label, .picker-filters label { display: flex; align-items: center; gap: 6px; white-space: nowrap; }
.filterbar label .el-select { width: 114px; }
.filterbar :deep(.el-range-editor) { width: 270px; }
.customer-page .quote-card { padding: 0; }
.quote-card .card-title { padding: 16px; border-bottom: 1px solid var(--el-border-color-light); }
.quote-card .card-head { padding: 0 16px; }
.quote-card .card-foot { padding: 0 16px 16px; margin-top: 8px; }
.quote-card :deep(.el-table__expanded-cell) { padding: 0 !important; background: var(--el-fill-color-lighter); }
.price-grid :deep(.compare-expand .cell) { display: none; }
.price-grid :deep(td.supplier-cell .cell) { display: flex; align-items: center; }
.price-grid :deep(td.supplier-cell .el-select) { width: 222px; }
.price-grid :deep(td.supplier-cell .el-button) { height: 34px; }
.price-grid :deep(th.el-table__cell) { padding-block: 15px; }
.price-grid :deep(td.el-table__cell) { padding-block: 12px; }
.price-grid :deep(td.el-table__expanded-cell) { padding: 0; }
.quote-card .el-button { font-size: 12px; }
.line-panels { width: min(1160px, calc(100vw - 300px)); min-width: min(100%, 720px); padding: 16px; position: sticky; left: 0; }
.line-panels .amount-expand { display: grid; grid-template-columns: 3fr 2fr; gap: 12px; padding: 12px 16px; }
.amount-expand label { display: grid; gap: 6px; font-size: 12px; }
.amount-expand .amount-calc, .amount-expand .warn { grid-column: 1 / -1; }
.line-panels .amount-expand .el-select { width: min(100%, 300px); }
.picker-results { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); max-height: 46vh; overflow: auto; border: 1px solid var(--el-border-color-light); border-radius: 6px; }
.picker-results label { display: flex; align-items: flex-start; gap: 10px; padding: 14px; cursor: pointer; border-bottom: 1px solid var(--el-border-color-light); overflow-wrap: anywhere; }
.picker-results label.picked { background: var(--el-color-primary-light-9); }
.picker-results small { display: block; margin-top: 4px; color: var(--el-text-color-secondary); font-size: 12px; }
.picker-bar .muted { margin-left: auto; }
.foot-actions, .card-head-right { flex-wrap: wrap; }
.tabbar, .subtabbar { display: flex; align-items: center; justify-content: space-between; border-bottom: 1px solid var(--el-border-color-light); margin-bottom: 16px; }
.subtabbar { margin-top: 4px; }
.tabbar-left { display: flex; gap: 8px; flex-wrap: wrap; }
.tabbar-actions { display: flex; gap: 10px; }
.tab { background: none; border: none; padding: 11px 10px; cursor: pointer; font-size: 13px; color: var(--app-text-secondary); border-bottom: 2px solid transparent; }
.tab.active { color: var(--el-color-primary); border-bottom-color: var(--el-color-primary); font-weight: 600; }
/* 报价审批的两个子标签（待审批 / 审批记录）：原型里是浅色胶囊，不抢外层 Tab 的视觉层级。 */
.subtabs { display: flex; gap: 8px; margin: 0 0 12px; }
.subtab { border: 1px solid var(--el-border-color); background: var(--el-bg-color); border-radius: 999px; padding: 5px 14px; font-size: 12px; cursor: pointer; color: var(--app-text-secondary); }
.subtab.active { border-color: var(--el-color-primary); color: var(--el-color-primary); font-weight: 600; }
.approval-filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-bottom: 12px; font-size: 12.5px; color: var(--app-text-secondary); }
.approval-filters label { display: flex; align-items: center; gap: 6px; }
.filterbar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; padding: 10px 12px; }
.flt { width: 120px; }
.filterbar .flt:first-child { width: 104px; }
.filterbar :deep(.el-select__placeholder) { color: var(--el-text-color-regular); }
.flt.keyword { flex: 1 1 190px; max-width: 380px; }
.grid { width: 100%; }
.cell-main { font-weight: 400; }
.customer-list :deep(td.el-table__cell) { padding: 7px 0; }
.customer-list :deep(.cell) { padding: 0 6px; }
.customer-list :deep(.el-button) { padding: 0 8px; }
.customer-list :deep(.el-tag) { margin: 1px 2px 1px 0; }
.cell-sub { color: var(--app-text-muted); font-size: 12px; margin-top: 2px; }
.stack-tag { display: block; width: fit-content; margin: 2px 0; }
.card { border: 1px solid var(--el-border-color-light); border-radius: 8px; padding: 16px; margin-bottom: 16px; background: var(--el-bg-color); }
.card-title { margin: 0 0 16px; font-size: 15px; font-weight: 600; }
.form-grid { margin-top: 0; display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px 20px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field label { font-size: 12px; color: var(--app-text-muted); }
.card-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.card-head-left, .card-head-right { display: flex; align-items: center; gap: 8px; }
.margin-input { width: 120px; }
.empty-hint { text-align: center; color: var(--app-text-muted); padding: 56px 0; }
.card-foot { display: flex; align-items: center; justify-content: space-between; gap: 20px; margin-top: 16px; flex-wrap: wrap; }

.table-count { padding: 10px 16px; text-align: left; color: var(--app-text-muted); font-size: 12px; margin-top: 8px; }
/* 商业条件整行铺满（原型是 textarea，不是单行输入）。 */
.field-wide { grid-column: 1 / -1; }
.picker-note { color: var(--app-text-muted); font-size: 12px; margin: 10px 0 0; }
/* 对比来源：行下展开的来源列表。展开箭头隐藏，靠「对比来源（N）」按钮收放。 */
.compare-expand .el-table__expand-icon { display: none; }
.compare-expand .cell { padding: 0; }
.source-compare { padding: 8px 0 4px; background: var(--el-fill-color-lighter); }
.source-compare .el-table { background: transparent; }
/* 严重报价提示：语气要"提醒"不要"报错"，所以用暖色而不是红色。 */
.severe-lead { margin: 0 0 12px; font-size: 13px; line-height: 1.7; color: #8a5a12; background: #fff8ea; border: 1px solid #f2e2c2; border-radius: 8px; padding: 10px 12px; }
.severe-tip { margin: 12px 0 0; font-size: 12px; color: var(--app-text-muted); }
.foot-actions { display: flex; gap: 10px; }
/* 2026-11-19：筛选条改成一行（对齐原型）。弹窗加宽到 1200px，五个控件 + 重置排一行；
   窄屏（<1100px）才允许换行，避免控件被压扁或溢出。 */
.picker-filters { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 12px 0; margin-bottom: 8px; }
.picker-filters label { display: flex; align-items: center; gap: 6px; font-size: 12px; white-space: nowrap; flex: 0 0 auto; }
.picker-filters .el-select { width: 88px; }
.picker-filters .picker-keyword { flex: 1 1 180px; }
@media (max-width: 1100px) { .picker-filters { flex-wrap: wrap; } }
.picker-bar { display: flex; align-items: center; gap: 10px; margin-bottom: 12px; flex-wrap: wrap; }
.approval-grid { margin-top: 18px; }
.dialog-form { margin-top: 16px; }
.form-error { margin-top: 14px; }
.muted { color: var(--app-text-muted); font-size: 12px; }
.warn { color: #b87327; }
.mono { font-variant-numeric: tabular-nums; }
@media (max-width: 1200px) { .form-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .card-foot { flex-direction: column; align-items: stretch; } }

/* 需求 11：组合列（一格两行 + 两个可点表头）。表头两行与单元格两行对齐，
   点击各自触发排序，箭头只出现在当前排序键上。 */
.combo-head{display:flex;gap:5px;align-items:flex-start;line-height:1.35}
.combo-head-btn{padding:0;border:0;background:none;font:inherit;color:var(--app-text-muted);cursor:pointer}
.combo-head-btn:hover{color:var(--el-color-primary)}
.combo-head-btn.active{color:var(--el-color-primary);font-weight:600}
.combo-cell{display:flex;flex-direction:column;line-height:1.35}

/* 需求 06：行内金额反算的展开区与展开里的计费明细表。 */
.amount-expand{display:flex;flex-wrap:wrap;gap:6px;margin-top:6px}
.amount-expand .el-input { width: 104px; }

.amount-calc{flex-basis:100%;font-size:12px;color:#5c6570}
.item-detail-inline{padding:8px 12px 0}
@media (max-width: 680px) {
  .opportunity, .picker-results, .form-grid, .line-panels .amount-expand { grid-template-columns: minmax(0,1fr); }
}
</style>
