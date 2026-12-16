<script setup lang="ts">
import { computed, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { catalogUpdates, type CatalogVendor, type ReviewBatch } from "../../../api/agentCatalog";
import { formatDateTime } from "../../../domain/date";
import CatalogInventoryCoverage from "./CatalogInventoryCoverage.vue";
import CatalogInventoryPreview from "./CatalogInventoryPreview.vue";
import CatalogTrialSources from "./CatalogTrialSources.vue";

const props = defineProps<{ batch?: ReviewBatch; selected: boolean; running: boolean; vendors?: CatalogVendor[]; canStart?: boolean }>();
const emit = defineEmits<{ enabled: []; continued: [id: string, vendor: string] }>();
const continuing = ref("");
const retries = new Map<string,string>();
async function resume(vendor: string, name: string) {
  if (continuing.value || !props.canStart) return;
  continuing.value = vendor;
  try {
    await ElMessageBox.confirm("将为「" + name + "」创建一个手动批次，优先补查未完成的资料。原批次的审核决定会保留。",
      "继续补采", { confirmButtonText: "开始补采", cancelButtonText: "取消" });
    const request = retries.get(vendor) || crypto.randomUUID();
    retries.set(vendor, request);
    const id = await catalogUpdates.start({ kind: "vendors", vendors: [vendor] }, request, new AbortController().signal);
    retries.delete(vendor);
    emit("continued", id, vendor);
  } catch (cause) {
    if (cause !== "cancel" && cause !== "close") ElMessage.warning("补采未确认受理，请刷新后重试。");
  } finally { continuing.value = ""; }
}
const open = ref(false);
const sourceLabels = { manual: "手动抓取", scheduled: "平台定时抓取" };
const statusLabels: Record<string, string> = {
  RUNNING: "抓取中", QUEUED: "排队中", COMPLETED: "已完成", SUCCEEDED: "已完成", PARTIAL: "部分失败", FAILED: "抓取失败",
};
const statuses = computed(() => {
  const runs = props.batch?.vendorRuns || [];
  const known = new Map(props.vendors?.map(vendor => [vendor.id, vendor.label]));
  return runs.map(run => ({ ...run, label: run.label || known.get(run.vendor) || run.vendor }));
});
const finished = computed(() => statuses.value.filter(run => ["SUCCEEDED", "PARTIAL", "FAILED"].includes(run.status)).length);
const failed = computed(() => statuses.value.filter(run => run.status === "FAILED").length);
const expanded = ref("");
const partial = computed(() => statuses.value.filter(run => run.status === "PARTIAL").length);
const totalModels = computed(() => statuses.value.reduce((sum, run) => sum + (run.progress?.models || 0), 0));
type Run = (typeof statuses.value)[number];
function runStatus(run: Run) {
  if (run.autoRetried) {
    if (run.status === "QUEUED") return "待自动重试";
    if (run.status === "RUNNING") return "自动重试中";
    if (run.status === "SUCCEEDED") return "重试成功";
    if (run.status === "FAILED") return "重试后仍失败";
  }
  return run.enriching ? "补采中" : run.status === "PARTIAL" && run.progress?.models ? "部分完成" : label(run.status);
}
function issues(run: Run, includeUnmatched = true) {
  const p = run.progress;
  if (!p) return "";
  return [p.access && p.access + ' 页读取失败', p.parse && p.parse + ' 页未能解析',
    p.analysis && p.analysis + ' 段分析失败', includeUnmatched && p.unmatched && p.unmatched + ' 个型号未匹配'].filter(Boolean).join(' · ');
}
function backlog(run: Run) {
  const p = run.progress;
  return p ? [p.pending && p.pending + ' 段原文待分析', p.pages && p.pages + ' 页待读取'].filter(Boolean).join(' · ') : '';
}
function resumable(run: Run) {
  return props.canStart && !run.canEnable && props.vendors?.some(v => v.id === run.vendor)
    && (run.status === 'FAILED' || run.status === 'PARTIAL' || (run.status === 'SUCCEEDED' && (backlog(run) || issues(run))));
}
const warnings = computed(() => statuses.value.filter(run => run.status === 'SUCCEEDED' && issues(run)).length);
const fallback = computed(() => props.batch?.summary?.split("；").map(text => text.trim()).filter(Boolean) || []);
const label = (state: string) => statusLabels[state.toUpperCase()] || state;
</script>

<template>
  <details v-if="batch" class="batch-progress" @toggle="open = ($event.currentTarget as HTMLDetailsElement).open">
    <summary>
      <div class="batch-title">
        <div class="batch-heading">
          <strong>{{ selected ? "当前批次" : "最近批次" }}</strong>
          <span class="state" :data-state="batch.status.toUpperCase()">{{ batch.status.toUpperCase() === 'PARTIAL' && totalModels ? '有异常' : label(batch.status) }}</span>
          <span v-if="!batch.coverage && totalModels" class="metadata">已取得 {{ totalModels }} 个候选</span>
          <span v-if="running && !['running', 'queued'].includes(batch.status)" class="other-running">另有批次抓取中</span>
        </div>
        <span class="metadata">{{ formatDateTime(batch.createdAt) }} · {{ sourceLabels[batch.source] }}</span>
      </div>
      <div v-if="batch.coverage || batch.inventoryPreview" class="batch-inventory">
        <CatalogInventoryCoverage v-if="batch.coverage" :coverage="batch.coverage" />
        <CatalogInventoryPreview v-if="batch.inventoryPreview" :preview="batch.inventoryPreview" snapshot />
      </div>
      <div v-if="statuses.length" class="meter">
        <div class="meter-label">
          <span>已处理 <strong>{{ finished }} / {{ statuses.length }}</strong> 家厂商</span>
          <span v-if="!batch.coverage && (failed || partial || warnings)" class="exceptions">{{ [failed && '抓取失败 ' + failed, partial && '结果不完整 ' + partial, warnings && warnings + ' 家补采异常'].filter(Boolean).join(' · ') }}</span>
        </div>
        <progress :value="finished" :max="statuses.length" aria-label="厂商处理进度" />
      </div>
      <span class="toggle">
        {{ open ? "收起批次进度" : "查看批次进度" }}
        <span class="chevron" aria-hidden="true" />
      </span>
    </summary>
    <div v-if="statuses.length" class="vendors">
      <div v-for="run in statuses" :key="run.vendor" class="vendor">
        <div class="vendor-heading">
          <strong>{{ run.label }}</strong>
          <span class="state" :data-state="run.status">{{ runStatus(run) }}</span>
        </div>
        <CatalogInventoryCoverage v-if="run.coverage" :coverage="run.coverage" />
        <template v-if="run.progress && run.status !== 'FAILED'">
          <div v-if="!run.coverage || expanded === run.vendor" class="detail counts">
            <span><b>{{ run.progress.models }}</b> 个候选</span>
            <span>规格有原文 {{ run.progress.specs }}</span>
            <span v-if="!run.progress.prices && run.progress.references">参考计费 {{ run.progress.references }}</span>
            <span v-else>已解析价格 {{ run.progress.prices }}</span>
          </div>
          <span v-if="backlog(run)" class="detail">{{ backlog(run) }}</span>
          <span v-if="issues(run, !run.coverage)" class="detail exceptions">{{ issues(run, !run.coverage) }}</span>
        </template>
        <span v-else-if="run.summary" class="detail">{{ run.summary }}</span>
        <div class="actions">
          <button v-if="run.sourceProfile || run.progress && run.status !== 'FAILED'" type="button" :aria-expanded="expanded === run.vendor"
            @click="expanded = expanded === run.vendor ? '' : run.vendor">{{ expanded === run.vendor ? '收起详情' : '查看详情' }}</button>
          <el-button v-if="resumable(run)" type="primary" link :loading="continuing === run.vendor" @click="resume(run.vendor, run.label)">继续补采</el-button>
          <span v-if="run.canEnable && expanded !== run.vendor" class="detail">展开详情确认来源</span>
        </div>
        <CatalogTrialSources v-if="expanded === run.vendor && run.sourceProfile"
          :vendor="run.vendor" :label="run.label" :profile="run.sourceProfile"
          :can-enable="!!(run.canEnable && canStart)" @enabled="emit('enabled')" />
        <div v-if="expanded === run.vendor && run.progress" class="run-detail">
          <span v-if="run.progress.newIds">新观测 {{ run.progress.newIds }} 个模型</span>
          <span v-if="run.progress.references">含参考计费 {{ run.progress.references }} 个模型</span>
          <span v-if="run.progress.changed">在库模型新增差异 {{ run.progress.changed }} 个</span>
          <span v-if="run.progress.reused">{{ run.progress.reused }} 个模型与上次对比结果相同，沿用原审核记录</span>
          <span v-if="run.progress.unpublished">{{ run.progress.unpublished }} 个模型有官网未公开的字段</span>
          <span v-if="run.progress.unverified">{{ run.progress.unverified }} 个模型有待核对资料</span>
          <span v-if="run.progress.unmatched">未匹配的型号保留原资料</span>
          <p v-if="run.summary">{{ run.summary }}</p>
          <p v-if="run.progress.pending">待分析的原文已读取，本轮尚未完成大模型分析。</p>
          <p v-if="run.progress.pages">待查的链接已发现，本轮尚未读取。</p>
          <p v-if="backlog(run) || issues(run)">已取得的候选可先审核。点击「继续补采」会新建该厂商的抓取批次。</p>
        </div>
      </div>
    </div>
    <ul v-else-if="fallback.length" class="vendors fallback">
      <li v-for="(line, index) in fallback" :key="index">{{ line }}</li>
    </ul>
    <p v-else class="empty">暂无厂商进度详情</p>
  </details>
  <p v-else-if="running" class="empty" role="status">后台抓取中</p>
</template>

<style scoped>
.batch-progress{margin-bottom:14px;border:1px solid var(--el-border-color-light);border-radius:8px;background:#f8f9fe;color:var(--el-text-color-primary)}
summary{display:flex;align-items:center;flex-wrap:wrap;gap:12px 24px;padding:11px 14px;list-style:none;cursor:pointer}
summary::-webkit-details-marker{display:none}
summary:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px;border-radius:8px}
.batch-title{display:grid;gap:5px}
.batch-inventory{display:grid;gap:4px;font-size:12px;max-width:420px}
.vendor .inventory-coverage{margin-top:5px}
.batch-heading,.meter-label,.vendor-heading{display:flex;align-items:center;gap:8px}
.metadata,.meter-label,.other-running,.detail,.fallback,.empty{color:var(--el-text-color-regular);font-size:12px}
.state{background:#eceef4;color:#535c70;padding:1px 7px;border-radius:4px;font-size:12px;line-height:20px;white-space:nowrap}
.state[data-state=RUNNING]{background:#e9ecff;color:#3f48a9}
.state[data-state=SUCCEEDED],.state[data-state=COMPLETED]{background:#e6f5eb;color:#256347}
.state[data-state=PARTIAL]{background:#fef0d8;color:#805015}
.state[data-state=FAILED]{background:#fce8e8;color:#9d303a}
.meter{display:grid;gap:6px;flex:1 1 190px;max-width:320px}
.meter-label{justify-content:space-between;flex-wrap:wrap;gap:2px 8px}
.meter-label strong{color:var(--el-text-color-primary);font-variant-numeric:tabular-nums}
.exceptions{color:#805015}
progress{display:block;width:100%;height:6px;border:0;border-radius:4px;background:#e2e6f4;appearance:none}
progress::-webkit-progress-bar{background:#e2e6f4;border-radius:4px}
progress::-webkit-progress-value{background:var(--el-color-primary);border-radius:4px}
progress::-moz-progress-bar{background:var(--el-color-primary);border-radius:4px}
.toggle{display:flex;align-items:center;gap:8px;margin-left:auto;color:var(--el-color-primary);white-space:nowrap;font-size:13px}
.chevron{width:6px;height:6px;border:solid currentColor;border-width:0 1.5px 1.5px 0;transform:rotate(45deg);margin-top:-3px}
details[open] .chevron{transform:rotate(225deg);margin-top:3px}
.vendors{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(224px,100%),1fr));gap:0 18px;padding:0 14px 5px;margin:0;background:var(--el-bg-color);border-radius:0 0 8px 8px}
.vendor,.fallback li{padding:11px 0;border-top:1px solid var(--el-border-color-lighter);overflow-wrap:anywhere}
.vendor-heading{justify-content:space-between}
.detail{display:block;margin-top:4px;line-height:1.5}

.vendor{display:flex;flex-direction:column;min-width:0}
.vendor-heading{font-size:14px}
.counts{display:flex;align-items:baseline;flex-wrap:wrap;gap:2px 0;font-variant-numeric:tabular-nums}
.counts span{white-space:nowrap}
.counts span+span::before{content:"·";margin:0 5px;color:var(--el-text-color-secondary)}
.counts b{color:var(--el-text-color-primary);font-weight:600}
.actions{display:flex;align-items:center;gap:16px;margin-top:auto;padding-top:6px}
.actions:empty{display:none}
.actions button{font-size:12px;line-height:20px;background:none;border:none;padding:0;cursor:pointer;color:var(--el-color-primary)}
.actions :deep(.el-button){font-size:12px;margin:0}
.run-detail{margin-top:6px;padding:8px 10px;background:var(--el-fill-color-light);border-radius:6px;font-size:12px;line-height:1.65;color:var(--el-text-color-regular)}
.run-detail span{display:block}
.run-detail p{margin:4px 0 0}
.fallback{list-style:none}
.empty{margin:0 14px 12px}
@media(max-width:640px){summary{gap:10px 14px}.meter{order:1;flex-basis:100%;max-width:none}}
</style>
