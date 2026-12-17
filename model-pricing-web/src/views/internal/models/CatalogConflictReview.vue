<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { ElMessageBox } from "element-plus";
import {
  catalogUpdates, evidenceLink, type CatalogEvent, type DecisionItem, type ReviewDecision, type ReviewField, type Receipt,
} from "../../../api/agentCatalog";
import { internalLabels } from "../../../api/standardModelFieldSchema";
import { formatDateTime } from "../../../domain/date";
import {
  comparisonFields, comparisonRows, reviewable, isPrice, comparisonPriceScope, comparisonValue, fieldKind, fieldLabel, filters, reviewFieldReason, reviewKindLabel, type ComparisonFilter,
} from "../../../api/catalogComparison";

const props = defineProps<{
  rows: CatalogEvent[];
  initial: ReviewDecision;
  batch: boolean;
  canSync: boolean;
  canStart: boolean;
}>();
const emit = defineEmits<{ close: []; saved: [synced: boolean] }>();
const controller = new AbortController();
const models = ref<CatalogEvent[]>([]);
const choice = ref(props.initial), reason = ref(""), error = ref("");
const submitting = ref(false), loading = ref(false);
const selected = ref<Record<string, string[]>>({});
const edits = ref<Record<string, string>>({});
const states = { SUPPORTED: "支持", UNSUPPORTED: "不支持", UNDISCLOSED: "未披露", UNVERIFIED: "待核实" };
const editKey = (row: CatalogEvent, field: ReviewField) => row.id + ":" + field.id;
const assistLoading = ref<Record<string, boolean>>({});
const assistErrors = ref<Record<string, string>>({});
const assistNote = (row: CatalogEvent, field: ReviewField) => row.assistance?.find(note => note.fieldId === field.id);
function assistFields(row: CatalogEvent) {
  const eligible = new Set(row.assistFieldIds);
  return [...row.fields, ...row.contextFields ?? []].filter(field => fieldKind(field) !== "missing" && (!row.priceOnly || isPrice(field)) && eligible.has(field.id));
}
async function assistSuggested(row: CatalogEvent) {
  const fields = assistFields(row).filter(field => !assistNote(row, field));
  const prices = fields.filter(field => field.path?.startsWith('price_items.') || field.path?.startsWith('agent.price.'));
  const others = fields.filter(field => !prices.includes(field));
  for (const field of [...prices, ...others].slice(0, 3)) {
    if (controller.signal.aborted) return;
    await assist(row, field);
    if (assistErrors.value[editKey(row, field)]) return;
  }
}
async function assist(row: CatalogEvent, field: ReviewField) {
  const key = editKey(row, field);
  if (assistLoading.value[key] || assistNote(row, field)) return;
  assistLoading.value[key] = true;
  delete assistErrors.value[key];
  try {
    const note = await catalogUpdates.assist(row, field.id, controller.signal);
    row.assistance = [...row.assistance || [], note];
  } catch (e) {
    if (!controller.signal.aborted) {
      assistErrors.value[key] = e instanceof Error ? e.message : "辅助核对暂不可用，可继续手动审核。";
    }
  } finally { delete assistLoading.value[key]; }
}
function beginEdit(row: CatalogEvent, field: ReviewField) {
  if (!field.editor) return;
  edits.value[editKey(row, field)] = field.editor.value;
  if (!selected.value[row.id].includes(field.id)) selected.value[row.id].push(field.id);
}
const results = ref<Receipt[]>([]);
const unavailable = ref<string[]>([]);
const decisions = { approve: "确认", reject: "拒绝", recollect: "重新采集" };
const statuses = { pending: "待审核", approved: "已通过", synced: "已入库", rejected: "已拒绝", reference: "仅供对照" };
const requiredIdentity = { company: "原厂", official_id: "官方 ID", name: "名称" };
const registrationField = (row: CatalogEvent, field: ReviewField) =>
  row.priceOnly && row.baseline === "new" && !!field.path && Object.hasOwn(requiredIdentity, field.path);
function identityFields(row: CatalogEvent) {
  return row.fields.filter(field => field.path && Object.hasOwn(requiredIdentity, field.path) &&
    fieldKind(field) !== "missing" && field.canAdopt && (field.status === "pending" || field.status === "approved"));
}
function missingIdentity(row: CatalogEvent) {
  const fields = identityFields(row);
  return Object.entries(requiredIdentity).filter(([path]) => fields.filter(field => field.path === path).length !== 1).map(([, label]) => label);
}
const filter = ref<ComparisonFilter>("all");
const comparisons = computed(() => models.value.map(row => {
  const fields = comparisonFields(row);
  const obtained = fields.filter(f => fieldKind(f) !== "missing").length;
  return { row, fields, obtained, unavailableCount: fields.length - obtained };
}));
const visibleModels = computed(() => comparisons.value.map(({row, fields, obtained, unavailableCount}) => {
  const ids = selected.value[row.id] || [];
  const regular = comparisonRows(row, filter.value, ids, fields);
  // Price-only tasks for new models can also carry real registration candidates.
  // Keep them outside the price totals and every bulk selection.
  const identity = row.fields.filter(f => registrationField(row, f));
  const registration = comparisonRows(row, filter.value, ids, identity);
  const groups = [...regular.map(group => ({...group, registration:false})),
    ...registration.map(group => ({...group, registration:true, title:"新模型建档信息"}))];
  const registrationCount = identity.filter(f => ids.includes(f.id)).length;
  return { row, groups, obtained, unavailableCount, registrationCount, selectedCount:ids.length - registrationCount,
    visible:regular.flatMap(group => group.fields) };
}));
function pendingFields(row: CatalogEvent) {
  return row.fields.filter(f => reviewable(f) && (!row.priceOnly || isPrice(f) || registrationField(row, f)));
}
function selectedPreview(row: CatalogEvent) {
  const ids = new Set(selected.value[row.id]);
  const names = row.fields.filter(field => ids.has(field.id)).map(fieldLabel);
  return names.length > 4 ? names.slice(0, 4).join("、") + `等 ${names.length} 项` : names.join("、");
}
function pendingWarningCount(row: CatalogEvent) {
  return pendingFields(row).filter(field => field.canAdopt && field.requiresConfirmation).length;
}
const hiddenCount = computed(() => choice.value === "recollect" ? 0 : visibleModels.value.reduce((sum, { row, groups }) =>
  sum + (selected.value[row.id] || []).filter(id => !groups.some(group => group.fields.some(f => f.id === id && reviewable(f)))).length, 0));
function selectVisible(row: CatalogEvent, visible: ReviewField[]) {
  const ids = new Set(selected.value[row.id]);
  for (const field of visible) if (allowed(field)) ids.add(field.id);
  selected.value[row.id] = [...ids];
}
const editable = computed(() => models.value.some(r => r.pending && pendingFields(r).length) && !results.value.length);
const title = computed(() => props.batch ? "批量确认" : "模型变更核对");
function reviewItem(row: CatalogEvent): DecisionItem {
  const fieldIds = pendingFields(row).filter(f => allowed(f) && selected.value[row.id]?.includes(f.id)).map(f => f.id);
  const { id, version } = row;
  const changes = choice.value !== "approve" ? [] : row.fields.flatMap(field => {
    const value = edits.value[editKey(row, field)]?.trim();
    return fieldIds.includes(field.id) && value !== undefined && value !== field.editor?.value
      ? [{ fieldId: field.id, value }] : [];
  });
  return { id, version, fieldIds, ...(changes.length ? { edits: changes } : {}) };
}
const items = computed(() => models.value.map(reviewItem).filter(item => item.fieldIds.length));
function warningFields(item: DecisionItem) {
  return models.value.find(row => row.id === item.id)?.fields.filter(field =>
    field.requiresConfirmation && item.fieldIds.includes(field.id)) ?? [];
}
const warningCount = computed(() => choice.value === "approve"
  ? items.value.reduce((sum, item) => sum + warningFields(item).length, 0) : 0);
function acknowledgeWarnings(item: DecisionItem): DecisionItem {
  const fieldIds = warningFields(item).map(field => field.id);
  return fieldIds.length ? { ...item, acknowledgedFieldIds: fieldIds } : item;
}
const invalidEdit = computed(() => items.value.some(item => item.edits?.some(e => !e.value)));
const count = computed(() => items.value.reduce((n, item) => n + item.fieldIds.length, 0));
const prices = computed(() => models.value.reduce((n, r) => n + r.fields.filter(f =>
  selected.value[r.id]?.includes(f.id) && isPrice(f)).length, 0));
const syncRow = computed(() => {
  const row = models.value[0];
  return !props.batch && props.canSync && row && row.baseline !== "changed" && (row.syncReady ?? row.status === "approved") && ["pending", "failed"].includes(row.syncStatus)
    && row.fields.some(f => f.status === "approved" && f.canAdopt) ? row : undefined;
});
function allowed(f: ReviewField) {
  return reviewable(f) && (choice.value !== "approve" || f.canAdopt);
}
function choose(action: ReviewDecision) {
  choice.value = action;
  filter.value = "all";
  const selectAll = props.batch || action !== "approve";
  selected.value = Object.fromEntries(models.value.map(r => [r.id, selectAll && r.pending
    ? pendingFields(r).filter(f => !registrationField(r,f) && allowed(f) && (action !== "approve" || !f.requiresConfirmation)).map(f => f.id) : []]));
}
async function load() {
  loading.value = true;
  error.value = "";
  try {
    // 列表只含截短的摘要。核对前按候选读取完整的计费条件、原文和来源。
    const details = await Promise.allSettled(props.rows.map(row => catalogUpdates.detail(row.id, controller.signal)));
    unavailable.value = [];
    models.value = details.flatMap((result, i) => {
      const row = props.rows[i];
      if (result.status === "rejected" || row.version !== result.value.version) {
        unavailable.value.push(row.modelName + (result.status === "rejected" ? " · 无法加载完整资料" : " · 记录已变化，请刷新列表"));
        return [];
      }
      if (result.value.baseline === "changed") {
        for (const field of result.value.fields) field.canAdopt = false;
        if (props.batch) { unavailable.value.push(row.modelName + " · 正式库已变更，请重新抓取"); return []; }
      }
      return [result.value];
    });
    choose(props.initial);
    if (!props.batch && models.value[0]) void assistSuggested(models.value[0]);
  } catch (e) { error.value = e instanceof Error ? e.message : "未能读取核对资料。"; }
  finally { loading.value = false; }
}
let intent: { payload: string; id: string } | undefined;
async function syncApproved(row: CatalogEvent, version: string) {
  if (!props.canSync || submitting.value) return;
  try {
    await ElMessageBox.confirm(row.baseline === "new"
      ? "将「" + row.modelName + "」已通过的字段写入标准模型库，并自动建立正式记录。"
      : "将「" + row.modelName + "」已通过的字段写入标准模型库，其余字段保留现值。",
    "写入已通过项", { confirmButtonText: "确认写入", cancelButtonText: "取消", type: "warning" });
  } catch { return; }
  if (controller.signal.aborted || submitting.value) return;
  submitting.value = true;
  error.value = "";
  try {
    const payload = JSON.stringify(["sync", row.id, version]);
    if (intent?.payload !== payload) intent = { payload, id: crypto.randomUUID() };
    const result = await catalogUpdates.sync({ id: row.id, version }, intent.id);
    results.value = results.value.length ? results.value.map(r => r.id === row.id ? result : r) : [result];
    emit("saved", result.ok);
  } catch {
    error.value = "未取得入库回执，请刷新核对入库状态。";
    emit("saved", false);
  } finally { submitting.value = false; }
}
function syncReceipt(receipt: Receipt) {
  const row = models.value.find(model => model.id === receipt.id);
  if (row && receipt.ok && receipt.syncVersion) void syncApproved(row, receipt.syncVersion);
}
async function submit() {
  if (submitting.value || results.value.length || !count.value || invalidEdit.value) return;
  const decision = choice.value;
  let submittedItems = items.value;
  if (hiddenCount.value) {
    filter.value = "selected";
    return;
  }
  if (decision === "approve" && warningCount.value) {
    submittedItems = submittedItems.map(acknowledgeWarnings);
    const affected = submittedItems.filter(item => item.acknowledgedFieldIds?.length).length;
    try {
      await ElMessageBox.confirm(`已选的 ${affected} 个模型中有 ${warningCount.value} 项原文证据未自动核齐。请核对来源和候选值，确认是否采纳。`,
        "确认采纳需核对项", { confirmButtonText: "已核对，确认采纳", cancelButtonText: "返回核对", type: "warning" });
    } catch { return; }
  }
  if (controller.signal.aborted || submitting.value) return;
  submitting.value = true;
  error.value = "";
  const note = decision === "reject" ? undefined : reason.value.trim() || undefined;
  const payload = JSON.stringify([decision, note, submittedItems]);
  try {
    if (intent?.payload !== payload) intent = { payload, id: crypto.randomUUID() };
    results.value = await catalogUpdates.decide(submittedItems, decision, note, intent.id);
    emit("saved", false);
  } catch (e) {
    error.value = e instanceof Error ? e.message : "未取得处理结果，请刷新核对。";
    emit("saved", false);
  } finally { submitting.value = false; }
}
onMounted(load);
onBeforeUnmount(() => controller.abort());
</script>

<template>
  <el-dialog :model-value="true" :title="title" width="min(1100px, 96vw)" append-to-body align-center
    :show-close="!submitting" :close-on-press-escape="!submitting" :close-on-click-modal="false" @close="emit('close')">
    <div class="review" v-loading="loading">
      <el-alert v-if="error" :title="error" type="warning" :closable="false">
        <el-button v-if="!models.length" link type="primary" @click="load">重新加载</el-button>
      </el-alert>
      <el-alert v-if="unavailable.length" type="warning" title="以下模型未纳入本次操作" :closable="false">
        <div v-for="(message, i) in unavailable" :key="i">{{ message }}</div>
      </el-alert>
      <template v-if="results.length">
        <p v-if="canSync && results.some(r => r.ok && r.syncVersion && models.find(m => m.id === r.id)?.baseline === 'new')" class="receipt-help">
          新模型首次写入已通过的字段时，会自动建档。
        </p>
        <article v-for="r in results" :key="r.id" class="receipt">
          <div class="receipt-model">
            <strong>{{ models.find(m => m.id === r.id)?.modelName }}</strong>
            <el-tag size="small" :type="r.ok ? 'success' : 'warning'">{{ r.ok ? (r.syncVersion ? '待入库' : '已处理') : '未完成' }}</el-tag>
            <small>{{ r.message }}</small>
          </div>
          <div v-if="r.ok && canSync" class="receipt-actions">
            <el-button v-if="r.syncVersion" type="primary" size="small" :disabled="submitting" @click="syncReceipt(r)">写入已通过项</el-button>
          </div>
        </article>
      </template>
      <template v-else>
        <div v-if="editable && !batch" class="actions">
          <el-radio-group :model-value="choice" :disabled="submitting" @change="(v: unknown) => choose(v as ReviewDecision)">
            <el-radio-button value="approve">确认</el-radio-button>
            <el-radio-button value="reject">拒绝</el-radio-button>
            <el-radio-button v-if="canStart" value="recollect">重新采集</el-radio-button>
          </el-radio-group>
          <span>{{ choice === "recollect"
            ? models[0]?.baseline === "new"
              ? "此候选尚未匹配正式模型，将重新采集该厂商，保留原审核记录。"
              : "重新采集当前模型的资料，保留原审核记录。"
            : "仅处理勾选的字段，未选项继续待审。" }}</span>
        </div>
        <nav v-if="models.length" class="filters" aria-label="字段筛选">
          <template v-for="(label, key) in filters" :key="key">
            <button v-if="key !== 'selected' || (editable && choice !== 'recollect')" type="button" :aria-pressed="filter === key" :disabled="submitting"
              @click="filter = key">{{ label }}<span v-if="key === 'selected'"> {{ count }}</span></button>
          </template>
        </nav>
        <article v-for="{ row, groups, visible, obtained, unavailableCount, selectedCount, registrationCount } in visibleModels" :key="row.id" :class="{ 'batch-model': batch }">
          <component :is="batch ? 'details' : 'div'" v-bind="batch ? { open: filter !== 'all' } : {}">
          <summary v-if="batch" class="model-summary">
            <span class="model-summary-name">
              <strong>{{ row.modelName }}</strong>
              <span v-if="row.officialId !== row.modelName" class="model-summary-id">{{ row.officialId }}</span>
              <small>{{ selectedPreview(row) || '尚未选择字段' }}</small>
              <small v-if="pendingWarningCount(row)" class="warning">{{ pendingWarningCount(row) }} 项需人工核对</small>
            </span>
            <span class="model-summary-count">已取得 {{ obtained }} 项 · 本次未取得 {{ unavailableCount }} 项 <b>已选 {{ selectedCount }} 项</b><small v-if="registrationCount">另选建档 {{ registrationCount }} 项</small></span>
          </summary>
          <header>
            <div><template v-if="!batch"><strong>{{ row.modelName }}</strong> {{ row.officialId }}</template>
              <small>{{ row.source === 'scheduled' ? '平台定时抓取' : '手动抓取' }} · {{ formatDateTime(row.createdAt) }}</small>
              <a v-if="row.vendor === 'anthropic'" href="https://www.anthropic.com/legal/supported-regions"
                target="_blank" rel="noopener noreferrer">Claude API 支持地区 ↗</a>
            </div>
            <div class="actions">
              <span v-if="!batch" class="model-summary-count">已取得 {{ obtained }} 项 · 本次未取得 {{ unavailableCount }} 项 <b>已选 {{ selectedCount }} 项</b><small v-if="registrationCount">另选建档 {{ registrationCount }} 项</small></span>
              <template v-if="row.pending && choice !== 'recollect'">
              <el-button link type="primary" :disabled="submitting || !visible.some(allowed)"
                @click="selectVisible(row, visible)">{{ choice === 'approve' ? '全选当前可采纳项' : '全选当前待审项' }}</el-button>
              <el-button link :disabled="submitting || !selected[row.id]?.length" @click="selected[row.id] = []">清空选择</el-button>
              </template>
            </div>
          </header>
          <p v-if="!batch && row.assistFieldIds" class="warning" aria-live="polite">
            {{ assistFields(row).length ? `辅助核对 · ${assistFields(row).length} 项可分析，结果显示在对应字段旁。` : '辅助核对 · 暂无带官方原文的疑难差异。' }}
          </p>
          <p v-if="row.syncStatus === 'unknown'" class="warning">同步结果待核实，请先由维护人员核对正式库资料与版本，避免重复写入。</p>
          <p v-if="row.syncMessage">{{ row.syncMessage }}</p>
          <p v-if="row.baseline === 'changed'" class="warning">BSS 正式资料已变化，请重新采集后核对。</p>
          <p v-if="!row.priceOnly && row.baseline === 'new'">新模型首次入库需确认原厂、官方 ID 和名称。其他字段可一并选择，也可之后补充。</p>
          <p v-if="filter === 'all' && row.priceOnly && row.baseline === 'new' && groups.some(g => g.registration)">首次入库前，请展开下方「新模型建档信息」逐项核对厂商、名称和官方 ID。全选仅包含计费项。</p>
          <p v-if="row.baseline === 'new' && missingIdentity(row).length" class="warning">
            本轮缺少可采纳的建档资料（{{ missingIdentity(row).join('、') }}）。可以保存审核结果，补齐资料后才能入库。
          </p>
          <p v-if="!groups.length">当前筛选下没有字段</p>
          <small v-if="filter === 'all'" class="empty-hint">— 表示该列暂无资料。本次未取得的字段保留原值。</small>
          <div class="grid heading"><span>核对字段</span><span>{{ row.baseline === 'snapshot' ? 'BSS 抓取时快照' : 'BSS 当前值' }}</span><span>本次抓取 / 运营修订</span></div>
          <details v-for="group in groups" :key="filter + group.title" class="field-group" :class="{ registration:group.registration }"
            :open="!group.registration || filter !== 'all'">
            <summary>{{ group.title }} <span v-if="group.registration">单独勾选 · 已选 {{ registrationCount }} 项</span>
              <span v-else>已取得 {{ group.obtained }} 项 · 本次未取得 {{ group.fields.length - group.obtained }} 项</span></summary>
            <div v-for="field in group.fields" :key="field.id" class="grid field" :class="[fieldKind(field), field.status]">
            <div v-if="fieldKind(field) === 'missing'">{{ fieldLabel(field) }}
              <small v-if="reviewFieldReason(field)">{{ reviewFieldReason(field) }}</small>
            </div>
            <div v-else>
              <el-checkbox v-if="row.pending && field.status === 'pending' && choice !== 'recollect'" :model-value="selected[row.id]?.includes(field.id)"
                :disabled="submitting || !allowed(field)" :aria-label="fieldLabel(field)"
                @change="(v: unknown) => selected[row.id] = v ? [...selected[row.id], field.id] : selected[row.id].filter(id => id !== field.id)">
                {{ fieldLabel(field) }}
              </el-checkbox>
              <strong v-else>{{ fieldLabel(field) }}</strong>
              <small><span class="kind">{{ reviewKindLabel(field) }}</span>
                <span v-if="field.status !== 'reference'"> · {{ statuses[field.status] }}</span>
              </small>
              <small v-if="field.reviewer || field.note">{{ field.reviewer }} {{ formatDateTime(field.reviewedAt, "") }} {{ field.note }}</small>
              <small v-if="reviewFieldReason(field)" class="warning">
                {{ reviewFieldReason(field) }}
              </small>
              <el-button v-if="!batch && row.assistFieldIds?.includes(field.id) && !assistNote(row, field)"
                link type="primary" :loading="assistLoading[editKey(row, field)]" @click="assist(row, field)">辅助核对</el-button>
              <small v-if="assistErrors[editKey(row, field)]" class="warning" role="status">{{ assistErrors[editKey(row, field)] }}</small>
            </div>
            <div v-for="(evidence, i) in [field.current, fieldKind(field) === 'missing' ? undefined : field.candidate]" :key="i">
              <span class="mobile-label">{{ i ? "本次抓取" : row.baseline === "snapshot" ? "BSS 抓取时快照" : "BSS 当前值" }}</span>
              <div class="value">{{ comparisonValue(field, evidence) }}</div>
              <template v-if="evidence">
              <small v-if="comparisonPriceScope(field, evidence)">{{ comparisonPriceScope(field, evidence) }}</small>
              <a v-if="evidenceLink(evidence?.sourceUrl)" :href="evidenceLink(evidence?.sourceUrl)" target="_blank" rel="noopener noreferrer">官方来源 ↗</a>
              <details v-if="evidence?.quote && evidence.quote.length > 85">
                <summary>{{ evidence.quote.includes('依据官网公式计算：') ? '查看官方依据与计算' : '查看官方原文' }}</summary><small>{{ evidence.quote }}</small>
              </details>
              <small v-else-if="evidence?.quote">{{ evidence.quote }}</small>
              <small v-if="evidence?.sourceType === 'MCP'">来自官方文档 MCP</small>
              <strong v-if="i && field.correction" class="corrected">运营修订为 {{ comparisonValue(field, {value: field.correction}) }}</strong>
              <div v-if="i && !batch && row.pending && field.editor && choice === 'approve' && allowed(field)" class="field-edit">
                <el-button v-if="edits[editKey(row, field)] === undefined" link type="primary" :disabled="submitting" @click="beginEdit(row, field)">编辑{{ field.editor.kind === "amount" ? "金额" : "" }}</el-button>
                <template v-else>
                  <el-select v-if="field.editor.kind === 'state'" v-model="edits[editKey(row, field)]" :disabled="submitting" :aria-label="'修订' + fieldLabel(field)">
                    <el-option v-for="(label, key) in states" :key="key" :label="label" :value="key" />
                  </el-select>
                  <el-input v-else v-model="edits[editKey(row, field)]" :disabled="submitting" :maxlength="field.editor.kind === 'name' ? 128 : 500" :aria-label="'修订' + fieldLabel(field)" />
                  <el-button link :disabled="submitting" @click="delete edits[editKey(row, field)]">还原</el-button>
                </template>
              </div>
              </template>
            </div>
            <details v-if="fieldKind(field) !== 'missing' && !batch && assistNote(row, field)" class="assist-note" open>
              <summary>DSH 辅助核对</summary>
              <p>{{ assistNote(row, field)?.condition }}</p>
              <ul v-if="assistNote(row, field)?.questions.length">
                <li v-for="question in assistNote(row, field)?.questions" :key="question">{{ question }}</li>
              </ul>
              <blockquote v-for="reference in assistNote(row, field)?.references" :key="reference.id + reference.quote">
                <small>{{ reference.id === 'current' ? '原资料' : '本次抓取' }} · {{ reference.quote }}</small>
                <a v-if="evidenceLink(reference.sourceUrl)" :href="evidenceLink(reference.sourceUrl)"
                  target="_blank" rel="noopener noreferrer">官方来源 ↗</a>
              </blockquote>
            </details>
            </div>
          </details>
          <details v-if="filter === 'all' && !row.priceOnly" class="field-group internal" open>
            <summary>BSS 内部资料 <span>只读 · 不参与抓取和勾选</span></summary>
            <div v-for="(label, key) in internalLabels" :key="key" class="grid">
              <span>{{ label }}</span>
              <div><span class="mobile-label">BSS 当前值</span><span>{{ row.internalInfo?.[key]?.trim() || '—' }}</span></div>
              <span>—</span>
            </div>
          </details>
          </component>
        </article>
        <el-input v-if="editable && !batch && choice !== 'reject'" v-model="reason" type="textarea" :rows="2" :disabled="submitting"
          :maxlength="500" placeholder="处理说明（选填）" />
      </template>
    </div>
    <template #footer>
      <div class="actions">
        <span v-if="editable && choice !== 'recollect'">已选 {{ items.length }} 个模型 · {{ count }} 项，含计费 {{ prices }} 项。
          <span v-if="warningCount" class="warning">{{ warningCount }} 项需人工核对。</span>
          <span v-if="hiddenCount" class="warning">筛选隐藏了 {{ hiddenCount }} 个已选项，请先核对。</span>
          <span v-else>{{ invalidEdit ? '修订值不能为空。' : choice !== 'approve' ? '' : !canSync ? '审核结果将保存在待同步队列。' : '确认所选项后，可在审核回执中写入已通过项。' }}</span>
        </span>
        <el-button class="back" :disabled="submitting" @click="emit('close')">{{ results.length ? '完成' : '关闭' }}</el-button>
        <el-button v-if="syncRow && !results.length" type="warning" plain :disabled="submitting" @click="syncApproved(syncRow, syncRow.version)">写入已通过项</el-button>
        <el-button v-if="editable" :type="choice === 'reject' ? 'danger' : 'primary'" :loading="submitting"
          :disabled="!count || (invalidEdit && !hiddenCount)" @click="hiddenCount ? filter = 'selected' : submit()">{{ hiddenCount ? '核对全部已选项' : choice === 'recollect' ? '发起重新采集' : decisions[choice] + '所选项' }}</el-button>
      </div>
    </template>
  </el-dialog>
</template>
<style scoped>
.assist-note{grid-column:1/-1;padding:10px 14px;border-radius:6px;background:var(--el-fill-color-light);color:var(--el-text-color-regular);overflow-wrap:anywhere}
.assist-note summary{cursor:pointer;font-weight:600}
.assist-note p,.assist-note ul,.assist-note blockquote{margin:8px 0}
.assist-note blockquote{padding-inline-start:10px;border-inline-start:2px solid var(--el-border-color)}
.assist-note a{margin-inline-start:8px}
.field-edit{display:flex;align-items:center;gap:8px;margin-top:5px}.corrected{display:block;margin-top:6px;color:var(--el-color-primary)}
.review{min-height:90px;max-height:calc(92dvh - 175px);overflow:auto;color:var(--el-text-color-regular);line-height:1.6}
.actions,.receipt{display:flex;align-items:center;flex-wrap:wrap;gap:10px;font-size:13px}
.actions .back{margin-left:auto}.actions .el-button+.el-button{margin-left:0}
article{margin:6px 0 14px;border:1px solid var(--el-border-color-lighter);border-radius:6px}
.batch-model{margin:8px 0 12px;overflow:hidden}
.model-summary{display:flex;align-items:center;gap:12px;padding:12px 14px;color:var(--el-text-color-primary);background:var(--el-fill-color-lighter);font-size:13px;list-style:none}
.model-summary::-webkit-details-marker{display:none}
.model-summary::before{content:"›";flex:none;color:var(--el-text-color-secondary);font-size:20px;line-height:1}
.batch-model>details[open]>.model-summary{border-bottom:1px solid var(--el-border-color-lighter)}
.batch-model>details[open]>.model-summary::before{transform:rotate(90deg)}
.model-summary-name{min-width:0;overflow-wrap:anywhere}
.model-summary-name strong{font-size:15px}
.model-summary-id{margin-inline-start:8px;color:var(--el-text-color-secondary)}
.model-summary-count{margin-inline-start:auto;color:var(--el-text-color-secondary);font-size:13px}
.model-summary-count b{display:inline-block;margin-inline-start:8px;color:var(--el-color-primary);font-weight:500}
.empty-hint{padding:0 14px 8px}
.internal .grid{color:var(--el-text-color-regular);font-size:13px;padding-block:6px}
.internal .grid+.grid{border-top:1px solid var(--el-border-color-lighter)}
.receipt{justify-content:space-between;gap:12px}
.receipt-model{min-width:0;overflow-wrap:anywhere}
.receipt-model strong+.el-tag{margin-inline-start:8px}
.receipt-actions{display:flex;flex-wrap:wrap;gap:8px}
.receipt-actions .el-button+.el-button{margin-inline-start:0}
.receipt-help{margin:8px 0 12px;color:var(--el-text-color-secondary);font-size:13px}
.filters{position:sticky;top:0;z-index:2;display:flex;flex-wrap:wrap;gap:4px;padding:10px 0 6px;background:var(--el-bg-color)}
.filters button{padding:5px 10px;font:inherit;font-size:13px;color:inherit;background:transparent;border:1px solid transparent;border-radius:5px;cursor:pointer}
.filters button[aria-pressed=true]{background:var(--el-color-primary-light-9);border-color:var(--el-color-primary-light-7);color:var(--el-color-primary)}
header{display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap}
.field-group>summary{font-weight:600;font-size:13px;line-height:1.5;color:var(--el-text-color-primary);margin:0;padding:8px 14px;background:var(--el-fill-color-lighter);border-block:1px solid var(--el-border-color-lighter)}
.field-group>summary span{display:inline-block;margin-left:4px;color:var(--el-text-color-secondary);font-size:12px;font-weight:400}
.pending.changed{background:var(--el-color-warning-light-9);box-shadow:inset 3px 0 var(--el-color-warning)}
.pending.added{background:var(--el-color-success-light-9);box-shadow:inset 3px 0 var(--el-color-success)}
.changed .kind,.evidence .kind,.incompatible .kind{color:#935009}
.added .kind{color:#13733c}.conflict .kind{color:var(--el-color-danger)}
.unchanged .value{color:var(--el-text-color-regular)}
summary{font-size:12px;color:var(--el-color-primary);cursor:pointer}
header,.receipt,article p{padding:10px 14px;overflow-wrap:anywhere}
header strong{color:var(--el-text-color-primary);font-size:15px;margin-right:8px}
.grid{display:grid;grid-template-columns:1fr 1.25fr 1.35fr;gap:14px;padding:10px 14px;overflow-wrap:anywhere}
.grid>*{min-width:0}.grid :deep(.el-checkbox){white-space:normal;height:auto}.grid :deep(.el-checkbox__label){min-width:0;line-height:1.55}
.heading{background:var(--el-fill-color-light);font-size:13px}.field+.field{border-top:1px solid var(--el-border-color-lighter)}
small,.mobile-label{font-size:12px;color:var(--el-text-color-secondary);display:block;margin-top:3px}.mobile-label{display:none}
.warning{color:#985100}a{color:var(--el-color-primary);font-size:13px}.value{white-space:pre-wrap;color:var(--el-text-color-primary);font-variant-numeric:tabular-nums}
@media(max-width:640px){.heading{display:none}.field{grid-template-columns:1fr;gap:5px}.mobile-label{display:block}.review{max-height:calc(92dvh - 222px)}}
@media(max-width:640px){.filters{position:static}.filters button{padding:4px 6px}.field-edit :deep(.el-input){min-width:0}}
.grid.missing{padding-block:5px;color:var(--el-text-color-secondary);font-size:13px}
.missing .value{color:inherit}
@media(max-width:640px){.model-summary{flex-wrap:wrap}.model-summary-count{margin-inline-start:0}.internal .grid{grid-template-columns:1fr}.internal .grid>span:last-child{display:none}}
</style>
