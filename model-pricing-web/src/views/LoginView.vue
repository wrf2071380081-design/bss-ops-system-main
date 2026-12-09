<script setup lang="ts">
import BrandLogo from "../components/BrandLogo.vue";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { fetchCaptcha, login, loginSupplierMobile, registerSupplier, sendSupplierOtp } from "../api/auth";
import { ApiError } from "../domain/common";
import SubjectDuplicateDialog from "../components/SubjectDuplicateDialog.vue";
import { subjectConflictsFrom, type SubjectConflict } from "../domain/subjectConflict";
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

// 供应商登录/注册
const supplierTab = ref<"login" | "register">("login");
const mobile = ref("");
const code = ref("");
const companyName = ref("");
// 商务主体属性：v0.2.3 版本变更说明 §3.2 要求「显式选择、不预选、不由平台/部署位置/税率/币种反推」。
const subjectAttribute = ref<"" | "DOMESTIC" | "OVERSEAS">("");
const region = ref<"CN" | "OVERSEAS">("CN");
const creditCode = ref("");
const contact = ref("");
const licenseName = ref("");
const agreement = ref(false);

// 演示人员（迁移 000053 种下）：只有「领导 / 员工」两级。
// 领导 = LEADER 角色 + can_approve_supplier=true；员工 = STAFF 角色（无审批权）。
const demoStaff = [
  { name: "林舟", role: "领导", login: "linzhou" },
  { name: "许澄", role: "领导", login: "xucheng" },
  { name: "陈乐", role: "员工", login: "chenle" },
  { name: "周宁", role: "员工", login: "zhouning" },
  { name: "沈安", role: "员工", login: "shenan" },
];
const DEMO_STAFF_PASSWORD = "Test@1234";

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

function onLicense(event: Event) {
  const input = event.target as HTMLInputElement;
  licenseName.value = input.files?.[0]?.name || "";
}

function errorText(cause: unknown) {
  if (cause instanceof ApiError) {
    if (cause.httpStatus === 401) return isInternal.value ? "账号或密码不正确。" : "手机号或验证码不正确。";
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

/** 演示人员一键登录：填入账号与统一口令后直接提交，等同原型顶栏「切换成员」。 */
async function loginAsStaff(item: { name: string; role: string; login: string }) {
  if (busy.value) return;
  account.value = item.login;
  password.value = DEMO_STAFF_PASSWORD;
  await submitInternal();
}

async function submitSupplierLogin() {
  if (busy.value) return;
  error.value = "";
  if (!mobile.value.trim() || !code.value.trim()) { error.value = "请输入手机号和验证码。"; return; }
  busy.value = true;
  try {
    const result = await loginSupplierMobile(mobile.value.trim(), code.value.trim());
    await finish(result, mobile.value.trim());
  } catch (cause) {
    error.value = errorText(cause);
  } finally {
    busy.value = false;
  }
}

// 自助注册命中主体池查重：只展示候选与指引（匿名用户没有内部档案权限，
// 给一个点了会 403 的「打开档案」反而更糟）。关联已有档案属任务 05 的范围。
const duplicateOpen = ref(false), duplicateCandidates = ref<SubjectConflict[]>([]), duplicateMessage = ref("");

/** 企业注册编号随主体属性换名：国内=统一社会信用代码，海外=当地注册编号。 */
const creditCodeLabel = computed(() =>
  subjectAttribute.value === "OVERSEAS" ? "企业注册编号（当地企业注册编号）" : "企业注册编号（统一社会信用代码）");
const creditCodePlaceholder = computed(() =>
  subjectAttribute.value === "OVERSEAS" ? "请输入当地企业注册编号（不限长度）" : "请输入 18 位统一社会信用代码");

/** 国内统一社会信用代码：18 位、数字或大写字母、不含 I O S V Z（与后端同一套规则）。 */
const UNIFIED_CREDIT_CODE = /^[0-9A-HJ-NPQRTUWXY]{18}$/;

async function submitSupplierRegister() {
  if (busy.value) return;
  error.value = "";
  if (!mobile.value.trim() || !code.value.trim() || !companyName.value.trim()) {
    error.value = "请填写手机号、验证码和企业名称。"; return;
  }
  if (!subjectAttribute.value) { error.value = "请选择商务主体属性（国内主体 / 海外主体）。"; return; }
  // 企业注册编号选填；填了才校验，且只有国内主体做 18 位格式校验（海外不限长度）。
  const credit = creditCode.value.trim().replace(/\s/g, "").toUpperCase();
  if (credit && subjectAttribute.value === "DOMESTIC" && !UNIFIED_CREDIT_CODE.test(credit)) {
    error.value = "统一社会信用代码须为 18 位数字或大写字母（不含 I O S V Z）。";
    return;
  }
  creditCode.value = credit;
  if (!agreement.value) { error.value = "请先勾选确认规则。"; return; }
  busy.value = true;
  try {
    const result = await registerSupplier({
      mobile: mobile.value.trim(),
      code: code.value.trim(),
      company_name: companyName.value.trim(),
      subject_attribute: subjectAttribute.value,
      region: region.value,
      credit_code: creditCode.value.trim(),
      contact: contact.value.trim(),
      license_name: licenseName.value,
      agreement: agreement.value,
    });
    // 2026-12-03「待认领」概念取消（文档与原型均无此流程）：注册后等运营开通即可用。
    ElMessage.success("注册成功，请等待运营开通后即可维护资料与提交申报");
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

      <div v-if="isInternal" class="demo-accounts">
        <span>演示人员（点击直接登录）：</span>
        <button v-for="item in demoStaff" :key="item.login" type="button" :disabled="busy" @click="loginAsStaff(item)">
          {{ item.name }} · {{ item.role }}
        </button>
      </div>

      <div v-else class="supplier-panel">
        <el-tabs v-model="supplierTab">
          <el-tab-pane label="登录" name="login">
            <form class="login-form" @submit.prevent="submitSupplierLogin">
              <label for="supplier-mobile">手机号</label>
              <el-input id="supplier-mobile" v-model="mobile" placeholder="请输入手机号" :disabled="busy" />
              <label for="supplier-code">验证码</label>
              <div class="code-row">
                <el-input id="supplier-code" v-model="code" placeholder="请输入 6 位验证码" maxlength="6" autocomplete="one-time-code" :disabled="busy" />
                <el-button :loading="sendingCode" :disabled="busy || cooldown > 0" @click="sendCode">{{ cooldown > 0 ? `重新获取(${cooldown}s)` : "获取验证码" }}</el-button>
              </div>
              <p class="login-hint">验证码 5 分钟内有效，用于登录或注册同一个手机号。</p>
              <p v-if="error" role="alert" class="login-error">{{ error }}</p>
              <el-button type="primary" native-type="submit" :loading="busy">登录</el-button>
            </form>

          </el-tab-pane>

          <el-tab-pane label="注册" name="register">
            <form class="login-form" @submit.prevent="submitSupplierRegister">
              <div class="form-grid">
                <div>
                  <label for="reg-mobile">手机号</label>
                  <el-input id="reg-mobile" v-model="mobile" placeholder="请输入手机号" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-code">验证码</label>
                  <div class="code-row">
                    <el-input id="reg-code" v-model="code" placeholder="请输入 6 位验证码" maxlength="6" autocomplete="one-time-code" :disabled="busy" />
                    <el-button :loading="sendingCode" :disabled="busy || cooldown > 0" @click="sendCode">{{ cooldown > 0 ? `重新获取(${cooldown}s)` : "获取验证码" }}</el-button>
                  </div>
                </div>
                <div>
                  <label for="reg-company">企业名称</label>
                  <el-input id="reg-company" v-model="companyName" placeholder="请输入企业名称" :disabled="busy" />
                </div>
                <div>
                  <label for="reg-attribute">商务主体属性</label>
                  <el-select id="reg-attribute" v-model="subjectAttribute" style="width: 100%" placeholder="请选择（不预选）" :disabled="busy">
                    <el-option value="DOMESTIC" label="国内主体" />
                    <el-option value="OVERSEAS" label="海外主体" />
                  </el-select>
                </div>
                <div>
                  <label for="reg-region">业务平台 / 部署节点</label>
                  <el-select id="reg-region" v-model="region" style="width: 100%" :disabled="busy">
                    <el-option value="CN" label="国内" />
                    <el-option value="OVERSEAS" label="海外" />
                  </el-select>
                </div>
                <div>
                  <!-- 国内主体填统一社会信用代码（18 位）；海外主体填当地注册编号（不限长度）。
                       两个都是选填，只有国内主体填了才做 18 位校验。 -->
                  <label for="reg-credit">{{ creditCodeLabel }}</label>
                  <el-input id="reg-credit" v-model="creditCode" :placeholder="creditCodePlaceholder" :disabled="busy" />
                  <p v-if="subjectAttribute === 'DOMESTIC'" class="login-hint">18 位数字或大写字母（不含 I O S V Z）；测试期不校验唯一性。</p>
                </div>
                <div>
                  <label for="reg-contact">对接负责人</label>
                  <el-input id="reg-contact" v-model="contact" placeholder="请输入对接负责人" :disabled="busy" />
                </div>
              </div>

              <label>营业执照</label>
              <input class="login-file" type="file" accept="image/*,.pdf" :disabled="busy" @change="onLicense" />
              <p class="login-hint">演示阶段仅记录文件名，不上传文件。</p>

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
.login-form > .el-button { width: 100%; margin-top: 14px; }
.login-hint { margin: 2px 0 0; color: var(--app-text-muted); font-size: 11px; }
.login-hint b { color: var(--app-accent); }
.login-error { margin: 4px 0 0; color: var(--el-color-danger); font-size: 12px; }
.code-row { display: flex; gap: 8px; }
.code-row .el-input { flex: 1; }
.supplier-panel { margin-top: 2px; }
.form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 11px 14px; }
.form-grid > div { display: grid; gap: 7px; }
.login-file { width: 100%; padding: 8px 10px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface-muted); color: var(--app-text-secondary); font-size: 12px; }
.demo-accounts { display: flex; flex-wrap: wrap; gap: 7px; margin-top: 16px; padding-top: 13px; border-top: 1px dashed var(--app-border); color: var(--app-text-muted); font-size: 11px; }
.demo-accounts button { padding: 4px 9px; border: 1px solid var(--app-border); border-radius: 999px; background: var(--app-surface); color: var(--app-text-secondary); cursor: pointer; font-size: 11px; }
.demo-accounts button:hover { border-color: var(--app-accent); color: var(--app-accent); }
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
