<script setup lang="ts">
import { reactive, ref, watch } from "vue";
import SubjectRegistrationFields from "../subjects/SubjectRegistrationFields.vue";
import { buildSupplierEntitySave, type SupplierEntityDTO, type SupplierEntityForm } from "../../../api/supplierEntities.contract";

const props = withDefaults(defineProps<{
  modelValue: boolean;
  profile?: SupplierEntityDTO;
  aliasesSupported?: boolean;
  saving?: boolean;
  reloading?: boolean;
  reloadKey?: number;
  conflict?: boolean;
  error?: string;
}>(), { profile: undefined, saving: false, reloading: false, reloadKey: 0, conflict: false, error: "" });

const emit = defineEmits<{
  "update:modelValue": [value: boolean];
  save: [form: SupplierEntityForm, reason: string];
  reload: [];
}>();

const emptyForm = (): SupplierEntityForm => ({
  registration_country: "",
  name: "", subject_attribute: "", region: "CN", registration_no: "", contact: "", phone: "", tax_rate_percent: "", remark: "", internal_remark: "",
  contact_title: "", contact_email: "", default_settlement: "", default_payment: "", invoice_preference: "",
  min_consumption: "", data_training_policy: "", log_retention_policy: "", default_sla: "",
});
const form = reactive<SupplierEntityForm>(emptyForm());
const reason = ref("");
const validationError = ref("");

function reset() {
  Object.assign(form, props.profile ? {
    name: props.profile.name,
    registration_country: props.profile.registration_country || "",
    subject_attribute: props.profile.subject_attribute,
    region: props.profile.region,
    registration_no: props.profile.registration_no,
    contact: props.profile.contact,
    phone: props.profile.phone,
    tax_rate_percent: "",
    remark: props.profile.remark,
    internal_remark: props.profile.internal_remark ?? "",
    contact_title: props.profile.contact_title ?? "",
    contact_email: props.profile.contact_email ?? "",
    default_settlement: props.profile.default_settlement ?? "",
    default_payment: props.profile.default_payment ?? "",
    invoice_preference: props.profile.invoice_preference ?? "",
    min_consumption: props.profile.min_consumption ?? "",
    data_training_policy: props.profile.data_training_policy ?? "",
    log_retention_policy: props.profile.log_retention_policy ?? "",
    default_sla: props.profile.default_sla ?? "",
  } : emptyForm());
  reason.value = "";
  validationError.value = "";
}

watch(() => props.modelValue, open => { if (open) reset(); });
watch(() => props.reloadKey, (value, previous) => { if (props.modelValue && value !== previous) reset(); });
function close() { if (!props.saving && !props.reloading) emit("update:modelValue", false); }
function submit() {
  if (props.saving || props.reloading || props.conflict) return;
  validationError.value = "";
  if (!props.profile) return;
  try {
    buildSupplierEntitySave(form, reason.value, props.profile.revision);
    emit("save", { ...form }, reason.value);
  } catch (value) { validationError.value = value instanceof Error ? value.message : "请检查主体资料。"; }
}
</script>

<template>
  <el-dialog :model-value="modelValue" title="维护供应商主体" width="min(760px, 94vw)" destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving && !reloading" :show-close="!saving && !reloading" @update:model-value="close">
    <el-alert v-if="validationError" :title="validationError" type="error" show-icon :closable="false" />
    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false">
      <template v-if="conflict && profile">
        <p>服务器资料已变化。为避免覆盖其他人的更新，请先载入最新资料，再检查并重新填写本次修改。</p>
        <el-button text :loading="reloading" :disabled="saving" @click="emit('reload')">载入最新资料</el-button>
      </template>
    </el-alert>
    <el-form v-if="profile" label-position="top" class="supplier-entity-form" :disabled="saving || reloading" @submit.prevent="submit">
      <div class="entity-form-grid">
        <el-form-item label="供应商名称" required><el-input v-model="form.name" maxlength="128" /></el-form-item>
        <el-form-item label="内部备注名"><el-input v-model="form.internal_remark" maxlength="128" clearable placeholder="选填，仅内部查找与区分使用，门户不可见，可清空" /></el-form-item>
        <el-form-item label="统一社会信用代码"><el-input v-model="form.registration_no" maxlength="64" /></el-form-item>
        <el-form-item label="联系人（仅只读查看）"><el-input :model-value="form.contact || '未填写'" disabled /></el-form-item>
        <el-form-item label="联系人职务（仅只读查看）"><el-input :model-value="form.contact_title || '未填写'" disabled /></el-form-item>
        <el-form-item label="联系人邮箱（仅只读查看）"><el-input :model-value="form.contact_email || '未绑定'" disabled /></el-form-item>
        <el-form-item label="联系电话（仅只读查看）"><el-input :model-value="form.phone || '未绑定'" disabled /></el-form-item>
        <SubjectRegistrationFields v-model="form.registration_country" :deployment-node="profile.deployment_node || ''" />
        <el-form-item label="备注" class="span-2"><el-input v-model="form.remark" type="textarea" :rows="2" maxlength="500" placeholder="选填，例如合作背景或特殊约定" /></el-form-item>
      </div>

      <h3 class="entity-form-section">主体默认商务与合规条款</h3>
      <p class="entity-form-hint">以下条款均可留空；示例文案只是提示，不会写入档案。</p>
      <div class="entity-form-grid">
        <el-form-item label="默认账期"><el-input v-model="form.default_settlement" maxlength="128" placeholder="预付 / 月结 / T+30" /></el-form-item>
        <el-form-item label="默认付款方式"><el-input v-model="form.default_payment" maxlength="128" placeholder="银行转账 / 在线支付 / 其他" /></el-form-item>
        <el-form-item label="发票偏好"><el-input v-model="form.invoice_preference" maxlength="128" placeholder="专用发票 / 普通发票 / 其他" /></el-form-item>
        <el-form-item label="最低消费"><el-input v-model="form.min_consumption" maxlength="128" placeholder="无 / 金额 + 币种 + 周期" /></el-form-item>
        <el-form-item label="数据训练政策"><el-input v-model="form.data_training_policy" maxlength="128" placeholder="不用于训练 / 经授权使用 / 按协议约定" /></el-form-item>
        <el-form-item label="日志留存与删除策略"><el-input v-model="form.log_retention_policy" maxlength="128" placeholder="不留存 / 留存 X 天 / 按协议删除" /></el-form-item>
        <el-form-item label="默认 SLA"><el-input v-model="form.default_sla" maxlength="128" placeholder="99.9% / 按合同约定" /></el-form-item>
      </div>

      <div class="entity-form-grid">
        <el-form-item label="操作说明" required class="span-2"><el-input v-model="reason" maxlength="500" placeholder="说明资料调整原因" /></el-form-item>
      </div>
    </el-form>

    <template #footer>
      <el-button :disabled="saving || reloading" @click="close">取消</el-button>
      <el-button type="primary" :loading="saving" :disabled="saving || reloading || conflict" @click="submit">保存</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.entity-form-grid{display:grid;grid-template-columns:1fr 1fr;column-gap:18px}.entity-form-grid :deep(.el-select){width:100%}
.entity-form-grid .span-2{grid-column:1 / -1}
.entity-form-section{margin:6px 0 4px;font-size:14px;font-weight:500}
.entity-form-hint{margin:0 0 10px;color:var(--app-text-muted);font-size:12px}
@media(max-width:700px){.entity-form-grid{grid-template-columns:1fr}}
</style>
