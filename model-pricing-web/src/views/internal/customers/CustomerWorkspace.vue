<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { customerWorkspaceApi, type CustomerApprovalRow, type CustomerQuoteRow, type CustomerWorkspaceRow } from "../../../api/customerWorkspace";
import { customerDetailApi } from "../../../api/customerDetail";
import { workbenchApi, type WorkbenchPersonDTO } from "../../../modules/workbench/api/workbench";
import { customerQuotesApi, type QuoteForEditLineDTO } from "../../../api/customerQuotes";
import { quoteCandidatesApi, type ResourceQuoteCandidate } from "../../../api/quoteCandidates";
import { resourceConnectivityConclusion, resourceConnectivityLatency } from "../../../api/resources.contract";
import { ApiError } from "../../../domain/common";
import { formatDateTime } from "../../../domain/date";
import { isDecimalAmount } from "../../../domain/money";
import { formatSupplierTaxRate } from "../../../domain/supplierTax";
import { formatAmount, isZeroAmount } from "../../../utils/format";
import Decimal from "decimal.js";
import { PERMISSIONS } from "../../../domain/permissions";
import { usePermissionStore } from "../../../stores/permission";
import { useSessionStore } from "../../../stores/session";
import CustomerTransferDialog from "./CustomerTransferDialog.vue";
import SubjectDuplicateDialog from "../../../components/SubjectDuplicateDialog.vue";
import { subjectConflictsFrom, type SubjectConflict } from "../../../domain/subjectConflict";
// 需求 06：金额反算（BigInt 精确十进制，与后端 quote_calc 同口径）。
import { computeAmountReprice } from "../../../domain/quoteAmount";

const route = useRoute();
const router = useRouter();
const permissions = usePermissionStore();
const session = useSessionStore();
const canTransfer = computed(() => permissions.canAction(PERMISSIONS.CUSTOMER_EDIT));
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
  // 新建客户：建完归属就是本人，放行。
  if (!form.customerId) return true;
  if (canWriteAnyQuote.value) return true;
  return Boolean(quoteOwnerID.value) && Number(session.user?.staffId) === quoteOwnerID.value;
});

const message = (value: unknown) => value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";
const positiveId = (value: string) => /^[1-9]\d*$/.test(value.trim()) && Number.isSafeInteger(Number(value));

const activeTab = ref<"list" | "quote">("list");
const quoteView = ref<"edit" | "records" | "logs">("edit");

function unique(values: string[]) {
  return Array.from(new Set(values.filter(Boolean)));
}
// 需求 11：注册地区可为空（商机可以没有地区）→ 显示「未记录」，绝不落到「国内」。
const regionText = (region: string) => region === "OVERSEAS" ? "海外" : region === "CN" ? "国内" : "未记录";
// 主体分类由 region 派生，缺失时显示「未知」（与「未记录」是两种不同表述，别都写成「—」）。
const subjectAttributeText = (value?: string) => value === "DOMESTIC" ? "国内主体" : value === "OVERSEAS" ? "海外主体" : "未知";

/**
 * 组合列「注册地 / 主体分类」的两个排序键（需求 11 §6.1）。
 *
 * 为什么不用 el-table 的 sortable：它是**列级**绑定，一列只能挂一个排序键；
 * 而这一格要"点注册地按地区排、点分类按分类排"。所以自己维护 key+order，
 * 表头两个 span 分别点击，表格数据走 sortedRows。客户列表是一次取满 200 条
 * 在前端过滤的，所以排序在全集上生效（不是只排当前页）。
 */
const comboSort = reactive({ key: "" as "" | "region" | "subject", order: "asc" as "asc" | "desc" });
function toggleComboSort(key: "region" | "subject") {
  if (comboSort.key === key) comboSort.order = comboSort.order === "asc" ? "desc" : "asc";
  else { comboSort.key = key; comboSort.order = "asc"; }
}
const currencyText = (currency: string) => currency === "USD" ? "美元 USD" : "人民币 CNY";
/**
 * 授信额度展示（需求 11 · 017）。
 *
 * 这一列**沿用业务语义**：credit_limit 的 0 表示「还没登记额度」，不是「额度为零」，
 * 所以 0/空都显示「未记录」（文案统一成「未记录」，原先叫「待记录」）。
 * 金额本身的格式化交给 formatAmount：千分位 + 保留后端给的精度，不经 float。
 */
function creditText(currency: string, amount: string) {
  if (isZeroAmount(amount)) return "未记录";
  return formatAmount(amount, currency) || "未记录";
}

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
  /** 原型是「搜索客户名称 / 曾用名」的自由文本；我们库里没有曾用名字段，只按法定名称匹配。 */
  keyword: string;
  owners: string[]; regions: string[]; contracts: string[]; stages: string[]; handlings: string[];
};
const emptyFilters = (): CustomerFilters => ({
  keyword: "", owners: [], regions: [], contracts: [], stages: [], handlings: [],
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

const options = computed(() => ({
  owners: unique(rows.value.map(row => row.owner_name)),
  regions: unique(rows.value.map(row => regionText(row.region))),
  contracts: unique(rows.value.map(row => row.contract_status)),
  stages: unique(rows.value.map(row => row.cooperation_stage)),
  handlings: unique(rows.value.map(row => row.handling_status)),
}));

const filteredRows = computed(() => rows.value.filter(row => {
  const keyword = filters.keyword.trim().toLowerCase();
  if (keyword && !row.name.toLowerCase().includes(keyword)) return false;
  if (filters.owners.length && !filters.owners.includes(row.owner_name)) return false;
  if (filters.regions.length && !filters.regions.includes(regionText(row.region))) return false;
  if (filters.contracts.length && !filters.contracts.includes(row.contract_status)) return false;
  if (filters.stages.length && !filters.stages.includes(row.cooperation_stage)) return false;
  if (filters.handlings.length && !filters.handlings.includes(row.handling_status)) return false;
  return true;
}));

const sortedRows = computed(() => {
  if (!comboSort.key) return filteredRows.value;
  const read = (row: CustomerWorkspaceRow) => comboSort.key === "region" ? regionText(row.region) : subjectAttributeText(row.subject_attribute);
  const factor = comboSort.order === "asc" ? 1 : -1;
  return [...filteredRows.value].sort((left, right) => read(left).localeCompare(read(right), "zh-Hans-CN") * factor);
});

async function loadCustomers() {
  loading.value = true;
  loadError.value = "";
  try {
    // 原型列表是单页滚动，不分页；一次取够后前端过滤。
    const result = await customerWorkspaceApi.customers({ page: 1, size: 200 });
    rows.value = result.list;
  } catch (error) {
    rows.value = [];
    loadError.value = message(error);
  } finally {
    loading.value = false;
  }
}
function resetFilters() {
  // 只清内存态：storage 的清理由上面的 watch 统一负责（全空即 removeItem），
  // 两处都写会出现"先 remove 再被 watch 回写"的竞态——QA 实测过这个现象。
  Object.assign(filters, emptyFilters());
}

// ---------------- 报价单 ----------------
const quoteRows = ref<CustomerQuoteRow[]>([]);
const quoteLoading = ref(false);
const quoteError = ref("");
const approvalRows = ref<CustomerApprovalRow[]>([]);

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
interface QuoteItem { key: string; label: string; amount: string; unitCost: string; currency: string }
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
 * 只剩一条提示线：毛利率 < 3% 时提交前弹「严重报价提示」，销售点「已知悉」才继续——
 * 与原型一致：平台只提示风险，把关交给审批人。
 */
const ALERT_MARGIN = 3;
const DEFAULT_MARGIN = "10";
// 候选资源（供应域已判可报价）。资源口径报价不再走价目表：基准价 = 官方价 × 采购系数。
const candidateTotal = ref(0);

// 需求 10：授信/报价的币种不再取主体的历史 settlement_currency，一律按业务区域派生。
const customerOptions = computed(() => rows.value.map(row => ({
  id: String(row.id), name: row.name, region: row.region, owner: row.owner_name,
})));
// 需求 11：报价单「关联客户」不再提供「+ 新建客户」。
// 建档入口统一收到客户管理页的「新增商机」（原型 :21888 也只有那一个入口）；
// 在这里顺手建客户会绕过 established=false 的商机语义，也绕过销售归属的默认值。

/** 结算币种跟业务区域走：国内=人民币、海外=美元（需求 10 起不再读主体的历史 settlement_currency）。 */
const currencyOfRegion = (region: string) => region === "OVERSEAS" ? "USD" : "CNY";
// 业务区域一变，之前选的模型可能来自另一个区域（海外客户买国内节点这种组合不成立），
// 统一清空并明确告知，避免带着混区明细继续提交。
function clearLinesOnRegionChange(next: string) {
  const prev = form.region;
  form.region = next;
  if (prev && next && prev !== next && lines.value.length) {
    const count = lines.value.length;
    lines.value = [];
    ElMessage.warning(`业务区域已切换为${regionText(next)}，已清空 ${count} 个${regionText(prev)}模型，请重新选择对应区域的资源。`);
  }
}

function onRegionChange(region: string) {
  clearLinesOnRegionChange(region);
  form.currency = currencyOfRegion(region);
}

function onCustomerChange(customerId: string) {
  const option = customerOptions.value.find(item => item.id === customerId);
  if (!option) { form.customerName = ""; return; }
  form.customerName = option.name;
  clearLinesOnRegionChange(option.region);
  form.currency = currencyOfRegion(option.region);
}

// 关联客户变化时不再重算基准价——资源口径的基准价来自候选资源的采购成本。

/**
 * 需求 09：重新报价上下文（从客户接入列表点「重新报价」进来时带的路由参数）。
 *
 * 只做三件事：预填客户 / 平台（币种跟着平台）/ 给一条提示条。
 * **不预填报价系数**（预填会让人以为"不改也能提交"），
 * **不预选采购参考来源**（需求明确要人自己选），也不往库里写任何东西。
 */
interface RepriceHint {
  customerName: string;
  modelName: string;
  platform: string;
  currentCoefficient: string;
  currentQuoteNo: string;
  suggestedSupplier: string;
}
const repriceHint = ref<RepriceHint | null>(null);

/** 退出重新报价上下文：清掉路由参数，避免刷新/返回后又把预填带回来。 */
function clearRepriceParams() {
  repriceHint.value = null;
  const { model_id: _m, platform: _p, reprice_link: _l, ...rest } = route.query;
  if (_m === undefined && _p === undefined && _l === undefined) return;
  void router.replace({ path: route.path, query: rest });
}

/**
 * 按路由参数进入「重新报价」预填。
 *
 * 注意这里**不调用 startNewQuote**：它会按客户区域清空行、并把 form.region 重置成客户区域，
 * 那样会把 reprice_link 带的平台覆盖掉（客户是海外、模型是国内的场景就会错）。
 */
function applyRepricePrefill(params: {
  customerID: string; modelID: string; platform: string; linkID: string;
}) {
  activeTab.value = "quote";
  quoteView.value = "edit";
  editingQuote.value = null;
  form.customerId = params.customerID;
  const option = customerOptions.value.find(item => item.id === params.customerID);
  form.customerName = option?.name || "";
  // 平台以**来源行**为准（它决定币种），不拿客户区域覆盖。
  form.region = params.platform || option?.region || "";
  form.currency = currencyOfRegion(form.region);
  form.ourCompany = "";
  form.remark = "";
  lines.value = [];
  repriceHint.value = {
    customerName: form.customerName,
    modelName: "",
    platform: regionText(form.region),
    currentCoefficient: "",
    currentQuoteNo: "",
    suggestedSupplier: "",
  };
  // 上下文接口只用于把提示条写实（模型名/旧系数/旧单号）。拿不到就保留空提示，
  // 不阻断编辑——预填三要素已经有了，人是来重新报价的，不是来看提示条的。
  void customerWorkspaceApi.repriceContext(params.linkID).then(ctx => {
    repriceHint.value = {
      customerName: ctx.customer_name || form.customerName,
      modelName: ctx.model_name,
      platform: regionText(ctx.platform),
      currentCoefficient: ctx.current_coefficient,
      currentQuoteNo: ctx.current_quote_no,
      suggestedSupplier: ctx.suggested_supplier_name,
    };
  }).catch(() => { /* 提示条降级，不影响编辑 */ });
}

function startNewQuote(row?: CustomerWorkspaceRow) {
  activeTab.value = "quote";
  quoteView.value = "edit";
  // 手动新建/继续编辑一律退出「关联重报」上下文，避免把上一张单的驳回范围带到新单上。
  editingQuote.value = null;
  // 需求 09：同理，手动新建也要退出「重新报价」上下文（否则提示条会一直挂着）。
  if (repriceHint.value) clearRepriceParams();
  form.customerId = row ? String(row.id) : "";
  form.customerName = "";
  form.region = row?.region || "";
  form.currency = currencyOfRegion(form.region);
  form.remark = "";
  lines.value = [];
  if (row) onCustomerChange(String(row.id));
}

// 采购系数、报价系数都是"对官方价的倍数"，所以一个模型一个系数就能覆盖它全部价项：
//   报价系数 = 采购系数 ÷ (1 − 毛利率)；毛利率 = 1 − 采购系数 ÷ 报价系数。
// 服务端 floor 是"成本 ÷ (1 − 最低毛利)"，与这套换算是同一口径，填出来的价不会天然破线。
/** 四舍五入到固定位数并去掉尾零：0.61111111 这种 8 位小数塞进输入框没人愿意看。 */
function roundText(value: number, digits: number) {
  return String(Number(value.toFixed(digits)));
}
/**
 * 报价系数 = 采购系数 ÷ (1 − 毛利率)，向上取整到 6 位。
 * 向上取整是有意的：毛利率压着 15% 红线时，四舍五入可能把单价算到 floor 下面，
 * 提交必被 409 拒掉；向上取整保证单价 ≥ floor（差 1e-6 以内）。
 */
function coefficientFromMargin(supplierCoefficient: string, marginPercent: string) {
  const coefficient = Number(supplierCoefficient), margin = Number(marginPercent) / 100;
  if (!Number.isFinite(coefficient) || coefficient <= 0) return "";
  if (!Number.isFinite(margin) || margin < 0 || margin >= 1) return "";
  const value = coefficient / (1 - margin);
  if (!Number.isFinite(value)) return "";
  return roundText(Math.ceil(value * 1e6) / 1e6, 6);
}
function marginFromCoefficient(supplierCoefficient: string, quoteCoefficient: string) {
  const coefficient = Number(supplierCoefficient), quoted = Number(quoteCoefficient);
  if (!Number.isFinite(coefficient) || coefficient <= 0) return "";
  if (!Number.isFinite(quoted) || quoted <= 0) return "";
  return roundText((1 - coefficient / quoted) * 100, 2);
}
/** 行内改「毛利率 %」→ 反算报价系数。 */
function onMarginChange(line: QuoteLine) {
  line.quoteCoefficient = coefficientFromMargin(line.coefficient, line.margin);
}
/** 行内改「报价系数」→ 反算毛利率。 */
function onQuoteCoefficientChange(line: QuoteLine) {
  line.margin = marginFromCoefficient(line.coefficient, line.quoteCoefficient);
}
/** 换供应商来源：系数、测试指标、价项全部换掉，但保留已填的目标毛利率。 */
function onSupplierChange(line: QuoteLine, resourceId: string) {
  const source = sourcesOf(line.modelKey).find(item => String(item.resource_id) === resourceId);
  if (!source) return;
  const next = buildLine(line.modelKey, source);
  next.margin = line.margin;
  next.quoteCoefficient = coefficientFromMargin(next.coefficient, next.margin);
  const current = lines.value.find(item => item.modelKey === line.modelKey);
  if (!current) return;
  // 2026-11-19：原地更新，不换对象。
  // 「对比来源」是展开行，展开单元格里拿到的 row 是渲染那一刻的行对象；如果这里用
  // map 换成一个新对象，主表格会刷新，但展开区里那份引用还指向旧对象——于是点了「选用」，
  // 数据已经切过去，来源表里的「当前 / 选用」却永远停在被点之前的样子。
  Object.assign(current, next);
}
/** 取当前最新的行对象：展开区里的行引用可能是旧的，用它兜底。 */
function lineByKey(modelKey: string): QuoteLine {
  return lines.value.find(item => item.modelKey === modelKey) || lines.value[0];
}
function sourcesOf(modelKey: string) {
  return sourcesByModel.value.get(modelKey) || [];
}
/** 展开「对比来源」的行：展开态由自己的按钮控制，表格自带的小箭头藏起来。 */
const expandedModels = ref<string[]>([]);
function toggleCompare(modelKey: string) {
  expandedModels.value = expandedModels.value.includes(modelKey)
    ? expandedModels.value.filter(key => key !== modelKey)
    : [...expandedModels.value, modelKey];
}
// 原型 3.10：一个下拉选"统一定价方式"，一个值，一个「统一当前全部模型」。
const pricingMode = ref<"margin" | "coefficient">("margin");
const pricingValue = ref("10");
const PRICING_MODES = [
  { value: "margin", label: "统一毛利率 %" },
  { value: "coefficient", label: "统一报价系数" },
] as const;
const pricingHint = computed(() => pricingMode.value === "margin" ? "如 10 = 10%" : "如 0.68");
function onPricingModeChange(value: "margin" | "coefficient") {
  pricingValue.value = value === "margin" ? "10" : "0.68";
}
function applyPricing() {
  if (!isDecimalAmount(pricingValue.value)) { ElMessage.error("统一定价值必须是合法十进制数，例如 10 或 0.68"); return; }
  if (!lines.value.length) { ElMessage.warning("请先添加模型"); return; }
  const value = Number(pricingValue.value);
  if (value <= 0) { ElMessage.error("统一定价值必须大于 0"); return; }
  let applied = 0;
  lines.value = lines.value.map(line => {
    if (pricingMode.value === "margin") {
      const quoteCoefficient = coefficientFromMargin(line.coefficient, pricingValue.value);
      if (!quoteCoefficient) return line;
      applied += 1;
      return { ...line, margin: pricingValue.value, quoteCoefficient };
    }
    applied += 1;
    return { ...line, quoteCoefficient: pricingValue.value, margin: marginFromCoefficient(line.coefficient, pricingValue.value) };
  });
  ElMessage.success(`已按「${PRICING_MODES.find(mode => mode.value === pricingMode.value)?.label}」统一 ${applied} 个模型`);
}
/** 统一去掉尾零（0.620000 → 0.62），避免把 8 位小数塞进表格。 */
function trimNumber(value: number) {
  return value.toFixed(8).replace(/0+$/, "").replace(/\.$/, "");
}
/** 行内「实际毛利率」：由当前报价系数反算，供填单时核对。 */
function actualMargin(line: QuoteLine) {
  if (!isDecimalAmount(line.quoteCoefficient)) return "—";
  const margin = marginFromCoefficient(line.coefficient, line.quoteCoefficient);
  return margin ? `${margin}%` : "—";
}
/** 单价的换算口径：官方价 × 报价系数（与采购系数、价项都无关）。 */
function priceFor(item: QuoteItem, line: QuoteLine) {
  const amount = Number(item.amount), quoted = Number(line.quoteCoefficient);
  if (!Number.isFinite(amount) || amount <= 0) return "";
  if (!Number.isFinite(quoted) || quoted <= 0) return "";
  return trimNumber(amount * quoted);
}
// 行内「提示」：把踩线情况直接写在行上，别让人自己去算。
// 平台不再设毛利红线，只有「低于 3%」这条提示线（对齐原型），低于采购成本才真的提交不过。
/** 报价明细摘要：模型行「N 项」的悬浮内容（原型点开是明细，我们先给悬浮摘要）。 */
/** 报价明细弹层（原型点「报价明细」展开一张表）。 */
const itemDetailLine = ref<QuoteLine>();
// ---------------- 需求 06：行内计价方式与计费明细 ----------------

/**
 * 该行金额反算的展示值（未取整倍率 / 最终倍率 / 实际单价 / 取整差异）。
 *
 * 计算交给 domain/quoteAmount（BigInt 精确十进制），这里只负责挑"基准价项"：
 * 默认取该行第一个有官方价的价项；用户可以在行内换一个。
 */
const amountBaseOf = (line: QuoteLine) =>
  line.items.find(item => item.key === line.amountBaseKey)
  ?? line.items.find(item => Number(item.amount) > 0);

const amountRepriceOf = (line: QuoteLine) => {
  if (line.pricingMode !== "AMOUNT") return null;
  const base = amountBaseOf(line);
  if (!base) return null;
  return computeAmountReprice(line.amountInput, base.amount);
};

/**
 * 金额变化 → 把反算出的系数写回行。
 *
 * 为什么写回 quoteCoefficient 而不是只在展示时算：提交、明细表、毛利率全部读这个字段，
 * 各算各的必然对不上（界面上会出现"系数 0.834、明细按 0.8333 算"）。
 */
function onAmountInput(line: QuoteLine) {
  const reprice = amountRepriceOf(line);
  if (reprice) line.quoteCoefficient = reprice.coefficient;
}

/** 切换计价方式：切到金额模式时，给基准价项一个默认值；切回系数模式保留当前系数（设计 §8 风险 3）。 */
function onPricingModeChangePerLine(line: QuoteLine) {
  if (line.pricingMode === "AMOUNT") {
    if (!line.amountBaseKey) line.amountBaseKey = amountBaseOf(line)?.key || "";
    const reprice = amountRepriceOf(line);
    if (reprice) line.quoteCoefficient = reprice.coefficient;
  }
}

/** 计费明细 8 列：项目 / 条件 / 单位 / 币种 / 官方基准价 / 采购价 / 销售价 / 毛利。 */
function itemRowsOf(line: QuoteLine) {
  const purchaseCoef = Number(line.coefficient);
  const saleCoef = Number(line.quoteCoefficient);
  return line.items.map(item => {
    const official = Number(item.amount);
    const hasOfficial = Number.isFinite(official) && official > 0;
    const hasPurchase = Number.isFinite(purchaseCoef) && purchaseCoef > 0;
    const purchase = hasOfficial && hasPurchase ? official * purchaseCoef : NaN;
    const sale = hasOfficial && Number.isFinite(saleCoef) && saleCoef > 0 ? official * saleCoef : NaN;
    const margin = Number.isFinite(sale) && sale > 0 && Number.isFinite(purchase)
      ? ((sale - purchase) / sale) * 100
      : NaN;
    return {
      key: item.key,
      label: item.label,
      condition: (item as { condition?: string }).condition || "默认档位",
      unit: (item as { unit?: string }).unit || "—",
      currency: item.currency,
      official: hasOfficial ? roundText(official, 8) : "—",
      purchase: Number.isFinite(purchase) ? roundText(purchase, 8) : "",
      sale: Number.isFinite(sale) ? roundText(sale, 8) : "",
      margin: Number.isFinite(margin) ? margin : NaN,
    };
  });
}

/** 毛利展示：缺依据显示「待核对」，不显示 0（0 会被读成"毛利为零"）。 */
const marginText = (value: number) => Number.isFinite(value) ? `${value.toFixed(2)}%` : "待核对";

function openItemDetail(line: QuoteLine) { itemDetailLine.value = line; }
function itemQuotedPrice(item: QuoteItem, line: QuoteLine) {
  const amount = Number(item.amount), quoted = Number(line.quoteCoefficient);
  if (!Number.isFinite(amount) || !Number.isFinite(quoted) || amount <= 0 || quoted <= 0) return "—";
  return roundText(amount * quoted, 4);
}

function itemsSummary(line: QuoteLine) {
  if (!line.items.length) return "暂无价项";
  return line.items.map(item => `${item.label || item.key}：${item.amount} ${item.currency}`).join("；");
}
function lineHint(line: QuoteLine) {
  if (!isDecimalAmount(line.quoteCoefficient) || Number(line.quoteCoefficient) <= 0) return "待填报价系数";
  const margin = lineMargin(line);
  if (margin < 0) return "低于采购成本";
  // 不设红线，但要让人一眼看到「这行低于 3%，提交时会弹严重提示」。
  return margin < ALERT_MARGIN ? `毛利率 ${margin}% 低于 ${ALERT_MARGIN}%` : "—";
}
/** 行的实际毛利率（百分数，两位小数）。报价系数没填时返回 NaN，调用方先判空。 */
function lineMargin(line: QuoteLine) {
  const coefficient = Number(line.coefficient), quoted = Number(line.quoteCoefficient);
  if (!Number.isFinite(coefficient) || coefficient <= 0) return 0;
  if (!Number.isFinite(quoted) || quoted <= 0) return Number.NaN;
  return Number(((1 - coefficient / quoted) * 100).toFixed(2));
}
/** 毛利率低于 3% 的行：提交前要弹「严重报价提示」让销售知悉。 */
function severeLines() {
  return lines.value
    .filter(line => isDecimalAmount(line.quoteCoefficient) && Number(line.quoteCoefficient) > 0)
    .map(line => ({ modelName: line.modelName, margin: lineMargin(line) }))
    .filter(item => Number.isFinite(item.margin) && item.margin < ALERT_MARGIN);
}
function removeLine(modelKey: string) {
  lines.value = lines.value.filter(line => line.modelKey !== modelKey);
}

// 添加/选择资源
const pickerVisible = ref(false);
const pickerKeyword = ref("");
const pickerLoading = ref(false);
const pickerError = ref("");
const pickerRows = ref<ResourceQuoteCandidate[]>([]);
// 选中的是「资源:价项」，一条资源有多个官方价项时可分别报价。
const pickerSelected = reactive(new Set<string>());
const pickerPage = ref(1);
const pickerTotal = ref(0);
let pickerSequence = 0;

/** 模型分组键：官方 ID 优先，缺官方 ID 时退回模型名；再带上模型公司，避免同名不同厂。 */
function modelKeyOf(candidate: ResourceQuoteCandidate) {
  return `${candidate.official_id || candidate.model_name}::${candidate.company || ""}`;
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
  groups.forEach(group => group.sources.sort((a, b) => Number(a.coefficient) - Number(b.coefficient)));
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
  if (pickerFilter.company && group.company !== pickerFilter.company) return false;
  if (pickerFilter.modelType && group.modelType !== pickerFilter.modelType) return false;
  if (pickerFilter.supplier && !group.sources.some(source => source.supplier_name === pickerFilter.supplier)) return false;
  if (pickerFilter.region && !group.sources.some(source => source.region === pickerFilter.region)) return false;
  return true;
}));
function resetPickerFilter() {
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
  pickerSelected.clear();
  pickerRows.value = [];
  await searchCandidates(false);
}
async function searchCandidates(append: boolean) {
  const sequence = ++pickerSequence;
  pickerLoading.value = true;
  pickerError.value = "";
  const page = append ? pickerPage.value + 1 : 1;
  try {
    // 只取客户所在区域的资源：海外客户看不到国内资源，反之亦然。
    const result = await quoteCandidatesApi.list(pickerKeyword.value.trim(), page, 20, form.region);
    if (sequence !== pickerSequence) return;
    pickerRows.value = append ? [...pickerRows.value, ...result.list] : result.list;
    pickerPage.value = page;
    pickerTotal.value = result.total;
    candidateTotal.value = result.total;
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
function unitCostOf(amount: string, coefficient: string) {
  const price = Number(amount), factor = Number(coefficient);
  if (!Number.isFinite(price) || price <= 0) return "";
  if (!Number.isFinite(factor) || factor <= 0) return "";
  return trimNumber(price * factor);
}

/**
 * 「继续编辑」回填的一行 → 编辑器行。
 *
 * 报价系数优先取**落库的原值**（000068 起每张单都存）。历史单据没有这个值，
 * 才用「已存单价 ÷ 官方价」兜一个编辑初值——那只是让编辑器能打开，
 * 用户保存后就会把系数正式写入，导出永远走落库值、不做反算。
 */
function lineFromEdit(dto: QuoteForEditLineDTO): QuoteLine {
  const coefficient = dto.coefficient || "";
  const items: QuoteItem[] = dto.price_items.map(item => ({
    key: item.item_key,
    label: item.label || item.item_key,
    amount: item.amount,
    unitCost: unitCostOf(item.amount, coefficient),
    currency: item.currency || form.currency,
  }));
  const stored = Number(dto.quotation_coefficient);
  let quoteCoefficient = Number.isFinite(stored) && stored > 0 ? trimNumber(stored) : "";
  if (!quoteCoefficient) {
    const ratios = dto.price_items
      .map(item => {
        const amount = Number(item.amount), unitPrice = Number(item.unit_price);
        return amount > 0 && unitPrice > 0 ? unitPrice / amount : NaN;
      })
      .filter(value => Number.isFinite(value) && value > 0);
    const quoted = ratios.length ? Math.min(...ratios) : NaN;
    quoteCoefficient = Number.isFinite(quoted) ? trimNumber(quoted) : "";
  }
  const supplierCoefficient = Number(coefficient);
  const margin = quoteCoefficient && Number.isFinite(supplierCoefficient) && supplierCoefficient > 0
    ? String(Number((100 * (1 - supplierCoefficient / Number(quoteCoefficient))).toFixed(1)))
    : DEFAULT_MARGIN;
  return {
    modelKey: `${dto.official_id || dto.model_name}::${dto.company || ""}`,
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
    amountBaseKey: "",
  };
}

/** 一个来源 → 一条报价行；默认毛利率 10%，报价系数按采购系数换算。 */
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
    items: source.price_items.map(item => ({ key: item.item_key, label: item.label, amount: item.amount, unitCost: item.unit_cost, currency: item.currency })),
    margin: DEFAULT_MARGIN,
    quoteCoefficient: coefficientFromMargin(source.coefficient, DEFAULT_MARGIN),
    // 需求 06：新建行默认「原倍率」，金额模式由用户在该行显式切换。
    pricingMode: "COEFFICIENT",
    amountInput: "",
    amountBaseKey: "",
  };
}
function confirmPicker() {
  if (!pickerSelected.size) { ElMessage.warning("请先在弹窗里勾选模型"); return; }
  const next = [...lines.value];
  let added = 0;
  for (const group of pickerGroups.value) {
    if (!pickerSelected.has(group.key)) continue;
    if (next.some(line => line.modelKey === group.key)) continue;
    const source = group.sources[0];
    if (!source) continue;
    next.push(buildLine(group.key, source));
    added += 1;
  }
  // 记录每个模型的可选来源，报价行里换供应商、看「对比来源」都靠它。
  const pool = new Map(sourcesByModel.value);
  pickerGroups.value.forEach(group => pool.set(group.key, group.sources));
  sourcesByModel.value = pool;
  lines.value = next;
  pickerVisible.value = false;
  if (!added) ElMessage.info("所选模型已在报价表中，未重复添加。");
}

function validateBeforeSubmit() {
  if (!form.region) return "请先选择客户业务区域";
  if (!positiveId(form.customerId)) return "请先选择关联客户。";
  if (!form.ourCompany.trim()) return "请填写我方公司。";
  if (!lines.value.length) return "请至少添加一个模型。";
  const bad = lines.value.find(line => !positiveId(line.resourceId) || !isDecimalAmount(line.quoteCoefficient) || Number(line.quoteCoefficient) <= 0);
  if (bad) return `${bad.modelName} 的报价系数必须是大于 0 的普通十进制字符串。`;
  const over = lines.value.find(line => Number(line.margin) >= 100);
  if (over) return `${over.modelName} 的毛利率必须低于 100%。`;
  // 红线没了，但「卖得比采购成本还低」服务端仍会拒（floor = 采购成本），这里先拦一次给出人话。
  const under = lines.value.find(line => lineMargin(line) < 0);
  if (under) return `${under.modelName} 的报价低于采购成本，需走特价审批，不能直接提交。`;
  const unpriced = lines.value.find(line => line.items.some(item => !isDecimalAmount(priceFor(item, line))));
  if (unpriced) return `${unpriced.modelName} 有价项缺少官方价，无法换算报价单价。`;
  return "";
}

const submitting = ref(false);
/**
 * 新增商机（需求 11；0.3.3 原型 :21888 的「新增商机」按钮）。
 *
 * 语义变化：建出来的**不是客户，是商机**——established=false，
 * 首次正式开通后才转合作（后端在开通时置真）。所以：
 *   · 弹窗只留 6 个字段（名称*、注册地区、企业注册编号、联系人、销售负责人*、备注）；
 *   · 不预设业务区域 / 商务属性 / 结算币种（区域没选就是「未记录」，不推断）；
 *   · 报价单「关联客户」不再有「+ 新建客户」，建档入口只有这一处。
 * 权限与建档命令沿用原口径：同一个 POST /api/internal/customers。
 */
const customerDialog = ref(false);
const creatingCustomer = ref(false);
const customerFormError = ref("");
const customerForm = reactive({
  legalName: "",
  /** 注册地区：可空（未记录）。主体分类与结算币种由它派生（需求 10），不单独选。 */
  region: "" as "" | "CN" | "OVERSEAS",
  /** 企业注册编号（统一社会信用代码），选填。 */
  uscc: "",
  /** 销售负责人：默认当前登录人，可改派（原型：默认填自己，允许选其他人）。 */
  salesOperatorId: "",
  contactName: "",
  remark: "",
});

const salesPeople = ref<WorkbenchPersonDTO[]>([]);
async function loadSalesPeople() {
  if (salesPeople.value.length) return;
  try { salesPeople.value = await workbenchApi.people(); } catch { salesPeople.value = []; }
}

function openCreateCustomerDialog() {
  void loadSalesPeople();
  customerForm.salesOperatorId = session.user?.staffId ? String(session.user.staffId) : "";
  customerForm.legalName = "";
  customerForm.region = "";
  customerForm.uscc = "";
  customerForm.contactName = "";
  customerForm.remark = "";
  customerFormError.value = "";
  customerDialog.value = true;
}

async function submitCreateCustomer() {
  if (creatingCustomer.value) return;
  customerFormError.value = "";
  const legalName = customerForm.legalName.trim();
  if (!legalName) { customerFormError.value = "请填写客户名称。"; return; }
  const operatorId = Number(customerForm.salesOperatorId || session.user?.staffId || 0);
  if (!operatorId) {
    customerFormError.value = "请选择销售负责人。";
    return;
  }
  creatingCustomer.value = true;
  try {
    const profile = await customerDetailApi.createCustomer({
      legal_name: legalName,
      subject_type: "COMPANY",
      // 需求 11：只送这 5 个（名称已在上面），不送地区时后端按「未记录」落库。
      // 不再有 first_region / subject_attribute / settlement_currency / tax_rate。
      uscc: customerForm.uscc.trim() || undefined,
      region: customerForm.region || undefined,
      owner_sales_operator_id: Number(operatorId),
      contact_name: customerForm.contactName.trim() || undefined,
      remark: customerForm.remark.trim() || undefined,
      reason: "新增商机",
    });
    customerDialog.value = false;
    ElMessage.success("商机已创建，正式开通后转「合作」");
    await router.push(`/internal/customers/${profile.id}`);
  } catch (value) {
    const candidates = subjectConflictsFrom(value);
    if (candidates.length) {
      const names = candidates.map(item => item.name || `#${item.id}`).join("、");
      customerFormError.value = `已存在同名或同证件的客户档案（${names}），请到客户列表里直接使用。`;
    } else {
      customerFormError.value = message(value) || "客户创建失败，请重试。";
    }
  } finally {
    creatingCustomer.value = false;
  }
}

// 主体查重命中（供应商/客户共用同一契约）：只换出口，判据完全由后端给，
// 前端不自己比名称/编号。候选结构不符时退回原来的抛错路径。
const duplicateOpen = ref(false), duplicateCandidates = ref<SubjectConflict[]>([]), duplicateMessage = ref("");
function openDuplicateArchive(candidate: SubjectConflict) {
  duplicateOpen.value = false;
  void router.push(`/internal/customers/${candidate.id}`);
}

/**
 * 提交/保存/导出的统一入口：先做「严重报价提示」拦截。
 * 平台不设毛利红线，只有毛利率 < 3% 时要销售明确知悉一次（点「已知悉」）才继续，与原型一致。
 */
const severeVisible = ref(false);
const severeRows = ref<Array<{ modelName: string; margin: number }>>([]);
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
    const result = await customerQuotesApi.generateResource({ customerId, validTo, ourCompany: form.ourCompany.trim(), items });
    if (exportAfter) {
      // 需求 07：导出 = **生成一张独立的正式单**（不再覆盖/续版同一张）。
      // 先 POST 成单拿到单号与新 id，再按新 id 下载——下载读的是定稿快照，
      // 之后改价改名都不会动这张单的内容。
      const created = await customerQuotesApi.exportAsNewQuote(result.id, { format: exportFormat }, crypto.randomUUID());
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
  quoteError.value = "";  try {
    const result = await customerWorkspaceApi.quotes({ page: 1, size: 200 });
    quoteRows.value = result.list;
    approvalRows.value = await customerWorkspaceApi.approvals();
  } catch (error) {
    quoteRows.value = [];
    quoteError.value = message(error);
  } finally {
    quoteLoading.value = false;
  }
}

// 「报价记录」= 全部报价单（原型 3.10 第三步：新单在最上面，靠「当前状态」区分阶段）。
const recordRows = computed(() => quoteRows.value);
/**
 * 报价操作日志：**没有独立审计表**（后端未记录报价事件）。
 * 所以这里只用已有事实拼事件流，不编造动作：
 *   ① 报价单创建（created_at + 负责人）
 *   ② 提交审批（approval.submitted_at + 提交人）
 *   ③ 审批结论（approval.decided_at + 决定人 + 状态）
 * 每条都标了「来源」，一眼能看出是哪个事实派生的。
 */
interface QuoteLogEvent {
  key: string; at: string; event: string; quoteID: number; version: number;
  customer: string; operator: string; note: string; source: string;
}
const logEvents = computed<QuoteLogEvent[]>(() => {
  const events: QuoteLogEvent[] = [];
  for (const quote of quoteRows.value) {
    events.push({
      key: `q-${quote.id}-create`, at: quote.created_at, event: "创建报价单",
      quoteID: quote.id, version: quote.version_no, customer: quote.customer_name || "—",
      operator: quote.owner_name || "—", note: `共 ${quote.item_count} 个价项`, source: "报价单",
    });
  }
  return events.sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
});

const statusText = (status: string) => ({ EFFECTIVE: "历史记录", DRAFT: "草稿", PENDING: "待审批", APPROVED: "已批准", PARTIAL: "部分批准", EXPIRED: "历史记录", REJECTED: "已驳回", FORMAL: "历史记录" } as Record<string, string>)[status] || status;
/** 已生效/过期的报价单只读：不能继续编辑，只能看。 */
const isReadonlyQuote = (status: string) => ["EFFECTIVE", "EXPIRED", "FORMAL"].includes(status);
const quoteStatusType = (status: string) => status === "APPROVED" ? "success" : status === "PENDING" || status === "PARTIAL" ? "warning" : isReadonlyQuote(status) ? "info" : status === "REJECTED" ? "danger" : "";
const quoteTypeText = (type: string) => ({ APPLY: "套用价目表", CLONE: "克隆历史", TEMP: "临时报价", RESOURCE: "按资源报价", SPECIAL: "特价", CONTRACT: "合同" } as Record<string, string>)[type] || type;

function switchQuoteView(view: "edit" | "records" | "logs") {
  // 需求 09：离开编辑视图即退出「重新报价」上下文，避免提示条留在别的页签上、
  // 也避免下次刷新又被预填。
  if (view !== "edit" && repriceHint.value) clearRepriceParams();
  quoteView.value = view;
  if (view !== "edit" && !quoteRows.value.length) void loadQuotes();
}

/** 已生效/过期的报价单是只读的：跳到该客户详情的「该客户报价」看明细。 */
/** 下载一张已定稿的报价单（需求 07）：后端读定稿快照，内容与首次导出完全一致。 */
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
  } catch (error) {
    ElMessage.error(message(error));
  } finally {
    downloadingQuoteId.value = "";
  }
}
const downloadingQuoteId = ref("");

function openQuoteRecord(row: CustomerQuoteRow) {
  void router.push({ path: `/internal/customers/${row.customer_id}`, query: { tab: "quotes" } });
}

/*
 * 需求 07：`openVersions` / `versionsRows` 与「历次版本」弹窗整个删除。
 * 报价单不再有"同一张单的 v1/v2/v3"，每张正式单就是一行、有独立单号，
 * 列表本身就是全部单据（按单号平铺），不需要再点开看"这张单的历史版本"。
 */

/**
 * 回填后补「来源池」：行内的「换供应商 / 对比来源」读的是它。
 *
 * 只补池里还没有的模型，且**必须包含当前行已在用的来源**才写入——
 * 否则当前资源已经下架（候选里查不到）时，下拉会显示空白，反而像是来源丢了。
 * 拉不到就静默放弃，保持「单来源摆文本」的既有表现，不打断回填。
 */
async function hydrateSourcePool(rows: QuoteLine[]) {
  const pool = new Map(sourcesByModel.value);
  await Promise.all(rows.map(async line => {
    if (pool.has(line.modelKey)) return;
    try {
      // 按该行自己的区域拉来源（回填的历史单可能跨区域），缺失时回落到表单区域。
      const result = await quoteCandidatesApi.list(line.modelName, 1, 50, line.region || form.region);
      const grouped = new Map<string, ResourceQuoteCandidate[]>();
      for (const row of result.list) {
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
  sourcesByModel.value = pool;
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
    onCustomerChange(String(detail.customer_id));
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

// 移交：逻辑全部收进 CustomerTransferDialog（B3b 第 4 项），这里只负责"对谁移交"与刷新。
const transferVisible = ref(false);
const transferTarget = ref<CustomerWorkspaceRow>();
function openTransfer(row: CustomerWorkspaceRow) {
  transferTarget.value = row;
  transferVisible.value = true;
}

onMounted(async () => {
  await loadCustomers();
  void loadQuotes();
  // 详情页「新建报价」会带 ?tab=quote&customer_id= 过来：预选关联客户，
  // 复用本页的编辑器（不把 380 行编辑器搬进详情页）。
  const preset = typeof route.query.customer_id === "string" ? route.query.customer_id : "";
  if (route.query.tab === "quote") {
    activeTab.value = "quote";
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
      applyRepricePrefill({ customerID: preset, modelID, platform, linkID });
    }
    // 客户详情「继续编辑」带 ?quote= 过来：把那张单的模型与报价带进编辑器。
    const quoteID = Number(route.query.quote);
    if (Number.isSafeInteger(quoteID) && quoteID > 0) {
      await loadQuotes();
      const target = quoteRows.value.find(item => Number(item.id) === quoteID);
      if (target) void openRowQuote(target);
      else ElMessage.warning("要编辑的报价单不在当前列表里，可能已被清理。");
    }
  }
});
</script>

<template>
  <section class="customer-page">
    <div class="tabbar">
      <div class="tabbar-left">
        <button class="tab" :class="{ active: activeTab === 'list' }" @click="activeTab = 'list'">客户列表</button>
        <button class="tab" :class="{ active: activeTab === 'quote' }" @click="activeTab = 'quote'">客户报价单</button>
      <!-- 需求 11：入口语义从「新增客户」改为「新增商机」（建出来 established=false）。 -->
      <div class="tabbar-actions">
        <el-button type="primary" :loading="creatingCustomer" @click="openCreateCustomerDialog">新增商机</el-button>
      </div>
      </div>
      <!-- 2026-11-19：列表页顶部的「新建报价」已下线。报价统一从「客户报价单」页签发起，
           避免同一件事有两个入口、且这里的入口不带对应客户上下文容易建错。 -->
    </div>

    <!-- ================= 客户列表 ================= -->
    <template v-if="activeTab === 'list'">
      <div class="filterbar">
        <el-select v-model="filters.owners" multiple filterable clearable collapse-tags placeholder="销售" class="flt" filter-placeholder="输入匹配已有选项">
          <el-option v-for="item in options.owners" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.regions" multiple filterable clearable collapse-tags placeholder="国内/海外" class="flt" filter-placeholder="输入匹配已有选项">
          <el-option v-for="item in options.regions" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.contracts" multiple filterable clearable collapse-tags placeholder="合同状态" class="flt" filter-placeholder="输入匹配已有选项">
          <el-option v-for="item in options.contracts" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.stages" multiple filterable clearable collapse-tags placeholder="合作/商机" class="flt" filter-placeholder="输入匹配已有选项">
          <el-option v-for="item in options.stages" :key="item" :label="item" :value="item" />
        </el-select>
        <el-select v-model="filters.handlings" multiple filterable clearable collapse-tags placeholder="办理状态" class="flt" filter-placeholder="输入匹配已有选项">
          <el-option v-for="item in options.handlings" :key="item" :label="item" :value="item" />
        </el-select>
        <el-input v-model="filters.keyword" class="flt keyword" placeholder="搜索客户名称 / 曾用名" clearable aria-label="搜索客户名称" />
        <el-button text @click="resetFilters">重置</el-button>
      </div>

      <el-alert v-if="loadError" :title="loadError" type="error" show-icon :closable="false">
        <el-button text @click="loadCustomers">重新加载</el-button>
      </el-alert>

      <el-table v-loading="loading" :data="sortedRows" row-key="id" class="grid">
        <el-table-column label="客户名称" min-width="190">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name }}</div>
          </template>
        </el-table-column>
        <el-table-column label="销售" width="110">
          <template #default="{ row }">{{ row.owner_name || "未分配" }}</template>
        </el-table-column>
        <!-- 需求 11：注册地 + 主体分类合成一列（一格两行），两个表头分别排序。 -->
        <el-table-column width="150">
          <template #header>
            <span class="combo-head">
              <button type="button" class="combo-head-btn" :class="{ active: comboSort.key === 'region' }" @click="toggleComboSort('region')">注册地{{ comboSort.key === 'region' ? (comboSort.order === 'asc' ? ' ▲' : ' ▼') : '' }}</button>
              <button type="button" class="combo-head-btn" :class="{ active: comboSort.key === 'subject' }" @click="toggleComboSort('subject')">主体分类{{ comboSort.key === 'subject' ? (comboSort.order === 'asc' ? ' ▲' : ' ▼') : '' }}</button>
            </span>
          </template>
          <template #default="{ row }">
            <div class="combo-cell">
              <span :class="{ muted: !row.region }">{{ regionText(row.region) }}</span>
              <span class="muted">{{ subjectAttributeText(row.subject_attribute) }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="已开通模型数" width="120" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.opened_model_count }}</span>
          </template>
        </el-table-column>
        <!-- 需求 10：credit_limit 是历史的单值字段，只作留档展示；真实授信以 credit_line 为准（见主体详情的授信凭证区）。 -->
        <el-table-column label="授信额度（历史）" width="150" align="right">
          <template #default="{ row }">
            <span class="mono">{{ creditText(currencyOfRegion(row.region), row.credit_limit) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="合同状态" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="row.contract_status === '已归档' ? 'success' : row.contract_status === '办理中' ? 'warning' : 'info'">{{ row.contract_status }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="税率" width="100">
          <template #default="{ row }">{{ formatSupplierTaxRate(row.tax_rate) }}</template>
        </el-table-column>
        <el-table-column label="合作阶段" width="110">
          <template #default="{ row }">
            <el-tag size="small" type="info" effect="plain">{{ row.cooperation_stage }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="办理状态" width="150">
          <template #default="{ row }">
            <el-button link type="primary" @click="openDetail(row, 'onboarding')">{{ row.handling_status }}</el-button>
          </template>
        </el-table-column>
        <!-- 行操作：详情（独立页）。
             2026-11-19：「移交」按钮按 PM 要求隐藏，当前版本不做客户移交；
             弹窗与接口都还在（CustomerTransferDialog / transfer 接口），要恢复只需把按钮加回来。 -->
        <el-table-column label="操作" width="90" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openDetail(row)">详情</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="没有符合条件的客户" :image-size="64" /></template>
      </el-table>
    </template>

    <!-- ================= 客户报价单 ================= -->
    <template v-else>
      <div class="subtabbar">
        <div class="tabbar-left">
          <button class="tab" :class="{ active: quoteView === 'edit' }" @click="switchQuoteView('edit')">报价</button>
          <button class="tab" :class="{ active: quoteView === 'records' }" @click="switchQuoteView('records')">报价记录</button>
          <button class="tab" :class="{ active: quoteView === 'logs' }" @click="switchQuoteView('logs')">报价操作日志</button>
        </div>
        <el-button v-if="canQuote" :disabled="!canEditQuote" @click="startNewQuote()">新建报价单</el-button>
      </div>

      <template v-if="quoteView === 'edit'">
        <!-- 需求 09：重新报价上下文提示条。
             讲清三件事：给谁报、报哪个模型/平台、以及"打开不等于改价"（新价要重走导出+审批+执行登记）。 -->
        <el-alert
          v-if="repriceHint"
          type="warning"
          show-icon
          class="block-gap"
          title="正在重新报价（打开本页不会改动现价）"
          @close="clearRepriceParams"
        >
          <template #default>
            <div>
              {{ repriceHint.customerName || "—" }} · {{ repriceHint.modelName || "待选模型" }} · {{ repriceHint.platform }}平台
              <span v-if="repriceHint.currentCoefficient">
                · 当前生效系数 {{ repriceHint.currentCoefficient }}
                <span v-if="repriceHint.currentQuoteNo">（依据 {{ repriceHint.currentQuoteNo }}）</span>
              </span>
            </div>
            <div class="hint">
              本次是新报价：需要重新选择采购参考来源（供应商资源）{{ repriceHint.suggestedSupplier ? `；上次这个模型采购自「${repriceHint.suggestedSupplier}」，仅提示，不会自动选中` : "" }}。
              报价系数要重新填；导出、客户确认、审批都走完之后才会生效。
            </div>
          </template>
        </el-alert>
        <!-- 继续编辑：明确「改的是哪一张单」，并说明保存会生成新版本（既有版本语义） -->
        <el-alert
          v-if="editingQuote"
          type="info"
          show-icon
          :closable="false"
          class="block-gap"
          :title="`正在编辑报价单 #${editingQuote.id} · V${editingQuote.versionNo}（${statusText(editingQuote.status)}）`"
        >
          <template #default>
            已带出这张单的模型与报价。保存会生成新版本（V{{ editingQuote.versionNo + 1 }}），原单保持不变；要作废原单请让审批人对它驳回。
          </template>
        </el-alert>
        <div class="card">
          <h3 class="card-title">报价信息</h3>
          <div class="form-grid">
            <div class="field">
              <label>关联客户</label>
              <el-select v-model="form.customerId" filterable clearable placeholder="搜索客户名称" @change="onCustomerChange">
                <el-option v-for="item in customerOptions" :key="item.id" :value="item.id" :label="`${item.name} · ${regionText(item.region)} · ${item.owner}`" />
              </el-select>
            </div>
            <div class="field"><label>客户名称</label><el-input v-model="form.customerName" disabled placeholder="选择关联客户后自动带出" /></div>
            <div class="field"><label>我方公司</label><el-input v-model="form.ourCompany" maxlength="128" placeholder="填写签约主体公司" /></div>
            <div class="field">
              <label>国内 / 海外业务区域</label>
              <el-select v-model="form.region" placeholder="请选择" @change="onRegionChange">
                <el-option value="CN" label="国内" /><el-option value="OVERSEAS" label="海外" />
              </el-select>
            </div>
            <div class="field field-wide"><label>商业条件</label><el-input v-model="form.remark" type="textarea" :rows="3" maxlength="200" placeholder="付款方式 / 账期 / 最低消费等" /></div>
          </div>
        </div>

        <div class="card">
          <div class="card-head">
            <div class="card-head-left">
              <el-button type="primary" :disabled="!canEditQuote" @click="openPicker">＋ 添加 / 选择模型</el-button>
              <span class="muted">已选 {{ lines.length }} 个</span>
              <span v-if="canQuote && !canEditQuote" class="hint">该客户由其他销售负责，仅可查看</span>
            </div>
            <div class="card-head-right">
              <!-- 需求 06：计价方式改为**逐行独立**。这里保留的只是"批量填充系数/毛利"的便捷入口，
                   不再是全局计价方式；金额模式只能在行内选。 -->
              <el-select v-model="pricingMode" style="width: 150px" aria-label="批量填充方式" @change="onPricingModeChange">
                <el-option v-for="mode in PRICING_MODES" :key="mode.value" :value="mode.value" :label="mode.label" />
              </el-select>
              <el-input v-model="pricingValue" class="margin-input" :placeholder="pricingHint" aria-label="统一定价值" />
              <el-button @click="applyPricing">统一全库模型</el-button>
            </div>
          </div>

          <el-table v-if="lines.length" :data="lines" row-key="modelKey" :expand-row-keys="expandedModels" class="grid">
            <!-- 对比来源：像原型那样在行下展开一张来源列表，而不是弹一个浮层 -->
            <el-table-column type="expand" width="1" class-name="compare-expand">
              <template #default="{ row: line }">
                <!-- 需求 06：计费明细 8 列并排（项目/条件/单位/币种/官方基准价/采购价/销售价/毛利）。
                     采购价 = 官方价 × 采购系数；销售价 = 官方价 × 销售系数；毛利 = (销-采)/销。 -->
                <div class="item-detail-inline">
                  <div class="table-count">计费明细 · {{ line.modelName }}</div>
                  <el-table :data="itemRowsOf(line)" size="small" row-key="key">
                    <el-table-column label="项目" min-width="120"><template #default="{ row: item }">{{ item.label || item.key }}</template></el-table-column>
                    <el-table-column label="条件" min-width="140"><template #default="{ row: item }">{{ item.condition }}</template></el-table-column>
                    <el-table-column label="单位" width="120"><template #default="{ row: item }">{{ item.unit }}</template></el-table-column>
                    <el-table-column label="币种" width="80"><template #default="{ row: item }">{{ item.currency }}</template></el-table-column>
                    <el-table-column label="官方基准价" width="130" align="right"><template #default="{ row: item }"><span class="mono">{{ item.official }}</span></template></el-table-column>
                    <el-table-column label="采购价" width="120" align="right"><template #default="{ row: item }"><span class="mono">{{ item.purchase || "待核对" }}</span></template></el-table-column>
                    <el-table-column label="销售价" width="120" align="right"><template #default="{ row: item }"><span class="mono">{{ item.sale || "待核对" }}</span></template></el-table-column>
                    <el-table-column label="毛利" width="110" align="right">
                      <template #default="{ row: item }">
                        <span class="mono" :class="{ warn: Number.isFinite(item.margin) && item.margin < 3 }">{{ marginText(item.margin) }}</span>
                      </template>
                    </el-table-column>
                  </el-table>
                </div>
                <div class="source-compare">
                  <el-table :data="sourcesOf(line.modelKey)" size="small">
                    <el-table-column prop="supplier_name" label="供应商名称" min-width="140" show-overflow-tooltip />
                    <el-table-column prop="supplier_model_id" label="接口模型 ID" min-width="200" show-overflow-tooltip />
                    <el-table-column label="部署节点" min-width="90" align="center"><template #default="{ row: source }">{{ regionText(source.region) }}</template></el-table-column>
                    <el-table-column label="采购系数" min-width="100" align="center"><template #default="{ row: source }"><span class="mono">{{ source.coefficient }}</span></template></el-table-column>
                    <el-table-column label="连通结论" min-width="100" align="center"><template #default="{ row: source }">{{ resourceConnectivityConclusion(source.connectivity) }}</template></el-table-column>
                    <el-table-column label="连通耗时 · ms" min-width="125" align="center"><template #default="{ row: source }"><span class="mono">{{ resourceConnectivityLatency(source.connectivity) }}</span></template></el-table-column>
                    <el-table-column label="评级" min-width="90" align="center"><template #default>未评级</template></el-table-column>
                    <!-- 2026-11-19：删掉「报价系数」「提示」「毛利率 %」三列。
                         报价系数全表同值（就是本行填的那个），占一列但没有比较价值；
                         「提示」只对当前来源有意义，非当前来源恒显示"非当前来源"，
                         当前来源的提示在主表格那一行本来就有，这里重复；
                         「毛利率 %」按当前报价系数反算，属于推导值，来源表只留客观指标
                         （采购系数 / 测试数据），要看收益直接切过去看主表格那一行。
                         对应函数 sourceMargin 已一并删除。 -->
                    <el-table-column label="操作" width="80" align="center">
                      <template #default="{ row: source }">
                        <el-button link type="primary" :disabled="String(source.resource_id) === lineByKey(line.modelKey).resourceId" @click="onSupplierChange(lineByKey(line.modelKey), String(source.resource_id))">
                          {{ String(source.resource_id) === lineByKey(line.modelKey).resourceId ? "当前" : "选用" }}
                        </el-button>
                      </template>
                    </el-table-column>
                  </el-table>
                  <div class="table-count">共 {{ sourcesOf(line.modelKey).length }} 条</div>
                </div>
              </template>
            </el-table-column>
            <el-table-column label="模型" min-width="150">
              <template #default="{ row }">
                <div class="cell-main">{{ row.modelName }}</div>
                <div class="cell-sub">{{ row.company || regionText(row.region) }}</div>
              </template>
            </el-table-column>
            <el-table-column label="供应商（采购系数升序）" min-width="230">
              <template #default="{ row }">
                <!-- 多来源才给下拉+对比；只有一个来源时摆文本，免得"下拉已写明供应商"下面再重复一行。 -->
                <template v-if="sourcesOf(row.modelKey).length > 1">
                  <el-select :model-value="row.resourceId" size="small" aria-label="供应商" @change="onSupplierChange(row, $event)">
                    <!-- 需求 06：选源显示「供应商 · 接口模型 ID · 采购系数」，不再暴露内部技术 ID（resource id）。 -->
                    <el-option v-for="source in sourcesOf(row.modelKey)" :key="source.resource_id" :value="String(source.resource_id)" :label="`${source.supplier_name} · ${source.supplier_model_id || '接口模型待补'} · 采购 ${source.coefficient}`" />
                  </el-select>
                  <el-button link type="primary" size="small" @click="toggleCompare(row.modelKey)">
                    {{ expandedModels.includes(row.modelKey) ? "收起来源" : `对比来源（${sourcesOf(row.modelKey).length}）` }}
                  </el-button>
                </template>
                <!-- 只有一个来源时没有"对比"可言，直接摆供应商名（区域作为副行），避免和下拉里的文案重复。 -->
                <div v-else class="cell-sub">{{ row.supplierName }} · {{ regionText(row.region) }}</div>
              </template>
            </el-table-column>
            <el-table-column label="报价明细" width="110">
              <template #default="{ row }">
                <el-button link type="primary" size="small" @click="openItemDetail(row)">{{ row.items.length }} 项</el-button>
              </template>
            </el-table-column>
            <!-- 需求 06：计价方式逐行独立。金额模式只影响本行，且只把「金额 + 基准价项」交给反算。 -->
            <el-table-column label="计价方式" width="250">
              <template #default="{ row }">
                <el-radio-group v-model="row.pricingMode" size="small" @change="onPricingModeChangePerLine(row)">
                  <el-radio-button value="COEFFICIENT">原倍率</el-radio-button>
                  <el-radio-button value="AMOUNT">基准金额</el-radio-button>
                </el-radio-group>
                <!-- 金额反算在该行下展开：金额 + 基于哪个价项 + 四个展示值 -->
                <div v-if="row.pricingMode === 'AMOUNT'" class="amount-expand">
                  <el-input v-model="row.amountInput" size="small" placeholder="销售金额" aria-label="销售金额" @change="onAmountInput(row)" />
                  <el-select v-model="row.amountBaseKey" size="small" placeholder="基准价项" aria-label="基准价项" @change="onAmountInput(row)">
                    <el-option v-for="item in row.items" :key="item.key" :value="item.key" :label="`${item.label || item.key}（官方 ${item.amount || '待补'}）`" />
                  </el-select>
                  <div v-if="amountRepriceOf(row)" class="amount-calc">
                    未取整 {{ amountRepriceOf(row)!.rawRatio }} ·
                    最终 <b>{{ amountRepriceOf(row)!.coefficient }}</b> ·
                    实际单价 {{ amountRepriceOf(row)!.salePrice }} ·
                    差异 {{ amountRepriceOf(row)!.roundingDiff }}
                  </div>
                  <div v-else class="cell-sub hint">填写销售金额后自动反算（向上取整到 3 位）</div>
                </div>
              </template>
            </el-table-column>
            <el-table-column label="毛利率 %" width="140">
              <template #default="{ row }">
                <!-- 金额模式下毛利率是反算结果的一部分，不再手填（免得两个值互相打架）。 -->
                <el-input v-model="row.margin" size="small" aria-label="目标毛利率" :disabled="row.pricingMode === 'AMOUNT'" @change="onMarginChange(row)" />
                <div class="cell-sub" :class="{ warn: lineMargin(row) < ALERT_MARGIN }">实际：{{ actualMargin(row) }}</div>
              </template>
            </el-table-column>
            <el-table-column label="报价系数" width="120">
              <template #default="{ row }">
                <el-input v-model="row.quoteCoefficient" size="small" aria-label="报价系数" :disabled="row.pricingMode === 'AMOUNT'" @change="onQuoteCoefficientChange(row)" />
              </template>
            </el-table-column>
            <el-table-column label="提示" min-width="180">
              <template #default="{ row }"><span :class="{ warn: lineHint(row) !== '—' }">{{ lineHint(row) }}</span></template>
            </el-table-column>
            <el-table-column label="操作" width="80">
              <template #default="{ row }"><el-button link type="danger" @click="removeLine(row.modelKey)">移除</el-button></template>
            </el-table-column>
          </el-table>
          <div v-else class="empty-hint">点击添加模型，在弹窗中搜索并勾选</div>

          <div v-if="lines.length" class="table-count">共 {{ lines.length }} 条</div>

          <div class="card-foot">
            <div class="foot-actions">

            </div>
            <div class="foot-actions">
              <el-button :loading="submitting" :disabled="!canEditQuote" @click="requestSave(false)">保存草稿</el-button>
              <el-button :disabled="!canQuote" @click="switchQuoteView('records')">查看草稿</el-button>
              <el-button :loading="submitting" :disabled="!canEditQuote" @click="requestSave(true)">导出正式报价</el-button>
              <el-button :loading="submitting" :disabled="!canEditQuote" @click="requestSave(true, 'detail')">导出报价详单</el-button>
            </div>
          </div>
        </div>
      </template>

      <template v-else-if="quoteView === 'records'">
        <!-- 原型 3.10 第三步：报价单 ID / 客户 / 销售 / 提交时间 / 模型数 / 当前状态 / 操作。
             任务从"按导出与否拆两个表"改为"一张表看当前状态"——同一张单会从草稿走到待审批再到历史记录。 -->
        <el-alert v-if="quoteError" :title="quoteError" type="error" show-icon :closable="false" />
        <el-table v-loading="quoteLoading" :data="recordRows" row-key="id" class="grid">
          <el-table-column label="报价单 ID" width="120"><template #default="{ row }">#{{ row.id }}</template></el-table-column>
          <el-table-column label="客户" min-width="200"><template #default="{ row }">{{ row.customer_name }}</template></el-table-column>
          <!-- 列名与原型一致：报价经办人 / 记录时间 / 模型数 / 当前状态（正式报价 · N 版）/ 查看。 -->
          <el-table-column label="报价经办人" width="130"><template #default="{ row }">{{ row.owner_name || "—" }}</template></el-table-column>
          <el-table-column label="记录时间" width="180"><template #default="{ row }">{{ formatDateTime(row.created_at, "—", false) }}</template></el-table-column>
          <el-table-column label="模型数" width="90" align="right"><template #default="{ row }"><span class="mono">{{ row.item_count }}</span></template></el-table-column>
          <!-- 需求 07：列从「版本」换成「报价单号」。草稿还没有单号，显示「草稿 · 未导出」。 -->
          <el-table-column label="报价单号" width="170">
            <template #default="{ row }">
              <span v-if="row.quote_no" class="mono">{{ row.quote_no }}</span>
              <span v-else class="hint">草稿</span>
            </template>
          </el-table-column>
          <el-table-column label="最后导出时间" width="190">
            <template #default="{ row }">
              <span v-if="row.exported_at">{{ formatDateTime(row.exported_at, "—", false) }}</span>
              <span v-else class="hint">未导出</span>
            </template>
          </el-table-column>
          <!-- 需求 07：「历次版本」删除。草稿可继续编辑；已定稿的单只能下载（内容不可变）。 -->
          <el-table-column label="操作" width="170">
            <template #default="{ row }">
              <el-button v-if="!row.quote_no" link type="primary" @click="openRowQuote(row)">继续编辑</el-button>
              <el-button v-else link type="primary" @click="downloadQuote(row)">下载</el-button>
            </template>
          </el-table-column>
          <template #empty><el-empty description="暂无报价记录" :image-size="64" /></template>
        </el-table>
      </template>

      <template v-else>
        <el-alert
          v-if="!logEvents.length"
          type="info"
          :closable="false"
          title="还没有可展示的报价事件"
          description="日志只由已有事实派生（创建 / 提交审批 / 审批结论）；系统尚未记录更细的操作事件。"
        />
        <el-table v-else v-loading="quoteLoading" :data="logEvents" row-key="key" class="grid">
          <el-table-column label="时间" width="180"><template #default="{ row }">{{ formatDateTime(row.at, "—", false) }}</template></el-table-column>
          <el-table-column label="事件" width="170">
            <template #default="{ row }"><span class="cell-main">{{ row.event }}</span></template>
          </el-table-column>
          <el-table-column label="报价单" width="120">
            <template #default="{ row }">#{{ row.quoteID }}<span v-if="row.version" class="cell-sub">V{{ row.version }}</span></template>
          </el-table-column>
          <el-table-column label="客户" min-width="180"><template #default="{ row }">{{ row.customer }}</template></el-table-column>
          <el-table-column label="操作人" width="130"><template #default="{ row }">{{ row.operator }}</template></el-table-column>
          <el-table-column label="说明" min-width="200"><template #default="{ row }">{{ row.note }}</template></el-table-column>
          <el-table-column label="来源" width="110">
            <template #default="{ row }"><el-tag size="small" type="info" effect="plain">{{ row.source }}</el-tag></template>
          </el-table-column>
        </el-table>
      </template>
    </template>

    <!-- 选择报价模型（对齐原型：按模型勾选，供应商在报价行里选）。
         标题写明区域，让销售一眼知道「这里只可能出现该区域的货源」。 -->
    <el-dialog v-model="pickerVisible" :title="`选择报价模型 · 仅显示${regionText(form.region)}资源`" width="min(1200px, 96vw)">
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
            <el-option v-for="item in pickerFilterOptions.modelType" :key="item" :label="item" :value="item" />
          </el-select>
        </label>
        <label>部署节点
          <el-select v-model="pickerFilter.region" clearable placeholder="全部">
            <el-option v-for="item in pickerFilterOptions.region" :key="item" :label="regionText(item)" :value="item" />
          </el-select>
        </label>
        <el-input v-model="pickerKeyword" class="picker-keyword" placeholder="输入模型名称 / 官方 ID" clearable @keyup.enter="searchCandidates(false)" />
        <el-button @click="resetPickerFilter">重置</el-button>
      </div>
      <div class="picker-bar">
        <el-button link type="primary" @click="selectAllGroups">全选当前筛选</el-button>
        <el-button link type="primary" @click="pickerSelected.clear()">取消当前筛选选择</el-button>
        <el-button link type="primary" @click="invertPickerSelection">反选当前筛选</el-button>
        <span class="muted">已选 {{ pickerSelected.size }} 个模型</span>
      </div>
      <el-alert v-if="pickerError" :title="pickerError" type="error" show-icon :closable="false" />
      <el-table v-loading="pickerLoading" :data="pickerVisibleGroups" row-key="key" max-height="380">
        <el-table-column width="44">
          <template #default="{ row }">
            <el-checkbox :model-value="pickerSelected.has(row.key)" @change="togglePick(row.key)" />
          </template>
        </el-table-column>
        <el-table-column label="模型" min-width="200">
          <template #default="{ row }">
            <div class="cell-main">{{ row.modelName }}</div>
            <div class="cell-sub">{{ row.company }} · {{ row.modelType }}</div>
          </template>
        </el-table-column>
        <el-table-column label="采购系数" width="150" align="right">
          <template #default="{ row }"><span class="mono">{{ coefficientRange(row) }}</span></template>
        </el-table-column>
        <el-table-column label="可选来源" width="100" align="right">
          <template #default="{ row }">{{ row.sources.length }} 个</template>
        </el-table-column>
        <template #empty><el-empty description="没有可报价的模型（需已接入、正式配置已确认、测试证据有效）" :image-size="64" /></template>
      </el-table>
      <p class="picker-note">只展示对应供应商已成功接入的可用资源；具体供应来源在报价卡片里逐模型选择。</p>
      <el-button v-if="pickerRows.length < pickerTotal" text :loading="pickerLoading" @click="searchCandidates(true)">加载更多</el-button>
      <template #footer>
        <el-button @click="pickerVisible = false">取消</el-button>
        <el-button type="primary" @click="confirmPicker">确认选择</el-button>
      </template>
    </el-dialog>

    <!-- 报价明细（原型：模型行点「报价明细」展开一张明细表） -->
    <el-dialog :model-value="Boolean(itemDetailLine)" :title="`报价明细 · ${itemDetailLine?.modelName || ''}`" width="min(720px, 94vw)" append-to-body @close="itemDetailLine = undefined">
      <template v-if="itemDetailLine">
        <p class="hint">官方单价来自标准模型资料；报价单价 = 官方价 × 报价系数（{{ itemDetailLine.quoteCoefficient || "未填" }}）。</p>
        <el-table :data="itemDetailLine.items" size="small" border class="grid">
          <el-table-column prop="label" label="计费项" min-width="150">
            <template #default="{ row }">{{ row.label || row.key }}</template>
          </el-table-column>
          <el-table-column prop="amount" label="官方单价" width="130" align="right">
            <template #default="{ row }"><span class="mono">{{ row.amount }}</span></template>
          </el-table-column>
          <el-table-column prop="currency" label="币种" width="80" />
          <el-table-column label="采购成本" width="130" align="right">
            <template #default="{ row }"><span class="mono">{{ row.unitCost || "—" }}</span></template>
          </el-table-column>
          <el-table-column label="报价单价" width="130" align="right">
            <template #default="{ row }"><span class="mono">{{ itemQuotedPrice(row, itemDetailLine!) }}</span></template>
          </el-table-column>
          <template #empty><el-empty description="该来源没有官方价项" :image-size="56" /></template>
        </el-table>
      </template>
      <template #footer><el-button @click="itemDetailLine = undefined">关闭</el-button></template>
    </el-dialog>

    <!-- 严重报价提示：毛利率 < 3% 时先让销售明确知悉，点「已知悉」才继续提交（对齐原型） -->
    <el-dialog v-model="severeVisible" title="严重报价提示" width="min(520px, 94vw)" append-to-body>
      <p class="severe-lead">
        以下模型的毛利率低于 {{ ALERT_MARGIN }}%，属于严重低价。平台不会拦截，但提交后审批人会重点核。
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

    <!-- 移交客户（共用弹窗组件） -->
    <CustomerTransferDialog
      v-model:visible="transferVisible"
      :customer-id="transferTarget ? String(transferTarget.id) : ''"
      :customer-name="transferTarget?.name || ''"
      :owner-name="transferTarget?.owner_name || ''"
      @transferred="loadCustomers"
    />

    <!-- 客户池查重命中：候选由后端给，选一条去它的客户档案继续办理 -->
    <SubjectDuplicateDialog v-model="duplicateOpen" pool="CUSTOMER" :message="duplicateMessage" :candidates="duplicateCandidates" @open="openDuplicateArchive" />
    <!-- 新增商机（需求 11 §6.3）：6 个字段，只有名称与销售负责人必填。
         没有业务区域 / 商务主体属性 / 结算币种——区域不选就是「未记录」。 -->
    <el-dialog v-model="customerDialog" title="新增商机" width="min(560px, 94vw)" :close-on-click-modal="false">
      <el-alert v-if="customerFormError" :title="customerFormError" type="error" :closable="false" show-icon />
      <el-form label-position="top" :disabled="creatingCustomer">
        <el-form-item label="客户名称" required>
          <el-input v-model="customerForm.legalName" maxlength="128" placeholder="填写客户名称" />
        </el-form-item>
        <el-form-item label="注册地区">
          <el-select v-model="customerForm.region" clearable placeholder="未记录" style="width: 100%">
            <el-option value="CN" label="中国" />
            <el-option value="OVERSEAS" label="海外" />
          </el-select>
          <small class="muted">选填。不选就是「未记录」，不推断成国内；主体分类与结算币种由它派生。</small>
        </el-form-item>
        <el-form-item label="企业注册编号">
          <el-input v-model="customerForm.uscc" maxlength="18" placeholder="统一社会信用代码，选填" />
        </el-form-item>
        <el-form-item label="联系人">
          <el-input v-model="customerForm.contactName" maxlength="64" placeholder="选填" />
        </el-form-item>
        <el-form-item label="销售负责人">
          <el-select v-model="customerForm.salesOperatorId" filterable placeholder="默认当前登录人，可改派" style="width: 100%">
            <el-option v-for="person in salesPeople" :key="person.id" :label="person.name" :value="String(person.id)" />
          </el-select>
          <small class="muted">默认填你自己，也可以直接改派给其他销售。</small>
        </el-form-item>
        <el-form-item label="备注">
          <el-input v-model="customerForm.remark" type="textarea" :rows="2" maxlength="500" show-word-limit placeholder="选填" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button :disabled="creatingCustomer" @click="customerDialog = false">取消</el-button>
        <el-button type="primary" :loading="creatingCustomer" @click="submitCreateCustomer">保存</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.customer-page { padding: 18px 22px 32px; }
.tabbar, .subtabbar { display: flex; align-items: center; justify-content: space-between; border-bottom: 1px solid var(--el-border-color-light); margin-bottom: 16px; }
.subtabbar { margin-top: 4px; }
.tabbar-left { display: flex; gap: 24px; }
.tabbar-actions { display: flex; gap: 10px; }
.tab { background: none; border: none; padding: 10px 2px; cursor: pointer; font-size: 14px; color: var(--app-text-secondary); border-bottom: 2px solid transparent; }
.tab.active { color: var(--el-color-primary); border-bottom-color: var(--el-color-primary); font-weight: 600; }
/* 报价审批的两个子标签（待审批 / 审批记录）：原型里是浅色胶囊，不抢外层 Tab 的视觉层级。 */
.subtabs { display: flex; gap: 8px; margin: 0 0 12px; }
.subtab { border: 1px solid var(--el-border-color); background: var(--el-bg-color); border-radius: 999px; padding: 5px 14px; font-size: 12px; cursor: pointer; color: var(--app-text-secondary); }
.subtab.active { border-color: var(--el-color-primary); color: var(--el-color-primary); font-weight: 600; }
.approval-filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-bottom: 12px; font-size: 12.5px; color: var(--app-text-secondary); }
.approval-filters label { display: flex; align-items: center; gap: 6px; }
.filterbar { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-bottom: 12px; }
.flt { width: 148px; }
.grid { width: 100%; }
.cell-main { font-weight: 600; }
.cell-sub { color: var(--app-text-muted); font-size: 12px; margin-top: 2px; }
.stack-tag { display: block; width: fit-content; margin: 2px 0; }
.card { border: 1px solid var(--el-border-color-light); border-radius: 10px; padding: 18px 20px; margin-bottom: 18px; background: var(--el-bg-color); }
.card-title { margin: 0 0 16px; font-size: 15px; font-weight: 600; }
.form-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px 20px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field label { font-size: 12px; color: var(--app-text-muted); }
.card-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.card-head-left, .card-head-right { display: flex; align-items: center; gap: 8px; }
.margin-input { width: 120px; }
.empty-hint { text-align: center; color: var(--app-text-muted); padding: 56px 0; }
.card-foot { display: flex; align-items: center; justify-content: space-between; gap: 20px; margin-top: 16px; flex-wrap: wrap; }
/* 报价单里的「共 N 条」与列表底部计数同款：贴着表格右下，轻量不抢视线。 */
.table-count { text-align: right; color: var(--app-text-muted); font-size: 12px; margin-top: 8px; }
/* 商业条件整行铺满（原型是 textarea，不是单行输入）。 */
.field-wide { grid-column: 1 / -1; }
.picker-note { color: var(--app-text-muted); font-size: 12px; margin: 10px 0 0; }
/* 对比来源：行下展开的来源列表。展开箭头隐藏，靠「对比来源（N）」按钮收放。 */
.compare-expand .el-table__expand-icon { display: none; }
.compare-expand .cell { padding: 0; }
.source-compare { padding: 8px 12px 4px 24px; background: var(--el-fill-color-lighter); }
.source-compare .el-table { background: transparent; }
/* 严重报价提示：语气要"提醒"不要"报错"，所以用暖色而不是红色。 */
.severe-lead { margin: 0 0 12px; font-size: 13px; line-height: 1.7; color: #8a5a12; background: #fff8ea; border: 1px solid #f2e2c2; border-radius: 8px; padding: 10px 12px; }
.severe-tip { margin: 12px 0 0; font-size: 12px; color: var(--app-text-muted); }
.foot-actions { display: flex; gap: 10px; }
/* 2026-11-19：筛选条改成一行（对齐原型）。弹窗加宽到 1200px，五个控件 + 重置排一行；
   窄屏（<1100px）才允许换行，避免控件被压扁或溢出。 */
.picker-filters { display: flex; align-items: center; gap: 8px; flex-wrap: nowrap; margin-bottom: 8px; }
.picker-filters label { display: flex; align-items: center; gap: 6px; font-size: 12px; white-space: nowrap; flex: 0 0 auto; }
.picker-filters .el-select { width: 132px; }
.picker-filters .picker-keyword { width: 220px; flex: 0 0 auto; }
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
.combo-head{display:flex;flex-direction:column;align-items:flex-start;line-height:1.35}
.combo-head-btn{padding:0;border:0;background:none;font:inherit;color:var(--app-text-muted);cursor:pointer}
.combo-head-btn:hover{color:var(--el-color-primary)}
.combo-head-btn.active{color:var(--el-color-primary);font-weight:600}
.combo-cell{display:flex;flex-direction:column;line-height:1.35}

/* 需求 06：行内金额反算的展开区与展开里的计费明细表。 */
.amount-expand{display:flex;flex-wrap:wrap;gap:6px;margin-top:6px}
.amount-expand .el-input{width:96px}
.amount-expand .el-select{width:150px}
.amount-calc{flex-basis:100%;font-size:12px;color:#5c6570}
.item-detail-inline{padding:8px 12px 0}
</style>
