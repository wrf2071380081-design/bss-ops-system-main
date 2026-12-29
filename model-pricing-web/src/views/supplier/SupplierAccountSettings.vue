<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { ElMessage, type UploadFile } from "element-plus";
import { supplierAccountApi } from "../../api/supplierAccount";
import type {
  SupplierAccountDTO,
  SupplierAccountSecurityDTO,
  SupplierOperationLogDTO,
} from "../../api/supplierAccount.types";
import { ApiError } from "../../domain/common";
import { formatDateTime } from "../../domain/date";
import { registrationLabelOf } from "../../api/supplierAccount.contract";
import { registrationCountryLabel } from "../../domain/registrationCountries";

const activeTab = ref<"profile" | "security" | "logs">("profile");
const account = ref<SupplierAccountDTO | null>(null);
const security = ref<SupplierAccountSecurityDTO | null>(null);
const securityLoading = ref(false);
const securityError = ref("");
const pwdMode = ref<"old" | "otp">("old");
const pwdForm = reactive({ oldPassword: "", code: "", newPassword: "", confirmPassword: "" });
const pwdSaving = ref(false);
const pwdError = ref("");
const resetOtpSending = ref(false);
const resetOtpCooldown = ref(0);
let resetOtpTimer: number | undefined;

function startResetOtpCooldown(seconds: number) {
  resetOtpCooldown.value = Math.max(1, seconds);
  window.clearInterval(resetOtpTimer);
  resetOtpTimer = window.setInterval(() => {
    resetOtpCooldown.value -= 1;
    if (resetOtpCooldown.value <= 0) window.clearInterval(resetOtpTimer);
  }, 1000);
}

onBeforeUnmount(() => {
  window.clearInterval(resetOtpTimer);
  window.clearInterval(rebindOldTimer);
  window.clearInterval(rebindNewTimer);
});

// 更换绑定手机号（0.4.5 需求 2.2：先验证原手机，再验证新手机，两项都通过才换绑）
const rebindOpen = ref(false);
const rebindForm = reactive({ oldCode: "", newPhone: "", newCode: "" });
const rebindSaving = ref(false);
const rebindError = ref("");
const rebindOldSending = ref(false);
const rebindNewSending = ref(false);
const rebindOldCooldown = ref(0);
const rebindNewCooldown = ref(0);
let rebindOldTimer: number | undefined;
let rebindNewTimer: number | undefined;

function openRebindDialog() {
  rebindForm.oldCode = "";
  rebindForm.newPhone = "";
  rebindForm.newCode = "";
  rebindError.value = "";
  rebindOpen.value = true;
}

function startRebindTimer(kind: "old" | "new", seconds: number) {
  const s = Math.max(1, seconds);
  if (kind === "old") {
    rebindOldCooldown.value = s;
    window.clearInterval(rebindOldTimer);
    rebindOldTimer = window.setInterval(() => {
      rebindOldCooldown.value -= 1;
      if (rebindOldCooldown.value <= 0) window.clearInterval(rebindOldTimer);
    }, 1000);
  } else {
    rebindNewCooldown.value = s;
    window.clearInterval(rebindNewTimer);
    rebindNewTimer = window.setInterval(() => {
      rebindNewCooldown.value -= 1;
      if (rebindNewCooldown.value <= 0) window.clearInterval(rebindNewTimer);
    }, 1000);
  }
}

async function sendRebindOldOtp() {
  if (rebindOldSending.value || rebindOldCooldown.value > 0) return;
  rebindOldSending.value = true;
  rebindError.value = "";
  try {
    const res = await supplierAccountApi.sendSecurityOtp({ scene: "verify_identity" });
    if (res.retry_after > 0) startRebindTimer("old", res.retry_after);
    ElMessage.success("验证码已发送至当前绑定手机号");
  } catch (value) {
    rebindError.value = errorMessage(value, "原手机验证码发送失败，请稍后重试。");
  } finally {
    rebindOldSending.value = false;
  }
}

async function sendRebindNewOtp() {
  if (rebindNewSending.value || rebindNewCooldown.value > 0) return;
  const phone = rebindForm.newPhone.trim();
  if (!/^1[3-9]\d{9}$/.test(phone)) {
    rebindError.value = "请输入正确的 11 位新手机号。";
    return;
  }
  if (phone === (security.value?.phone || account.value?.phone || "").trim()) {
    rebindError.value = "新手机号不能与当前绑定手机号相同。";
    return;
  }
  rebindNewSending.value = true;
  rebindError.value = "";
  try {
    const res = await supplierAccountApi.sendSecurityOtp({ scene: "bind_phone", phone });
    if (res.retry_after > 0) startRebindTimer("new", res.retry_after);
    ElMessage.success("验证码已发送至新手机号");
  } catch (value) {
    rebindError.value = errorMessage(value, "新手机验证码发送失败，请稍后重试。");
  } finally {
    rebindNewSending.value = false;
  }
}

async function submitRebindPhone() {
  if (rebindSaving.value) return;
  rebindError.value = "";
  const newPhone = rebindForm.newPhone.trim();
  if (!rebindForm.oldCode.trim()) { rebindError.value = "请输入原绑定手机号的验证码。"; return; }
  if (!/^1[3-9]\d{9}$/.test(newPhone)) { rebindError.value = "请输入正确的 11 位新手机号。"; return; }
  if (!rebindForm.newCode.trim()) { rebindError.value = "请输入新手机号的验证码。"; return; }
  rebindSaving.value = true;
  try {
    await supplierAccountApi.rebindPhone({
      old_code: rebindForm.oldCode.trim(),
      new_phone: newPhone,
      new_code: rebindForm.newCode.trim(),
    });
    rebindOpen.value = false;
    ElMessage.success("手机号换绑成功，后续请使用新手机号登录");
    void loadSecurity();
    void refreshAccount();
    void loadLogs();
  } catch (value) {
    rebindError.value = errorMessage(value, "手机号换绑失败，请检查验证码或新手机号。");
  } finally {
    rebindSaving.value = false;
  }
}

async function sendResetPasswordOtp() {
  if (resetOtpSending.value || resetOtpCooldown.value > 0) return;
  resetOtpSending.value = true;
  pwdError.value = "";
  try {
    const res = await supplierAccountApi.sendSecurityOtp({ scene: "reset_password" });
    if (res.retry_after > 0) startResetOtpCooldown(res.retry_after);
    ElMessage.success("验证码已发送至您当前绑定的手机号");
  } catch (value) {
    pwdError.value = errorMessage(value, "验证码发送失败，请稍后重试。");
  } finally {
    resetOtpSending.value = false;
  }
}
const logs = ref<SupplierOperationLogDTO[]>([]);
const logsTotal = ref(0);
const loading = ref(false);
const logsLoading = ref(false);
const saving = ref(false);
const error = ref("");
const logsError = ref("");
const detail = ref<SupplierOperationLogDTO | null>(null);
/** 已选但还没上传的企业证明文件（支持多份追加，保存账户设置时一并提交）。 */
const pendingFiles = ref<File[]>([]);
const licenseActionBusyId = ref<string>("");

const form = reactive({
  name: "", registrationNo: "", contact: "",
  contactTitle: "", contactEmail: "",
  defaultSettlement: "", defaultPayment: "", invoicePreference: "", minConsumption: "",
  dataTrainingPolicy: "", logRetentionPolicy: "", defaultSla: "",
});

/** 页头副标题：主体名 · 国内/海外主体（原型「澄海智算（演示） · 国内主体」）。 */
const regionLabel = computed(() => (account.value?.region === "OVERSEAS" ? "海外主体" : "国内主体"));

const countryDisplay = computed(() => registrationCountryLabel(account.value?.registrationCountry));
const deploymentNodeDisplay = computed(() => {
  const node = account.value?.deploymentNode;
  if (node === "CN") return "国内节点（已锁定）";
  if (node === "OVERSEAS") return "海外节点（已锁定）";
  return "未记录";
});
const subjectClassificationDisplay = computed(() => {
  const attr = account.value?.subjectAttribute;
  if (attr === "DOMESTIC") return "国内主体";
  if (attr === "OVERSEAS") return "海外主体";
  return regionLabel.value;
});
const settlementCurrencyDisplay = computed(() => account.value?.settlementCurrency || "待核对");
const taxRateDisplay = computed(() => {
  const raw = account.value?.taxRate;
  if (raw === null || raw === undefined || raw === "") return "待核对";
  const num = Number(raw);
  return Number.isFinite(num) ? `${(num * 100).toFixed(num * 100 % 1 === 0 ? 0 : 2)}%` : raw;
});

/** 注册编号的 label 由**已保存**的 region 决定（原型实测如此，见测试用例 B05）。
 * 区域字段本身已按原型从账户设置里去掉，但它的值仍决定这行文案。 */
const registrationLabel = computed(() => registrationLabelOf(account.value?.region || "CN"));

const licenses = computed(() => account.value?.licenses || (account.value?.license ? [account.value.license] : []));

const errorMessage = (value: unknown, fallback = "操作失败，请稍后重试。") =>
  value instanceof ApiError ? value.message : value instanceof Error ? value.message : fallback;

function syncForm(value: SupplierAccountDTO) {
  form.name = value.name;
  form.registrationNo = value.registrationNo;
  form.contact = value.contact;
  form.contactTitle = value.contactTitle ?? "";
  form.contactEmail = value.contactEmail ?? "";
  form.defaultSettlement = value.defaultSettlement ?? "";
  form.defaultPayment = value.defaultPayment ?? "";
  form.invoicePreference = value.invoicePreference ?? "";
  form.minConsumption = value.minConsumption ?? "";
  form.dataTrainingPolicy = value.dataTrainingPolicy ?? "";
  form.logRetentionPolicy = value.logRetentionPolicy ?? "";
  form.defaultSla = value.defaultSla ?? "";
  pendingFiles.value = [];
}

async function loadAccount() {
  loading.value = true;
  error.value = "";
  try {
    const value = await supplierAccountApi.getAccount();
    account.value = value;
    syncForm(value);
  } catch (value) {
    account.value = null;
    error.value = errorMessage(value, "账户资料暂时无法加载。");
  } finally {
    loading.value = false;
  }
}

/**
 * 静默刷新（不打 loading 遮罩）：保存成功后用它回读一次服务端状态。
 *
 * 为什么不直接用 PUT 的响应：PUT 挂了幂等，同一份请求体重复提交时可能拿到上一次的缓存结果，
 * 而「先传企业证明再保存资料」的典型流程恰好是"资料字段没变、只有证明变了"——
 * 这时 PUT 响应里的 license 可能是旧的。回读一次 GET 才是权威值。
 */
async function refreshAccount() {
  try {
    const value = await supplierAccountApi.getAccount();
    account.value = value;
    syncForm(value);
  } catch {
    // 回读失败不影响保存结果，页面保留 PUT 响应里的值。
  }
}

async function loadLogs() {
  logsLoading.value = true;
  logsError.value = "";
  try {
    const page = await supplierAccountApi.listOperationLogs({ page: 1, size: 50 });
    logs.value = page.list;
    logsTotal.value = page.total;
  } catch (value) {
    logs.value = [];
    logsTotal.value = 0;
    logsError.value = errorMessage(value, "操作记录暂时无法加载。");
  } finally {
    logsLoading.value = false;
  }
}

async function loadSecurity() {
  securityLoading.value = true;
  securityError.value = "";
  try {
    security.value = await supplierAccountApi.getSecurity();
  } catch (value) {
    securityError.value = errorMessage(value, "账号安全信息暂时无法加载。");
  } finally {
    securityLoading.value = false;
  }
}

async function submitPasswordChange() {
  if (pwdSaving.value) return;
  pwdError.value = "";
  const isOtpReset = Boolean(security.value?.has_password && pwdMode.value === "otp");
  const needOld = Boolean(security.value?.has_password && !security.value?.must_change_password && !isOtpReset);
  if (isOtpReset && !pwdForm.code.trim()) {
    pwdError.value = "请输入短信验证码。";
    return;
  }
  if (needOld && !pwdForm.oldPassword) {
    pwdError.value = "请输入当前密码。";
    return;
  }
  const pwd = pwdForm.newPassword;
  if (pwd.length < 8 || pwd.length > 64 || !/[A-Za-z]/.test(pwd) || !/\d/.test(pwd)) {
    pwdError.value = "新密码须为 8～64 位，且同时包含字母和数字。";
    return;
  }
  if (pwd !== pwdForm.confirmPassword) {
    pwdError.value = "两次输入的新密码不一致。";
    return;
  }
  pwdSaving.value = true;
  try {
    if (isOtpReset) {
      await supplierAccountApi.resetPasswordByOtp({
        code: pwdForm.code.trim(),
        new_password: pwd,
      });
    } else {
      await supplierAccountApi.changePassword({
        ...(needOld ? { old_password: pwdForm.oldPassword } : {}),
        new_password: pwd,
      });
    }
    pwdForm.oldPassword = "";
    pwdForm.code = "";
    pwdForm.newPassword = "";
    pwdForm.confirmPassword = "";
    ElMessage.success(isOtpReset ? "密码已通过手机验证码重设" : "登录密码已更新");
    void loadSecurity();
    void loadLogs();
  } catch (value) {
    pwdError.value = errorMessage(value, "密码修改失败，请重试。");
  } finally {
    pwdSaving.value = false;
  }
}

function onTabChange(name: string | number) {
  if (name === "security" && !security.value && !securityLoading.value) void loadSecurity();
  if (name === "logs" && !logs.value.length && !logsLoading.value) void loadLogs();
}

function chooseLicense(file: UploadFile) {
  if (file.size && file.size > 10 * 1024 * 1024) {
    ElMessage.error("企业证明不能超过 10 MB。");
    return;
  }
  if (!file.raw) {
    ElMessage.error("无法读取所选文件，请重新选择。");
    return;
  }
  pendingFiles.value.push(file.raw);
  ElMessage.success("已加入待提交列表，点击「保存账户设置」后生效。");
}

function removePendingLicense(index: number) {
  pendingFiles.value.splice(index, 1);
}

async function openLicenseFile(item: { id?: string; name: string }, mode: "view" | "download") {
  if (!item.id || licenseActionBusyId.value) return;
  licenseActionBusyId.value = `${item.id}:${mode}`;
  try {
    const blob = await supplierAccountApi.fetchLicenseFile(item.id, mode === "view");
    const url = URL.createObjectURL(blob);
    if (mode === "view") {
      window.open(url, "_blank", "noopener");
      window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
    } else {
      const a = document.createElement("a");
      a.href = url;
      a.download = item.name || "企业证明";
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
    }
  } catch (value) {
    ElMessage.error(errorMessage(value, mode === "view" ? "查看企业证明失败，请重试。" : "下载企业证明失败，请重试。"));
  } finally {
    licenseActionBusyId.value = "";
  }
}

async function save() {
  if (saving.value || !account.value) return;
  const name = form.name.trim();
  // 原型：清空企业名称保存 → 统一 toast「企业资料必填」。
  if (!name) {
    ElMessage.error("企业资料必填");
    return;
  }
  const contact = form.contact.trim();
  if (!contact) {
    ElMessage.error("请填写联系人姓名");
    return;
  }
  saving.value = true;
  try {
    // 企业证明采用追加制：依次上传待提交的新证明，旧证明保留不替换、不删除。
    const uploadedQueue: File[] = [...pendingFiles.value];
    for (const file of uploadedQueue) {
      await supplierAccountApi.uploadLicense(file, contact);
    }
    pendingFiles.value = [];
    const updated = await supplierAccountApi.updateAccount({
      name,
      registrationNo: form.registrationNo.trim(),
      contact,
      contactTitle: form.contactTitle.trim(),
      contactEmail: account.value.contactEmail ?? "",
      defaultSettlement: form.defaultSettlement.trim(),
      defaultPayment: form.defaultPayment.trim(),
      invoicePreference: form.invoicePreference.trim(),
      minConsumption: form.minConsumption.trim(),
      dataTrainingPolicy: form.dataTrainingPolicy.trim(),
      logRetentionPolicy: form.logRetentionPolicy.trim(),
      defaultSla: form.defaultSla.trim(),
    });
    account.value = updated;
    syncForm(updated);
    ElMessage.success("已保存并留痕");
    // 回读一次拿服务端权威值（含企业证明），见 refreshAccount 注释。
    void refreshAccount();
    void loadLogs();
  } catch (value) {
    ElMessage.error(errorMessage(value, "保存失败，请稍后重试。"));
  } finally {
    saving.value = false;
  }
}

const formatTime = (value?: string) => formatDateTime(value, "—", true);
const payloadText = (value?: Record<string, unknown>) =>
  value && Object.keys(value).length ? JSON.stringify(value, null, 2) : "{}";

onMounted(loadAccount);
</script>

<template>
  <section class="supplier-portal-head">
    <div class="eyebrow">TOKEN OPS / PORTAL</div>
    <h1>供应商报价系统</h1>
    <p>{{ account?.name || "—" }} · {{ regionLabel }}</p>
  </section>

  <el-alert v-if="error" :title="error" type="error" show-icon :closable="false">
    <el-button text @click="loadAccount">重新加载</el-button>
  </el-alert>

  <!-- Tab 与原型对齐：vAccountPage → vTab('account',['账户资料','操作记录']) -->
  <el-tabs v-model="activeTab" class="supplier-tabs" @tab-change="onTabChange">
    <el-tab-pane label="账户资料" name="profile">
      <section v-loading="loading" class="panel account-card">
        <div class="account-card__head"><h2>账户设置</h2></div>

        <div class="account-form">
          <label class="account-field">
            <span class="account-field__label">企业名称 <span class="req-mark">*</span></span>
            <el-input v-model="form.name" maxlength="128" placeholder="请输入企业名称" />
          </label>

          <label class="account-field">
            <span class="account-field__label">{{ registrationLabel }}</span>
            <el-input v-model="form.registrationNo" maxlength="64" placeholder="请输入注册编号" />
          </label>

          <label class="account-field">
            <span class="account-field__label">注册国家或地区</span>
            <el-input :model-value="countryDisplay" disabled />
          </label>

          <label class="account-field">
            <span class="account-field__label">部署节点</span>
            <el-input :model-value="deploymentNodeDisplay" disabled />
          </label>

          <label class="account-field">
            <span class="account-field__label">主体分类</span>
            <el-input :model-value="subjectClassificationDisplay" disabled />
          </label>

          <label class="account-field">
            <span class="account-field__label">默认结算币种 / 税率</span>
            <el-input :model-value="`${settlementCurrencyDisplay} · ${taxRateDisplay}`" disabled />
          </label>

          <label class="account-field">
            <span class="account-field__label">联系人姓名 <span class="req-mark">*</span></span>
            <el-input v-model="form.contact" maxlength="64" placeholder="请输入联系人姓名" />
          </label>

          <label class="account-field">
            <span class="account-field__label">联系人职务</span>
            <el-input v-model="form.contactTitle" maxlength="64" placeholder="选填" />
          </label>

          <label class="account-field">
            <span class="account-field__label">
              绑定手机号
              <el-button link type="primary" size="small" @click="activeTab = 'security'; onTabChange('security')">前往账号安全维护</el-button>
            </span>
            <el-input :model-value="account?.phone || '未绑定'" disabled aria-label="绑定手机号（请在账号安全维护）" />
          </label>

          <label class="account-field">
            <span class="account-field__label">绑定邮箱（通过账号安全维护）</span>
            <el-input :model-value="account?.contactEmail || '未绑定'" disabled aria-label="绑定邮箱（请在账号安全维护）" />
          </label>

          <div class="account-field account-field--license">
            <span class="account-field__label">企业证明（只增不删，新证明按上传时间排在前面）</span>
            <div class="license-row">
              <el-upload
                accept=".pdf,.png,.jpg,.jpeg,.txt"
                multiple
                :auto-upload="false"
                :show-file-list="false"
                :on-change="chooseLicense"
              >
                <el-button size="small">上传文件</el-button>
              </el-upload>
              <span class="muted">支持 pdf / png / jpg / jpeg / txt，单份不超过 10 MB；选好后点击下方「保存账户设置」一起提交。</span>
            </div>

            <div v-if="pendingFiles.length" class="pending-proofs">
              <div class="pending-proofs__title">待提交的新证明（{{ pendingFiles.length }}）</div>
              <ul class="pending-proofs__list">
                <li v-for="(file, idx) in pendingFiles" :key="`${file.name}-${idx}`">
                  <span>{{ file.name }}</span>
                  <el-button link type="danger" size="small" :disabled="saving" @click="removePendingLicense(idx)">移除待提交</el-button>
                </li>
              </ul>
            </div>

            <el-table v-if="licenses.length" :data="licenses" size="small" class="license-table">
              <el-table-column label="文件名" min-width="200" prop="name" />
              <el-table-column label="上传人员" width="130">
                <template #default="{ row }">{{ row.uploadedBy || "—" }}</template>
              </el-table-column>
              <el-table-column label="上传时间" width="170">
                <template #default="{ row }">{{ row.uploadedAt ? formatDateTime(row.uploadedAt) : "—" }}</template>
              </el-table-column>
              <el-table-column label="操作" width="130">
                <template #default="{ row }">
                  <el-button
                    v-if="row.id"
                    link
                    type="primary"
                    size="small"
                    :loading="licenseActionBusyId === `${row.id}:view`"
                    @click="openLicenseFile(row, 'view')"
                  >查看</el-button>
                  <el-button
                    v-if="row.id"
                    link
                    type="primary"
                    size="small"
                    :loading="licenseActionBusyId === `${row.id}:download`"
                    @click="openLicenseFile(row, 'download')"
                  >下载</el-button>
                  <span v-if="!row.id" class="muted">—</span>
                </template>
              </el-table-column>
            </el-table>
            <p v-else class="muted">暂无已上传的企业证明</p>
          </div>
        </div>

        <!-- 主体默认商务与合规条款：原型里是独立一块，全部可选自由文本，
             占位文案只是提示，留空即「未填写」（示例不入库）。 -->
        <div class="account-section">
          <h3 class="account-section__title">主体默认商务与合规条款</h3>
          <div class="account-form account-form--terms">
            <label class="account-field">
              <span class="account-field__label">默认账期</span>
              <el-input v-model="form.defaultSettlement" maxlength="128" placeholder="预付 / 月结 / T+30" />
            </label>
            <label class="account-field">
              <span class="account-field__label">默认付款方式</span>
              <el-input v-model="form.defaultPayment" maxlength="128" placeholder="银行转账 / 在线支付 / 其他" />
            </label>
            <label class="account-field">
              <span class="account-field__label">发票偏好</span>
              <el-input v-model="form.invoicePreference" maxlength="128" placeholder="专用发票 / 普通发票 / 其他" />
            </label>
            <label class="account-field">
              <span class="account-field__label">最低消费</span>
              <el-input v-model="form.minConsumption" maxlength="128" placeholder="无 / 金额 + 币种 + 周期" />
            </label>
            <label class="account-field">
              <span class="account-field__label">数据训练政策</span>
              <el-input v-model="form.dataTrainingPolicy" maxlength="128" placeholder="不用于训练 / 经授权使用 / 按协议约定" />
            </label>
            <label class="account-field">
              <span class="account-field__label">日志留存与删除策略</span>
              <el-input v-model="form.logRetentionPolicy" maxlength="128" placeholder="不留存 / 留存 X 天 / 按协议删除" />
            </label>
            <label class="account-field">
              <span class="account-field__label">默认 SLA</span>
              <el-input v-model="form.defaultSla" maxlength="128" placeholder="99.9% / 按合同约定" />
            </label>
          </div>
        </div>

        <div class="account-actions">
          <el-button type="primary" size="small" :loading="saving" :disabled="!account" @click="save">保存账户设置</el-button>
        </div>
      </section>
    </el-tab-pane>

    <el-tab-pane label="账号安全" name="security">
      <section v-loading="securityLoading" class="panel account-card">
        <div class="account-card__head"><h2>账号安全</h2></div>
        <el-alert v-if="securityError" :title="securityError" type="error" show-icon :closable="false" class="security-alert">
          <el-button text @click="loadSecurity">重新加载</el-button>
        </el-alert>

        <div class="security-summary">
          <div class="security-row">
            <div>
              <strong>绑定手机号</strong>
              <p class="muted">{{ security?.phone || account?.phone || "未绑定" }}（同时用于登录与日常业务联系；至少保留一种有效登录方式）</p>
            </div>
            <div class="security-row__actions">
              <el-button size="small" type="primary" plain @click="openRebindDialog">更换手机号</el-button>
              <el-tooltip content="至少保留一种有效的登录联系方式，当前不可移除" placement="top">
                <span><el-button size="small" disabled>移除</el-button></span>
              </el-tooltip>
            </div>
          </div>
          <div class="security-row">
            <div>
              <strong>登录密码</strong>
              <p class="muted">{{ security?.has_password ? "已设置登录密码，建议定期更换以保障账号安全" : "尚未设置登录密码，设置后可使用手机号+密码登录" }}</p>
            </div>
          </div>
        </div>

        <div class="account-section">
          <div class="security-pwd-head">
            <h3 class="account-section__title">{{ security?.has_password ? "修改 / 重设登录密码" : "设置登录密码" }}</h3>
            <div v-if="security?.has_password && !security?.must_change_password" class="security-mode-switch" role="tablist">
              <button type="button" class="security-mode-btn" :class="{ 'is-active': pwdMode === 'old' }" @click="pwdMode = 'old'; pwdError = ''">原密码修改</button>
              <button type="button" class="security-mode-btn" :class="{ 'is-active': pwdMode === 'otp' }" @click="pwdMode = 'otp'; pwdError = ''">忘记密码（手机验证码重设）</button>
            </div>
          </div>
          <el-alert v-if="pwdError" :title="pwdError" type="error" show-icon :closable="false" class="security-alert" />
          <form class="security-pwd-form" @submit.prevent="submitPasswordChange">
            <template v-if="security?.has_password && pwdMode === 'otp'">
              <label class="account-field">
                <span class="account-field__label">当前绑定手机号</span>
                <el-input :model-value="security?.phone || account?.phone || ''" disabled />
              </label>
              <label class="account-field">
                <span class="account-field__label">短信验证码 <span class="req-mark">*</span></span>
                <div class="otp-row">
                  <el-input v-model="pwdForm.code" maxlength="6" placeholder="请输入 6 位验证码" :disabled="pwdSaving" />
                  <el-button :loading="resetOtpSending" :disabled="pwdSaving || resetOtpCooldown > 0" @click="sendResetPasswordOtp">
                    {{ resetOtpCooldown > 0 ? `重新获取(${resetOtpCooldown}s)` : "获取验证码" }}
                  </el-button>
                </div>
              </label>
            </template>
            <label v-else-if="security?.has_password && !security?.must_change_password" class="account-field">
              <span class="account-field__label">当前密码 <span class="req-mark">*</span></span>
              <el-input v-model="pwdForm.oldPassword" type="password" show-password autocomplete="current-password" placeholder="请输入当前登录密码" :disabled="pwdSaving" />
            </label>
            <label class="account-field">
              <span class="account-field__label">新密码 <span class="req-mark">*</span></span>
              <el-input v-model="pwdForm.newPassword" type="password" show-password autocomplete="new-password" placeholder="8～64 位，同时包含字母和数字" :disabled="pwdSaving" />
            </label>
            <label class="account-field">
              <span class="account-field__label">确认新密码 <span class="req-mark">*</span></span>
              <el-input v-model="pwdForm.confirmPassword" type="password" show-password autocomplete="new-password" placeholder="请再次输入新密码" :disabled="pwdSaving" />
            </label>
            <div>
              <el-button type="primary" size="small" native-type="submit" :loading="pwdSaving">
                {{ security?.has_password && pwdMode === "otp" ? "验证并重设密码" : "保存新密码" }}
              </el-button>
            </div>
          </form>
        </div>
      </section>
    </el-tab-pane>

    <el-tab-pane label="操作记录" name="logs">
      <section v-loading="logsLoading" class="panel account-card">
        <div class="account-card__head"><h2>操作记录</h2></div>
        <el-alert v-if="logsError" :title="logsError" type="error" :show-icon="true" :closable="false">
          <el-button text @click="loadLogs">重新加载</el-button>
        </el-alert>
        <el-table :data="logs" size="small" empty-text="暂无操作记录">
          <el-table-column label="操作" min-width="160">
            <template #default="{ row }"><el-button link type="primary" @click="detail = row">{{ row.action }}</el-button></template>
          </el-table-column>
          <el-table-column label="对象" min-width="180" prop="object" />
          <el-table-column label="操作人" width="140" prop="operator" />
          <el-table-column label="时间" width="180">
            <template #default="{ row }">{{ formatDateTime(row.operatedAt) }}</template>
          </el-table-column>
        </el-table>
        <p class="muted">共 {{ logsTotal }} 条，显示最近 50 条。</p>
      </section>
    </el-tab-pane>
  </el-tabs>

  <el-dialog :model-value="Boolean(detail)" :title="detail?.action || '操作详情'" width="min(560px, 94vw)" @close="detail = null">
    <template v-if="detail">
      <p class="detail-meta">{{ detail.operator }} · {{ formatTime(detail.operatedAt) }}</p>
      <pre class="detail-payload">{{ payloadText(detail.payload) }}</pre>
    </template>
    <template #footer>
      <el-button @click="detail = null">关闭</el-button>
    </template>
  </el-dialog>

  <!-- 更换绑定手机号弹窗：先核验原手机号，再验证新手机号 -->
  <el-dialog
    v-model="rebindOpen"
    title="更换绑定手机号"
    width="min(480px, 94vw)"
    :close-on-click-modal="false"
    :close-on-press-escape="!rebindSaving"
    :show-close="!rebindSaving"
  >
    <p class="rebind-hint">换绑须先验证原绑定手机号，再验证新手机号，两项验证均通过后生效。换绑后登录手机号与业务联系电话将同步更新。</p>
    <el-alert v-if="rebindError" :title="rebindError" type="error" show-icon :closable="false" class="rebind-err" />
    <el-form label-position="top" :disabled="rebindSaving" @submit.prevent="submitRebindPhone">
      <el-form-item label="第 1 步：验证当前绑定手机号">
        <el-input :model-value="security?.phone || account?.phone || ''" disabled />
      </el-form-item>
      <el-form-item label="原手机验证码" required>
        <div class="otp-row">
          <el-input v-model="rebindForm.oldCode" maxlength="6" placeholder="请输入原手机收到的验证码" />
          <el-button :loading="rebindOldSending" :disabled="rebindSaving || rebindOldCooldown > 0" @click="sendRebindOldOtp">
            {{ rebindOldCooldown > 0 ? `重新获取(${rebindOldCooldown}s)` : "获取验证码" }}
          </el-button>
        </div>
      </el-form-item>
      <el-form-item label="第 2 步：输入并验证新手机号" required>
        <el-input v-model="rebindForm.newPhone" maxlength="32" placeholder="请输入新的 11 位手机号" />
      </el-form-item>
      <el-form-item label="新手机验证码" required>
        <div class="otp-row">
          <el-input v-model="rebindForm.newCode" maxlength="6" placeholder="请输入新手机收到的验证码" />
          <el-button :loading="rebindNewSending" :disabled="rebindSaving || rebindNewCooldown > 0" @click="sendRebindNewOtp">
            {{ rebindNewCooldown > 0 ? `重新获取(${rebindNewCooldown}s)` : "获取验证码" }}
          </el-button>
        </div>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="rebindSaving" @click="rebindOpen = false">取消</el-button>
      <el-button type="primary" :loading="rebindSaving" @click="submitRebindPhone">确认换绑</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.supplier-portal-head { margin-bottom: 18px; }
.supplier-portal-head .eyebrow { color: var(--app-text-muted); font-size: 11px; letter-spacing: .16em; }
.supplier-portal-head h1 { margin: 8px 0 6px; font-size: 32px; letter-spacing: -.02em; }
.supplier-portal-head p { margin: 0; color: var(--app-text-muted); font-size: 13px; }
.supplier-tabs :deep(.el-tabs__header) { margin-bottom: 16px; }

.account-card { padding: 0; overflow: hidden; }
.account-card__head { padding: 18px 22px; border-bottom: 1px solid var(--app-border); }
.account-card__head h2 { margin: 0; font-size: 17px; }

.account-form { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px 22px; padding: 22px 22px 6px; max-width: 760px; }
.account-field { display: flex; flex-direction: column; gap: 8px; }
.account-field__label { color: var(--app-text-muted); font-size: 12px; }
/* 企业证明独占一行，列表展示多份追加记录。 */
.account-field--license { grid-column: 1 / -1; max-width: 760px; }
.license-row { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; min-height: 32px; }
.pending-proofs { margin-top: 8px; padding: 10px 12px; border: 1px dashed var(--app-border); border-radius: 8px; background: var(--app-surface-muted); }
.pending-proofs__title { font-size: 12px; font-weight: 600; margin-bottom: 6px; }
.pending-proofs__list { list-style: none; margin: 0; padding: 0; display: grid; gap: 4px; }
.pending-proofs__list li { display: flex; justify-content: space-between; align-items: center; font-size: 12px; }
.license-table { margin-top: 8px; }

.account-actions { padding: 18px 22px 22px; }

/* 主体默认商务与合规条款：与基础资料同一张卡里，用分隔线分成两块（原型如此）。 */
.account-section { border-top: 1px solid var(--app-border); margin-top: 8px; }
.account-section__title { margin: 18px 22px 0; font-size: 15px; font-weight: 500; }
.account-form--terms { padding-top: 14px; }
.security-alert { margin: 14px 22px 0; width: auto; }
.security-summary { padding: 14px 22px; display: grid; gap: 12px; }
.security-row { display: flex; justify-content: space-between; align-items: center; gap: 12px; padding: 10px 14px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface-muted); }
.security-row__actions { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.rebind-hint { margin: 0 0 12px; color: var(--app-text-muted); font-size: 12px; line-height: 1.5; }
.rebind-err { margin-bottom: 12px; }
.security-row p { margin: 4px 0 0; }
.security-pwd-form { display: grid; gap: 14px; padding: 16px 22px 22px; max-width: 460px; }
.security-pwd-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; padding: 18px 22px 0; }
.security-pwd-head .account-section__title { margin: 0; }
.security-mode-switch { display: inline-flex; gap: 4px; padding: 3px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface-muted); }
.security-mode-btn { padding: 5px 12px; border: 0; border-radius: 6px; background: transparent; color: var(--app-text-secondary); font-size: 12px; font-weight: 600; cursor: pointer; }
.security-mode-btn.is-active { background: var(--app-surface); color: var(--app-accent); box-shadow: 0 1px 2px rgba(0, 0, 0, .08); }
.otp-row { display: flex; gap: 8px; }
.otp-row .el-input { flex: 1; }
.req-mark { color: var(--el-color-danger, #f56c6c); }

.account-logs { padding: 0; overflow: hidden; }
.account-logs__table { padding-top: 6px; }
.account-logs__total { margin: 0; padding: 12px 22px 18px; color: var(--app-text-muted); font-size: 12px; }


.detail-meta { margin: 0 0 12px; color: var(--app-text-muted); font-size: 12px; }
.detail-payload { margin: 0; padding: 12px; border-radius: 6px; background: var(--app-bg); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }

@media (max-width: 760px) {
  .account-form { grid-template-columns: 1fr; }
  .account-field--license { max-width: none; }
}
</style>
