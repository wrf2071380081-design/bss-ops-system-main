<script setup lang="ts">
import BrandLogo from "../components/BrandLogo.vue";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { fetchCaptcha, login, loginSupplierMobile, registerSupplier, sendSupplierOtp } from "../api/auth";
import { ApiError } from "../domain/common";
import SubjectDuplicateDialog from "../components/SubjectDuplicateDialog.vue";
import { subjectConflictsFrom, type SubjectConflict } from "../domain/subjectConflict";
import {
  REGISTRATION_COUNTRY_OPTIONS,
  UNIFIED_CREDIT_CODE_RE,
  PROOF_MAX_COUNT,
  fileToBase64,
  isDomesticCountry,
  registrationNumberLabel,
  registrationNumberPlaceholder,
  registrationProofLabel,
  validateProofFile,
} from "../domain/registrationCountries";
import { useSessionStore, type PortalType } from "../stores/session";
import { usePermissionStore } from "../stores/permission";

const route = useRoute();
const router = useRouter();
const session = useSessionStore();

const portal = computed(() => route.meta.portal as PortalType);
const isInternal = computed(() => portal.value === "internal");
const homes: Record<PortalType, string> = {
  internal: "/internal/workbench",
  supplier: "/supplier/home",
  customer: "/internal/login",
};
const roles: Array<{ portal: PortalType; label: string; hint: string; mark: string }> = [
  { portal: "internal", label: "内部用户", hint: "员工账号", mark: "内" },
  { portal: "supplier", label: "供应商", hint: "手机号登录", mark: "供" },
];

const account = ref("");
const password = ref("");
const busy = ref(false);
const error = ref("");

// 供应商登录/注册（0.4.5 需求 2.1 / 2.2）
const supplierTab = ref<"login" | "register">("login");
const supplierLoginMode = ref<"otp" | "password">("otp");
const mobile = ref("");
const code = ref("");
const supplierPassword = ref("");
const regPassword = ref("");
const regPasswordConfirm = ref("");
const companyName = ref("");
const registrationCountry = ref("");
const deploymentNode = ref<"" | "CN" | "OVERSEAS">("");
const creditCode = ref("");
const contact = ref("");
const contactTitle = ref("");
const proofFiles = ref<File[]>([]);
const agreement = ref(false);

watch(portal, () => {
  password.value = "";
  error.value = "";
  supplierTab.value = "login";
});

/**
 * 发码倒计时：同号 60 秒内不能重复获取（后端也会拦，这里只是别让用户白点）。
 */
const cooldown = ref(0);
const sendingCode = ref(false);
let cooldownTimer: number | undefined;

function startCooldown(seconds: number) {
  cooldown.value = Math.max(1, seconds);
  window.clearInterval(cooldownTimer);
  cooldownTimer = window.setInterval(() => {
    cooldown.value -= 1;
    if (cooldown.value <= 0) window.clearInterval(cooldownTimer);
  }, 1000);
}

onBeforeUnmount(() => window.clearInterval(cooldownTimer));

/**
 * 获取验证码（2026-12-09）：先弹「安全验证」图形码，通过后才真正发短信。
 *
 * 图形码只保护"发短信"这个动作（防脚本刷短信），不保护登录本身。
 * 图形码一次性：无论对错，提交后都要换一张。
 */
const captchaOpen = ref(false);
const captchaID = ref("");
const captchaImage = ref("");
const captchaInput = ref("");
const captchaLoading = ref(false);
const captchaSending = ref(false);
const captchaError = ref("");

async function loadCaptcha() {
  captchaLoading.value = true;
  captchaError.value = "";
  try {
    const result = await fetchCaptcha("supplier");
    captchaID.value = result.captcha_id;
    captchaImage.value = result.image;
  } catch (cause) {
    captchaError.value = cause instanceof Error ? cause.message : "图形验证码加载失败，请重试。";
    captchaID.value = "";
    captchaImage.value = "";
  } finally {
    captchaLoading.value = false;
  }
}

/** 点「获取验证码」：先校验手机号，再打开图形码弹窗。 */
async function sendCode() {
  if (sendingCode.value || cooldown.value > 0) return;
  const phone = mobile.value.trim();
  if (!/^1[3-9]\d{9}$/.test(phone)) {
    error.value = "请输入正确的 11 位手机号。";
    return;
  }
  error.value = "";
  captchaInput.value = "";
  captchaOpen.value = true;
  await loadCaptcha();
}

/** 弹窗里点「发送动态码」：带上图形码去发短信。 */
async function confirmCaptchaAndSend() {
  if (captchaSending.value) return;
  const code_ = captchaInput.value.trim();
  if (!code_) {
    captchaError.value = "请输入图形验证码。";
    return;
  }
  captchaSending.value = true;
  captchaError.value = "";
  try {
    const result = await sendSupplierOtp({
      mobile: mobile.value.trim(),
      scene: supplierTab.value === "login" ? "login" : "register",
      captcha_id: captchaID.value,
      captcha_code: code_,
    });
    // retry_after=0 表示后端关闭了频控（本地联调），不要自己补 60 秒倒计时。
    if (result.retry_after > 0) startCooldown(result.retry_after);
    captchaOpen.value = false;
    ElMessage.success("验证码已发送，请查收短信");
  } catch (cause) {
    // 图形码是一次性的：失败后必须换图，不能让用户对着同一张图重试。
    captchaError.value = otpErrorMessage(cause);
    captchaInput.value = "";
    await loadCaptcha();
  } finally {
    captchaSending.value = false;
  }
}

/** 把后端业务码翻成人话；提示要指向下一步动作，而不是只说失败。 */
function otpErrorMessage(cause: unknown) {
  if (cause instanceof ApiError) {
    if (cause.code === 10010) return "操作过于频繁，请稍后再试。";
    if (cause.code === 10012) return "短信发送失败，请稍后重试或联系管理员。";
    if (cause.code === 10001) return "手机号格式不正确，请检查后重试。";
    if (cause.code === 10011) return "图形验证码错误或已过期，请重新输入。";
  }
  return cause instanceof Error ? cause.message : "验证码发送失败，请重试。";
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

function errorText(cause: unknown) {
  if (cause instanceof ApiError) {
    if (cause.httpStatus === 401) {
      if (isInternal.value) return "账号或密码不正确。";
      return supplierLoginMode.value === "password" ? "手机号或密码不正确。" : "手机号或验证码不正确。";
    }
    if (cause.httpStatus === 409) return "该手机号或企业已注册。";
    return cause.message;
  }
  return "登录响应不符合约定，请联系管理员。";
}

async function finish(result: Parameters<typeof session.startSession>[0], displayName: string) {
  const target = portal.value;
  session.startSession(result, target, displayName);
  // startSession 内部已用服务端返回的 perms / roles 重建权限集，这里可以直接判定。
  const permissions = usePermissionStore();
  const redirect = route.query.redirect;
  const destination = typeof redirect === "string" && redirect.startsWith(`/${target}/`)
    ? router.resolve(redirect) : null;
  // 只校验「路由存在 + 需要登录 + portal 匹配」是不够的：登录前所在的页面未必是
  // 当前账号有权访问的页面。典型场景——超级管理员在「账号管理」页退出登录，
  // redirect 仍是 /internal/accounts，换成新员工账号登录后会被送回该页，
  // 路由守卫判定无权 → 落地即 /403（用户看到「无权访问」，点返回才恢复）。
  // 所以落地前必须再校验一次目标 routeKey，无权就回该门户首页。
  const routeKey = destination?.meta.routeKey as string | undefined;
  const landingAllowed = Boolean(destination?.meta.requiresAuth)
    && destination?.meta.portal === target
    && (!routeKey || permissions.canRoute(routeKey));
  await router.replace(landingAllowed && destination ? destination.fullPath : homes[target]);
}

async function submitInternal() {
  if (busy.value) return;
  error.value = "";
  if (!account.value.trim() || !password.value) { error.value = "请输入账号和密码。"; return; }
  busy.value = true;
  try {
    const loginID = account.value.trim();
    const result = await login("internal", loginID, password.value);
    await finish(result, loginID);
  } catch (cause) {
    error.value = errorText(cause);
  } finally {
    password.value = "";
    busy.value = false;
  }
}

async function submitSupplierLogin() {
  if (busy.value) return;
  error.value = "";
  const phone = mobile.value.trim();
  if (supplierLoginMode.value === "password") {
    if (!phone || !supplierPassword.value) { error.value = "请输入手机号和密码。"; return; }
    busy.value = true;
    try {
      const result = await login("supplier", phone, supplierPassword.value);
      await finish(result, phone);
    } catch (cause) {
      error.value = errorText(cause);
    } finally {
      supplierPassword.value = "";
      busy.value = false;
    }
    return;
  }
  if (!phone || !code.value.trim()) { error.value = "请输入手机号和验证码。"; return; }
  busy.value = true;
  try {
    const result = await loginSupplierMobile(phone, code.value.trim());
    await finish(result, phone);
  } catch (cause) {
    error.value = errorText(cause);
  } finally {
    busy.value = false;
  }
}

// 自助注册命中主体池查重：只展示候选与指引（匿名用户没有内部档案权限）。
const duplicateOpen = ref(false), duplicateCandidates = ref<SubjectConflict[]>([]), duplicateMessage = ref("");

const creditCodeLabel = computed(() => registrationNumberLabel(registrationCountry.value));
const creditCodePlaceholder = computed(() => registrationNumberPlaceholder(registrationCountry.value));
const proofLabel = computed(() => registrationProofLabel(registrationCountry.value));

async function submitSupplierRegister() {
  if (busy.value) return;
  error.value = "";
  const phone = mobile.value.trim();
  if (!/^1[3-9]\d{9}$/.test(phone)) { error.value = "请输入正确的 11 位手机号。"; return; }
  if (!code.value.trim()) { error.value = "请输入短信验证码。"; return; }
  if (!companyName.value.trim()) { error.value = "请输入企业名称。"; return; }
  if (!registrationCountry.value) { error.value = "请选择注册国家或地区。"; return; }
  if (!deploymentNode.value) { error.value = "请选择部署节点（国内 / 海外）。"; return; }
  const credit = creditCode.value.trim().replace(/\s/g, "").toUpperCase();
  if (!credit) { error.value = "请填写企业注册编号。"; return; }
  if (isDomesticCountry(registrationCountry.value) && !UNIFIED_CREDIT_CODE_RE.test(credit)) {
    error.value = "中国大陆企业统一社会信用代码须为 18 位数字或大写字母（不含 I O S V Z）。";
    return;
  }
  creditCode.value = credit;
  if (!contact.value.trim()) { error.value = "请填写联系人姓名。"; return; }
  if (proofFiles.value.length === 0) { error.value = "请至少上传一份企业证明。"; return; }
  if (regPassword.value.length < 8 || regPassword.value.length > 64 || !/[A-Za-z]/.test(regPassword.value) || !/\d/.test(regPassword.value)) {
    error.value = "登录密码须为 8～64 位，且同时包含字母和数字。";
    return;
  }
  if (regPassword.value !== regPasswordConfirm.value) {
    error.value = "两次输入的密码不一致。";
    return;
  }
  if (!agreement.value) { error.value = "请先勾选确认规则。"; return; }

  busy.value = true;
  try {
    const proofs = await Promise.all(
      proofFiles.value.map(async (file) => ({
        file_name: file.name,
        content_base64: await fileToBase64(file),
      })),
    );
    const result = await registerSupplier({
      mobile: phone,
      code: code.value.trim(),
      password: regPassword.value,
      company_name: companyName.value.trim(),
      registration_country: registrationCountry.value,
      deployment_node: deploymentNode.value,
      credit_code: credit,
      contact: contact.value.trim(),
      contact_title: contactTitle.value.trim() || undefined,
      proofs,
      agreement: agreement.value,
    });
    ElMessage.success("注册成功，可直接维护企业资料并提交模型申报");
    await finish(result, companyName.value.trim());
  } catch (cause) {
    const candidates = subjectConflictsFrom(cause);
    if (candidates.length) {
      duplicateCandidates.value = candidates;
      duplicateMessage.value = errorText(cause);
      duplicateOpen.value = true;
    } else {
      error.value = errorText(cause);
    }
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <main class="login-page">
    <section class="login-card">
      <div class="login-brand">
        <BrandLogo :size="34" />
        <span class="login-brand__name">Token Operation Platform</span>
      </div>

      <header class="login-head">
        <h1>{{ isInternal ? "用户登录" : "供应商登录" }}</h1>
        <p>{{ isInternal ? "使用员工账号进入内部工作台。" : "供应商登录 / 注册；验证码将发送到你的手机。" }}</p>
      </header>

      <nav class="login-roles" aria-label="选择登录身份">
        <router-link
          v-for="role in roles"
          :key="role.portal"
          class="login-role"
          :class="{ 'is-active': portal === role.portal }"
          :aria-current="portal === role.portal ? 'page' : undefined"
          :to="`/${role.portal}/login`"
        >
          <span class="login-role__mark">{{ role.mark }}</span>
          <span class="login-role__text"><strong>{{ role.label }}</strong><small>{{ role.hint }}</small></span>
        </router-link>
      </nav>

      <form v-if="isInternal" class="login-form" @submit.prevent="submitInternal">
        <label for="login-account">账号</label>
        <el-input id="login-account" v-model="account" autocomplete="username" placeholder="请输入账号" :disabled="busy" />
        <label for="login-password">密码</label>
        <el-input id="login-password" v-model="password" type="password" autocomplete="current-password" placeholder="请输入密码" :disabled="busy" />
        <p v-if="error" role="alert" class="login-error">{{ error }}</p>
        <el-button type="primary" native-type="submit" :loading="busy">登录</el-button>
      </form>

      <div v-else class="supplier-panel">
        <el-tabs v-model="supplierTab">
          <el-tab-pane label="登录" name="login">
            <div class="login-mode-switch" role="tablist" aria-label="选择登录方式">
              <button
                type="button"
                class="login-mode-btn"
                :class="{ 'is-active': supplierLoginMode === 'otp' }"
                @click="supplierLoginMode = 'otp'; error = ''"
              >
                验证码登录
              </button>
              <button
                type="button"
                class="login-mode-btn"
                :class="{ 'is-active': supplierLoginMode === 'password' }"
                @click="supplierLoginMode = 'password'; error = ''"
              >
                密码登录
              </button>
            </div>

            <form class="login-form" @submit.prevent="submitSupplierLogin">
              <label for="supplier-mobile">手机号</label>
              <el-input id="supplier-mobile" v-model="mobile" placeholder="请输入手机号" :disabled="busy" />

              <template v-if="supplierLoginMode === 'otp'">
                <label for="supplier-code">验证码</label>
                <div class="code-row">
                  <el-input id="supplier-code" v-model="code" placeholder="请输入 6 位验证码" maxlength="6" autocomplete="one-time-code" :disabled="busy" />
                  <el-button :loading="sendingCode" :disabled="busy || cooldown > 0" @click="sendCode">{{ cooldown > 0 ? `重新获取(${cooldown}s)` : "获取验证码" }}</el-button>
                </div>
                <p class="login-hint">验证码 5 分钟内有效，用于登录已注册的手机号。</p>
              </template>

              <template v-else>
                <label for="supplier-password">密码</label>
                <el-input id="supplier-password" v-model="supplierPassword" type="password" show-password autocomplete="current-password" placeholder="请输入登录密码" :disabled="busy" />
              </template>

              <p v-if="error" role="alert" class="login-error">{{ error }}</p>
              <el-button type="primary" native-type="submit" :loading="busy">登录</el-button>
            </form>

          </el-tab-pane>

          <el-tab-pane label="注册" name="register">
            <form class="login-form" @submit.prevent="submitSupplierRegister">
              <div class="form-grid">
                <div>
                  <label for="reg-company">企业名称<span class="req-mark">*</span></label>
                  <el-input id="reg-company" v-model="companyName" maxlength="128" placeholder="请输入企业名称" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-country">注册国家或地区<span class="req-mark">*</span></label>
                  <el-select
                    id="reg-country"
                    v-model="registrationCountry"
                    filterable
                    style="width: 100%"
                    placeholder="请选择注册国家或地区"
                    :disabled="busy"
                  >
                    <el-option
                      v-for="item in REGISTRATION_COUNTRY_OPTIONS"
                      :key="item.code"
                      :value="item.code"
                      :label="`${item.label} (${item.code})`"
                    />
                  </el-select>
                </div>
                <div>
                  <label for="reg-credit">{{ creditCodeLabel }}<span class="req-mark">*</span></label>
                  <el-input id="reg-credit" v-model="creditCode" maxlength="64" :placeholder="creditCodePlaceholder" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-node">部署节点<span class="req-mark">*</span></label>
                  <el-select id="reg-node" v-model="deploymentNode" style="width: 100%" placeholder="请选择（开户后锁定）" :disabled="busy">
                    <el-option value="CN" label="国内节点" />
                    <el-option value="OVERSEAS" label="海外节点" />
                  </el-select>
                </div>
                <div>
                  <label for="reg-contact">联系人姓名<span class="req-mark">*</span></label>
                  <el-input id="reg-contact" v-model="contact" maxlength="64" placeholder="请输入联系人姓名" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-contact-title">联系人职务</label>
                  <el-input id="reg-contact-title" v-model="contactTitle" maxlength="64" placeholder="选填" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-mobile">手机号（用于登录与业务联系）<span class="req-mark">*</span></label>
                  <el-input id="reg-mobile" v-model="mobile" placeholder="请输入 11 位手机号" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-code">验证码<span class="req-mark">*</span></label>
                  <div class="code-row">
                    <el-input id="reg-code" v-model="code" placeholder="请输入验证码" maxlength="6" autocomplete="one-time-code" :disabled="busy" />
                    <el-button :loading="sendingCode" :disabled="busy || cooldown > 0" @click="sendCode">{{ cooldown > 0 ? `重新获取(${cooldown}s)` : "获取验证码" }}</el-button>
                  </div>
                </div>
                <div>
                  <label for="reg-password">登录密码<span class="req-mark">*</span></label>
                  <el-input id="reg-password" v-model="regPassword" type="password" show-password autocomplete="new-password" placeholder="8～64 位，含字母和数字" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-password-confirm">确认密码<span class="req-mark">*</span></label>
                  <el-input id="reg-password-confirm" v-model="regPasswordConfirm" type="password" show-password autocomplete="new-password" placeholder="请再次输入密码" :disabled="busy" />
                </div>
              </div>

              <label>{{ proofLabel }}<span class="req-mark">*</span>（至少上传 1 份）</label>
              <input class="login-file" type="file" multiple accept=".pdf,.png,.jpg,.jpeg,.txt" :disabled="busy" @change="onProofSelect" />
              <ul v-if="proofFiles.length" class="proof-list">
                <li v-for="(file, idx) in proofFiles" :key="`${file.name}-${idx}`">
                  <span>{{ file.name }}</span>
                  <button type="button" class="proof-remove" :disabled="busy" @click="removeProof(idx)">移除</button>
                </li>
              </ul>
              <p class="login-hint">支持 pdf / png / jpg / jpeg / txt，单份不超过 10 MB。部署节点开户后锁定，后续申报自动沿用。</p>

              <el-checkbox v-model="agreement" :disabled="busy">
                我已知悉并确认主体、部署节点、签约主体及上架平台的对应规则
              </el-checkbox>

              <p v-if="error" role="alert" class="login-error">{{ error }}</p>
              <el-button type="primary" native-type="submit" :loading="busy">注册并进入</el-button>
            </form>
          </el-tab-pane>
        </el-tabs>
      </div>
    </section>
  </main>
  <!-- 安全验证（图形码）：发短信前的必过关卡 -->
  <el-dialog v-model="captchaOpen" title="安全验证" width="min(420px, 92vw)" :close-on-click-modal="false">
    <div class="captcha-body">
      <div class="captcha-row">
        <el-input v-model="captchaInput" placeholder="请输入图形验证码" maxlength="4" aria-label="图形验证码" @keyup.enter="confirmCaptchaAndSend" />
        <button type="button" class="captcha-image" :disabled="captchaLoading" aria-label="点击换一张" @click="loadCaptcha">
          <img v-if="captchaImage" :src="captchaImage" alt="图形验证码" width="120" height="40" />
          <span v-else class="captcha-placeholder">{{ captchaLoading ? "加载中…" : "点击获取" }}</span>
        </button>
      </div>
      <button type="button" class="captcha-refresh" :disabled="captchaLoading" @click="loadCaptcha">看不清，换一张！</button>
      <p v-if="captchaError" role="alert" class="login-error">{{ captchaError }}</p>
    </div>
    <template #footer>
      <el-button :disabled="captchaSending" @click="captchaOpen = false">取消</el-button>
      <el-button type="primary" :loading="captchaSending" @click="confirmCaptchaAndSend">发送动态码</el-button>
    </template>
  </el-dialog>

  <SubjectDuplicateDialog
    v-model="duplicateOpen"
    pool="SUPPLIER"
    :message="duplicateMessage"
    :candidates="duplicateCandidates"
    :actionable="false"
    hint="自助注册暂不支持关联已有档案：请改用其他企业名称注册，或联系对接采购人用已有档案开通门户账号。"
  />
</template>

<style scoped>
.login-page { min-height: 100vh; display: grid; place-items: center; padding: 32px; background: radial-gradient(circle at 50% 0%, var(--app-hover-bg), transparent 58%), var(--app-bg); }
.login-card { width: min(100%, 620px); padding: 38px 40px 34px; border: 1px solid var(--app-border); border-radius: 22px; background: var(--app-surface); box-shadow: 0 26px 80px rgba(22, 35, 70, .10); }
.login-brand { display: flex; align-items: center; gap: 11px; color: var(--app-text-secondary); font-size: 13px; font-weight: 700; }
.login-brand__mark { display: grid; width: 36px; height: 36px; place-items: center; border-radius: 10px; background: var(--app-accent); color: var(--app-accent-contrast); font-size: 20px; }
.login-brand small { display: block; margin-top: 2px; color: var(--app-text-muted); font-size: 9px; font-weight: 500; letter-spacing: .12em; }
.login-head { margin: 24px 0 22px; }
.login-head h1 { margin: 0 0 8px; font-size: 30px; letter-spacing: -.02em; }
.login-head p { margin: 0; color: var(--app-text-muted); font-size: 13px; line-height: 1.6; }
.login-roles { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; margin-bottom: 24px; }
.login-role { display: flex; align-items: center; gap: 9px; min-height: 72px; padding: 12px; border: 1px solid var(--app-border); border-radius: 13px; background: var(--app-surface-muted); color: var(--app-text-primary); text-decoration: none; transition: border-color .18s, background-color .18s, transform .18s; }
.login-role:hover { border-color: var(--app-accent); transform: translateY(-2px); }
.login-role:focus-visible { outline: 2px solid var(--app-accent); outline-offset: 2px; }
.login-role.is-active { border-color: var(--app-accent); background: var(--app-hover-bg); box-shadow: inset 0 0 0 1px var(--app-accent); }
.login-role__mark { display: grid; flex: 0 0 32px; height: 32px; place-items: center; border-radius: 9px; background: var(--app-surface); color: var(--app-accent); font-size: 13px; font-weight: 700; }
.login-role__text { display: grid; gap: 3px; min-width: 0; }
.login-role__text strong { font-size: 13px; }
.login-role__text small { color: var(--app-text-muted); font-size: 11px; }
.login-form { display: grid; gap: 9px; }
.login-form label { margin-top: 7px; font-size: 13px; font-weight: 650; }
.req-mark { color: var(--el-color-danger, #f56c6c); margin-left: 2px; }
.login-form > .el-button { width: 100%; margin-top: 14px; }
.login-hint { margin: 2px 0 0; color: var(--app-text-muted); font-size: 11px; }
.login-hint b { color: var(--app-accent); }
.login-error { margin: 4px 0 0; color: var(--el-color-danger); font-size: 12px; }
.code-row { display: flex; gap: 8px; }
.code-row .el-input { flex: 1; }
.supplier-panel { margin-top: 2px; }
.login-mode-switch { display: inline-flex; gap: 6px; padding: 3px; margin-bottom: 10px; border: 1px solid var(--app-border); border-radius: 10px; background: var(--app-surface-muted); }
.login-mode-btn { padding: 6px 14px; border: 0; border-radius: 7px; background: transparent; color: var(--app-text-secondary); font-size: 12px; font-weight: 600; cursor: pointer; transition: background-color .15s, color .15s; }
.login-mode-btn.is-active { background: var(--app-surface); color: var(--app-accent); box-shadow: 0 1px 3px rgba(0, 0, 0, .08); }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 11px 14px; }
.form-grid > div { display: grid; gap: 7px; }
.login-file { width: 100%; padding: 8px 10px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface-muted); color: var(--app-text-secondary); font-size: 12px; }
.proof-list { list-style: none; margin: 2px 0 0; padding: 0; display: grid; gap: 6px; }
.proof-list li { display: flex; justify-content: space-between; align-items: center; padding: 6px 10px; border: 1px solid var(--app-border); border-radius: 6px; background: var(--app-surface-muted); font-size: 12px; }
.proof-remove { border: 0; background: none; color: var(--el-color-danger); cursor: pointer; font-size: 12px; }
@media (max-width: 560px) { .login-page { padding: 16px; }.login-card { padding: 26px 20px; }.login-roles { grid-template-columns: 1fr; }.form-grid { grid-template-columns: 1fr; } }

/* 登录页品牌名对齐原型：两行粗体 */
.login-brand__name {
  font-size: 17px;
  font-weight: 800;
  line-height: 1.2;
  letter-spacing: 0.2px;
  color: #17171f;
  max-width: 170px;
}
/* 安全验证弹窗：输入框 + 图片一行，下面是"换一张"和错误提示 */
.captcha-body { display: flex; flex-direction: column; gap: 8px; }
.captcha-row { display: flex; gap: 10px; align-items: center; }
.captcha-image { padding: 0; border: 1px solid var(--el-border-color, #dcdfe6); border-radius: 4px; background: #fff; cursor: pointer; line-height: 0; }
.captcha-image:disabled { cursor: progress; }
.captcha-placeholder { display: inline-flex; width: 120px; height: 40px; align-items: center; justify-content: center; font-size: 12px; color: var(--el-text-color-secondary, #909399); }
.captcha-refresh { align-self: flex-start; padding: 0; border: 0; background: none; color: var(--el-color-primary, #409eff); font-size: 12px; cursor: pointer; }
</style>
