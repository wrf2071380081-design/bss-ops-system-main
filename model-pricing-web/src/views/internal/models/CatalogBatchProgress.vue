<script setup lang="ts">
import { computed, ref } from "vue";
import type { CatalogVendor, ReviewBatch } from "../../../api/agentCatalog";
import { formatDateTime } from "../../../domain/date";

const props = defineProps<{ batch?: ReviewBatch; selected: boolean; running: boolean; vendors?: CatalogVendor[] }>();
const open = ref(false);
const sourceLabels = { manual: "手动抓取", scheduled: "平台定时抓取" };
const statusLabels: Record<string, string> = {
  RUNNING: "抓取中", QUEUED: "排队中", COMPLETED: "已完成", SUCCEEDED: "已完成", PARTIAL: "部分完成", FAILED: "失败",
};
const statuses = computed(() => {
  const runs = props.batch?.vendorRuns || [];
  const known = new Map(props.vendors?.map(vendor => [vendor.id, vendor.label]));
  return runs.map(run => ({ ...run, label: known.get(run.vendor) || run.vendor }));
});
const finished = computed(() => statuses.value.filter(run => ["SUCCEEDED", "PARTIAL", "FAILED"].includes(run.status)).length);
const failed = computed(() => statuses.value.filter(run => run.status === "FAILED").length);
const partial = computed(() => statuses.value.filter(run => run.status === "PARTIAL").length);
const fallback = computed(() => props.batch?.summary?.split("；").map(text => text.trim()).filter(Boolean) || []);
const label = (state: string) => statusLabels[state.toUpperCase()] || state;
</script>

<template>
  <details v-if="batch" class="batch-progress" @toggle="open = ($event.currentTarget as HTMLDetailsElement).open">
    <summary>
      <div class="batch-title">
        <div class="batch-heading">
          <strong>{{ selected ? "当前批次" : "最近批次" }}</strong>
          <span class="state" :data-state="batch.status.toUpperCase()">{{ label(batch.status) }}</span>
          <span v-if="running && !['running', 'queued'].includes(batch.status)" class="other-running">另有批次抓取中</span>
        </div>
        <span class="metadata">{{ formatDateTime(batch.createdAt) }} · {{ sourceLabels[batch.source] }}</span>
      </div>
      <div v-if="statuses.length" class="meter">
        <div class="meter-label">
          <span>已处理 <strong>{{ finished }} / {{ statuses.length }}</strong> 家厂商</span>
          <span v-if="failed || partial" class="exceptions">{{ [failed && '失败 ' + failed, partial && '部分完成 ' + partial].filter(Boolean).join(' · ') }}</span>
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
        <div class="vendor-heading"><strong>{{ run.label }}</strong><span class="state" :data-state="run.status">{{ label(run.status) }}</span></div>
        <span v-if="run.summary" class="detail">{{ run.summary }}</span>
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
.vendors{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(220px,100%),1fr));gap:0 18px;padding:0 14px 5px;margin:0;background:var(--el-bg-color);border-radius:0 0 8px 8px}
.vendor,.fallback li{padding:9px 0;border-top:1px solid var(--el-border-color-lighter);overflow-wrap:anywhere}
.vendor-heading{justify-content:space-between}
.detail{display:block;margin-top:4px;line-height:1.5}
.fallback{list-style:none}
.empty{margin:0 14px 12px}
@media(max-width:640px){summary{gap:10px 14px}.meter{order:1;flex-basis:100%;max-width:none}}
</style>
