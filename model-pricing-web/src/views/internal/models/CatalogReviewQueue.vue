<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { catalogUpdates, type CatalogEvent, type CrawlSource, type ReviewQueue } from "../../../api/agentCatalog";
import { formatDateTime } from "../../../domain/date";
import CatalogBatchProgress from "./CatalogBatchProgress.vue";
import CatalogConflictReview from "./CatalogConflictReview.vue";

const emit = defineEmits<{ synced: [] }>();
const data = ref<ReviewQueue>();
const error = ref(""), loading = ref(false);
const status = ref<"all" | "pending">("pending");
const props = defineProps<{ initialBatch?: string }>();
const source = ref<CrawlSource>(), batchId = ref<string | undefined>(props.initialBatch);
const vendor = ref<string>();
const page = ref(1), pageSize = 20;
const selection = ref<CatalogEvent[]>([]);
const dialog = ref<{ rows: CatalogEvent[]; batch: boolean }>();
const sourceLabels = { manual: "手动抓取", scheduled: "平台定时抓取" };
const statusLabels = { pending: "待审核", partial: "部分处理", approved: "已通过", rejected: "已拒绝", synced: "已同步", stale: "需重新核对", observed: "本次无变更" };
const syncLabels = { none: "", pending: "待同步", synced: "已同步", failed: "同步失败", unknown: "同步结果待核实", blocked: "同步受限" };
const batches = computed(() => data.value?.batches.filter(b => !source.value || source.value === b.source) || []);
const batch = computed(() => batchId.value ? batches.value.find(b => b.id === batchId.value) : batches.value[0]);
function label(row: CatalogEvent) {
  if (row.pending && row.syncStatus === "synced") return "已入库部分字段 · 仍待审";
  const sync = syncLabels[row.syncStatus];
  return statusLabels[row.status] + (sync && sync !== statusLabels[row.status] ? " · " + sync : "");
}
function selectable(row: CatalogEvent) {
  return row.pending && row.fields.some(f => f.status === "pending" && f.canAdopt);
}
function pendingGroups(row: CatalogEvent) {
  if (row.status !== "partial") return "";
  const counts = new Map<string, number>();
  row.fields.filter(f => !row.pending || f.status === "pending").forEach(f => counts.set(f.group, (counts.get(f.group) || 0) + 1));
  return "待处理 · " + Array.from(counts, ([group, n]) => group + " " + n + " 项").join("、");
}
let request: AbortController | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
function poll() {
  if (!selection.value.length && !dialog.value) void load(page.value, true);
  else timer = setTimeout(poll, 5000);
}
async function load(next = 1, quiet = false) {
  clearTimeout(timer);
  request?.abort();
  const { signal } = request = new AbortController();
  loading.value = !quiet;
  if (!quiet) selection.value = [];
  try {
    const response = await catalogUpdates.queue({
      page: next, size: pageSize, status: status.value, source: source.value || undefined, batchId: batchId.value || undefined,
      vendor: vendor.value || undefined,
    }, signal);
    if (signal.aborted) return;
    if (next > 1 && !response.rows.length) { void load(Math.max(1, Math.ceil(response.total / pageSize))); return; }
    if (quiet && (selection.value.length || dialog.value)) { timer = setTimeout(poll, 5000); return; }
    data.value = response;
    page.value = next;
    error.value = "";
    if (response.running) timer = setTimeout(poll, 5000);
  } catch {
    if (signal.aborted) return;
    error.value = "采集记录暂时不可用，请稍后重试。";
    data.value = undefined;
  } finally { if (!signal.aborted) loading.value = false; }
}
function continued(id: string, selectedVendor: string) {
  source.value = "manual";
  batchId.value = id;
  vendor.value = selectedVendor;
  void load();
}
function review(row?: CatalogEvent) {
  if (loading.value) return;
  dialog.value = { rows: row ? [row] : [...selection.value], batch: !row };
}
function saved(synced: boolean) {
  if (synced) emit("synced");
  void load(page.value);
}
onMounted(() => load());
onBeforeUnmount(() => { clearTimeout(timer); request?.abort(); });
</script>

<template>
  <section class="queue" aria-label="抓取批次与审核列表">
    <header>
      <el-radio-group v-model="status" aria-label="审核状态" @change="load()">
        <el-radio-button value="all">全部</el-radio-button>
        <el-radio-button value="pending">待审核 {{ data?.pendingCount ?? "—" }}</el-radio-button>
      </el-radio-group>
      <el-select v-model="source" aria-label="抓取来源" placeholder="全部来源" clearable style="width:145px" @change="batchId = undefined; load()">
        <el-option v-for="(value, key) in sourceLabels" :key="key" :label="value" :value="key" />
      </el-select>
      <el-select v-if="data?.vendors?.length" v-model="vendor" aria-label="厂商筛选" placeholder="全部厂商"
        clearable filterable style="width:145px" @change="load()">
        <el-option v-for="item in data.vendors" :key="item.id" :label="item.label" :value="item.id" />
      </el-select>
      <el-select v-model="batchId" aria-label="采集批次" placeholder="全部批次" filterable clearable style="width:275px" @change="load()">
        <el-option v-for="b in batches" :key="b.id" :label="formatDateTime(b.createdAt, '—', true) + ' · ' + sourceLabels[b.source] + ' · ' + b.id.slice(-6)" :value="b.id" />
      </el-select>
      <el-button class="refresh" :loading="loading" @click="load(page)">刷新</el-button>
      <el-button type="primary" :disabled="loading || !selection.length" @click="review()">批量确认{{ selection.length ? ' (' + selection.length + ')' : '' }}</el-button>
    </header>
    <el-alert v-if="error" :title="error" type="warning" show-icon :closable="false" />
    <template v-else>
      <CatalogBatchProgress :key="batch?.id" :batch="batch" :selected="!!batchId" :running="!!data?.running" :vendors="data?.vendors"
        :can-start="data?.canStart && !selection.length && !dialog" @continued="continued" @enabled="load(page)" />
      <el-table v-loading="loading" :data="data?.rows || []" row-key="id" :row-class-name="({ row }: { row: CatalogEvent }) => row.pending ? 'changed' : ''"
        :empty-text="loading ? '正在加载…' : status === 'pending' ? '暂无待审核模型' : '该范围内没有采集变更'" @selection-change="(rows: CatalogEvent[]) => selection = rows">
        <el-table-column type="selection" :selectable="selectable" width="44" />
        <el-table-column label="模型 / 官方 ID" min-width="170">
          <template #default="{ row }">
            <strong>{{ row.modelName }}</strong>
            <small>{{ [data?.vendors?.find(item => item.id === row.vendor)?.label ||
              batches.find(item => item.id === row.batchId)?.vendorRuns?.find(run => run.vendor === row.vendor)?.label ||
              row.vendor, row.officialId].filter(Boolean).join(" · ") }}</small>
          </template>
        </el-table-column>
        <el-table-column label="变更摘要" min-width="205">
          <template #default="{ row }">{{ row.summary }}<small v-if="row.status === 'partial'">{{ pendingGroups(row) }}</small></template>
        </el-table-column>
        <el-table-column label="来源 / 时间" width="198">
          <template #default="{ row }: { row: CatalogEvent }">{{ sourceLabels[row.source] }}<small :title="row.batchId">{{ formatDateTime(row.createdAt) }} · {{ row.batchId.slice(-6) }}</small></template>
        </el-table-column>
        <el-table-column label="审核状态" min-width="165">
          <template #default="{ row }">
            <el-tag :type="row.pending ? 'warning' : row.status === 'synced' ? 'success' : 'info'">{{ label(row) }}</el-tag>
            <small v-if="row.reviewer">{{ row.reviewer }} · {{ formatDateTime(row.reviewedAt) }}</small>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="96" align="center" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="review(row)">审查</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-pagination v-if="data" small layout="total, prev, pager, next" :current-page="page" :page-size="pageSize" :total="data.total" @current-change="load" />
    </template>
    <CatalogConflictReview v-if="dialog" v-bind="dialog" initial="approve" :can-start="!!data?.canStart" :can-sync="!!data?.canSync" @close="dialog = undefined" @saved="saved" />
  </section>
</template>

<style scoped>
.queue{padding:4px;min-width:0}
header{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:14px}
header>strong{font-size:16px;margin-right:4px}.refresh{margin-left:auto}header .el-button+.el-button{margin-left:0}
small{display:block;line-height:1.55;margin-top:3px;font-size:12px;color:var(--el-text-color-secondary);overflow-wrap:anywhere}
.queue :deep(.changed>td.el-table__cell){background:#fffaeb}
.queue :deep(.changed>td:first-child){box-shadow:inset 3px 0 #dfa82f}
.queue :deep(.changed:hover>td.el-table__cell){background:#fff4d5}
.el-pagination{justify-content:flex-end;margin-top:12px;flex-wrap:wrap}
@media(max-width:640px){.queue{padding:12px}.refresh{margin-left:0}header>strong{width:100%}}
</style>
