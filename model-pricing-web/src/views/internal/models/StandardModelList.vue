<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { ElMessage } from "element-plus";
import { useRoute, useRouter } from "vue-router";
import { formatDateTime } from "../../../domain/date";
import { standardModelsApi } from "../../../api/standardModels";
import { inputModalityLabels, modelTypeLabels } from "../../../api/standardModels.contract";
import type { ModelFilterOptions, StandardModelDTO, StandardModelQuery } from "../../../api/standardModels.types";
import { supplierEntitiesApi } from "../../../api/supplierEntities";
import StandardModelMaintainDialog from "./StandardModelMaintainDialog.vue";
import StandardModelOperationRecords from "./StandardModelOperationRecords.vue";
import CatalogFilterSelect from "./CatalogFilterSelect.vue";
import { modelParameterLabel, modelPriceGroups, modelFactText } from "../../../api/standardModelPresentation";
import { useSessionStore } from "../../../stores/session";
import CatalogUpdateDialog from "./CatalogUpdateDialog.vue";
import CatalogReviewCard from "./CatalogReviewCard.vue";
const reviewRefresh = ref(0);
const route = useRoute(), router = useRouter();
const prefillTask = ref<string>();

const updateOpen = ref(false);
const activeTab = ref("models");
const companyOptions = computed(() => options.value.companies.map(value => ({ label: value, value })));
const typeOptions = Object.entries(modelTypeLabels).map(([value, label]) => ({ label, value }));
const regionOptions = [{ label: "国内", value: "CN" }, { label: "海外", value: "OVERSEAS" }];
// 原型的筛选只有「厂商 / 类型 / 生命周期」，部署节点筛选不属于标准模型库口径，已下线。
void regionOptions;
let keywordTimer: ReturnType<typeof setTimeout> | undefined;

const query = reactive<StandardModelQuery>({ page: 1, size: 100, keyword: "", companies: [], model_types: [], supplier_ids: [], regions: [], verify_status: "", sort_by: "updated_at", order: "desc" });
const data = ref<{ list: StandardModelDTO[]; total: number }>(), loading = ref(false), error = ref(""), editorOpen = ref(false), editID = ref<string>();
const editorPanel = ref<'profile' | 'history' | 'records' | 'advanced'>('profile');
let request: AbortController | undefined;
let active = true;
const options = ref<ModelFilterOptions>({ companies: [], suppliers: [], has_more: false }), optionsLoading = ref(false), optionsError = ref("");
let optionsRequest: AbortController | undefined;
async function loadOptions(keyword = "") {
  optionsRequest?.abort(); const current = optionsRequest = new AbortController();
  optionsLoading.value = true; optionsError.value = "";
  try { const result = await standardModelsApi.options(keyword, [...(query.regions || [])], current.signal); if (active && !current.signal.aborted) options.value = result; }
  catch (value) { if (active && !current.signal.aborted) { options.value = { companies: [], suppliers: [], has_more: false }; optionsError.value = value instanceof Error ? value.message : "筛选选项暂时无法加载。"; } }
  finally { if (active && !current.signal.aborted) optionsLoading.value = false; }
}
function regionChanged() { query.supplier_ids = []; void loadOptions(); void load(true); }
function filtersChanged() { void load(true); }
function keywordChanged() { clearTimeout(keywordTimer); keywordTimer = setTimeout(() => { void load(true); }, 250); }
async function load(reset = false) {
  if (reset) query.page = 1;
  request?.abort(); const currentRequest = request = new AbortController();
  loading.value = true; error.value = "";
  const params = { ...query, companies: [...(query.companies || [])], model_types: [...(query.model_types || [])], supplier_ids: [...(query.supplier_ids || [])], regions: [...(query.regions || [])] };
  try {
    const list: StandardModelDTO[] = [], ids = new Set<string>(); let total: number | undefined;
    for (let page = 1; ; page++) {
      const result = await standardModelsApi.list({ ...params, page, include_untyped: true }, currentRequest.signal);
      if (!active || currentRequest.signal.aborted) return;
      if (result.page !== page || result.size !== params.size || result.list.length > params.size || (total !== undefined && total !== result.total)) throw new Error("模型资料已变化，请重新加载。");
      total = result.total;
      for (const model of result.list) { if (ids.has(model.id)) throw new Error("模型资料已变化，请重新加载。"); ids.add(model.id); list.push(model); }
      if (list.length === total) break;
      if (!result.list.length || list.length > total) throw new Error("模型资料分页不完整，请重新加载。");
    }
    data.value = { list, total: total! };
  }
  catch (value) { if (active && !currentRequest.signal.aborted) { data.value = undefined; error.value = value instanceof Error ? value.message : "模型资料暂时无法加载，请重试。"; } }
  finally { if (active && !currentRequest.signal.aborted) loading.value = false; }
}
function reset() { clearTimeout(keywordTimer); Object.assign(query, { page: 1, size: 100, keyword: "", companies: [], model_types: [], supplier_ids: [], regions: [], verify_status: "", sort_by: "updated_at", order: "desc" }); void load(); void loadOptions(); }
function open(model?: StandardModelDTO, panel: 'profile' | 'history' | 'records' | 'advanced' = 'profile') {
  // 读不出来的行也必须能进详情：否则「资料异常 → 需要维护人重新保存 → 但保存要先打开详情」
  // 形成死锁，异常永远修不好（2026-12-04 反馈）。
  // 这里放行并在详情里标明是降级编辑，保存即覆盖异常资料。
  if (model?.load_error) {
    ElMessage.warning(`${model.load_error}（本次为降级编辑，保存后会覆盖这条异常资料）`);
  }
  prefillTask.value = undefined;
  editID.value = model?.id; editorPanel.value = panel; editorOpen.value = true;
}
function openMore(model: StandardModelDTO, panel: unknown) {
  if (panel === "resource") { void openManualResource(model); return; }
  if (panel === 'history' || panel === 'records' || panel === 'advanced') open(model, panel);
}
// 零货源模型手工登记一条资源（运营兜底）。
// 落库是 PENDING_TEST，仍然要过测试与准入；这里只是省掉"必须先有供应商申报"这一步。
const resOpen = ref(false);
const resModel = ref<StandardModelDTO>();
const resSaving = ref(false);
const resError = ref("");
const resForm = reactive({ supplier_id: "", supplier_model_name: "", coefficient: "", region: "CN", reason: "" });
const resSuppliers = ref<{ id: string; name: string }[]>([]);
async function openManualResource(model: StandardModelDTO) {
  resModel.value = model;
  resError.value = "";
  resForm.supplier_id = "";
  resForm.supplier_model_name = model.official_id || model.name;
  resForm.coefficient = "";
  resForm.region = "CN";
  resForm.reason = "人工补录线下已确认的货源";
  resOpen.value = true;
  if (!resSuppliers.value.length) {
    try {
      const page = await supplierEntitiesApi.list({ page: 1, size: 200 });
      resSuppliers.value = page.list.map((item: { id: number | string; name: string }) => ({ id: String(item.id), name: item.name }));
    } catch { resSuppliers.value = []; }
  }
}
async function submitManualResource() {
  if (resSaving.value || !resModel.value) return;
  resError.value = "";
  resSaving.value = true;
  try {
    await standardModelsApi.manualResource(String(resModel.value.id), { ...resForm }, undefined);
    ElMessage.success("已登记一条资源（待接入）。测试与准入通过后才可用于报价");
    resOpen.value = false;
    await load();
  } catch (value) {
    resError.value = value instanceof Error ? value.message : "登记失败，请重试。";
  } finally { resSaving.value = false; }
}

const factText = modelFactText;
const session = useSessionStore();
const canCrawl = computed(() => session.permissionCodes.includes("M1:E"));
onMounted(() => {
  void load(); void loadOptions();
  const { prefillTask: task, ...query } = route?.query ?? {};
  if (typeof task !== "string" || !/^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$/i.test(task)) return;
  void router.replace({ query, hash: route.hash });
  if (!canCrawl.value) {
    ElMessage.warning("当前没有模型维护权限。"); return;
  }
  open();
  prefillTask.value = task;
});
onBeforeUnmount(() => { active = false; clearTimeout(keywordTimer); request?.abort(); optionsRequest?.abort(); });
</script>

<template>
  <section class="standard-library">
    <div class="catalog-toolbar">
      <el-tabs v-model="activeTab" class="catalog-tabs">
        <el-tab-pane label="标准模型" name="models" />
        <el-tab-pane label="操作记录" name="records" />
      </el-tabs>
      <div v-if="activeTab === 'models' || canCrawl" class="catalog-actions">
        <CatalogReviewCard v-if="activeTab === 'models'" :refresh-key="reviewRefresh" @synced="load()" />
        <el-button v-if="canCrawl && activeTab === 'models'" @click="updateOpen = true">手动更新</el-button>
        <el-button v-if="canCrawl" type="primary" @click="open()">＋ 新增模型</el-button>
      </div>
    </div>
    <section v-if="activeTab === 'records'" class="catalog-panel records-panel">
      <StandardModelOperationRecords />
    </section>
    <template v-else>
      <section class="catalog-panel standard-model-panel">
      <form class="catalog-filters" @submit.prevent="load(true)">
        <CatalogFilterSelect v-model="query.companies!" label="厂商" :options="companyOptions" :loading="optionsLoading" remote @search="loadOptions" @change="filtersChanged" />
        <CatalogFilterSelect v-model="query.model_types!" label="类型" :options="typeOptions" @change="filtersChanged" />
        <el-input v-model="query.keyword" class="catalog-search" clearable aria-label="搜索模型名称、Model ID、别名或系列" placeholder="搜索模型名称 / Model ID / 别名 / 系列" @input="keywordChanged" />
        <el-button @click="reset">重置</el-button>
      </form>
      <el-alert v-if="optionsError" :title="optionsError" type="warning" :closable="false"><el-button text @click="loadOptions()">重新加载筛选选项</el-button></el-alert>
      <p v-if="options.has_more" class="options-hint">还有更多选项，请输入名称缩小搜索范围。</p>
      <div class="catalog-note"><span>{{ data ? `${data.total} 个模型 · 官方参数快照` : '官方参数快照' }}</span><span>价格币种和特殊单位逐项标注 · 未核实 ≠ 不支持 · 内容随页面宽度排列，窄屏支持横向滚动</span></div>
      <el-alert v-if="error" :title="error" type="error" show-icon :closable="false"><el-button text @click="load()">重新加载</el-button></el-alert>
      <div v-loading="loading" class="official-scroll" tabindex="0" role="region" aria-label="官方模型参数表，可横向和纵向滚动">
        <table class="official-table"><thead><tr>
          <th scope="col">模型 / 官方 ID</th><th scope="col">厂商</th><th scope="col">类型</th>
          <th scope="col">技术规格</th><th scope="col">核心能力</th><th scope="col">官方计费</th><th scope="col">API</th><th scope="col">生命周期</th>
          <th scope="col">官方来源</th><th scope="col">更新时间</th><th scope="col">操作</th>
        </tr></thead><tbody>
          <tr v-for="model in data?.list || []" :key="model.id">
            <td><strong>{{ model.name || model.official_id || '待补充名称' }}</strong><el-tag v-if="model.load_error" class="load-error-tag" size="small" type="danger" effect="plain" :title="model.load_error">资料异常</el-tag><p class="spec-line model-id">{{ model.official_id || '官方 ID 待补齐' }}</p></td>
            <td>{{ model.company || '待补齐' }}</td>
            <td><span class="model-type">{{ modelTypeLabels[model.model_type] || '类型待补齐' }}</span><p class="spec-line">输入：{{ model.input_modalities.map(value => inputModalityLabels[value]).join('、') || '待补齐' }}</p><p class="spec-line">输出：{{ model.output_modalities.map(value => modelTypeLabels[value]).join('、') || '待补齐' }}</p></td>
            <td><p v-for="fact in model.capacity" :key="fact.key" class="spec-line" :class="{ unknown: fact.disclosure !== 'DISCLOSED' }">{{ fact.label || modelParameterLabel(fact.key) }}：{{ factText(fact) }}</p><span v-if="!model.capacity.length" class="unknown">待补齐</span></td>
            <td><p v-for="ability in model.abilities" :key="ability.key" class="spec-line" :class="{ unknown: !['SUPPORTED', 'UNSUPPORTED'].includes(ability.state) }">{{ modelParameterLabel(ability.key) }}：{{ ability.state === 'SUPPORTED' ? '支持' : ability.state === 'UNSUPPORTED' ? '不支持' : ability.state === 'UNDISCLOSED' ? '未披露' : '未核实' }}<span v-if="ability.description">（{{ ability.description }}）</span></p><span v-if="!model.abilities.length" class="unknown">待补齐</span></td>
            <td class="price-cell" :title="model.load_error || '点击编辑官方价格与计费项'" @click="open(model)"><div v-for="group in modelPriceGroups(model.price_items)" :key="group.key" class="price-group"><!-- 原型是一档位一行：「&lt;200k：输入 $1.25 / 输出 $10」。
               之前每个计费项各占一行，24 项就把整列撑爆（2026-12-04 反馈）。 -->
            <p class="spec-line"><span v-if="group.condition" class="price-condition">{{ group.condition }}：</span>{{ group.lines.join(' / ') }}</p><p class="spec-line">{{ group.unit }}</p><p v-for="value in group.dimensions" :key="value" class="spec-line">{{ value }}</p></div><span v-if="!model.price_items.length" class="unknown">{{ model.load_error ? '资料异常' : '未核实' }}</span></td>
            <td><p v-for="fact in model.api_access" :key="fact.key" class="spec-line" :class="{ unknown: fact.disclosure !== 'DISCLOSED' }">{{ fact.label || modelParameterLabel(fact.key) }}：{{ factText(fact) }}</p><span v-if="!model.api_access.length" class="unknown">待补齐</span></td>
            <td><p v-for="fact in model.lifecycle" :key="fact.key" class="spec-line" :class="{ unknown: fact.disclosure !== 'DISCLOSED' }">{{ fact.label || modelParameterLabel(fact.key) }}：{{ factText(fact) }}</p><span v-if="!model.lifecycle.length" class="unknown">待补齐</span></td>
            <!-- 官方来源：统一按「官方来源 1/2/3」编号展示，不出现「模型卡」这类内部叫法。
                 链接来源是 xlsx 的模型卡链接，运营可在详情「补充资料线索」里继续补。 -->
            <td><a v-for="(source, index) in model.sources" :key="source.url" class="source-link" :href="source.url" target="_blank" rel="noopener noreferrer">官方来源{{ index + 1 }}</a><span v-if="!model.sources.length" class="unknown">待补齐</span></td>
            <td><span class="mono">{{ formatDateTime(model.updated_at, '未记录') }}</span></td>
            <td><el-button size="small" :title="model.load_error || '查看并维护模型资料'" @click="open(model)">详情</el-button></td>
          </tr>
          <tr v-if="!loading && !error && !data?.list.length"><td colspan="11" class="empty-row">当前筛选暂无模型</td></tr>
        </tbody></table>
      </div>

      </section>
    </template>
    <StandardModelMaintainDialog v-if="editorOpen" :id="editID" :prefill-task="prefillTask" :initial-panel="editorPanel" @close="editorOpen = false" @saved="load()" @started="reviewRefresh++" />
  </section>

  <CatalogUpdateDialog v-if="updateOpen && canCrawl" @close="updateOpen = false" @started="reviewRefresh++" />

  <!-- 登记货源：零货源模型手工补一条资源（待接入，不等于准入） -->
  <el-dialog v-model="resOpen" :title="`登记货源 · ${resModel?.name || ''}`" width="min(560px, 94vw)">
    <el-alert type="info" :closable="false" show-icon
      title="登记后资源状态为「待接入」，仍需通过测试与准入才可用于报价；已有货源的模型请到供应商侧维护。" />
    <el-alert v-if="resError" :title="resError" type="error" :closable="false" show-icon />
    <el-form label-position="top">
      <el-form-item label="供应商">
        <el-select v-model="resForm.supplier_id" filterable placeholder="选择供应商" style="width: 100%">
          <el-option v-for="item in resSuppliers" :key="item.id" :label="item.name" :value="item.id" />
        </el-select>
      </el-form-item>
      <el-form-item label="接口模型名（供应商侧的调用名）">
        <el-input v-model="resForm.supplier_model_name" maxlength="128" placeholder="例如 deepseek-v3" />
      </el-form-item>
      <el-form-item label="采购系数（相对官方价的折扣）">
        <el-input v-model="resForm.coefficient" inputmode="decimal" placeholder="例如 0.5200" />
      </el-form-item>
      <el-form-item label="部署节点">
        <el-select v-model="resForm.region" style="width: 100%">
          <el-option label="国内" value="CN" /><el-option label="海外" value="OVERSEAS" />
        </el-select>
      </el-form-item>
      <el-form-item label="登记说明（必填，会进操作记录）">
        <el-input v-model="resForm.reason" maxlength="200" placeholder="例如：线下已确认，先补录以便走测试" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="resSaving" @click="resOpen = false">取消</el-button>
      <el-button type="primary" :loading="resSaving" @click="submitManualResource">登记</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
/* Standard-model layout and metrics follow Token-Ops-v0.1.0. */
.standard-library{background:#fff;color:#1c1d1f;--el-color-primary:#315ee8}
.library-heading{display:flex;justify-content:space-between;align-items:center;gap:20px;margin-bottom:16px}
.library-heading h1{font-size:22px;margin:0 0 7px}
.library-heading p{color:#8a9099;font-size:12px;margin:0}
.catalog-toolbar{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin:10px 10px 16px;border-bottom:1px solid #e6e8eb}
.catalog-tabs{min-width:175px}
.catalog-actions{display:flex;align-items:center;flex-wrap:wrap;gap:10px;padding:6px 0}.catalog-actions .el-button+.el-button{margin-left:0}
.records-panel{margin:0 10px 16px}
.catalog-tabs:deep(.el-tabs__header){margin:0}
.catalog-tabs:deep(.el-tabs__item){font-size:13px;height:44px;font-weight:500}
.catalog-tabs:deep(.el-tabs__nav-wrap:after){height:1px}
.catalog-panel{border:1px solid #e6e8eb;background:#fff;border-radius:8px;overflow:hidden}
/* 仅在标准模型列表激活时，用门户剩余高度约束表格滚动区。 */
:global(.app-workspace:has(> .app-main > .standard-library > .standard-model-panel)) {
  display: flex;
  flex-direction: column;
  height: 100dvh;
}
:global(.app-main:has(> .standard-library > .standard-model-panel)) {
  display: flex;
  flex: 1;
  flex-direction: column;
  width: 100%;
}
.standard-library:has(> .standard-model-panel), .standard-model-panel {
  display: flex;
  flex: 1;
  flex-direction: column;
}
.standard-model-panel { min-height: min-content; }
.catalog-toolbar, .standard-model-panel > :not(.official-scroll) { flex: none; }
.catalog-filters{display:flex;align-items:center;gap:8px;flex-wrap:wrap;padding:12px 16px;border-bottom:1px solid #e6e8eb}
.catalog-search{flex:1;min-width:180px;width:220px}
.catalog-filters>.el-button{margin:0}
.options-hint{margin:0;padding:8px 16px;font-size:12px;color:#8d929a}
.catalog-note{display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;padding:10px 16px;font-size:12px;color:#8d929a}
.official-scroll {
  flex: 1;
  width: 100%;
  min-height: 180px;
  overflow: auto;
  overscroll-behavior-x: contain;
  /* 避免表格行数撑大外层布局。 */
  contain: size;
}
.official-scroll::-webkit-scrollbar { width: 10px; height: 10px; }
.official-scroll::-webkit-scrollbar-track, .official-scroll::-webkit-scrollbar-corner { background: #f1f4f7; }
.official-scroll::-webkit-scrollbar-thumb { background: #8b98a8; border-radius: 5px; }
.official-table{width:100%;min-width:1150px;border-collapse:separate;border-spacing:0;table-layout:fixed;font-size:12px;line-height:1.5;font-variant-numeric:tabular-nums}
.official-table th,.official-table td{padding:12px;text-align:left;vertical-align:top;border-bottom:1px solid #eceef1;overflow-wrap:anywhere;white-space:normal}
.official-table th{position:sticky;top:0;z-index:2;background:#edf3f3;color:#536a70;font-size:12px;font-weight:500}
.official-table th:first-child{width:12%}
.official-table th:nth-child(5){width:15%}
.official-table th:nth-last-child(2){width:13%}
.official-table th:last-child{width:76px}
.official-table th:first-child,.official-table td:first-child{position:sticky;left:0;border-right:1px solid #eceef1}
.official-table th:first-child{z-index:3}
.official-table td:first-child{z-index:1}
.official-table td{background:white}
.official-table tbody tr:nth-child(even) td{background:#f8fafb}
.official-table tbody tr:hover td{background:#f4f7fa}
.official-table strong{display:block;font-size:13px;font-weight:700}
.official-table code{display:block;margin:5px 0;font-size:11px;color:#617a82;word-break:break-word}
.spec-line{margin:3px 0;line-height:1.5;white-space:pre-line}
/* 官方来源：原型是「官方来源 N」，点开即官方模型卡页面。 */
.source-link{display:block;color:#2f6fdd;text-decoration:none;line-height:1.6}
.source-link:hover{text-decoration:underline}
.model-id{margin:2px 0 0;color:#8b9299;font-size:12px}
.unknown,.price-condition{color:#8b9299}
.price-group+.price-group{margin-top:10px}
.official-table td.empty-row{text-align:center;padding:40px 20px;color:#8b9098}
.load-error-tag{margin-left:6px;vertical-align:middle;cursor:help}
.catalog-pagination{display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap;padding:10px 16px;font-size:12px;color:#91969f}
.catalog-pagination :deep(.el-pagination){font-weight:400}
:deep(.el-button--primary){--el-button-bg-color:#315ee8;--el-button-border-color:#315ee8}
@media(max-width:900px){.official-table{min-width:1100px}
}
@media(max-width:700px){.library-heading{align-items:flex-start;flex-wrap:wrap}
.catalog-search{flex-basis:100%}
.catalog-note{align-items:flex-start}
.catalog-filters:deep(.catalog-select){width:158px}
}

.price-cell { cursor: pointer; }

.price-cell:hover { background: #f5f9ff; }

.model-type{display:inline-block;font-size:10px;line-height:18px;background:#f0f1f4;border-radius:5px;padding:2px 6px;color:#727985;margin-bottom:4px}

.standard-library :deep(.el-button){border-radius:6px;font-weight:400}

.official-table :deep(.el-button),.catalog-filters>.el-button{height:28px;padding:4px 9px;font-size:12px}

.catalog-search :deep(.el-input__wrapper){min-height:34px;font-size:12px}
</style>
