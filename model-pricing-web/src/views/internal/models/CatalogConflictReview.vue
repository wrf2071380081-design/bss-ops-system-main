<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { ElMessageBox } from "element-plus";
import {
  catalogUpdates, evidenceLink, modelCaptureEnabled, type CatalogEvent, type ReviewDecision, type ReviewField, type Receipt,
} from "../../../api/agentCatalog";
import { formatDateTime } from "../../../domain/date";
import {
  comparisonRows, comparisonScope, comparisonValue, fieldKind, fieldLabel, filters, reviewFieldReason, reviewKindLabel, type ComparisonFilter,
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
const filter = ref<ComparisonFilter>("all");
const visibleModels = computed(() => models.value.map(row => {
  const groups = comparisonRows(row, filter.value, selected.value[row.id] || []);
  return { row, groups, visible: groups.flatMap(group => group.fields) };
}));
const hiddenCount = computed(() => choice.value === "recollect" ? 0 : visibleModels.value.reduce((sum, { row, visible }) =>
  sum + (selected.value[row.id] || []).filter(id => !visible.some(f => f.id === id && f.status === "pending")).length, 0));
function selectVisible(row: CatalogEvent, visible: ReviewField[]) {
  const ids = new Set(selected.value[row.id]);
  for (const field of visible) if (allowed(field)) ids.add(field.id);
  selected.value[row.id] = [...ids];
}
const editable = computed(() => models.value.some(r => r.pending) && !results.value.length);
const title = computed(() => props.batch ? "批量确认" : "模型变更核对");
const items = computed(() => models.value.map(row => {
  const { id, version } = row;
  const fieldIds = selected.value[id] || [];
  const changes = choice.value !== "approve" ? [] : row.fields.flatMap(field => {
    const value = edits.value[editKey(row, field)]?.trim();
    return fieldIds.includes(field.id) && value !== undefined && value !== field.editor?.value
      ? [{ fieldId: field.id, value }] : [];
  });
  return { id, version, fieldIds, ...(changes.length ? { edits: changes } : {}) };
}).filter(item => item.fieldIds.length));
const invalidEdit = computed(() => items.value.some(item => item.edits?.some(e => !e.value)));
const count = computed(() => items.value.reduce((n, item) => n + item.fieldIds.length, 0));
const prices = computed(() => models.value.reduce((n, r) => n + r.fields.filter(f =>
  selected.value[r.id]?.includes(f.id) && /价|费/.test(f.group)).length, 0));
const syncRow = computed(() => {
  const row = models.value[0];
  return !props.batch && props.canSync && row && row.baseline !== "changed" && (row.syncReady ?? row.status === "approved") && ["pending", "failed"].includes(row.syncStatus)
    && row.fields.some(f => f.status === "approved" && f.canAdopt) ? row : undefined;
});
function allowed(f: ReviewField) {
  return f.status === "pending" && (choice.value !== "approve" || f.canAdopt);
}
function choose(action: ReviewDecision) {
  choice.value = action;
  filter.value = "all";
  const selectAll = props.batch || !modelCaptureEnabled || action !== "approve";
  selected.value = Object.fromEntries(models.value.map(r => [r.id, selectAll && r.pending ? r.fields.filter(allowed).map(f => f.id) : []]));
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
  } catch (e) { error.value = e instanceof Error ? e.message : "未能读取核对资料。"; }
  finally { loading.value = false; }
}
let intent: { payload: string; id: string } | undefined;
async function syncApproved(receipt: Receipt) {
  if (!props.canSync || !receipt.ok || !receipt.syncVersion || submitting.value) return;
  const row = models.value.find(m => m.id === receipt.id);
  if (!row) return;
  try {
    await ElMessageBox.confirm("将「" + row.modelName + "」已确认的字段写入正式模型库，其余字段保留现值。", "确认入库",
      { confirmButtonText: "确认入库", cancelButtonText: "取消", type: "warning" });
  } catch { return; }
  if (controller.signal.aborted || submitting.value) return;
  submitting.value = true;
  try {
    const result = await catalogUpdates.sync({ id: receipt.id, version: receipt.syncVersion }, crypto.randomUUID());
    results.value = results.value.map(r => r.id === receipt.id ? result : r);
    emit("saved", result.ok);
  } catch {
    error.value = "未取得入库回执，请刷新核对入库状态。";
    delete receipt.syncVersion;
    emit("saved", false);
  } finally { submitting.value = false; }
}
async function submit(sync?: CatalogEvent) {
  if (submitting.value || results.value.length) return;
  if (sync) {
    if (sync !== syncRow.value) return;
    try {
      await ElMessageBox.confirm("将已通过的字段写入正式模型库，剩余字段继续待审。确认继续？",
        "同步标准模型库", { confirmButtonText: "确认同步", cancelButtonText: "取消", type: "warning" });
    } catch { return; }
  } else if (!count.value || invalidEdit.value) return;
  else if (hiddenCount.value) {
    filter.value = "selected";
    return;
  }
  if (controller.signal.aborted || submitting.value) return;
  submitting.value = true;
  error.value = "";
  const note = choice.value === "reject" ? undefined : reason.value.trim() || undefined;
  const payload = JSON.stringify(sync ? [sync.id, sync.version] : [choice.value, note, items.value]);
  try {
    if (intent?.payload !== payload) intent = { payload, id: crypto.randomUUID() };
    results.value = sync ? [await catalogUpdates.sync(sync, intent.id)]
      : await catalogUpdates.decide(items.value, choice.value, note, intent.id);
    emit("saved", !!sync && !!results.value[0]?.ok);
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
        <div v-for="r in results" :key="r.id" class="receipt">
          <strong>{{ models.find(m => m.id === r.id)?.modelName }}</strong>
          <el-tag :type="r.ok ? 'success' : 'warning'">{{ r.ok ? '成功' : '未完成' }}</el-tag>
          <span>{{ r.message }}</span>
          <el-button v-if="r.ok && r.syncVersion && canSync" type="primary" size="small" :disabled="submitting" @click="syncApproved(r)">确认入库</el-button>
        </div>
      </template>
      <template v-else>
        <div v-if="editable && !batch" class="actions">
          <el-radio-group :model-value="choice" :disabled="submitting" @change="(v: unknown) => choose(v as ReviewDecision)">
            <el-radio-button value="approve">确认</el-radio-button>
            <el-radio-button value="reject">拒绝</el-radio-button>
            <el-radio-button v-if="canStart" value="recollect">重新采集</el-radio-button>
          </el-radio-group>
          <span>{{ choice === "recollect"
            ? modelCaptureEnabled && models[0]?.baseline === "new"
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
        <article v-for="{ row, groups, visible } in visibleModels" :key="row.id">
          <header>
            <div><strong>{{ row.modelName }}</strong> {{ row.officialId }}
              <small>{{ row.source === 'scheduled' ? '平台定时抓取' : '手动抓取' }} · {{ formatDateTime(row.createdAt) }}</small>
            </div>
            <div v-if="row.pending && choice !== 'recollect'" class="actions">
              <span>已选 {{ selected[row.id]?.length || 0 }} 项</span>
              <el-button link type="primary" :disabled="submitting || !visible.some(allowed)"
                @click="selectVisible(row, visible)">{{ choice === 'approve' ? '全选当前可采纳项' : '全选当前待审项' }}</el-button>
              <el-button link :disabled="submitting || !selected[row.id]?.length" @click="selected[row.id] = []">清空选择</el-button>
            </div>
          </header>
          <p v-if="row.syncStatus === 'unknown'" class="warning">同步结果待核实，请先由维护人员核对正式库资料与版本，避免重复写入。</p>
          <p v-if="row.syncMessage">{{ row.syncMessage }}</p>
          <p v-if="row.baseline === 'changed'" class="warning">BSS 正式资料已变化，请重新采集后核对。</p>
          <p v-if="row.baseline === 'new'">新增模型候选</p>
          <p v-if="!visible.length">当前筛选下没有字段</p>
          <div v-else class="grid heading"><span>核对字段</span><span>{{ row.baseline === 'snapshot' ? 'BSS 抓取时快照' : 'BSS 当前值' }}</span><span>本次抓取 / 运营修订</span></div>
          <section v-for="group in groups" :key="group.title">
            <h4>{{ group.title }} <span>{{ group.fields.length }}</span></h4>
            <div v-for="field in group.fields" :key="field.id" class="grid field" :class="[fieldKind(field), field.status]">
            <div>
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
            <div v-for="(evidence, i) in [field.current, field.candidate]" :key="i">
              <span class="mobile-label">{{ i ? "本次抓取" : row.baseline === "snapshot" ? "BSS 抓取时快照" : "BSS 当前值" }}</span>
              <div class="value">{{ i && fieldKind(field) === 'missing'
                ? (field.current?.value ? '本轮未取得，保留原值' : '本轮未取得')
                : comparisonValue(field, evidence) }}</div>
              <small v-if="evidence?.scope">{{ comparisonScope(evidence.scope) }}</small>
              <a v-if="evidenceLink(evidence?.sourceUrl)" :href="evidenceLink(evidence?.sourceUrl)" target="_blank" rel="noopener noreferrer">官方来源 ↗</a>
              <details v-if="evidence?.quote && evidence.quote.length > 85">
                <summary>查看官方原文</summary><small>{{ evidence.quote }}</small>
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
            </div>
            <details v-if="!batch && assistNote(row, field)" class="assist-note" open>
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
          </section>
        </article>
        <el-input v-if="editable && !batch && choice !== 'reject'" v-model="reason" type="textarea" :rows="2" :disabled="submitting"
          :maxlength="500" placeholder="处理说明（选填）" />
      </template>
    </div>
    <template #footer>
      <div class="actions">
        <span v-if="editable && choice !== 'recollect'">已选 {{ items.length }} 个模型 · {{ count }} 项，含计费 {{ prices }} 项。
          <span v-if="hiddenCount" class="warning">筛选隐藏了 {{ hiddenCount }} 个已选项，请先核对。</span>
          <span v-else>{{ invalidEdit ? '修订值不能为空。' : choice !== 'approve' ? '' : !canSync ? '审核结果将保存在待同步队列。' : !modelCaptureEnabled ? '整行审核完成后可确认入库。' : !batch && models[0]?.baseline === 'new' ? '新模型需先确认原厂、官方 ID、名称和类型。' : '已通过字段可先入库，剩余字段继续待审。' }}</span>
        </span>
        <el-button class="back" :disabled="submitting" @click="emit('close')">{{ results.length ? '完成' : '关闭' }}</el-button>
        <el-button v-if="syncRow && !results.length" type="warning" plain :disabled="submitting" @click="submit(syncRow)">同步已通过项</el-button>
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
.filters{position:sticky;top:0;z-index:2;display:flex;flex-wrap:wrap;gap:4px;padding:10px 0 6px;background:var(--el-bg-color)}
.filters button{padding:5px 10px;font:inherit;font-size:13px;color:inherit;background:transparent;border:1px solid transparent;border-radius:5px;cursor:pointer}
.filters button[aria-pressed=true]{background:var(--el-color-primary-light-9);border-color:var(--el-color-primary-light-7);color:var(--el-color-primary)}
header{display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap}
h4{font-size:13px;line-height:1.5;color:var(--el-text-color-primary);margin:0;padding:8px 14px;background:var(--el-fill-color-lighter);border-block:1px solid var(--el-border-color-lighter)}
h4 span{display:inline-block;margin-left:4px;color:var(--el-text-color-secondary);font-size:12px;font-weight:400}
.pending.changed{background:var(--el-color-warning-light-9);box-shadow:inset 3px 0 var(--el-color-warning)}
.pending.added{background:var(--el-color-success-light-9);box-shadow:inset 3px 0 var(--el-color-success)}
.changed .kind,.evidence .kind,.incompatible .kind{color:#935009}
.added .kind{color:#13733c}.conflict .kind{color:var(--el-color-danger)}
.missing .value,.unchanged .value{color:var(--el-text-color-regular)}
summary{font-size:12px;color:var(--el-color-primary);cursor:pointer}
header,.receipt,article p{padding:10px 14px;overflow-wrap:anywhere}.receipt+.receipt{border-top:1px solid var(--el-border-color-lighter)}
header strong{color:var(--el-text-color-primary);font-size:15px;margin-right:8px}
.grid{display:grid;grid-template-columns:1fr 1.25fr 1.35fr;gap:14px;padding:10px 14px;overflow-wrap:anywhere}
.grid>*{min-width:0}.grid :deep(.el-checkbox){white-space:normal;height:auto}.grid :deep(.el-checkbox__label){min-width:0;line-height:1.55}
.heading{background:var(--el-fill-color-light);font-size:13px}.field+.field{border-top:1px solid var(--el-border-color-lighter)}
small,.mobile-label{font-size:12px;color:var(--el-text-color-secondary);display:block;margin-top:3px}.mobile-label{display:none}
.warning{color:#985100}a{color:var(--el-color-primary);font-size:13px}.value{white-space:pre-wrap;color:var(--el-text-color-primary);font-variant-numeric:tabular-nums}
@media(max-width:640px){.heading{display:none}.field{grid-template-columns:1fr;gap:5px}.mobile-label{display:block}.review{max-height:calc(92dvh - 222px)}}
@media(max-width:640px){.filters{position:static}.filters button{padding:4px 6px}.field-edit :deep(.el-input){min-width:0}}
</style>
