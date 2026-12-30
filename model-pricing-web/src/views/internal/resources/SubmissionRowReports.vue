<script setup lang="ts">
import { computed, ref } from "vue";
import type { SubmissionFlowView } from "../../../api/submissionFlows";
import InspectorTaskEmbed from "./InspectorTaskEmbed.vue";
import ResourceReportsPanel from "./ResourceReportsPanel.vue";

const props = defineProps<{ submissionId: string; row: SubmissionFlowView["rows"][number] }>();
const target = computed(() => ({ submissionId: props.submissionId, rowId: props.row.id }));
const jobs = computed(() => [
  { label: "连通性测试", id: props.row.connectivity_job_id },
  { label: "压力测试", id: props.row.stress_job_id },
].filter(job => job.id));
const selected = ref<string>();
const current = computed(() => jobs.value.find(job => job.id === selected.value));
const probeResult = computed(() => {
  switch (props.row.probe_status?.toUpperCase()) {
    case "PASS": return "通过";
    case "FAIL": return "未通过";
    case "STALE": return "已失效";
    default: return "暂无结论";
  }
});
</script>

<template>
  <ResourceReportsPanel v-if="row.resource_id" :resource-i-d="row.resource_id" :model-name="row.model_name" />
  <section v-else aria-label="申报行测试与报告">
    <h3>{{ row.model_name }} · 测试与报告</h3>
    <p>申报单 #{{ submissionId }} · 模型行 #{{ row.id }} · {{ row.interface_model_id }}</p>
    <template v-if="current">
      <el-button link type="primary" @click="selected = undefined">← 返回测试列表</el-button>
      <h4>{{ current.label }}</h4>
      <InspectorTaskEmbed :target="target" :test-job-id="current.id">
        <p>原执行 #{{ current.id }}</p>
        <p v-if="current.id === row.connectivity_job_id">连通性：{{ probeResult }}</p>
      </InspectorTaskEmbed>
    </template>
    <template v-else>
      <p>申报连通性：{{ probeResult }}</p>
      <el-empty v-if="!jobs.length" description="本申报行暂无关联的测试任务" />
      <div v-for="job in jobs" :key="job.id" class="row-job">
        <span>{{ job.label }} · 原执行 #{{ job.id }}</span>
        <el-button link type="primary" @click="selected = job.id">查看</el-button>
      </div>
    </template>
  </section>
</template>

<style scoped>
.row-job { display: flex; justify-content: space-between; padding: 12px 0; border-top: 1px solid var(--el-border-color-light); }
</style>
