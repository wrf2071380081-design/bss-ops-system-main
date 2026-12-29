<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import {
  supplierEntitiesApi,
  type InternalSupplierOnboardResult,
} from "../../../api/supplierEntities";
import { ApiError } from "../../../domain/common";
import {
  PROOF_MAX_COUNT,
  REGISTRATION_COUNTRY_OPTIONS,
  UNIFIED_CREDIT_CODE_RE,
  fileToBase64,
  isDomesticCountry,
  registrationNumberLabel,
  registrationNumberPlaceholder,
  registrationProofLabel,
  validateProofFile,
} from "../../../domain/registrationCountries";
import { subjectConflictsFrom, type SubjectConflict } from "../../../domain/subjectConflict";
import { formatDateTime } from "../../../domain/date";

const props = defineProps<{ modelValue: boolean }>();
const emit = defineEmits<{
  "update:modelValue": [value: boolean];
  created: [result: InternalSupplierOnboardResult];
  duplicate: [payload: { message: string; candidates: SubjectConflict[] }];
}>();

const form = reactive({
  name: "",
  internalRemark: "",
  registrationCountry: "",
  registrationNo: "",
  deploymentNode: "" as "" | "CN" | "OVERSEAS",
  contact: "",
  contactTitle: "",
  phone: "",
  code: "",
  authConfirmed: false,
});

const proofFiles = ref<File[]>([]);
const saving = ref(false);
const sendingOtp = ref(false);
const cooldown = ref(0);
const error = ref("");
const resultDialogOpen = ref(false);
const createdResult = ref<InternalSupplierOnboardResult | null>(null);
let cooldownTimer: number | undefined;

const regNoLabel = computed(() => registrationNumberLabel(form.registrationCountry));
const regNoPlaceholder = computed(() => registrationNumberPlaceholder(form.registrationCountry));
const proofLabel = computed(() => registrationProofLabel(form.registrationCountry));

function reset() {
  Object.assign(form, {
    name: "",
    internalRemark: "",
    registrationCountry: "",
    registrationNo: "",
    deploymentNode: "",
    contact: "",
    contactTitle: "",
    phone: "",
    code: "",
    authConfirmed: false,
  });
  proofFiles.value = [];
  error.value = "";
}

watch(() => props.modelValue, (open) => {
  if (open) reset();
});

onBeforeUnmount(() => window.clearInterval(cooldownTimer));

function startCooldown(seconds: number) {
  cooldown.value = Math.max(1, seconds);
  window.clearInterval(cooldownTimer);
  cooldownTimer = window.setInterval(() => {
    cooldown.value -= 1;
    if (cooldown.value <= 0) window.clearInterval(cooldownTimer);
  }, 1000);
}

function close() {
  if (!saving.value) emit("update:modelValue", false);
}

function onProofSelect(event: Event) {
  const input = event.target as HTMLInputElement;
  const picked = Array.from(input.files || []);
  input.value = "";
  if (!picked.length) return;
  for (const file of picked) {
    const msg = validateProofFile(file);
    if (msg) {
      error.value = msg;
      return;
    }
    if (proofFiles.value.length >= PROOF_MAX_COUNT) {
      error.value = `最多上传 ${PROOF_MAX_COUNT} 份企业证明。`;
      return;
    }
    proofFiles.value.push(file);
  }
  error.value = "";
}

function removeProof(index: number) {
  proofFiles.value.splice(index, 1);
}

async function sendOtp() {
  if (sendingOtp.value || cooldown.value > 0) return;
  const phone = form.phone.trim();
  if (!/^1[3-9]\d{9}$/.test(phone)) {
    error.value = "请输入正确的 11 位供应商联系人手机号。";
    return;
  }
  sendingOtp.value = true;
  error.value = "";
  try {
    const res = await supplierEntitiesApi.sendOnboardOtp(phone);
    if (res.retry_after > 0) startCooldown(res.retry_after);
    ElMessage.success("开户验证码已发送至供应商联系人手机");
  } catch (cause) {
    error.value = cause instanceof ApiError ? cause.message : cause instanceof Error ? cause.message : "验证码发送失败，请重试。";
  } finally {
    sendingOtp.value = false;
  }
}

async function submit() {
  if (saving.value) return;
  error.value = "";
  if (!form.name.trim()) { error.value = "请填写企业名称。"; return; }
  if (!form.registrationCountry) { error.value = "请选择注册国家或地区。"; return; }
  const regNo = form.registrationNo.trim().replace(/\s/g, "").toUpperCase();
  if (!regNo) { error.value = "请填写企业注册编号。"; return; }
  if (isDomesticCountry(form.registrationCountry) && !UNIFIED_CREDIT_CODE_RE.test(regNo)) {
    error.value = "中国大陆企业统一社会信用代码须为 18 位数字或大写字母（不含 I O S V Z）。";
    return;
  }
  form.registrationNo = regNo;
  if (!form.deploymentNode) { error.value = "请选择部署节点（国内 / 海外）。"; return; }
  if (!form.contact.trim()) { error.value = "请填写联系人姓名。"; return; }
  const phone = form.phone.trim();
  if (!/^1[3-9]\d{9}$/.test(phone)) { error.value = "请输入正确的 11 位手机号。"; return; }
  if (!form.code.trim()) { error.value = "请输入验证码。"; return; }
  if (proofFiles.value.length === 0) { error.value = "请至少上传一份企业证明。"; return; }
  if (!form.authConfirmed) { error.value = "请先勾选确认已获得供应商授权。"; return; }

  saving.value = true;
  try {
    const proofs = await Promise.all(
      proofFiles.value.map(async (file) => ({
        file_name: file.name,
        content_base64: await fileToBase64(file),
      })),
    );
    const result = await supplierEntitiesApi.onboard(
      {
        name: form.name.trim(),
        internal_remark: form.internalRemark.trim() || undefined,
        registration_country: form.registrationCountry,
        registration_no: regNo,
        deployment_node: form.deploymentNode,
        contact: form.contact.trim(),
        contact_title: form.contactTitle.trim() || undefined,
        phone,
        code: form.code.trim(),
        proofs,
        auth_confirmed: form.authConfirmed,
      },
      crypto.randomUUID(),
    );
    createdResult.value = result;
    emit("update:modelValue", false);
    resultDialogOpen.value = true;
    emit("created", result);
  } catch (cause) {
    const candidates = subjectConflictsFrom(cause);
    if (candidates.length) {
      const msg = cause instanceof ApiError ? cause.message : "该企业注册编号已存在。";
      emit("duplicate", { message: msg, candidates });
      return;
    }
    error.value = cause instanceof ApiError ? cause.message : cause instanceof Error ? cause.message : "开户失败，请稍后重试。";
  } finally {
    saving.value = false;
  }
}

async function copyInitialPassword() {
  if (!createdResult.value?.initial_password) return;
  try {
    await navigator.clipboard.writeText(createdResult.value.initial_password);
    ElMessage.success("初始密码已复制到剪贴板");
  } catch {
    ElMessage.warning("浏览器禁止自动复制，请手动选中密码复制");
  }
}

function closeResultDialog() {
  resultDialogOpen.value = false;
  createdResult.value = null;
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    title="新增供应商（经授权一并开户）"
    width="min(720px, 95vw)"
    destroy-on-close
    :close-on-click-modal="false"
    :close-on-press-escape="!saving"
    :show-close="!saving"
    @update:model-value="close"
  >
    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false" class="mb-12" />
    <p class="onboard-hint">
      内部新增供应商将同时建立企业档案与供应商门户账号，初始密码仅在开户成功后展示一次。编号在全部供应商中查重（同码异名不可重复开户，同名不同码允许独立开户）。
    </p>

    <el-form label-position="top" :disabled="saving" @submit.prevent="submit">
      <div class="onboard-grid">
        <el-form-item label="企业名称" required>
          <el-input v-model="form.name" maxlength="128" placeholder="请输入企业正式名称" />
        </el-form-item>
        <el-form-item label="内部备注名">
          <el-input v-model="form.internalRemark" maxlength="128" placeholder="选填，仅内部可见与搜索" />
        </el-form-item>

        <el-form-item label="注册国家或地区" required>
          <el-select v-model="form.registrationCountry" filterable placeholder="请选择注册国家或地区" style="width: 100%">
            <el-option
              v-for="item in REGISTRATION_COUNTRY_OPTIONS"
              :key="item.code"
              :value="item.code"
              :label="`${item.label} (${item.code})`"
            />
          </el-select>
        </el-form-item>
        <el-form-item :label="regNoLabel" required>
          <el-input v-model="form.registrationNo" maxlength="64" :placeholder="regNoPlaceholder" />
        </el-form-item>

        <el-form-item label="部署节点" required>
          <el-select v-model="form.deploymentNode" placeholder="请选择（开户后锁定）" style="width: 100%">
            <el-option value="CN" label="国内节点" />
            <el-option value="OVERSEAS" label="海外节点" />
          </el-select>
        </el-form-item>
        <el-form-item label="联系人姓名" required>
          <el-input v-model="form.contact" maxlength="64" placeholder="请输入供应商联系人姓名" />
        </el-form-item>

        <el-form-item label="联系人职务">
          <el-input v-model="form.contactTitle" maxlength="64" placeholder="选填" />
        </el-form-item>
        <el-form-item label="联系人手机号（登录与业务联系）" required>
          <el-input v-model="form.phone" maxlength="32" placeholder="请输入 11 位手机号" />
        </el-form-item>

        <el-form-item label="手机验证码" required class="span-2">
          <div class="otp-row">
            <el-input v-model="form.code" maxlength="6" placeholder="请输入供应商收到的验证码" />
            <el-button :loading="sendingOtp" :disabled="saving || cooldown > 0" @click="sendOtp">
              {{ cooldown > 0 ? `重新获取(${cooldown}s)` : "获取验证码" }}
            </el-button>
          </div>
        </el-form-item>

        <el-form-item :label="`${proofLabel}（至少上传 1 份）`" required class="span-2">
          <input class="proof-input" type="file" multiple accept=".pdf,.png,.jpg,.jpeg,.txt" :disabled="saving" @change="onProofSelect" />
          <ul v-if="proofFiles.length" class="proof-list">
            <li v-for="(file, idx) in proofFiles" :key="`${file.name}-${idx}`">
              <span>{{ file.name }}</span>
              <el-button link type="danger" size="small" :disabled="saving" @click="removeProof(idx)">移除</el-button>
            </li>
          </ul>
          <div class="muted">支持 pdf / png / jpg / jpeg / txt，单份不超过 10 MB。</div>
        </el-form-item>

        <el-form-item class="span-2">
          <el-checkbox v-model="form.authConfirmed">
            已获得供应商授权，确认新增供应商
          </el-checkbox>
          <div class="muted">系统将记录本次授权确认、经办人及确认时间。</div>
        </el-form-item>
      </div>
    </el-form>

    <template #footer>
      <el-button :disabled="saving" @click="close">取消</el-button>
      <el-button type="primary" :loading="saving" @click="submit">新增供应商</el-button>
    </template>
  </el-dialog>

  <!-- 一次性初始密码交付弹窗 -->
  <el-dialog
    v-model="resultDialogOpen"
    title="供应商开户成功 · 一次性交付初始密码"
    width="min(520px, 94vw)"
    :close-on-click-modal="false"
    :close-on-press-escape="false"
    @close="closeResultDialog"
  >
    <el-alert
      title="初始密码仅在本次弹窗展示一次，关闭后系统不再回显，请立即复制并安全交付给供应商联系人。"
      type="warning"
      show-icon
      :closable="false"
      class="mb-12"
    />
    <div v-if="createdResult" class="result-card">
      <div class="result-row"><span>企业名称</span><strong>{{ createdResult.name }}</strong></div>
      <div class="result-row"><span>登录手机号</span><strong class="mono">{{ createdResult.phone }}</strong></div>
      <div class="result-row result-row--pwd">
        <span>初始密码</span>
        <div class="pwd-box">
          <strong class="mono">{{ createdResult.initial_password }}</strong>
          <el-button size="small" type="primary" plain @click="copyInitialPassword">复制密码</el-button>
        </div>
      </div>
      <div class="result-row"><span>首次登录要求</span><span>首次登录必须修改密码</span></div>
      <div class="result-row"><span>经办人与确认时间</span><span>{{ createdResult.auth_operator_name || createdResult.auth_operator_id }} · {{ formatDateTime(createdResult.auth_confirmed_at) }}</span></div>
    </div>
    <template #footer>
      <el-button type="primary" @click="closeResultDialog">我已妥善记录并关闭</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.mb-12 { margin-bottom: 12px; }
.onboard-hint { margin: 0 0 14px; color: var(--app-text-muted); font-size: 12px; line-height: 1.5; }
.onboard-grid { display: grid; grid-template-columns: 1fr 1fr; column-gap: 16px; }
.onboard-grid .span-2 { grid-column: 1 / -1; }
.otp-row { display: flex; gap: 10px; width: 100%; }
.otp-row .el-input { flex: 1; }
.proof-input { width: 100%; padding: 7px 10px; border: 1px solid var(--app-border); border-radius: 6px; font-size: 12px; }
.proof-list { list-style: none; margin: 8px 0 0; padding: 0; width: 100%; display: grid; gap: 6px; }
.proof-list li { display: flex; justify-content: space-between; align-items: center; padding: 5px 10px; border: 1px solid var(--app-border); border-radius: 6px; font-size: 12px; }
.muted { color: #8a9099; font-size: 12px; margin-top: 4px; }
.mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; }
.result-card { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface-muted); }
.result-row { display: flex; justify-content: space-between; align-items: center; gap: 12px; font-size: 13px; }
.result-row > span:first-child { color: var(--app-text-muted); flex-shrink: 0; }
.pwd-box { display: flex; align-items: center; gap: 10px; }
@media (max-width: 700px) { .onboard-grid { grid-template-columns: 1fr; } }
</style>
