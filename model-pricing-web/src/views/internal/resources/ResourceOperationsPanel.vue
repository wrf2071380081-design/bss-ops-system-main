<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { resourceOperationsApi } from "../../../api/resourceOperations";
import { completeResourceAccess } from "../../../api/resourceAccess";
import { canAdmitResource, canBindFormalConfig, type FormalConfigOption } from "../../../api/resourceOperations.contract";
import { resourceRegionLabels } from "../../../api/resources.contract";
import type { ResourceRow } from "../../../api/resources.types";
import type { ResourceWorkflowActions } from "../../../api/resourceWorkflow.contract";

const props = defineProps<{ resource: ResourceRow; variant?: "card" | "plain" }>();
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

// ---- 原型「接口配置」：接口模型 ID / Base URL / API Key 三个字段 + 一次「完成当前模型技术登记」----
// 一个按钮内部依次完成「建或复用正式配置 → 关联 → 挂测试证据（尽力而为）→ 登记接入」，
// 四步各自留审计；测试不是前置条件（申报阶段已跑过，这里只是把结果挂上）。
const accessForm = reactive({ base_url: "", api_key: "" });
/**
 * 供方准入来源（只读）。数据由后端从「资源 → 最新申报行 → 准入配置组」取；
 * 前端不做任何推导，也不与生产配置互相回填——两类对象按 12 §121 不得混用。
 */
const accessConfig = ref<{ interface_model_id: string; base_url: string; key_set: boolean; protocols: { id: string; path: string }[] }>({
  interface_model_id: "", base_url: "", key_set: false, protocols: [],
});
async function loadAccessConfig() {
  try {
    const result = await resourceOperationsApi.accessConfig(props.resource.id);
    if (active) accessConfig.value = result;
  } catch {
    // 取不到就显示「未记录」，不影响下段填写。
    if (active) accessConfig.value = { interface_model_id: "", base_url: "", key_set: false, protocols: [] };
  }
}
/** 准入 Key 由供应商维护，内部只确认「已设置」，不提供明文或复制明文。 */
function copyAccessKeyHint() { ElMessage.info("准入 Key 由供应商维护，此处只显示是否已设置。"); }
const accessBusy = ref(false), accessError = ref(""), accessDone = ref(false);
// 登记成功后父组件可能还没来得及刷新，这里先记住刚绑定的配置，避免摘要显示「未登记」。
const accessResult = ref<FormalConfigOption>();
const boundConfig = computed(() => accessResult.value ?? configs.value.find(item => item.id === props.resource.formal_config_id));
// 只有该资源的指定技术办理人（服务端下发 can_bind / can_admit）才给可编辑表单，其余账号只读。
const canHandleAccess = computed(() => Boolean(workflow.value?.can_bind || workflow.value?.can_admit));
// 只有"真的已接入 / 真的绑过配置"才给只读摘要。
// 之前还加了一条 `workflow && !canHandleAccess`，结果未接入的模型也被判定成
// "已有有效生产配置"并锁死表单（2026-11-20 反馈：v4.1 / GLM 无法配置）。
// 只读摘要**只**用于「真的已经接入了」的资源。
// 之前还看 formal_config_id：供应商接入模型页传进来的行不带这个字段，
// 却因为别处给了个值而被判定"已有配置"，表单被锁死在只读态（2026-11-20 二次反馈）。
const showAccessSummary = computed(() => Boolean(props.resource.ever_admitted) || accessDone.value);
const showQuickAccess = computed(() => !showAccessSummary.value);
// 该地址已有正式配置时可复用，API Key 可以留空（原型里同一供应商的配置也是复用的）。
// 2026-11-23 业务裁决：每个模型单独配置。不再"看到同 URL 的配置就沿用 Key"——
// 那会让同批其它模型看起来"自动填好了"，实际是复用了别人的凭据。
const reuseConfig = computed(() => undefined);
// 能用「接口配置」一步走完时，分步面板收起；不能时自动展开，避免功能被藏起来。
// 只有当这条配置**确实绑在本资源上**才回填 URL。
// 之前只要"能解析出某个配置"就回填，加上组件复用，就变成"配一个同批全填好"。
watch(boundConfig, (config) => {
  if (config && props.resource.formal_config_id && config.id === props.resource.formal_config_id && !accessForm.base_url) {
    accessForm.base_url = config.base_url;
  }
}, { immediate: true });

async function copyField(value: string, label: string) {
  if (!value) { ElMessage.info(`${label}尚未填写`); return; }
  try { await navigator.clipboard.writeText(value); ElMessage.success(`${label}已复制`); }
  catch { ElMessage.warning("浏览器未授权剪贴板，请手动选择复制"); }
}
function copyKeyHint() { ElMessage.info("API Key 不回显；需要更换请在下方「正式配置」里修改。"); }

async function completeAccess() {
  if (accessBusy.value) return;
  const baseURL = accessForm.base_url.trim(), apiKey = accessForm.api_key.trim();
  accessError.value = "";
  if (!baseURL) { accessError.value = "请填写 Base URL。"; return; }
  accessBusy.value = true;
  try {
    const { config } = await completeResourceAccess(props.resource, { baseURL, apiKey });
    accessDone.value = true;
    accessResult.value = config;
    accessForm.api_key = "";
    ElMessage.success("当前模型技术登记已完成");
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
    await resourceOperationsApi.admit(props.resource, { externalConfirmed: externalConfirmed.value, completionNote: completionNote.value, reason: admissionReason.value }, admissionLifecycle.value);
    if (!active) return;
    admissionMessage.value = "资源接入已登记"; externalConfirmed.value = false; completionNote.value = ""; admissionReason.value = ""; admissionLifecycle.value = crypto.randomUUID();
    emit("updated");
  } catch (error) { if (active) admissionError.value = error instanceof Error ? error.message : "资源接入登记失败，请重试。"; }
  finally { if (active) admissionBusy.value = false; }
}

// 配置列表始终加载：既用于「接口配置」预填/复用，也用于已接入资源的只读摘要。
onMounted(() => { void loadWorkflow(); void loadConfigs(); void loadAccessConfig(); });
watch(() => props.resource.revision, () => { void loadWorkflow(); void loadConfigs(); });
watch(() => props.resource.id, () => {
  // 弹窗切换模型时组件是复用的，不会重新挂载——必须手动清空上一个模型填过的
  // Base URL / API Key，否则下一个模型打开就是"已经填好了"（2026-11-23 反复踩）。
  accessForm.base_url = "";
  accessForm.api_key = "";
  accessDone.value = false;
  accessResult.value = undefined;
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
onBeforeUnmount(() => { active = false; configRequest?.abort(); workflowRequest?.abort(); });
</script>

<template>
  <section class="resource-operations" :class="{ 'is-plain': props.variant === 'plain' }">
    <p class="operation-context">{{ resource.supplier_name }} · {{ resource.model_name }} · {{ resourceRegionLabels[resource.region] }}</p>
    <el-alert v-if="props.variant !== 'plain'" type="info" :closable="false" title="服务端将按当前流程节点校验办理人；此页面不指定办理人。" />
    <el-alert v-if="workflowError" type="warning" :closable="false" :title="workflowError"><el-button text :loading="workflowBusy" @click="loadWorkflow">刷新办理信息</el-button></el-alert>
    <!-- 原型「接口配置」：接口模型 ID / Base URL / API Key 三个字段，一次点击完成技术登记 -->
    <section v-if="showQuickAccess" class="operation-card quick-access">
      <!-- 上段：供应商申报配置（只读）。依据 22 §64 / 12 §121，
           内部只展示供方准入来源，不授予修改权限。 -->
      <h3>供应商申报配置</h3>
      <p class="muted">由供应商在申报表单维护，内部只展示、不可修改。</p>
      <el-form label-position="top">
        <el-form-item label="接口模型 ID">
          <el-input :model-value="accessConfig.interface_model_id" readonly placeholder="未记录" aria-label="准入接口模型 ID">
            <template #append><el-button :disabled="!accessConfig.interface_model_id" @click="copyField(accessConfig.interface_model_id, '接口模型 ID')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="Base URL">
          <el-input :model-value="accessConfig.base_url" readonly placeholder="未记录" aria-label="准入 Base URL">
            <template #append><el-button :disabled="!accessConfig.base_url" @click="copyField(accessConfig.base_url, 'Base URL')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="API Key">
          <el-input :model-value="''" readonly :placeholder="accessConfig.key_set ? '已设置（脱敏）' : '未记录'" aria-label="准入 API Key">
            <template #append><el-button :disabled="!accessConfig.key_set" @click="copyAccessKeyHint">复制</el-button></template>
          </el-input>
        </el-form-item>
      </el-form>
      <h4 class="access-path-title">接口协议与路径</h4>
      <p v-if="!accessConfig.protocols.length" class="muted">未记录</p>
      <ul v-else class="access-paths">
        <li v-for="item in accessConfig.protocols" :key="item.id + item.path">{{ item.id }} <code>{{ item.path }}</code></li>
      </ul>

      <!-- 下段：我方生产接入配置（可编辑）。 -->
      <h3 class="access-section-title">我方生产接入配置</h3>
      <el-form label-position="top" @submit.prevent="completeAccess">
        <el-form-item label="接口模型 ID">
          <el-input :model-value="resource.supplier_model_id" readonly aria-label="接口模型 ID">
            <template #append><el-button @click="copyField(resource.supplier_model_id, '接口模型 ID')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="Base URL *">
          <el-input v-model="accessForm.base_url" placeholder="未记录" maxlength="512" aria-label="Base URL">
            <template #append><el-button @click="copyField(accessForm.base_url, 'Base URL')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="API Key *">
          <el-input v-model="accessForm.api_key" type="password" show-password autocomplete="new-password"
            :disabled="Boolean(reuseConfig)"
            :placeholder="accessForm.api_key ? '' : '未记录'"
            maxlength="512" aria-label="API Key">
            <template #append><el-button @click="copyField(accessForm.api_key, 'API Key')">复制</el-button></template>
          </el-input>
        </el-form-item>
      </el-form>
      <h4 class="access-path-title">接口协议与路径</h4>
      <p class="muted">未记录</p>
      <el-alert v-if="accessError" type="error" :closable="false" :title="accessError" />
      <el-button type="primary" :loading="accessBusy" :disabled="accessBusy || !accessForm.base_url.trim()" @click="completeAccess">完成当前模型技术登记</el-button>
    </section>

    <!-- 已登记或非本人办理：同一组字段只读展示 -->
    <section v-else-if="showAccessSummary" class="operation-card">
      <h3>接口配置</h3>
      <p class="muted">
        <template v-if="resource.ever_admitted || accessDone || resource.formal_config_id">当前模型已有有效生产配置。</template>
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
    <div class="advanced-block">
    <section v-if="workflow?.can_refresh_tests" class="operation-card">
      <h3>同步办理测试结果</h3><p class="muted">把申报阶段跑出来的连通、压力结果挂到本资源上；这是可选动作，不挂也能登记接入。</p>
      <el-input v-model="evidenceReason" aria-label="同步测试原因" placeholder="填写同步原因" maxlength="300" :disabled="evidenceBusy" />
      <el-alert v-if="evidenceError" type="error" :closable="false" :title="evidenceError" />
      <el-button :loading="evidenceBusy" :disabled="!evidenceReason.trim()" @click="refreshEvidence">同步测试结果</el-button>
    </section>

    <section v-if="bindable" class="operation-card">
      <header class="config-heading"><h3>正式配置</h3><el-button size="small" @click="openCreateConfig">新建正式配置</el-button></header>
      <p class="muted">正式凭据与供应商申报测试 Key 分开维护；列表只显示安全摘要。</p>
      <el-alert v-if="configError" type="error" :closable="false" :title="configError"><el-button text @click="loadConfigs">重新加载配置</el-button></el-alert>
      <el-table :data="configs" row-key="id" empty-text="暂无正式配置" size="small">
        <el-table-column prop="scope" label="配置名称" min-width="120" />
        <el-table-column prop="base_url" label="服务地址" min-width="220" />
        <el-table-column label="状态 / 版本" min-width="130"><template #default="{ row }"><el-tag :type="row.status === 'ACTIVE' ? 'success' : 'info'">{{ row.status === 'ACTIVE' ? '有效' : '已停用' }}</el-tag><div class="muted">修订 {{ row.revision }}</div></template></el-table-column>
        <el-table-column label="凭据" width="90"><template #default="{ row }">{{ row.has_api_key ? '已设置' : '未设置' }}</template></el-table-column>
        <el-table-column label="操作" width="130"><template #default="{ row }"><el-button link type="primary" :disabled="row.status !== 'ACTIVE'" @click="openEditConfig(row)">修改</el-button><el-button link type="danger" :disabled="row.status !== 'ACTIVE'" @click="disableConfig(row)">停用</el-button></template></el-table-column>
      </el-table>
      <h3>关联正式配置</h3>
      <p class="muted">选择此供应商和区域下已人工确认、包含正式凭据的配置。测试凭据不会写入此关联。</p>
      <el-alert v-if="!loadingConfigs && !eligibleConfigs.length && !configError" type="warning" :closable="false" title="没有可关联的已确认配置，请先由有权限人员维护并确认正式配置。" />
      <el-form label-position="top" @submit.prevent="bindConfig">
        <el-form-item label="正式配置">
          <el-select v-model="selectedConfigID" aria-label="正式配置" placeholder="选择已确认的正式配置" :loading="loadingConfigs" :disabled="loadingConfigs || !eligibleConfigs.length || bindBusy">
            <el-option v-for="config in eligibleConfigs" :key="config.id" :label="`${config.scope} · ${config.base_url} · 修订 ${config.revision}`" :value="config.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="操作原因"><el-input v-model="bindReason" aria-label="操作原因" maxlength="300" show-word-limit :disabled="bindBusy" /></el-form-item>
      </el-form>
      <el-alert v-if="bindMessage" type="success" :closable="false" :title="bindMessage" />
      <el-alert v-if="bindError" type="error" :closable="false" :title="bindError"><el-button text @click="emit('updated')">刷新资源后重试</el-button></el-alert>
      <el-button type="primary" :loading="bindBusy" :disabled="!workflow?.can_bind || loadingConfigs || !eligibleConfigs.length || !selectedConfigID || !bindReason.trim()" @click="bindConfig">关联正式配置</el-button>
    </section>

    <section v-if="admissible" class="operation-card">
      <h3>登记资源接入</h3>
      <p class="muted">正式配置关联后即可登记；测试结果不作为前置条件。页面记录外部实际操作依据，办理资格由服务端核验。</p>
      <el-checkbox v-model="externalConfirmed" :disabled="admissionBusy">已在{{ resourceRegionLabels[resource.region] }} B 端完成该模型实际配置</el-checkbox>
      <el-form label-position="top" @submit.prevent="admit">
        <el-form-item label="完成依据"><el-input v-model="completionNote" aria-label="完成依据" type="textarea" :rows="3" maxlength="500" show-word-limit :disabled="admissionBusy" /></el-form-item>
        <el-form-item label="登记原因"><el-input v-model="admissionReason" aria-label="登记原因" maxlength="300" show-word-limit :disabled="admissionBusy" /></el-form-item>
      </el-form>
      <el-alert v-if="admissionMessage" type="success" :closable="false" :title="admissionMessage" />
      <el-alert v-if="admissionError" type="error" :closable="false" :title="admissionError"><el-button text @click="emit('updated')">刷新资源后重试</el-button></el-alert>
      <el-button type="primary" :loading="admissionBusy" :disabled="!workflow?.can_admit || admissionBusy || !externalConfirmed || !completionNote.trim() || !admissionReason.trim()" @click="admit">登记接入</el-button>
    </section>
    </div>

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

    <el-alert v-if="!showQuickAccess && !showAccessSummary && workflow && !workflow.approved_prices.length" type="info" :closable="false" title="当前账号没有此资源待执行的配置关联、接入或批准改价任务。" />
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
</style>
