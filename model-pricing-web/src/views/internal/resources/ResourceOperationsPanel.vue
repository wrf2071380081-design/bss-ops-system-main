<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { resourceOperationsApi } from "../../../api/resourceOperations";
import { canCompleteAccess } from "../../../api/resourceAccess";
import { resourceAccessLinesApi, type AccessLine } from "../../../api/resourceAccessLines";
import { canAdmitResource, canBindFormalConfig, type FormalConfigOption } from "../../../api/resourceOperations.contract";
import { resourceRegionLabels } from "../../../api/resources.contract";
import type { ResourceRow } from "../../../api/resources.types";
import type { ResourceWorkflowActions } from "../../../api/resourceWorkflow.contract";
import { copyText } from "../../../utils/clipboard";

const props = defineProps<{ resource: ResourceRow; variant?: "card" | "plain"; approvedPriceOnly?: boolean }>();
const emit = defineEmits<{ updated: [] }>();
const configs = ref<FormalConfigOption[]>([]), selectedConfigID = ref(""), loadingConfigs = ref(false), configError = ref("");
const bindReason = ref(""), bindBusy = ref(false), bindMessage = ref(""), bindError = ref("");
const externalConfirmed = ref(false), completionNote = ref(""), admissionReason = ref(""), admissionBusy = ref(false), admissionMessage = ref(""), admissionError = ref("");
const bindLifecycle = ref(crypto.randomUUID()), admissionLifecycle = ref(crypto.randomUUID());
const configDialogOpen = ref(false), configBusy = ref(false);
const editingConfig = ref<FormalConfigOption>();
const configLifecycle = ref(crypto.randomUUID());
const configForm = reactive({ scope: "", base_url: "", api_key: "", reason: "", externalConfirmed: false });
const workflow = ref<ResourceWorkflowActions>(), workflowError = ref(''), workflowBusy = ref(false);
const priceForm=reactive({source:'',confirmed:false,note:'',reason:''}), priceBusy=ref(false), priceError=ref(''), priceLifecycle=ref(crypto.randomUUID());
const evidenceReason=ref(''), evidenceBusy=ref(false), evidenceError=ref(''), evidenceLifecycle=ref(crypto.randomUUID());
async function refreshEvidence(){
 if(evidenceBusy.value||!workflow.value?.can_refresh_tests)return;
 evidenceBusy.value=true;evidenceError.value='';
 try{await resourceOperationsApi.refreshEvidence(props.resource,evidenceReason.value,evidenceLifecycle.value);if(active){evidenceLifecycle.value=crypto.randomUUID();evidenceReason.value='';ElMessage.success('已同步当前申报行的测试结果');emit('updated');}}
 catch(error){if(active)evidenceError.value=error instanceof Error?error.message:'测试同步失败，请重试。';}
 finally{if(active)evidenceBusy.value=false;}
}
let workflowRequest: AbortController | undefined;
async function loadWorkflow(){
 workflowRequest?.abort();const request=workflowRequest=new AbortController();workflowBusy.value=true;workflowError.value='';workflow.value=undefined;
 try {const result=await resourceOperationsApi.workflow(props.resource.id,request.signal);if(active&&!request.signal.aborted){workflow.value=result;if(!result.approved_prices.some(p=>p.source_row_id===priceForm.source))priceForm.source=result.approved_prices[0]?.source_row_id||'';}}
 catch(error){if(active&&!request.signal.aborted)workflowError.value=error instanceof Error?error.message:'当前办理信息不可用。';}
 finally{if(active&&!request.signal.aborted)workflowBusy.value=false;}
}
async function applyPrice(){
 if(priceBusy.value)return;
 const source=workflow.value?.approved_prices.find(p=>p.source_row_id===priceForm.source);if(!source){priceError.value='请刷新并选择已批准、分派给本人的改价申报。';return;}
 priceBusy.value=true;priceError.value='';
 try{await resourceOperationsApi.applyApprovedPrice(props.resource,source,priceForm.confirmed,priceForm.note,priceForm.reason,priceLifecycle.value);if(!active)return;ElMessage.success('批准改价已登记完成');Object.assign(priceForm,{source:'',confirmed:false,note:'',reason:''});priceLifecycle.value=crypto.randomUUID();emit('updated');void loadWorkflow();}
 catch(error){if(active)priceError.value=error instanceof Error?error.message:'改价应用失败，输入已保留。';}
 finally{if(active)priceBusy.value=false;}
}
/** 该资源所属的准入配置组（同组共用一条正式配置；不同组必须各配一次）。 */
const configGroup = ref<{ config_group_id?: string; config_group_name?: string; base_url?: string; has_api_key?: boolean } | null>(null);
const bindable = computed(() => canBindFormalConfig(props.resource));
const admissible = computed(() => canAdmitResource(props.resource));
const sameSupplierActive = computed(() => configs.value.filter(config => config.supplier_id === props.resource.supplier_id && config.region === props.resource.region && config.status === "ACTIVE" && config.has_api_key && config.revision === config.confirmed_revision));
/** 只有**同配置组**的配置可以复用；历史数据没有组信息（空）时按兼容处理。 */
const eligibleConfigs = computed(() => {
  const group = configGroup.value?.config_group_id || "";
  if (!group) return sameSupplierActive.value;
  return sameSupplierActive.value.filter(config => !config.config_group_id || config.config_group_id === group);
});
/** 其他组的配置：仅展示，不能选（不同组必须单独配）。 */
const foreignConfigs = computed(() => {
  const eligible = new Set(eligibleConfigs.value.map(item => item.id));
  return sameSupplierActive.value.filter(item => !eligible.has(item.id));
});
let active = true, configRequest: AbortController | undefined;

const accessLines = ref<AccessLine[]>([]), selectedLineID = ref("");
const accessLinesBusy = ref(false), accessLinesError = ref("");
const selectedLine = computed(() => accessLines.value.find(line => line.id === selectedLineID.value));
let accessLinesRequest: AbortController | undefined;
async function loadAccessLines() {
  accessLinesRequest?.abort();
  const request = accessLinesRequest = new AbortController();
  const id = props.resource.id;
  accessLinesBusy.value = true;
  accessLinesError.value = "";
  try {
    const result = await resourceAccessLinesApi.list(id, request.signal);
    if (request.signal.aborted || !active) return;
    accessLines.value = result.list;
    if (!accessLines.value.some(line => line.id === selectedLineID.value)) {
      selectedLineID.value = workflow.value?.prepared_access_line?.id || "";
    }
  } catch (error) {
    if (!request.signal.aborted && active) {
      accessLinesError.value = error instanceof Error ? error.message : "接入信息加载失败，请重试。";
      accessLines.value = [];
    }
  } finally {
    if (!request.signal.aborted && active) accessLinesBusy.value = false;
  }
}
const accessBusy = ref(false), accessError = ref("");
const accessLifecycle = ref(crypto.randomUUID());
// 父组件重新加载资源前，下一次保存继续使用刚返回的配置及资源修订号。
const accessResult = ref<{ config: FormalConfigOption; revision: string; previousRevision: string }>();
const savedAccess = computed(() => {
  const saved = accessResult.value;
  return saved && [saved.previousRevision, saved.revision].includes(props.resource.revision) ? saved : undefined;
});
const boundConfig = computed(() => savedAccess.value?.config ?? configs.value.find(item =>
  item.id === props.resource.formal_config_id && item.region === props.resource.region));
const showQuickAccess = computed(() => canCompleteAccess(props.resource));
const showAccessSummary = computed(() => !showQuickAccess.value && Boolean(props.resource.ever_admitted || props.resource.formal_config_id));
watch(workflow, value => {
  if (!selectedLineID.value && value?.prepared_access_line) selectedLineID.value = value.prepared_access_line.id;
});

async function copyField(value: string, label: string) {
  if (!value) { ElMessage.info(`${label}尚未填写`); return; }
  try { await copyText(value); ElMessage.success(`${label}已复制`); }
  catch { ElMessage.warning("复制失败，请手动选择复制"); }
}
function copyKeyHint() { ElMessage.info("API Key 不回显；需要更换请在下方「正式配置」里修改。"); }

async function completeAccess() {
  const line = selectedLine.value;
  if (accessBusy.value || !line?.internal_connectivity_passed || !line.key_set) return;
  accessError.value = "";
  accessBusy.value = true;
  try {
    if (!line.has_stress_report) {
      try {
        await ElMessageBox.confirm(
          h("span", { class: "access-stress-warning" }, "这条线路的当前配置暂无压测记录。是否继续完成当前模型登记？"),
          "完成当前模型登记",
          { confirmButtonText: "继续登记", cancelButtonText: "取消" },
        );
      } catch { return; }
    }
    if (!active) return;
    const saved = savedAccess.value;
    const resource = saved ? { ...props.resource, revision: saved.revision,
      formal_config_id: saved.config.id, formal_config_revision: saved.config.revision } : props.resource;
    const { config, revision } = await resourceOperationsApi.prepareAccessLine(
      resource, line, configGroup.value?.config_group_id, accessLifecycle.value,
    );
    if (!active) return;
    accessResult.value = { config, revision, previousRevision: props.resource.revision };
    accessLifecycle.value = crypto.randomUUID();
    ElMessage.success("当前模型登记已完成");
    emit("updated");
  } catch (error) {
    accessError.value = error instanceof Error ? error.message : "接入失败，请重试。";
  } finally {
    if (active) accessBusy.value = false;
  }
}

async function loadConfigs() {
  configRequest?.abort(); const request = configRequest = new AbortController();
  loadingConfigs.value = true; configError.value = "";
  try {
    const result = await resourceOperationsApi.formalConfigs(props.resource.supplier_id, props.resource.region, request.signal);
    if (!active || request.signal.aborted) return;
    configs.value = result;
    if (!eligibleConfigs.value.some(config => config.id === selectedConfigID.value)) selectedConfigID.value = eligibleConfigs.value[0]?.id || "";
  } catch (error) {
    if (active && !request.signal.aborted) { configs.value = []; selectedConfigID.value = ""; configError.value = error instanceof Error ? error.message : "正式配置暂时无法加载。"; }
  } finally { if (active && !request.signal.aborted) loadingConfigs.value = false; }
}

async function bindConfig() {
  if (bindBusy.value) return;
  if (!workflow.value?.can_bind) {bindError.value='当前没有可办理的配置绑定任务，请刷新办理信息。';return;}
  const config = eligibleConfigs.value.find(item => item.id === selectedConfigID.value);
  if (!config) { bindError.value = "请选择同一供应商和区域中已核验的正式配置。"; return; }
  bindBusy.value = true; bindError.value = ""; bindMessage.value = "";
  try {
    await resourceOperationsApi.bindFormalConfig(props.resource, config, bindReason.value, bindLifecycle.value);
    if (!active) return;
    bindMessage.value = "正式配置已关联"; bindReason.value = ""; bindLifecycle.value = crypto.randomUUID();
    emit("updated");
  } catch (error) { if (active) bindError.value = error instanceof Error ? error.message : "配置关联失败，请重试。"; }
  finally { if (active) bindBusy.value = false; }
}

function openCreateConfig() {
  editingConfig.value = undefined;
  Object.assign(configForm, { scope: "", base_url: "", api_key: "", reason: "", externalConfirmed: false });
  configLifecycle.value = crypto.randomUUID();
  configError.value = "";
  configDialogOpen.value = true;
}
function openEditConfig(config: FormalConfigOption) {
  editingConfig.value = config;
  Object.assign(configForm, { scope: config.scope, base_url: config.base_url, api_key: "", reason: "", externalConfirmed: false });
  configLifecycle.value = crypto.randomUUID();
  configError.value = "";
  configDialogOpen.value = true;
}
async function saveFormalConfig() {
  if (configBusy.value) return;
  const scope = configForm.scope.trim(), baseURL = configForm.base_url.trim(), key = configForm.api_key.trim(), reason = configForm.reason.trim();
  if (!scope || !baseURL || !reason || !configForm.externalConfirmed || (!editingConfig.value && !key)) {
    configError.value = "请填写配置名称、URL、原因，并确认已完成外部平台操作；新建时还需填写 API Key。";
    return;
  }
  try {
    const url = new URL(baseURL);
    if (url.protocol !== "http:" && url.protocol !== "https:") throw new Error("invalid URL scheme");
  } catch { configError.value = "请输入有效的 HTTP 或 HTTPS 地址。"; return; }
  configBusy.value = true;
  configError.value = "";
  try {
    // 配置必须跟着**资源的部署区域**走，不是供应商主体区域：
    // 同一供应商可能同时有国内/海外资源，按主体建会让绑定校验永远对不上。
    const input = { scope, base_url: baseURL, api_key: key, reason, region: props.resource.region, config_group_id: configGroup.value?.config_group_id };
    const saved = editingConfig.value
      ? await resourceOperationsApi.updateFormalConfig(props.resource.supplier_id, editingConfig.value, input, configLifecycle.value)
      : await resourceOperationsApi.createFormalConfig(props.resource.supplier_id, input, configLifecycle.value);
    if (!active) return;
    selectedConfigID.value = saved.id;
    configDialogOpen.value = false;
    configForm.api_key = "";
    const created = !editingConfig.value;
    ElMessage.success(created ? "正式配置已创建" : "正式配置已更新");
    await loadConfigs();
    // 一步到位：新建后如果当前模型正在等配置，直接自动关联，
    // 不再让办理人"建完→再选中→再点关联"三下（2026-11-18 反馈）。
    if (created && workflow.value?.can_bind && saved.id) {
      selectedConfigID.value = saved.id;
      if (!bindReason.value.trim()) bindReason.value = "新建正式配置后自动关联";
      await bindConfig();
    }
  } catch (error) { if (active) configError.value = error instanceof Error ? error.message : "正式配置保存失败，请重试。"; }
  finally { if (active) configBusy.value = false; }
}
async function disableConfig(config: FormalConfigOption) {
  try {
    const { value } = await ElMessageBox.prompt("停用后不能再绑定新资源；已被资源引用时服务端会拒绝停用。", "停用正式配置", { inputPlaceholder: "操作原因", inputValidator: value => Boolean(value?.trim()) || "请填写停用原因", confirmButtonText: "确认停用", cancelButtonText: "取消", type: "warning" });
    await resourceOperationsApi.disableFormalConfig(props.resource.supplier_id, config, value, crypto.randomUUID());
    ElMessage.success("正式配置已停用");
    await loadConfigs();
  } catch (error) {
    if (error === "cancel" || error === "close") return;
    configError.value = error instanceof Error ? error.message : "正式配置停用失败，请重试。";
  }
}

async function admit() {
  if (admissionBusy.value) return;
  if (!workflow.value?.can_admit) {admissionError.value='当前没有可办理的接入任务，请刷新办理信息。';return;}
  admissionBusy.value = true; admissionError.value = ""; admissionMessage.value = "";
  try {
    const result = await resourceOperationsApi.admit(props.resource, { externalConfirmed: externalConfirmed.value, completionNote: completionNote.value, reason: admissionReason.value }, admissionLifecycle.value);
    if (!active) return;
    admissionMessage.value = result.state === "PENDING_BUSINESS" ? "待商务办理，完成后自动接入。" : "资源接入已登记";
    externalConfirmed.value = false; completionNote.value = ""; admissionReason.value = ""; admissionLifecycle.value = crypto.randomUUID();
    emit("updated");
  } catch (error) { if (active) admissionError.value = error instanceof Error ? error.message : "资源接入登记失败，请重试。"; }
  finally { if (active) admissionBusy.value = false; }
}

// 配置列表始终加载：既用于「接口配置」预填/复用，也用于已接入资源的只读摘要。
function reloadOperations() {
  void loadWorkflow();
  if (!props.approvedPriceOnly) void loadConfigs();
}
onMounted(reloadOperations);
watch(() => props.resource.revision, reloadOperations);
watch(() => props.resource.id, () => {
  if (props.approvedPriceOnly) return;
  accessLinesRequest?.abort();
  accessLines.value = [];
  selectedLineID.value = "";
  if (showQuickAccess.value) void loadAccessLines();
  accessResult.value = undefined;
  accessLifecycle.value = crypto.randomUUID();
  accessError.value = "";
  void loadConfigGroup();
  void loadConfigs();
}, { immediate: true });
async function loadConfigGroup() {
  const id = props.resource.id;
  try {
    const group = await resourceOperationsApi.configGroup(id);
    if (active && props.resource.id === id) configGroup.value = group;
  } catch { if (active) configGroup.value = null; }
}
onBeforeUnmount(() => { active = false; configRequest?.abort(); workflowRequest?.abort(); accessLinesRequest?.abort(); });
</script>

<template>
  <section class="resource-operations" :class="{ 'is-plain': props.variant === 'plain' }">
    <p v-if="!approvedPriceOnly" class="operation-context">{{ resource.supplier_name }} · {{ resource.model_name }} · {{ resourceRegionLabels[resource.region] }}</p>
    <el-alert v-if="props.variant !== 'plain'" type="info" :closable="false" title="服务端将按当前流程节点校验办理人；此页面不指定办理人。" />
    <el-alert v-if="workflowError" type="warning" :closable="false" :title="workflowError"><el-button text :loading="workflowBusy" @click="loadWorkflow">刷新办理信息</el-button></el-alert>
    <section v-if="!approvedPriceOnly && showQuickAccess" class="operation-card quick-access">
      <h3>生产接入线路</h3>
      <el-form label-position="top" :disabled="accessBusy" @submit.prevent>
        <el-form-item label="接入信息">
          <el-select v-model="selectedLineID" :loading="accessLinesBusy" placeholder="请选择已录入的线路" aria-label="接入信息">
            <el-option v-for="line in accessLines" :key="line.id" :label="line.name" :value="line.id" />
          </el-select>
        </el-form-item>
      </el-form>
      <el-alert v-if="accessLinesError" type="error" :closable="false" :title="accessLinesError">
        <el-button text @click="loadAccessLines">重新加载</el-button>
      </el-alert>
      <p v-else-if="!accessLinesBusy && !accessLines.length" class="muted">暂无线路，请先在「接入信息」录入。</p>
      <template v-if="selectedLine">
        <el-descriptions :column="1" border>
          <el-descriptions-item label="接口模型 ID">{{ selectedLine.supplier_model_id }}</el-descriptions-item>
          <el-descriptions-item label="Base URL">{{ selectedLine.base_url }}</el-descriptions-item>
          <el-descriptions-item label="API Key">{{ selectedLine.key_set ? '已设置（脱敏）' : '未设置' }}</el-descriptions-item>
          <el-descriptions-item v-if="selectedLine.protocols?.length" label="接口协议">
            <ul class="access-paths">
              <li v-for="item in selectedLine.protocols" :key="item.id">{{ item.id }} <code v-if="item.path">{{ item.path }}</code></li>
            </ul>
          </el-descriptions-item>
          <el-descriptions-item label="内部连通性测试">
            <el-tag :type="selectedLine.internal_connectivity_passed ? 'success' : 'danger'">
              {{ selectedLine.internal_connectivity_passed ? '已通过' : '暂无通过记录' }}
            </el-tag>
          </el-descriptions-item>
        </el-descriptions>
        <p v-if="!selectedLine.internal_connectivity_passed" class="access-stress-warning">请先在「接入信息」完成该线路的内部连通性测试。</p>
      </template>
      <el-alert v-if="accessError" type="error" :closable="false" :title="accessError" />
      <el-button type="primary" :loading="accessBusy" :disabled="accessLinesBusy || !selectedLine?.internal_connectivity_passed || !selectedLine?.key_set" @click="completeAccess">完成当前模型登记</el-button>
    </section>

    <!-- 已登记或非本人办理：同一组字段只读展示 -->
    <section v-else-if="!approvedPriceOnly && showAccessSummary" class="operation-card">
      <h3>接口配置</h3>
      <p class="muted">
        <template v-if="resource.ever_admitted || resource.formal_config_id">当前模型已有有效生产配置。</template>
        <template v-else-if="configGroup?.config_group_id">
          当前模型属于「{{ configGroup.config_group_name || '未命名' }}」配置组：同组配置可复用，
          <template v-if="foreignConfigs.length">其他组的 {{ foreignConfigs.length }} 条配置不可直接选用（需为本组单独登记）。</template>
        </template>
        <template v-else>该供应商已有配置时可直接关联；不同通道请新建。</template>
      </p>
      <el-form label-position="top">
        <el-form-item label="接口模型 ID">
          <el-input :model-value="resource.supplier_model_id" readonly aria-label="接口模型 ID">
            <template #append><el-button @click="copyField(resource.supplier_model_id, '接口模型 ID')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="Base URL">
          <el-input :model-value="boundConfig?.base_url || ''" readonly placeholder="未登记正式配置" aria-label="Base URL">
            <template #append><el-button @click="copyField(boundConfig?.base_url || '', 'Base URL')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="API Key">
          <el-input :model-value="boundConfig ? (boundConfig.has_api_key ? '已登记（不回显）' : '未设置') : ''" readonly placeholder="未登记正式配置" aria-label="API Key">
            <template #append><el-button @click="copyKeyHint">复制</el-button></template>
          </el-input>
        </el-form-item>
      </el-form>
    </section>

    <!-- 原型与交接文档里都没有「分步办理/高级」这一层：这几块能力直接平铺，
         不再自造一个折叠入口。 -->
    <!-- 原型接口配置弹窗只有两段配置 + 完成登记；同步测试/配置列表/关联/登记接入
         这四块在 v0.2.3 原型里没有，按产品口径移除。登记接入由「完成当前模型技术登记」内部完成。 -->

    <section v-if="workflow?.approved_prices.length" class="operation-card">
      <h3>供应商批准改价</h3>
      <p class="muted">仅显示已批准并分派给本人的申报行；采购系数由批准内容确定。</p>
      <el-form label-position="top" :disabled="priceBusy" @submit.prevent="applyPrice">
        <el-form-item label="批准改价申报"><el-select v-model="priceForm.source" aria-label="批准改价申报"><el-option v-for="source in workflow.approved_prices" :key="source.source_row_id" :value="source.source_row_id" :label="`申报行 ${source.source_row_id} · 修订 ${source.source_revision} · 采购系数 ${source.coefficient}`" /></el-select></el-form-item>
        <el-checkbox v-model="priceForm.confirmed">已在外部平台完成批准的采购系数调整</el-checkbox>
        <el-form-item label="改价完成依据"><el-input v-model="priceForm.note" aria-label="改价完成依据" type="textarea" maxlength="500" /></el-form-item>
        <el-form-item label="改价登记原因"><el-input v-model="priceForm.reason" aria-label="改价登记原因" maxlength="300" /></el-form-item>
      </el-form>
      <el-alert v-if="priceError" type="error" :closable="false" :title="priceError"><el-button text @click="loadWorkflow();emit('updated')">刷新办理信息与资源</el-button></el-alert>
      <el-button type="primary" :loading="priceBusy" :disabled="!priceForm.source || !priceForm.confirmed || !priceForm.note.trim() || !priceForm.reason.trim()" @click="applyPrice">登记批准改价完成</el-button>
    </section>

    <el-alert v-if="!approvedPriceOnly && !showQuickAccess && !showAccessSummary && workflow && !workflow.approved_prices.length" type="info" :closable="false" title="当前账号没有此资源待执行的配置关联、接入或批准改价任务。" />
  </section>

  <el-dialog v-model="configDialogOpen" append-to-body :title="editingConfig ? '修改正式配置' : '新建正式配置'" width="min(560px, 94vw)" :close-on-click-modal="false">
    <el-alert title="此处提交的是正式环境凭据；测试凭据不会自动复制。页面不会回显已保存的 Key。" type="warning" :closable="false" />
    <el-alert v-if="configError" :title="configError" type="error" :closable="false" />
    <el-form label-position="top" :disabled="configBusy">
      <el-form-item label="配置名称 *"><el-input v-model="configForm.scope" maxlength="255" /></el-form-item>
      <el-form-item label="服务地址 *"><el-input v-model="configForm.base_url" placeholder="https://api.example.com" /></el-form-item>
      <el-form-item :label="editingConfig ? '轮换 API Key（留空保留）' : 'API Key *'">
        <el-input v-model="configForm.api_key" type="password" show-password autocomplete="new-password" />
        <!-- Key 加密存储、永不回显：保存成功后这里必然是空的，不是没保存上。 -->
        <p class="muted" style="margin:6px 0 0;font-size:12px">
          <template v-if="editingConfig">该配置已保存过 Key（出于安全不回显）。留空 = 保留原 Key；要更换直接粘贴新的。</template>
          <template v-else>粘贴 Key 后保存即可；出于安全，保存后不会再显示明文。</template>
        </p>
      </el-form-item>
      <el-form-item label="操作原因 *"><el-input v-model="configForm.reason" type="textarea" :rows="2" maxlength="300" show-word-limit /></el-form-item>
      <el-checkbox v-model="configForm.externalConfirmed">已在外部平台完成对应配置</el-checkbox>
    </el-form>
    <template #footer><el-button :disabled="configBusy" @click="configDialogOpen = false">取消</el-button><el-button type="primary" :loading="configBusy" @click="saveFormalConfig">保存正式配置</el-button></template>
  </el-dialog>
</template>

<style scoped>
.resource-operations{display:grid;gap:18px;color:#1c1d1f;--el-color-primary:#315ee8}.operation-context,.muted{font-size:13px;line-height:1.75;color:#8a9099;margin:0}.operation-card{border:1px solid #e6e8ed;border-radius:8px;padding:18px}.operation-card h3{font-size:16px;margin:0 0 8px}.operation-card .el-form{margin-top:14px}.operation-card .el-select{width:100%}.operation-card .el-alert{margin:10px 0}.operation-card .el-checkbox{margin:10px 0}.operation-card>.el-button{margin-top:6px}
.config-heading{display:flex;align-items:center;justify-content:space-between;gap:12px}.config-heading h3{margin:0}
/* 嵌在「接口配置」弹窗里时不再套一层卡片边框，视觉上就是原型那张表单。 */
.resource-operations.is-plain .operation-card{border:0;border-radius:0;padding:0}
.resource-operations.is-plain .operation-card>.el-button{margin-top:4px}
/* 两段式接口配置：上段只读、下段可编辑，中间用分隔线区分（对齐原型布局） */
.access-paths{margin:0;padding:0;list-style:none;font-size:13px;line-height:1.9;color:#6e747e}
.access-paths code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;color:#30343b}
.quick-access > .el-button{margin-top:16px}
:global(.access-stress-warning){color:var(--el-color-danger)}
</style>
