<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { catalogUpdates, type CatalogVendor, type InventoryPreview, type UpdateScope } from "../../../api/agentCatalog";
import { standardModelsApi } from "../../../api/standardModels";
import { ApiError } from "../../../domain/common";
import CatalogInventoryPreview from "./CatalogInventoryPreview.vue";

const props = defineProps<{ initialModelId?: string }>();
const emit = defineEmits<{ close: []; started: [] }>();
type ScopeMode = "all-vendors" | "selected-vendors" | "all" | "model" | "trial";
const mode = ref<ScopeMode>(props.initialModelId ? "model" : "all-vendors");
const selectedModel = ref(props.initialModelId ?? "");
const selectedVendors = ref<string[]>([]);
const trial = ref({ vendorName: "", officialUrl: "", catalogUrl: "", pricingUrl: "" });
const vendors = ref<CatalogVendor[]>();
const inventory = ref<InventoryPreview>();
const models = ref<{ id: string; label: string }[]>();
const loading = ref(false), sending = ref(false), error = ref(""), unavailable = ref("");
const loadingModels = ref(false), modelsError = ref("");
function isHTTPS(value: string) {
  try {
    const parsed = new URL(value);
    return parsed.protocol === "https:" && !parsed.username && !parsed.password && !parsed.port && !parsed.search && !parsed.hash;
  } catch { return false; }
}
const trialError = computed(() => [trial.value.officialUrl, trial.value.catalogUrl, trial.value.pricingUrl]
  .some(value => value.trim() && !isHTTPS(value.trim())) ? "请填写公开的 HTTPS 网页地址。" : "");
const scope = computed<UpdateScope | undefined>(() => {
  switch (mode.value) {
    case "all": return inventory.value?.locatable === 0 ? undefined : { kind: "all" };
    case "model":
      return models.value?.some(model => model.id === selectedModel.value)
        ? { kind: "model", modelId: selectedModel.value } : undefined;
    case "all-vendors":
      return vendors.value?.length ? { kind: "vendors", vendors: vendors.value.map(item => item.id) } : undefined;
    case "selected-vendors":
      return selectedVendors.value.length && selectedVendors.value.every(id => vendors.value?.some(item => item.id === id))
        ? { kind: "vendors", vendors: [...selectedVendors.value].sort() } : undefined;
    case "trial": {
      const vendorName = trial.value.vendorName.trim(), officialUrl = trial.value.officialUrl.trim();
      const catalogUrl = trial.value.catalogUrl.trim(), pricingUrl = trial.value.pricingUrl.trim();
      return vendorName && officialUrl && !trialError.value ? { kind: "trial", vendorName, officialUrl,
        ...(catalogUrl ? { catalogUrl } : {}), ...(pricingUrl ? { pricingUrl } : {}) } : undefined;
    }
  }
});
const notes: Record<ScopeMode, string> = {
  "all-vendors": "从厂商官网发现新模型并核对在库模型。",
  "selected-vendors": "从所选厂商官网发现新模型并核对在库模型。",
  all: "仅核对在库模型。",
  model: "仅更新所选模型。",
  trial: "试抓结果会进入共享审核。核实官方来源和识别结果后，可在批次进度中启用该厂商。",
};
let request: AbortController | undefined;
let intent: { key: string; requestId: string } | undefined;

async function loadModels(signal: AbortSignal) {
  // 选择范围独立于列表的搜索词、筛选和页码。只保留选择器需要的信息。
  const items = new Map<string, string>();
  let total: number | undefined;
  for (let page = 1; ; page++) {
    const result = await standardModelsApi.list({ page, size: 100, sort_by: "updated_at", order: "desc", include_untyped: true }, signal);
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
  vendors.value = undefined;
  inventory.value = undefined;
  try {
    const service = await catalogUpdates.queue({ page: 1, size: 1, status: "all" }, signal);
    if (signal.aborted) return;
    if (!service.canStart) {
      unavailable.value = "当前暂不能发起手动更新。";
      return;
    }
    vendors.value = service.vendors;
    inventory.value = service.inventoryPreview;
    selectedVendors.value = selectedVendors.value.filter(id => vendors.value?.some(item => item.id === id));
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
    ElMessage.success(requested.kind === "trial"
      ? "试抓任务已受理，请在「模型抓取审核」查看结果。"
      : "更新任务已受理，请在「模型抓取审核」查看进度和待审核资料。");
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
          <el-radio value="all-vendors" :disabled="!vendors?.length">全部厂商<template v-if="vendors">（{{ vendors.length }} 家）</template></el-radio>
          <el-radio value="selected-vendors" :disabled="!vendors?.length">指定厂商</el-radio>
          <el-radio value="all">全部在库模型<template v-if="inventory">（{{ inventory.total }} 个）</template></el-radio>
          <el-radio value="model">指定模型</el-radio>
          <el-radio value="trial">试抓新厂商</el-radio>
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
      <template v-if="mode === 'trial'">
        <el-form-item label="厂商名称" required>
          <el-input v-model="trial.vendorName" aria-label="厂商名称" maxlength="128" :disabled="sending" />
        </el-form-item>
        <el-form-item label="厂商官网" required :error="trialError">
          <el-input v-model="trial.officialUrl" aria-label="厂商官网" maxlength="2048" :disabled="sending" placeholder="https://" />
        </el-form-item>
        <el-form-item label="官方模型目录（选填）">
          <el-input v-model="trial.catalogUrl" aria-label="官方模型目录" maxlength="2048" :disabled="sending" placeholder="https://" />
        </el-form-item>
        <el-form-item label="公开计费页（选填）">
          <el-input v-model="trial.pricingUrl" aria-label="公开计费页" maxlength="2048" :disabled="sending" placeholder="https://" />
        </el-form-item>
      </template>
    </el-form>
    <CatalogInventoryPreview v-if="mode === 'all' && inventory" class="scope-preview" :preview="inventory" />
    <p v-else-if="mode === 'all' && !loading && !unavailable" class="scope-note">在库范围统计暂不可用。</p>
    <p class="scope-note">{{ notes[mode] }}{{ mode === "trial" ? "" : "抓取结果经共享审核后需另行同步。" }}</p>
    <el-alert v-if="!loading && !unavailable && !vendors?.length && mode !== 'trial'" type="warning" show-icon
      :closable="false" title="厂商列表暂未就绪，当前无法发起新模型发现。" />
    <el-alert v-if="mode === 'model' && modelsError" :title="modelsError" type="warning" show-icon :closable="false">
      <el-button v-if="!models" link type="primary" @click="ensureModels">重新加载模型</el-button>
    </el-alert>
    <el-alert v-if="unavailable || error" :title="unavailable || error" type="warning" show-icon :closable="false">
      <el-button v-if="unavailable" link type="primary" @click="load">重新加载</el-button>
    </el-alert>
    <template #footer>
      <el-button :disabled="sending" @click="emit('close')">取消</el-button>
      <el-button type="primary" :loading="sending" :disabled="loading || !scope || !!unavailable" @click="start">{{ mode === "trial" ? "开始试抓" : "开始更新" }}</el-button>
    </template>
  </el-dialog>
</template>
<style scoped>
.scope-preview{font-size:13px;margin:-6px 0 10px}
.scope-note{font-size:13px;line-height:1.6;color:var(--el-text-color-regular);margin:0 0 14px}
.el-radio-group{display:grid;grid-template-columns:max-content auto;gap:4px 32px;width:100%;font-variant-numeric:tabular-nums}
.el-radio{margin-right:0}
@media(max-width:400px){.el-radio-group{grid-template-columns:1fr;gap:0}}
</style>
