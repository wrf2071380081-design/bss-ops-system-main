<script setup lang="ts">
import { defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { catalogUpdates, type ReviewQueue } from "../../../api/agentCatalog";
import { formatDateTime } from "../../../domain/date";

const Queue = defineAsyncComponent(() => import("./CatalogReviewQueue.vue"));
const props = defineProps<{ refreshKey?: number; initiallyOpen?: boolean; initialBatch?: string }>();
const emit = defineEmits<{ synced: [] }>();
const open = ref(!!props.initiallyOpen);
const latest = ref<ReviewQueue["batches"][number]>();
const pending = ref<number>();
const unavailable = ref(false);
const statuses: Record<string, string> = {
  running: "抓取中", queued: "排队中", completed: "已完成", succeeded: "已完成", partial: "部分失败", failed: "抓取失败",
};
let request: AbortController | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
function stop() { clearTimeout(timer); request?.abort(); }
async function refresh() {
  stop();
  if (open.value || document.hidden) return;
  const { signal } = request = new AbortController();
  let delay = 60000;
  try {
    const result = await catalogUpdates.queue({ page: 1, size: 1, status: "pending" }, signal);
    if (signal.aborted) return;
    latest.value = result.batches[0];
    pending.value = result.pendingCount;
    unavailable.value = false;
    if (result.running) delay = 5000;
  } catch { if (!signal.aborted) unavailable.value = true; }
  finally { if (!signal.aborted) timer = setTimeout(refresh, delay); }
}
watch([open, () => props.refreshKey], refresh);
onMounted(() => { void refresh(); document.addEventListener("visibilitychange", refresh); });
onBeforeUnmount(() => { stop(); document.removeEventListener("visibilitychange", refresh); });
</script>

<template>
  <button type="button" class="review-card" aria-label="模型抓取审核" aria-haspopup="dialog" @click="open = true">
    <strong>模型抓取审核</strong>
    <span v-if="!unavailable && pending" class="count">待审核 {{ pending }}</span>
    <span v-if="unavailable">抓取记录暂不可用</span>
    <span v-else-if="latest">上次抓取 {{ formatDateTime(latest.completedAt ?? latest.createdAt, "—", true) }} · {{ latest.source === "manual" ? "手动" : "定时" }} · {{ statuses[latest.status] || latest.status }}</span>
    <span v-else>{{ pending === undefined ? "正在读取…" : "暂无抓取记录" }}</span>
    <span aria-hidden="true">›</span>
  </button>
  <el-dialog v-if="open" v-model="open" title="模型抓取审核" width="min(1150px, 96vw)" align-center append-to-body
    :close-on-click-modal="false" class="catalog-review-modal">
    <Queue :initial-batch="props.initialBatch" @synced="emit('synced')" />
  </el-dialog>
</template>

<style scoped>
.review-card{display:flex;flex-wrap:wrap;align-items:center;gap:6px 10px;padding:7px 12px;background:var(--el-bg-color);border:1px solid var(--el-border-color);border-radius:8px;color:var(--el-text-color-regular);font:inherit;font-size:12px;cursor:pointer;line-height:18px;text-align:left}
.review-card strong{font-size:14px;color:var(--el-color-primary);font-weight:500}
.count{padding:1px 7px;border-radius:10px;color:#905315;background:#fff4d8}
.review-card:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
:global(.catalog-review-modal .el-dialog__body){max-height:calc(90dvh - 72px);overflow:auto}
</style>
