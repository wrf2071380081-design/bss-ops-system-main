<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { catalogUpdates, type CatalogVendor, type UpdateScope } from "../../../api/agentCatalog";
import { standardModelsApi } from "../../../api/standardModels";
import { ApiError } from "../../../domain/common";

const props = defineProps<{ initialModelId?: string }>();
const emit = defineEmits<{ close: []; started: [] }>();
type ScopeMode = "all-vendors" | "selected-vendors" | "all" | "model";
const mode = ref<ScopeMode>(props.initialModelId ? "model" : "all-vendors");
const selectedModel = ref(props.initialModelId ?? "");
const selectedVendors = ref<string[]>([]);
const vendors = ref<CatalogVendor[]>([]);
const models = ref<{ id: string; label: string }[]>();
const loading = ref(false), sending = ref(false), error = ref(""), unavailable = ref("");
const loadingModels = ref(false), modelsError = ref("");
const scope = computed<UpdateScope | undefined>(() => {
  switch (mode.value) {
    case "all": return { kind: "all" };
    case "model":
      return models.value?.some(model => model.id === selectedModel.value)
        ? { kind: "model", modelId: selectedModel.value } : undefined;
    case "all-vendors":
      return vendors.value.length ? { kind: "vendors", vendors: vendors.value.map(item => item.id) } : undefined;
    case "selected-vendors":
      return selectedVendors.value.length && selectedVendors.value.every(id => vendors.value.some(item => item.id === id))
        ? { kind: "vendors", vendors: [...selectedVendors.value].sort() } : undefined;
  }
});
const notes: Record<ScopeMode, string> = {
  "all-vendors": "从所有已接入厂商的官方来源发现新模型，并核对已有模型。",
  "selected-vendors": "从所选厂商的官方来源发现新模型，并核对已有模型。",
  all: "更新标准模型库中的全部现有模型。",
  model: "仅更新所选模型。",
};
let request: AbortController | undefined;
let intent: { key: string; requestId: string } | undefined;

async function loadModels(signal: AbortSignal) {
  // 选择范围独立于列表的搜索词、筛选和页码。只保留选择器需要的信息。
  const items = new Map<string, string>();
  let total: number | undefined;
  for (let page = 1; ; page++) {
    const result = await standardModelsApi.list({ page, size: 100, sort_by: "updated_at", order: "desc" }, signal);
    if (signal.aborted) return;
    if (result.page !== page || result.size !== 100 || (total !== undefined && total !== result.total))
      throw Error("模型目录已变化，请重新加载。");
    total = result.total;
    for (const model of result.list) {
      if (items.has(model.id)) throw Error("模型目录已变化，请重新加载。");
      items.set(model.id, [model.name || "待补齐名称", model.official_id || "官方 ID 待补齐"].join(" · "));
    }
    if (items.size === total) break;
    if (items.size > total || !result.list.length) throw Error("模型目录不完整，请重新加载。");
  }
  models.value = Array.from(items, ([id, label]) => ({ id, label }));
  if (!models.value.length) modelsError.value = "当前没有可更新的模型。";
  if (selectedModel.value && !models.value.some(model => model.id === selectedModel.value)) {
    selectedModel.value = "";
    modelsError.value = "该模型已不在当前目录，请重新选择。";
  }
}

async function ensureModels() {
  if (!request || loadingModels.value || models.value) return;
  const { signal } = request;
  loadingModels.value = true;
  modelsError.value = "";
  try {
    await loadModels(signal);
  } catch (cause) {
    if (!signal.aborted) modelsError.value = cause instanceof Error ? cause.message : "模型目录加载失败。";
  } finally {
    if (!signal.aborted) loadingModels.value = false;
  }
}

async function load() {
  request?.abort();
  const { signal } = request = new AbortController();
  loading.value = true;
  error.value = unavailable.value = modelsError.value = "";
  loadingModels.value = false;
  models.value = undefined;
  vendors.value = [];
  try {
    const service = await catalogUpdates.queue({ page: 1, size: 1, status: "all" }, signal);
    if (signal.aborted) return;
    if (!service.canStart) {
      unavailable.value = "当前暂不能发起手动更新。";
      return;
    }
    vendors.value = service.vendors ?? [];
    selectedVendors.value = selectedVendors.value.filter(id => vendors.value.some(item => item.id === id));
    if (!vendors.value.length && (mode.value === "all-vendors" || mode.value === "selected-vendors")) mode.value = "all";
    if (mode.value === "model") await ensureModels();
  } catch (cause) {
    if (signal.aborted) return;
    unavailable.value = cause instanceof ApiError && cause.httpStatus === 403
      ? "当前账号无权访问采集服务。"
      : "手动更新服务尚未接入或暂时不可用，请稍后重试。";
  } finally {
    if (!signal.aborted) loading.value = false;
  }
}

async function start() {
  const requested = scope.value;
  if (!request || !requested || sending.value || loading.value || unavailable.value) return;
  const key = JSON.stringify(requested);
  const { signal } = request;
  sending.value = true;
  error.value = "";
  try {
    if (intent?.key !== key) intent = { key, requestId: crypto.randomUUID() };
    await catalogUpdates.start(requested, intent.requestId, signal);
    if (signal.aborted) return;
    emit("started");
    ElMessage.success("更新任务已受理，请在「模型抓取审核」查看进度和待审核资料。");
    emit("close");
  } catch (cause) {
    if (signal.aborted) return;
    if (cause instanceof ApiError && cause.httpStatus === 409) unavailable.value = "更新范围或任务状态已变化，请重新加载。";
    else error.value = cause instanceof Error ? cause.message : "未取得任务回执，请到「模型抓取审核」确认任务状态。";
  } finally { sending.value = false; }
}
watch(mode, value => {
  if (value === "model" && !loading.value && !unavailable.value) void ensureModels();
});
onMounted(load);
onBeforeUnmount(() => request?.abort());
</script>

<template>
  <el-dialog :model-value="true" title="手动更新" width="min(520px, 94vw)" align-center append-to-body
    :show-close="!sending" :close-on-click-modal="false" :close-on-press-escape="!sending" @close="emit('close')">
    <el-form label-position="top" @submit.prevent="start">
      <el-form-item label="更新范围">
        <el-radio-group v-model="mode" aria-label="更新范围" :disabled="loading || sending || !!unavailable">
          <el-radio v-if="vendors.length" value="all-vendors">全部厂商</el-radio>
          <el-radio v-if="vendors.length" value="selected-vendors">指定厂商</el-radio>
          <el-radio value="all">全部在库模型</el-radio>
          <el-radio value="model">指定模型</el-radio>
        </el-radio-group>
      </el-form-item>
      <el-form-item v-if="mode === 'selected-vendors'" label="厂商">
        <el-select v-model="selectedVendors" multiple filterable aria-label="厂商" :disabled="loading || sending || !!unavailable"
          placeholder="选择一个或多个厂商" no-match-text="未找到匹配的厂商">
          <el-option v-for="item in vendors" :key="item.id" :label="item.label" :value="item.id" />
        </el-select>
      </el-form-item>
      <el-form-item v-if="mode === 'model'" label="模型">
        <el-select v-model="selectedModel" filterable aria-label="模型" :loading="loadingModels"
          :disabled="loading || loadingModels || sending || !!unavailable"
          placeholder="搜索模型名称或官方 ID" no-match-text="未找到匹配的模型">
          <el-option v-for="item in models" :key="item.id" :label="item.label" :value="item.id" />
        </el-select>
      </el-form-item>
    </el-form>
    <p class="scope-note">{{ notes[mode] }}抓取结果进入共享审核，审核通过后需另行同步。</p>
    <el-alert v-if="mode === 'model' && modelsError" :title="modelsError" type="warning" show-icon :closable="false">
      <el-button v-if="!models" link type="primary" @click="ensureModels">重新加载模型</el-button>
    </el-alert>
    <el-alert v-if="unavailable || error" :title="unavailable || error" type="warning" show-icon :closable="false">
      <el-button v-if="unavailable" link type="primary" @click="load">重新加载</el-button>
    </el-alert>
    <template #footer>
      <el-button :disabled="sending" @click="emit('close')">取消</el-button>
      <el-button type="primary" :loading="sending" :disabled="loading || !scope || !!unavailable" @click="start">开始更新</el-button>
    </template>
  </el-dialog>
</template>
<style scoped>
.scope-note{font-size:13px;line-height:1.6;color:var(--el-text-color-secondary);margin:-6px 0 14px}
.el-radio-group{gap:8px 16px}
.el-radio{margin-right:0}
</style>
