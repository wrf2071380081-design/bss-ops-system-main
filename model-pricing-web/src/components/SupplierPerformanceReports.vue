<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from "vue";
import { supplierPerformanceReportsApi, type SupplierPerformanceReport } from "../api/supplierPerformanceReports";
import { canPreviewReport, downloadReportFile, reportPreviewURL } from "../utils/submissionReportFiles";

const props = defineProps<{ endpoint: string; history?: boolean; toolbar?: boolean }>();
const open = ref(false);
const loading = ref(false);
const error = ref("");
const reports = ref<SupplierPerformanceReport[]>([]);
const preview = ref("");
const fileBusy = ref(false);
let request: AbortController | undefined;

function closePreview() {
  if (preview.value) URL.revokeObjectURL(preview.value);
  preview.value = "";
}
function reset() {
  request?.abort();
  loading.value = false;
  fileBusy.value = false;
  closePreview();
}
async function show() {
  reset();
  reports.value = [];
  error.value = "";
  open.value = true;
  const current = request = new AbortController();
  loading.value = true;
  try {
    const list = await supplierPerformanceReportsApi.list(props.endpoint, current.signal);
    if (!current.signal.aborted) reports.value = list;
  } catch (value) {
    if (!current.signal.aborted) error.value = value instanceof Error ? value.message : "无法读取性能报告。";
  } finally {
    if (!current.signal.aborted) loading.value = false;
  }
}
async function getFile(row: SupplierPerformanceReport, forPreview: boolean) {
  if (fileBusy.value) return;
  error.value = "";
  fileBusy.value = true;
  const current = request = new AbortController();
  try {
    const file = await supplierPerformanceReportsApi.file(props.endpoint, row.id, current.signal);
    if (current.signal.aborted) return;
    if (forPreview) {
      closePreview();
      preview.value = reportPreviewURL(file, row.name);
    } else downloadReportFile(file, row.name);
  } catch (value) {
    if (!current.signal.aborted) error.value = value instanceof Error ? value.message : "原件暂不可用。";
  } finally {
    if (!current.signal.aborted) fileBusy.value = false;
  }
}
watch(() => props.endpoint, () => { reset(); open.value = false; });
onBeforeUnmount(reset);
</script>

<template>
  <el-button v-if="toolbar" size="small" @click="show">供应商性能报告</el-button>
  <el-button v-else link type="primary" @click="show">{{ history ? "性能报告历史" : "性能报告" }}</el-button>
  <el-dialog v-model="open" title="供应商性能报告" width="min(760px, 94vw)" append-to-body @close="reset">
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-table v-loading="loading" :data="reports" empty-text="暂无供应商性能报告">
      <el-table-column label="原文件名" prop="name" min-width="180" />
      <el-table-column v-if="history" label="原模型行 ID" prop="row_id" min-width="95" />
      <el-table-column label="上传人" prop="uploader" min-width="100" />
      <el-table-column label="上传时间" min-width="165">
        <template #default="{ row }">{{ new Date(row.uploaded_at).toLocaleString('zh-CN', { hour12: false }) }}</template>
      </el-table-column>
      <el-table-column label="提交版本" prop="revision" width="90" />
      <el-table-column label="操作" width="126">
        <template #default="{ row }">
          <el-button v-if="canPreviewReport(row.name)" link type="primary" :disabled="fileBusy" @click="getFile(row, true)">预览</el-button>
          <el-button link type="primary" :disabled="fileBusy" @click="getFile(row, false)">下载</el-button>
        </template>
      </el-table-column>
    </el-table>
    <iframe v-if="preview" :src="preview" title="性能报告预览" sandbox="" class="report-preview" />
  </el-dialog>
</template>

<style scoped>
.report-preview { width: 100%; height: min(440px, 55vh); border: 1px solid var(--el-border-color); margin-top: 12px; }
</style>
