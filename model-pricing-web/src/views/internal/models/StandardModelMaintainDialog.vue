<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { identityLabels, internalLabels, modelGroups } from "../../../api/standardModelFieldSchema";
import { useModelPrefill } from "./useModelPrefill";
import { onBeforeRouteLeave } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { ApiError } from "../../../domain/common";
import { standardModelsApi } from "../../../api/standardModels";
import { commercialBasisApi, type CommercialBasisDTO, type CommercialBasisItem } from "../../../api/commercialBasis";
import { abilityLabels, copyStandardModel, emptyStandardModel, formatStandardPrice, factLabels, inputModalityLabels, modelTypeLabels, shanghaiToday, sourceLabels, standardFieldLabel, validateStandardModel } from "../../../api/standardModels.contract";
import type { StandardModelDTO, StandardModelPage } from "../../../api/standardModels.types";
import { applyModelNotes, modelNotes } from "../../../api/standardModelEditor";
import StandardPriceEditor from "./StandardPriceEditor.vue";
import { formatDateTime } from "../../../domain/date";
import { modelFactText, modelParameterLabel, modelPriceGroups } from "../../../api/standardModelPresentation";

import CatalogUpdateDialog from "./CatalogUpdateDialog.vue";
import { useSessionStore } from "../../../stores/session";

const session = useSessionStore();
const props = defineProps<{ id?: string; prefillTask?: string; initialPanel?: 'profile' | 'history' | 'records' | 'advanced' }>();
const emit = defineEmits<{ close: []; saved: []; started: [] }>();
const current = ref<StandardModelDTO>();

/**
 * 新增时的两条默认计费项（原型：输入 / 输出，适用条件「标准 API 计费」）。
 * 只给「新增」用：维护已有模型时按服务端资料展示，不塞默认行。
 * task_type 先按文本填，选完模型类型后由下面的 watch 跟随改写。
 */
const SEED_PRICE_KEYS = ["price_1", "price_2"] as const;
function seedPriceItems() {
  return [
    { item_key: "price_1", label: "输入", task_type: "TEXT_INPUT", amount: "", currency: "USD", unit_code: "TOKEN", unit_quantity: "1000000", condition: "标准 API 计费", dimensions: {}, source_url: "" },
    { item_key: "price_2", label: "输出", task_type: "TEXT_OUTPUT", amount: "", currency: "USD", unit_code: "TOKEN", unit_quantity: "1000000", condition: "标准 API 计费", dimensions: {}, source_url: "" },
  ];
}
function blankDraft() {
  const draft = emptyStandardModel();
  if (props.id) return draft;
  draft.checked_at = shanghaiToday();
  draft.price_items = seedPriceItems();
  return draft;
}

const draft = ref(blankDraft());
// 新增时让默认两行的计费任务跟随模型类型（文本→TEXT_*，图片→IMAGE_* …），
// 否则换成图片模型后仍挂着 TEXT_OUTPUT，资料永远补不齐。
watch(() => draft.value.model_type, value => {
  if (current.value || props.id) return;
  const type = value || "TEXT";
  for (const price of draft.value.price_items) {
    if (price.amount || !(SEED_PRICE_KEYS as readonly string[]).includes(price.item_key)) continue;
    price.task_type = /输出/.test(price.label) ? `${type}_OUTPUT` : `${type}_INPUT`;
  }
}, { flush: "sync" });
const notes = ref(modelNotes(draft.value));
const noteGroups = (["modalities", "capacity", "abilities", "api_access", "lifecycle"] as const)
  .map(group => ({ group, key: group === "api_access" ? "api" as const : group }));
const initialNotes = ref(JSON.stringify(notes.value));
const sourceURL = ref("");
const priceEditor = ref<InstanceType<typeof StandardPriceEditor>>();
const baseline = ref(JSON.stringify(draft.value));
const reason = ref("");
const loading = ref(false), saving = ref(false), error = ref(""), conflict = ref(false), tab = ref<string>(props.initialPanel || "profile");
const versions = ref<StandardModelPage>(), selectedHistory = ref<StandardModelDTO>();
const historyLoading = ref(false), historyError = ref("");
const records = ref<Awaited<ReturnType<typeof standardModelsApi.records>>>([]), recordsLoading = ref(false), recordsError = ref("");
const readonly = computed(() => current.value ? !current.value.permissions.can_edit : !!props.id);
/**
 * 详情和人工编辑独立于采集流程。
 * 原型详情页底部只有 关闭 / 手动更新 / 补充资料线索，没有直接的编辑控件。
 */
const detailMode = ref(!!props.id);
const canPrefill = computed(() => session.permissionCodes.includes("M1:E") && !readonly.value);
const prefill = reactive(useModelPrefill(draft, notes, sourceURL, current, () => priceEditor.value?.dirty ? priceEditor.value.getRows() : undefined, openExisting));
const showDetails = ref(false);
watch(() => prefill.running, () => { showDetails.value = false; });
function openExisting(model: StandardModelDTO) {
  apply(model);
  detailMode.value = !model.permissions.can_edit;
  void loadBasis(model.id);
}
async function switchToExisting() {
  const id = prefill.existing;
  if (!id || !await canLeave() || !active) return;
  loading.value = true;
  detailRequest?.abort();
  const request = detailRequest = new AbortController();
  try {
    const model = await standardModelsApi.get(id, request.signal);
    if (active && !request.signal.aborted) openExisting(model);
  } catch (value) { if (active && !request.signal.aborted) error.value = message(value); }
  finally { if (active && !request.signal.aborted) loading.value = false; }
}

// 只读详情的文本拼装：与列表页同一套口径（事实写成「参数：值 · 语义」）。
const factText = (facts?: StandardModelDTO["capacity"]) =>
  (facts ?? []).map(fact => `${fact.label || modelParameterLabel(fact.key)}：${modelFactText(fact)}`).join('；');
const technicalSpecText = computed(() => factText(current.value?.capacity) || '尚未采集');
/**
 * 上下文长度单独一栏（任务要求「任何单字段缺失只影响它自己那一格」）：
 * 上下文是最常被问的一个值，混在「技术规格」整段里会让缺失看起来像整块没有。
 * 取不到就给「尚未采集」，不影响同排的其它字段。
 */
const contextText = computed(() => {
  const fact = (current.value?.capacity ?? []).find(item => ['context_window', 'context_length', 'context'].includes(item.key));
  return fact ? modelFactText(fact) : '尚未采集';
});
const abilityText = computed(() => (current.value?.abilities ?? []).map(a => `${modelParameterLabel(a.key)}：${abilityLabels[a.state] || a.state}`).join('；') || '尚未采集');
const apiText = computed(() => factText(current.value?.api_access) || '尚未采集');
const lifecycleText = computed(() => factText(current.value?.lifecycle) || '尚未采集');
// ---------------- 有效商业计价依据（01 §54–56） ----------------
//
// 一期只做「能确认、能看、官方变动只提示」：确认基准不改官方计费，也不参与报价取价。
// 数据独立于标准模型快照（独立表 + 独立接口），官方资料更新不会自动改写基准。
const basis = ref<CommercialBasisDTO>();
const basisLoading = ref(false);
const basisError = ref("");

async function loadBasis(modelID?: string) {
  const id = modelID || current.value?.id || props.id;
  if (!id) { basis.value = undefined; return; }
  basisLoading.value = true; basisError.value = "";
  try {
    basis.value = await commercialBasisApi.get(id);
  } catch (value) {
    basisError.value = message(value);
  } finally {
    basisLoading.value = false;
  }
}

const basisCurrent = computed(() => basis.value?.current ?? null);
const basisOfficialChanged = computed(() => Boolean(basis.value?.official_changed));

/** 确认 / 换版弹窗：行来自「当前基准」（换版）或「官方计费」（首次），可改展示名、分类、单价。 */
const basisFormVisible = ref(false);
const basisFormMode = ref<"FIRST" | "NEW">("FIRST");
const basisRows = ref<CommercialBasisItem[]>([]);
const basisSource = ref("");
const basisReason = ref("");
const basisSaving = ref(false);
const basisFormError = ref("");
const basisHistoryVisible = ref(false);

/** 官方计费行 → 基准行（首次确认的默认值，不伪造任何价格）。 */
function basisRowsFromOfficial(): CommercialBasisItem[] {
  return (current.value?.price_items ?? []).map(item => ({
    usage_key: item.item_key,
    label: item.label || item.item_key,
    display_name: item.label || item.item_key,
    category: /CACHE/.test(item.task_type) ? "CACHE" : /OUTPUT/.test(item.task_type) ? "OUTPUT" : /INPUT/.test(item.task_type) ? "INPUT" : "OTHER",
    currency: item.currency,
    unit_price: item.amount,
    unit_quantity: item.unit_quantity,
    unit_code: item.unit_code,
    condition: item.condition,
    source_url: item.source_url || "",
    reason: "",
  }));
}

/** 官方单价（用于提示"这一行改过价"）。 */
function officialAmount(key: string) {
  return (current.value?.price_items ?? []).find(item => item.item_key === key)?.amount ?? "";
}
/** 与官方不同 = 必须填理由（后端也会拦，这里让提示早点出现）。 */
const basisRepricedKeys = computed(() =>
  basisRows.value.filter(row => officialAmount(row.usage_key) !== "" && row.unit_price.trim() !== officialAmount(row.usage_key).trim()).map(row => row.usage_key));

function openBasisForm() {
  if (!current.value) return;
  basisFormMode.value = basisCurrent.value ? "NEW" : "FIRST";
  basisRows.value = basisCurrent.value
    ? basisCurrent.value.items.map(item => ({ ...item, reason: "" }))
    : basisRowsFromOfficial();
  basisSource.value = basisCurrent.value?.basis_source || current.value.sources?.[0]?.url || "";
  basisReason.value = basisCurrent.value ? "官方调价后核对" : "首次确认";
  basisFormError.value = "";
  basisFormVisible.value = true;
}

async function submitBasis() {
  const model = current.value;
  if (!model || basisSaving.value) return;
  if (!basisRows.value.length) { basisFormError.value = "没有可确认的计价行。"; return; }
  if (!basisSource.value.trim()) { basisFormError.value = "请填写依据来源（官方文档 URL / 合同编号 / 内部核定单号）。"; return; }
  const missing = basisRows.value.find(row => basisRepricedKeys.value.includes(row.usage_key) && !String(row.reason || "").trim());
  if (missing) { basisFormError.value = `${missing.usage_key} 的单价与官方计费不同，必须填写改价理由。`; return; }
  basisSaving.value = true; basisFormError.value = "";
  try {
    const result = await commercialBasisApi.confirm(model.id, {
      items: basisRows.value.map(row => ({ ...row, unit_price: row.unit_price.trim() })),
      basis_source: basisSource.value.trim(),
      expected_revision: String(basisCurrent.value?.version_no ?? 0),
      reason: basisReason.value.trim(),
    }, crypto.randomUUID());
    basis.value = result;
    basisFormVisible.value = false;
    ElMessage.success(`商业基准已确认到 v${result.current?.version_no ?? 1}`);
  } catch (value) {
    basisFormError.value = message(value);
  } finally {
    basisSaving.value = false;
  }
}

const basisCategoryOptions = ["INPUT", "OUTPUT", "CACHE", "OTHER"];

const detailPriceGroups = computed(() => modelPriceGroups(current.value?.price_items ?? []));
const dirty = computed(() => JSON.stringify(draft.value) !== baseline.value || JSON.stringify(notes.value) !== initialNotes.value || sourceURL.value !== (draft.value.sources[0]?.url || "") || !!priceEditor.value?.dirty || !!reason.value.trim());
function formData() {
  const result = applyModelNotes(draft.value, notes.value);
  // 默认两行计费项只是"预填模板"：单价留空表示这一项还没填，
  // 保存时整行丢弃（等价于改动前没有这一行），这样「只填名称先存草稿」仍然可用。
  result.price_items = (priceEditor.value?.getRows() || result.price_items).filter(price => price.amount.trim() !== "");
  const primary = draft.value.sources[0];
  result.sources = [...(sourceURL.value.trim() ? [{ ...(primary || { label: "官方资料", source_kind: "OFFICIAL_DOCS" }), url: sourceURL.value.trim() }] : []), ...draft.value.sources.slice(1).map(source => ({ ...source }))];
  return result;
}
const issues = computed(() => { try { return validateStandardModel(formData()); } catch (value) { return [{ path: "", message: value instanceof Error ? value.message : "请核对资料内容。" }]; } });
const companies = computed(() => [...new Set([draft.value.company, "OpenAI", "Google", "DeepSeek", "阿里云", "Anthropic", "MiniMax", "智谱", "豆包", "腾讯混元", "快手可灵", "Kimi", "阶跃星辰", "Vidu", "Wan"].filter(Boolean))]);
const operationLabels: Record<string, string> = { CREATE: "创建", UPDATE: "更新", UPDATE_NOOP: "保存（无变化）", VERIFY: "人工核验", VERIFY_NOOP: "核验（无变化）", MANUAL_SAVE: "保存并留痕", MANUAL_SAVE_NOOP: "保存并留痕（无变化）" };
const verificationLabels: Record<string, string> = { INCOMPLETE: "资料待补齐", UNVERIFIED: "待人工核验", VERIFIED: "已人工核验" };
const blocked = computed(() => saving.value || loading.value || readonly.value || conflict.value);
let active = true;
let detailRequest: AbortController | undefined, historyRequest: AbortController | undefined, recordsRequest: AbortController | undefined;
let intent = crypto.randomUUID();
const message = (value: unknown) => value instanceof Error ? value.message : "请求未完成，请重试。";
function operationLabel(action: string) { return operationLabels[action] ?? action; }
function addSource() {
  if (!draft.value.sources.length) draft.value.sources.push({ label: "官方资料", url: sourceURL.value, source_kind: "OFFICIAL_DOCS" });
  draft.value.sources.push({ label: "", url: "", source_kind: "OFFICIAL_DOCS" });
}
function apply(model: StandardModelDTO) {
  prefill.reset();
  current.value = model; draft.value = copyStandardModel(model); notes.value = modelNotes(draft.value); initialNotes.value = JSON.stringify(notes.value);
  sourceURL.value = draft.value.sources[0]?.url || ""; baseline.value = JSON.stringify(draft.value); reason.value = ""; intent = crypto.randomUUID();
}
async function load() {
  const id = current.value?.id ?? props.id;
  if (!id) return;
  detailRequest?.abort(); const request = detailRequest = new AbortController();
  loading.value = true; error.value = "";
  try { const result = await standardModelsApi.get(id, request.signal); if (active && !request.signal.aborted) { apply(result); conflict.value = false; void loadBasis(result.id); } }
  catch (value) { if (active && !request.signal.aborted) error.value = message(value); }
  finally { if (active && !request.signal.aborted) loading.value = false; }
}
async function canLeave() {
  if (saving.value) return false;
  if (!dirty.value) return true;
  try { await ElMessageBox.confirm("尚有未保存的资料，是否放弃这些修改？", "离开维护", { confirmButtonText: "放弃修改", cancelButtonText: "继续编辑", type: "warning" }); return true; } catch { return false; }
}
async function close() { if (await canLeave()) emit("close"); }

/**
 * 「补充资料线索」：运营在详情里补官方链接或可回查线索。
 *
 * 它与「手动补全」不同——不改模型有效事实，只落一条记录给采集/核验环节消费。
 * 涉及资料下拉对应原型：全部资料 / 基本信息 / 技术规格 / 核心能力 / 官方计费 / API / 生命周期。
 */
const clueOpen = ref(false);
const updateScopeOpen = ref(false);
const clueBusy = ref(false);
const clueError = ref("");
const clueScope = ref("全部资料");
const clueLinks = ref("");
const clueNote = ref("");
const CLUE_SCOPES = ["全部资料", "基本信息", "技术规格", "核心能力", "官方计费", "API", "生命周期"];

function openClue() {
  clueScope.value = "全部资料";
  clueLinks.value = "";
  clueNote.value = "";
  clueError.value = "";
  clueOpen.value = true;
}

async function submitClue() {
  const id = props.id;
  if (!id || clueBusy.value) return;
  const links = clueLinks.value
    .split(/[\s,，\n]+/)
    .map(value => value.trim())
    .filter(Boolean);
  const bad = links.find(value => !/^https?:\/\//.test(value));
  if (bad) { clueError.value = `链接必须以 http:// 或 https:// 开头：${bad}`; return; }
  if (!links.length && !clueNote.value.trim()) {
    clueError.value = "请至少填写一条官方资料链接或补充说明。";
    return;
  }
  clueBusy.value = true;
  clueError.value = "";
  try {
    await standardModelsApi.createClue(id, {
      scope: clueScope.value,
      links,
      note: clueNote.value.trim(),
    });
    clueOpen.value = false;
    ElMessage.success("线索已记录，采集核验时会参考");
    emit("saved");
  } catch (value) {
    clueError.value = value instanceof ApiError ? value.message : "线索提交失败，请重试。";
  } finally {
    clueBusy.value = false;
  }
}
async function reload() { if (await canLeave()) await load(); }
function failed(value: unknown) {
  error.value = message(value);
  // 409 有两种：版本冲突（要用户重新读取再改）和「库里已有同名/同官方 ID 的模型」（要用户去维护那条）。
  // 后者的处理动作完全不同，不能挂「记录已更新，请重新读取」的横幅，只展示后端给的具体文案。
  // 10008 = apperr.ErrConflict（数据已存在）；10005 = 版本/幂等冲突。
  if (value instanceof ApiError && value.httpStatus === 409 && Number(value.code) !== 10008) conflict.value = true;
}
const saveAttempted = ref(false);
const form = ref<{ $el: HTMLElement }>();
const missingRequired = computed(() => ({
  company: draft.value.company.trim() ? "" : "请选择厂商",
  name: draft.value.name.trim() ? "" : "请填写官方标准名称",
  official_id: draft.value.official_id.trim() ? "" : "请填写官方 Model ID／版本",
  model_type: draft.value.model_type ? "" : "请选择模型类型",
}));
const showRequired = computed(() => !current.value && saveAttempted.value);
async function save() {
  if (blocked.value) return;
  saveAttempted.value = true;
  if (showRequired.value && Object.values(missingRequired.value).some(Boolean)) {
    error.value = "";
    await nextTick();
    form.value?.$el.querySelector(".is-error")?.scrollIntoView({ block: "nearest" });
    return;
  }
  if (issues.value.length) { error.value = `${issues.value[0]!.path ? standardFieldLabel(issues.value[0]!.path) + "：" : ""}${issues.value[0]!.message}`; return; }
  prefill.cancel();
  saving.value = true; error.value = "";
  try {
    const saved = await standardModelsApi.manualSave(formData(), reason.value.trim() || (current.value ? '手动补全官方资料' : '新增标准模型资料'), intent, current.value);
    if (active) { apply(saved); ElMessage.success(saved.missing_fields.length ? "已保存，仍有资料待补齐" : "已保存并记录人工核验"); emit("saved"); emit("close"); }
  } catch (value) { if (active) failed(value); }
  finally { if (active) saving.value = false; }
}
async function history(page = 1) {
  if (!current.value || historyLoading.value) return;
  historyRequest?.abort(); const request = historyRequest = new AbortController();
  historyLoading.value = true; historyError.value = "";
  try { const result = await standardModelsApi.versions(current.value.id, page, request.signal); if (active && !request.signal.aborted) { versions.value = result; selectedHistory.value = undefined; } }
  catch (value) { if (active && !request.signal.aborted) historyError.value = message(value); }
  finally { if (active && !request.signal.aborted) historyLoading.value = false; }
}
async function logs() {
  if (!current.value || recordsLoading.value) return;
  recordsRequest?.abort(); const request = recordsRequest = new AbortController();
  recordsLoading.value = true; recordsError.value = "";
  try { const result = await standardModelsApi.records(current.value.id, request.signal); if (active && !request.signal.aborted) records.value = result; }
  catch (value) { if (active && !request.signal.aborted) recordsError.value = message(value); }
  finally { if (active && !request.signal.aborted) recordsLoading.value = false; }
}
function changedTab() { if (tab.value === "history") void history(); if (tab.value === "records") void logs(); }
function beforeUnload(event: BeforeUnloadEvent) { if (dirty.value || saving.value) { event.preventDefault(); event.returnValue = ""; } }
onBeforeRouteLeave(canLeave);
onMounted(async () => {
  window.addEventListener("beforeunload", beforeUnload);
  if (props.prefillTask && canPrefill.value) {
    loading.value = true;
    try { await prefill.run(props.prefillTask); }
    finally { loading.value = false; }
  } else { await load(); changedTab(); }
});
onBeforeUnmount(() => { active = false; detailRequest?.abort(); historyRequest?.abort(); recordsRequest?.abort(); window.removeEventListener("beforeunload", beforeUnload); });
</script>

<template>
  <el-dialog class="standard-model-dialog" :model-value="true" :title="`${readonly ? '标准模型详情' : '手动补全'}${current?.name ? ' · ' + current.name : ''}`" width="min(880px, 95vw)" align-center :before-close="close" :close-on-click-modal="false" :close-on-press-escape="!saving" destroy-on-close append-to-body>
    <div v-loading="loading" class="model-maintenance">
      <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />
      <el-alert v-if="conflict" title="记录已更新。你的输入已保留，请核对最新资料后重新编辑。" type="warning" :closable="false"><el-button text @click="reload">重新读取当前资料</el-button></el-alert>
      <el-alert v-if="readonly && !loading" title="当前为只读查看；仅绑定维护人可以补全资料并保存核验记录。" type="info" :closable="false" />
      <el-alert v-if="detailMode && current?.missing_fields.length" class="missing-fields" type="warning" :closable="false" title="待补齐资料"><p>{{ current.missing_fields.map(standardFieldLabel).join('、') }}</p></el-alert>
      <!-- 只读详情（对齐原型「标准模型详情」）：有值就给值，没有就写「尚未采集」 -->
      <div v-if="detailMode" class="model-detail">
        <h4 class="detail-title">基本信息</h4>
        <el-descriptions :column="2" border size="small">
          <el-descriptions-item label="标准模型名称">{{ current?.name || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="厂商">{{ current?.company || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="官方 Model ID">{{ current?.official_id || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="类型">{{ modelTypeLabels[current?.model_type || ''] || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="系列">{{ current?.series || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="输入模态">{{ (current?.input_modalities ?? []).map(v => inputModalityLabels[v]).join('、') || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="输出模态">{{ (current?.output_modalities ?? []).map(v => modelTypeLabels[v]).join('、') || '尚未采集' }}</el-descriptions-item>
          <el-descriptions-item label="上下文">{{ contextText }}</el-descriptions-item>
          <el-descriptions-item label="技术规格">{{ technicalSpecText }}</el-descriptions-item>
          <el-descriptions-item label="官方能力" :span="2">{{ abilityText }}</el-descriptions-item>
          <el-descriptions-item label="API 与访问条件" :span="2">{{ apiText }}</el-descriptions-item>
          <el-descriptions-item label="官方生命周期" :span="2">{{ lifecycleText }}</el-descriptions-item>
        </el-descriptions>

        <h4 class="detail-title">官方计费</h4>
        <p v-if="!current?.price_items?.length" class="unknown">官方计费待补充</p>
        <div v-else class="detail-price">
          <p v-for="group in detailPriceGroups" :key="group.key" class="spec-line">
            <span v-if="group.condition" class="price-condition">{{ group.condition }}：</span>{{ group.lines.join(' / ') }}
          </p>
          <p class="spec-line">{{ detailPriceGroups[0]?.unit }}</p>
        </div>

        <h4 class="detail-title">有效商业计价依据</h4>
        <div v-loading="basisLoading" class="basis-block">
          <el-alert v-if="basisError" :title="basisError" type="error" :closable="false" show-icon />
          <template v-else-if="basisCurrent">
            <p class="basis-head">
              <strong>基准 v{{ basisCurrent.version_no }}</strong>
              <span class="muted">· {{ basisCurrent.currency }} · 确认人 {{ basisCurrent.confirmed_by }} · {{ formatDateTime(basisCurrent.confirmed_at) }}</span>
            </p>
            <p class="muted">
              依据来源：
              <a v-if="/^https?:/i.test(basisCurrent.basis_source)" :href="basisCurrent.basis_source" target="_blank" rel="noopener noreferrer">{{ basisCurrent.basis_source }} ↗</a>
              <span v-else>{{ basisCurrent.basis_source }}</span>
            </p>
            <el-table :data="basisCurrent.items" size="small" row-key="usage_key" class="basis-table">
              <el-table-column label="计费项目" min-width="150"><template #default="{ row }">{{ row.display_name || row.label || "—" }}</template></el-table-column>
              <el-table-column label="Usage Key" min-width="190"><template #default="{ row }"><span class="mono">{{ row.usage_key }}</span></template></el-table-column>
              <el-table-column label="分类" width="90"><template #default="{ row }">{{ row.category || "—" }}</template></el-table-column>
              <el-table-column label="计量/计价基数" width="130"><template #default="{ row }">{{ [row.unit_quantity, row.unit_code].filter(Boolean).join(' ') || "—" }}</template></el-table-column>
              <el-table-column label="币种" width="70"><template #default="{ row }">{{ row.currency || "—" }}</template></el-table-column>
              <el-table-column label="适用条件" min-width="140"><template #default="{ row }">{{ row.condition || "—" }}</template></el-table-column>
              <el-table-column label="单价" width="120" align="right"><template #default="{ row }"><span class="mono">{{ row.unit_price }}</span></template></el-table-column>
            </el-table>
            <el-alert v-if="basisOfficialChanged" type="warning" :closable="false" show-icon class="basis-alert"
              title="官方计费有变动，待核对（基准不会自动变）">
              <p>{{ (basis?.official_change_summary || []).join('；') }}</p>
              <p class="muted">确认过的依据继续有效；需要采用新口径请点「换版核对」。</p>
            </el-alert>
            <div class="basis-actions">
              <el-button size="small" :disabled="!(basis?.history || []).length" @click="basisHistoryVisible = true">查看历史版本</el-button>
              <el-button v-if="!readonly" size="small" type="primary" plain @click="openBasisForm">换版核对</el-button>
            </div>
          </template>
          <template v-else>
            <p class="unknown">暂无商业计价依据</p>
            <p class="muted">官方计费是外部事实；商业基准需内部核对后单独确认，官方更新不会自动改写。</p>
            <el-button v-if="!readonly" size="small" type="primary" plain @click="openBasisForm">确认商业基准</el-button>
          </template>
        </div>

        <h4 class="detail-title">官方来源</h4>
        <p v-if="!current?.sources?.length" class="unknown">尚未采集</p>
        <p v-else><a v-for="(source, index) in current.sources" :key="source.url" class="source-link" :href="source.url" target="_blank" rel="noopener noreferrer">官方来源{{ index + 1 }} ↗</a></p>
      </div>

      <el-form v-else ref="form" label-position="top" :disabled="blocked" class="model-form">
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('company') }" :label="identityLabels.company"
          :required="!current" :error="showRequired ? missingRequired.company : ''">
          <el-select v-model="draft.company" filterable allow-create default-first-option aria-label="厂商">
            <el-option v-for="company in companies" :key="company" :label="company" :value="company" />
          </el-select>
        </el-form-item>
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('model_type') }" :label="identityLabels.model_type"
          :required="!current" :error="showRequired ? missingRequired.model_type : ''">
          <el-select v-model="draft.model_type" clearable value-on-clear="" aria-label="模型类型">
            <el-option v-for="(text, key) in modelTypeLabels" :key="key" :label="text" :value="key" />
          </el-select>
        </el-form-item>
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('name') }" :label="identityLabels.name"
          :required="!current" :error="showRequired ? missingRequired.name : ''">
          <el-input v-model="draft.name" />
        </el-form-item>
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('official_id') }" :label="identityLabels.official_id"
          :required="!current" :error="showRequired ? missingRequired.official_id : ''">
          <el-input v-model="draft.official_id" />
        </el-form-item>
        <section v-if="canPrefill && !prefill.running && (prefill.completed || prefill.message || prefill.canUndo)"
          class="full prefill" :class="{ warning: prefill.message }" role="status">
          <div class="prefill-row">
            <span v-if="prefill.completed" class="prefill-stats">已补全 {{ prefill.stats.filledGroups }} 类资料 · {{ prefill.stats.filledPrices }} 条价格</span>
            <span v-else>{{ prefill.message || "已保留手动修改" }}</span>
            <el-button v-if="prefill.completed" link type="primary" :aria-expanded="showDetails" @click="showDetails = !showDetails">{{ showDetails ? "收起详情" : "查看详情" }}</el-button>
            <el-button v-if="prefill.message && !prefill.choices.length" link type="primary" @click="prefill.retry">重试</el-button>
            <el-button v-if="prefill.canUndo" link type="primary" @click="prefill.undo">撤销</el-button>
          </div>
          <div v-if="prefill.choices.length" class="prefill-row">
            <el-button v-for="choice in prefill.choices" :key="choice.company + choice.officialId" link type="primary"
              @click="prefill.choose(choice)">{{ [choice.company, choice.name, choice.officialId].filter(Boolean).join(" · ") }}</el-button>
          </div>
          <div v-if="prefill.existing" class="prefill-row">
            <span>标准模型库已有该型号。</span>
            <el-button link type="primary" @click="switchToExisting">打开已有记录</el-button>
          </div>
          <div v-if="showDetails && prefill.completed" class="prefill-details">
            <div v-if="prefill.links.length">官方来源</div>
            <a v-for="link in prefill.links" :key="link" class="prefill-link" :href="link" target="_blank" rel="noopener noreferrer">{{ link }} ↗</a>
            <div v-if="prefill.unavailable.length">本次未取得：{{ prefill.unavailable.join("、") }}</div>
            <div v-if="prefill.stats.undisclosed.length">官网明确未披露：{{ prefill.stats.undisclosed.join("、") }}</div>
            <div v-for="issue in prefill.issues" :key="issue" class="prefill-issue">{{ issue }}</div>
          </div>
          <div v-for="item in prefill.suggestions" :key="item.key" class="prefill-row">
            <span>{{ item.label }} · {{ item.value }}</span>
            <a v-if="item.url" :href="item.url" target="_blank" rel="noopener noreferrer">查看来源 ↗</a>
            <el-button link type="primary" @click="prefill.adopt(item)">采用官网值</el-button>
          </div>
        </section>
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('sources') }" :label="modelGroups.sources" class="full"><el-input v-model="sourceURL" placeholder="https://" /></el-form-item>
        <el-form-item v-for="item in noteGroups" :key="item.key" class="full" :label="modelGroups[item.group]"
          :class="{ autofilled: item.group === 'modalities' ? prefill.stats.groups.has('input_modalities') || prefill.stats.groups.has('output_modalities') : prefill.stats.groups.has(item.group) }">
          <el-input v-model="notes[item.key]" type="textarea" :rows="3" />
        </el-form-item>
        <el-form-item :class="{ autofilled: prefill.stats.groups.has('price_items') }" :label="modelGroups.price_items" class="full"><StandardPriceEditor ref="priceEditor" v-model="draft.price_items" :disabled="blocked" :model-type="draft.model_type" /></el-form-item>
        <el-form-item :label="internalLabels.pricingBasis" class="full">
          <span v-if="basisCurrent">基准 v{{ basisCurrent.version_no }} · {{ basisCurrent.currency }} · {{ basisCurrent.confirmed_by }} · {{ formatDateTime(basisCurrent.confirmed_at) }}</span>
          <span v-else class="unknown">暂无商业计价依据</span>
        </el-form-item>
        <el-form-item :label="internalLabels.checkedAt"><input v-model="draft.checked_at" class="verification-date" type="date" :max="shanghaiToday()" :disabled="blocked" aria-label="核验日期" /></el-form-item>
      </el-form>
      <p v-if="issues.length && !readonly" class="validation-hint">{{ issues.length }} 处已填写内容需修正：{{ issues[0]!.path ? standardFieldLabel(issues[0]!.path) + '，' : '' }}{{ issues[0]!.message }}</p>
    </div>
    <template #footer><div class="dialog-actions">
      <el-button :disabled="saving" @click="detailMode || !current ? close() : (prefill.cancel(), detailMode = true)">{{ detailMode ? '关闭' : '取消' }}</el-button>
      <el-button v-if="detailMode && current && session.permissionCodes.includes('M1:E')" @click="updateScopeOpen = true">手动更新</el-button>
      <!-- 编辑资料：原型详情页没有这个按钮，但异常/缺失资料必须有人工补齐的入口，
           否则「异常了不能改」的死锁会重现。仅对有维护权限的人显示。 -->
      <el-button v-if="detailMode && !readonly" type="primary" plain @click="detailMode = false">编辑资料</el-button>
      <el-button v-if="detailMode" type="primary" @click="openClue">补充资料线索</el-button>
      <el-tooltip v-if="!detailMode && canPrefill" :disabled="prefill.ready || prefill.running"
        content="请选择厂商，并填写官方标准名称或官方 Model ID／版本" placement="top">
        <span class="prefill-trigger">
          <el-button type="primary" plain :disabled="blocked || !prefill.ready" :loading="prefill.running"
            @click="prefill.run()">{{ prefill.running ? '补全中…' : '智能补全' }}</el-button>
        </span>
      </el-tooltip>
      <el-button v-if="!detailMode" type="primary" :disabled="blocked" :loading="saving" @click="save">保存并留痕</el-button>
    </div></template>
  </el-dialog>
  <CatalogUpdateDialog v-if="updateScopeOpen && current && session.permissionCodes.includes('M1:E')"
    :initial-model-id="current.id" @close="updateScopeOpen = false" @started="emit('started')" />

  <!-- 补充资料线索（原型同名弹窗）：涉及资料 + 官方链接/可回查线索 + 补充说明 -->
  <!-- 确认 / 换版商业基准：先让人看清"确认的是什么"，再提交（不做一步点完） -->
  <el-dialog v-model="basisFormVisible" :title="basisFormMode === 'FIRST' ? '确认商业基准' : '换版核对商业基准'" width="min(1040px, 96vw)" append-to-body :close-on-click-modal="false">
    <el-alert type="info" :closable="false" show-icon
      title="确认的是「内部认可的商业计价依据」：行来自官方计费，展示名/分类可改；改单价必须写理由。确认不会改动官方资料，也不会影响现有报价。" />
    <p class="muted">单价与官方不同时，该行必须填写改价理由（后端会拦）。共 {{ basisRows.length }} 行，其中 {{ basisRepricedKeys.length }} 行改过价。</p>
    <el-table :data="basisRows" size="small" row-key="usage_key" max-height="380" class="basis-form-table">
      <el-table-column label="Usage Key" min-width="190"><template #default="{ row }"><span class="mono">{{ row.usage_key }}</span></template></el-table-column>
      <el-table-column label="展示名" min-width="150"><template #default="{ row }"><el-input v-model="row.display_name" size="small" /></template></el-table-column>
      <el-table-column label="分类" width="110">
        <template #default="{ row }">
          <el-select v-model="row.category" size="small">
            <el-option v-for="option in basisCategoryOptions" :key="option" :label="option" :value="option" />
          </el-select>
        </template>
      </el-table-column>
      <el-table-column label="单价" width="150">
        <template #default="{ row }">
          <el-input v-model="row.unit_price" size="small" />
          <p v-if="basisRepricedKeys.includes(row.usage_key)" class="muted">官方 {{ officialAmount(row.usage_key) }}</p>
        </template>
      </el-table-column>
      <el-table-column label="改价理由（改价必填）" min-width="170">
        <template #default="{ row }">
          <el-input v-model="row.reason" size="small" :disabled="!basisRepricedKeys.includes(row.usage_key)" placeholder="例如：合同议价 / 官方页面未更新" />
        </template>
      </el-table-column>
      <el-table-column label="适用条件" min-width="140"><template #default="{ row }">{{ row.condition || "—" }}</template></el-table-column>
    </el-table>
    <el-form label-position="top" class="basis-form">
      <el-form-item label="依据来源（必填：官方文档 URL / 合同编号 / 内部核定单号）">
        <el-input v-model="basisSource" placeholder="https://… 或 HT-2026-001" />
      </el-form-item>
      <el-form-item label="确认说明">
        <el-input v-model="basisReason" placeholder="首次确认 / 官方调价后核对 …" />
      </el-form-item>
    </el-form>
    <el-alert v-if="basisFormError" :title="basisFormError" type="error" :closable="false" show-icon />
    <template #footer>
      <el-button :disabled="basisSaving" @click="basisFormVisible = false">取消</el-button>
      <el-button type="primary" :loading="basisSaving" @click="submitBasis">确认并落版本</el-button>
    </template>
  </el-dialog>

  <!-- 历史版本：只读，回答"上一版是什么、什么时候被替换" -->
  <el-dialog v-model="basisHistoryVisible" title="商业基准历史版本" width="min(900px, 96vw)" append-to-body>
    <el-table :data="basis?.history || []" size="small" row-key="version_no" empty-text="还没有更早的版本">
      <el-table-column label="版本" width="80"><template #default="{ row }">v{{ row.version_no }}</template></el-table-column>
      <el-table-column label="币种" width="80"><template #default="{ row }">{{ row.currency }}</template></el-table-column>
      <el-table-column label="确认人 / 时间" min-width="200">
        <template #default="{ row }">{{ row.confirmed_by }} · {{ formatDateTime(row.confirmed_at) }}</template>
      </el-table-column>
      <el-table-column label="被替换时间" width="180"><template #default="{ row }">{{ row.superseded_at ? formatDateTime(row.superseded_at) : "当前有效" }}</template></el-table-column>
      <el-table-column label="行数" width="80" align="right"><template #default="{ row }">{{ row.items.length }}</template></el-table-column>
      <el-table-column label="依据来源" min-width="200" show-overflow-tooltip><template #default="{ row }">{{ row.basis_source }}</template></el-table-column>
    </el-table>
  </el-dialog>

  <el-dialog v-if="clueOpen" :model-value="true" title="补充资料线索" width="min(720px, 95vw)" append-to-body :close-on-click-modal="false" @close="clueOpen = false">
    <el-alert v-if="clueError" :title="clueError" type="error" :closable="false" show-icon />
    <el-form label-position="top" :disabled="clueBusy">
      <el-form-item label="涉及资料">
        <el-select v-model="clueScope" style="width: 240px">
          <el-option v-for="scope in CLUE_SCOPES" :key="scope" :label="scope" :value="scope" />
        </el-select>
      </el-form-item>
      <el-form-item label="官方资料链接或其他可回查线索">
        <el-input v-model="clueLinks" type="textarea" :rows="3" placeholder="每行一条，例如 https://aistudio.google.com/docs/pricing" />
      </el-form-item>
      <el-form-item label="补充说明（选填）">
        <el-input v-model="clueNote" type="textarea" :rows="3" placeholder="例如：官方已改用新的计费页面，请按此链接核对" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="clueBusy" @click="clueOpen = false">取消</el-button>
      <el-button type="primary" :loading="clueBusy" @click="submitClue">提交线索</el-button>
    </template>
  </el-dialog>
  <el-dialog v-if="tab === 'advanced'" :model-value="true" title="补充模型资料" width="min(880px, 95vw)" align-center append-to-body :close-on-click-modal="false" @close="tab = 'profile'">
    <p class="hint">补充来源、计费维度和自定义操作说明；返回手动补全后统一保存并留痕。</p>
    <el-form label-position="top" :disabled="blocked">
      <el-form-item label="补充官方来源"><div class="supplementary-sources"><div v-for="(source, index) in draft.sources.slice(1)" :key="index" class="source-row"><el-input v-model="source.label" :aria-label="`补充来源${index + 1}名称`" placeholder="来源名称" /><el-select v-model="source.source_kind" :aria-label="`补充来源${index + 1}类别`"><el-option v-for="(text, key) in sourceLabels" :key="key" :label="text" :value="key" /></el-select><el-input v-model="source.url" :aria-label="`补充来源${index + 1}网址`" placeholder="https://…" /><el-button v-if="!readonly" @click="draft.sources.splice(index + 1, 1)">移除</el-button></div><el-button v-if="!readonly" size="small" @click="addSource">添加来源</el-button></div></el-form-item>
      <StandardPriceEditor v-model="draft.price_items" :disabled="blocked" :model-type="draft.model_type" details-only />
      <el-form-item v-if="!readonly" label="操作说明"><el-input v-model="reason" type="textarea" :rows="2" placeholder="选填，不填写时记录本次手动补全操作" /></el-form-item>
    </el-form>
    <template #footer><el-button @click="tab = 'profile'">返回手动补全</el-button></template>
  </el-dialog>
  <el-dialog v-if="tab === 'history' || tab === 'records'" :model-value="true" title="模型资料追溯" width="min(1000px, 95vw)" align-center append-to-body @close="tab = 'profile'">
    <el-tabs v-model="tab" @tab-change="changedTab">
        <el-tab-pane label="历史版本" name="history" :disabled="!current">
          <el-alert v-if="historyError" :title="historyError" type="error" :closable="false"><el-button text @click="history()">重试</el-button></el-alert>
          <el-table v-loading="historyLoading" :data="versions?.list || []" empty-text="暂无历史版本"><el-table-column prop="version_no" label="版本" /><el-table-column label="记录时间"><template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template></el-table-column><el-table-column label="核验状态"><template #default="{ row }">{{ verificationLabels[row.verify_status] || row.verify_status }}</template></el-table-column><el-table-column label="详情"><template #default="{ row }"><el-button text @click="selectedHistory = row">查看</el-button></template></el-table-column></el-table>
          <el-pagination v-if="versions" :current-page="versions.page" :page-size="versions.size" :total="versions.total" layout="prev, pager, next" @current-change="history" />
          <section v-if="selectedHistory" class="history-snapshot"><h3>版本 {{ selectedHistory.version_no }} · 只读快照</h3><p>历史资料仅用于追溯，不能作为新报价依据。</p><dl><dt>名称 / ID / 公司</dt><dd>{{ selectedHistory.name }} / {{ selectedHistory.official_id }} / {{ selectedHistory.company }}</dd><dt>模型类型 / 输入输出</dt><dd>{{ modelTypeLabels[selectedHistory.model_type] }} / {{ selectedHistory.input_modalities.map(value => inputModalityLabels[value]).join('、') }} → {{ selectedHistory.output_modalities.map(value => modelTypeLabels[value]).join('、') }}</dd><dt>容量规格</dt><dd v-for="fact in selectedHistory.capacity" :key="fact.key">{{ fact.key }}：{{ fact.value || factLabels[fact.disclosure] }}</dd><dt>核心能力</dt><dd v-for="ability in selectedHistory.abilities" :key="ability.key">{{ ability.key }}：{{ abilityLabels[ability.state] }} {{ ability.description }}</dd><dt>官方价格</dt><dd v-for="price in selectedHistory.price_items" :key="price.item_key">{{ formatStandardPrice(price) }} · {{ price.condition }}</dd><dt>API / 访问条件</dt><dd v-for="fact in selectedHistory.api_access" :key="fact.key">{{ fact.key }}：{{ fact.value || factLabels[fact.disclosure] }}</dd><dt>发布 / 生命周期</dt><dd v-for="fact in selectedHistory.lifecycle" :key="fact.key">{{ fact.key }}：{{ fact.value || factLabels[fact.disclosure] }}</dd><dt>来源 / 核对日期</dt><dd v-for="source in selectedHistory.sources" :key="source.url">{{ source.label }}：{{ source.url }}</dd><dd>{{ selectedHistory.checked_at || '未核对' }}</dd></dl></section>
        </el-tab-pane>
        <el-tab-pane label="操作记录" name="records" :disabled="!current"><el-alert v-if="recordsError" :title="recordsError" type="error" :closable="false"><el-button text @click="logs">重试</el-button></el-alert><el-table v-loading="recordsLoading" :data="records" empty-text="暂无操作记录"><el-table-column label="操作"><template #default="{ row }">{{ operationLabel(row.action) }}</template></el-table-column><el-table-column prop="operator_name" label="操作人" /><el-table-column prop="reason" label="说明" /><el-table-column label="时间"><template #default="{ row }">{{ formatDateTime(row.created_at) }}</template></el-table-column></el-table><p class="hint">显示最近100条记录。</p></el-tab-pane>

    </el-tabs><template #footer><el-button @click="tab = 'profile'">返回维护</el-button></template>
  </el-dialog>
</template>
<style scoped>
.prefill{padding:8px 12px;background:#f0f9f4;border:1px solid #d6ebdf;border-radius:6px;color:#24644b;font-size:12px;line-height:1.6;overflow-wrap:anywhere}
.prefill.warning{background:#fff9ed;color:#96520a;border-color:#f6e1b5}
.prefill-row{display:flex;align-items:center;flex-wrap:wrap;gap:4px 12px}
.prefill-row span{flex:1;min-width:120px;white-space:pre-wrap}
.prefill a{color:#385bc4}
.prefill-trigger{display:inline-flex}
.prefill-trigger .el-button:disabled{pointer-events:none}
.prefill-row .el-button{font-size:12px;margin:0;white-space:normal;height:auto}
.prefill-issue{color:#96520a}
.prefill-link{display:block}
.prefill-details{margin-top:4px;max-height:160px;overflow:auto}
.model-form .autofilled :deep(.el-form-item__label)::after{content:'自动获取';color:#157150;background:#e8f7ee;font-size:11px;padding:2px 6px;border-radius:4px;margin-left:8px}
:global(.standard-model-dialog){--el-color-primary:#315ee8;--el-color-primary-dark-2:#284fc4;padding:0;border-radius:10px;overflow:hidden}:global(.standard-model-dialog .el-dialog__header){padding:20px 22px;border-bottom:1px solid #e3e6eb;margin:0}:global(.standard-model-dialog .el-dialog__title){font-size:15px;font-weight:600;color:#30343b}:global(.standard-model-dialog .el-dialog__headerbtn){top:10px;right:12px}:global(.standard-model-dialog .el-dialog__body){max-height:calc(90vh - 142px);overflow-y:auto;padding:20px}:global(.standard-model-dialog .el-dialog__footer){padding:12px 20px;border-top:1px solid #e3e6eb;background:#fafbfc}
.model-maintenance{min-height:250px;color:#30343b}.maintenance-note{background:#f8f9fb;border:1px solid #e8ebef;color:#6e747e;padding:12px;border-radius:6px;font-size:12px;line-height:1.6;margin-bottom:0}.missing-fields{margin-bottom:16px}.model-form{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:14px 16px}.model-form>.full{grid-column:1/-1}.model-form:deep(.el-form-item){margin-bottom:0;min-width:0}.model-form:deep(.el-form-item__label){padding:0;margin-bottom:6px;line-height:18px;height:auto;font-size:12px;color:#69707c}.model-form:deep(.el-select),.model-form:deep(.el-date-editor){width:100%}.model-form:deep(.el-textarea__inner){font-family:inherit;font-size:12px;line-height:19px;min-height:75px;padding:8px 10px;resize:vertical}.model-form:deep(.el-input__inner){font-size:12px}.trace-links{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-top:14px;font-size:12px;color:#8b9098}.trace-links .el-button{margin:0}.source-extra{font-size:12px;color:#8b9098}.source-extra summary{cursor:pointer}.source-row{display:grid;grid-template-columns:1fr 110px 2fr auto;gap:8px;margin:10px 0}.validation-hint{font-size:12px;color:#b45309}.dialog-actions{display:flex;justify-content:flex-end;gap:8px}.dialog-actions .el-button{margin:0}.history-snapshot{padding:18px;background:#f8f9fb;margin-top:18px;font-size:13px}.history-snapshot dt{font-weight:600;margin-top:14px}.history-snapshot dd{margin:7px 0;overflow-wrap:anywhere}.hint{font-size:12px;color:#8b9098}@media(max-width:600px){.model-form{grid-template-columns:minmax(0,1fr)}.model-form>div:empty{display:none}.source-row{grid-template-columns:1fr}.model-form>.full{grid-column:auto}:global(.standard-model-dialog .el-dialog__body){padding:14px}}
:global(.standard-model-dialog .el-dialog__header){padding:20px;border-color:#e2e6ed}:global(.standard-model-dialog .el-dialog__title){font-size:16px}:global(.standard-model-dialog .el-dialog__headerbtn){top:14px;right:20px;width:36px;height:34px;border:1px solid #e2e6ed;border-radius:6px}:global(.standard-model-dialog .el-dialog__headerbtn .el-dialog__close){font-size:12px}:global(.standard-model-dialog .el-dialog__body){padding:20px;max-height:calc(90vh - 128px)}:global(.standard-model-dialog .el-dialog__footer){padding:12px 20px;background:#fafbfc}.maintenance-note{margin-bottom:20px}.model-form{gap:20px 16px}.model-form:deep(.el-form-item__label){font-size:12px;margin-bottom:8px;color:#778391}.model-form:deep(.el-input__wrapper),.model-form:deep(.el-select__wrapper){min-height:34px}.model-form:deep(.el-textarea__inner){min-height:76px}.verification-date{box-sizing:border-box;display:block;width:100%;min-width:0;height:34px;padding:0 10px;border:1px solid #dfe4ed;border-radius:5px;background:#fff;color:#263b57;font:inherit;font-size:12px;color-scheme:light}.verification-date:focus{outline:2px solid #315ee8;outline-offset:-1px}.verification-date:disabled{background:#f5f7fa;color:#a8abb2}.supplementary-sources{width:100%}.dialog-actions .el-button{height:30px;padding:0 12px;font-size:12px;border-radius:5px}.dialog-actions .el-button--primary{font-weight:600}@media(max-width:600px){:global(.standard-model-dialog .el-dialog__header){padding:18px 16px}:global(.standard-model-dialog .el-dialog__body){padding:16px}:global(.standard-model-dialog .el-dialog__footer){padding:12px 16px}}
/* 商业基准：版本头 + 价格表 + 官方变动提示 + 动作按钮 */
.basis-block{margin-bottom:6px}.basis-head{margin:0 0 4px;font-size:13px}.basis-table{margin:8px 0}.basis-alert{margin:10px 0}.basis-alert p{margin:2px 0}.basis-actions{display:flex;gap:8px;margin-top:8px}.basis-form{margin-top:12px}.basis-form-table{margin-top:8px}
</style>
