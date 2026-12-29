<script setup lang="ts">
import BrandLogo from "../components/BrandLogo.vue";
import { computed, onMounted, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { logout } from "../api/auth";
import { ApiError } from "../domain/common";
import { useSessionStore } from "../stores/session";
import { supplierAccountApi } from "../api/supplierAccount";

const route = useRoute();
const router = useRouter();
const session = useSessionStore();
const loggingOut = ref(false);
// 待认领（v2 任务 08）：自助注册的企业在平台认领前没有归属采购人，
// 申报/模型这类页面还打不开。这里先给出人话说明，别让用户撞「记录不存在」。
const pendingClaim = ref(false);
// 认领前只有「账户设置」可用（它读 supplier 表本身，不依赖主体档案）。
const lockedPaths = ["/supplier/home", "/supplier/models"];
const isLocked = (path: string) => pendingClaim.value && lockedPaths.includes(path);

// 0.4.5 需求 2.2：内部开户账号首次登录强制改密（直接输入新密码和确认密码，确定即完成）。
const mustChangePassword = computed(() => Boolean(session.user?.mustChangePassword));
const firstPwdForm = reactive({ password: "", confirm: "" });
const firstPwdSaving = ref(false);
const firstPwdError = ref("");

async function submitFirstPasswordChange() {
  if (firstPwdSaving.value) return;
  firstPwdError.value = "";
  const pwd = firstPwdForm.password;
  if (pwd.length < 8 || pwd.length > 64 || !/[A-Za-z]/.test(pwd) || !/\d/.test(pwd)) {
    firstPwdError.value = "新密码须为 8～64 位，且同时包含字母和数字。";
    return;
  }
  if (pwd !== firstPwdForm.confirm) {
    firstPwdError.value = "两次输入的密码不一致。";
    return;
  }
  firstPwdSaving.value = true;
  try {
    await supplierAccountApi.changePassword({ new_password: pwd });
    session.setMustChangePassword(false);
    firstPwdForm.password = "";
    firstPwdForm.confirm = "";
    ElMessage.success("密码修改成功，请继续使用系统");
  } catch (cause) {
    firstPwdError.value = cause instanceof ApiError ? cause.message : cause instanceof Error ? cause.message : "密码修改失败，请重试。";
  } finally {
    firstPwdSaving.value = false;
  }
}

onMounted(async () => {
  try {
    pendingClaim.value = (await supplierAccountApi.getAccount()).pendingClaim;
  } catch { /* 读不到账户就不打扰用户 */ }
  try {
    const sec = await supplierAccountApi.getSecurity();
    session.setMustChangePassword(Boolean(sec.must_change_password));
  } catch { /* 兜底同步失败保留本地登录态标记 */ }
  // 认领前「申报 / 模型管理」会撞 404 记录不存在：直接把人送到账户设置页，
  // 配合顶部提示说清原因，而不是让他在报错页里打转。
  if (pendingClaim.value && lockedPaths.includes(route.path)) {
    void router.replace("/supplier/account");
  }
});

// 菜单与顺序逐字对齐 v0.2.3 原型：['申报','模型管理','账户设置']
// （Token-Ops-v0.2.3.html：portal?['申报','模型管理','账户设置'].map(...)）
const menu = [
  { path: "/supplier/home", label: "申报", mark: "▤" },
  { path: "/supplier/models", label: "模型管理", mark: "◇" },
  { path: "/supplier/account", label: "账户设置", mark: "○" },
];

function isActive(path: string) {
  if (path === "/supplier/home") return route.path === path;
  return route.path === path || route.path.startsWith(`${path}/`);
}

function goBack() {
  const prev = typeof window !== "undefined" && typeof window.history.state?.back === "string"
    ? window.history.state.back
    : "";
  const isSupplierPortalPage = prev.startsWith("/supplier/") && !prev.startsWith("/supplier/login");
  if (isSupplierPortalPage) {
    router.back();
    return;
  }
  if (route.path !== "/supplier/home") {
    void router.push("/supplier/home");
  }
}

async function signOut() {
  if (loggingOut.value) return;
  loggingOut.value = true;
  try {
    if (session.token) await logout("supplier");
  } catch {
    // 会话已过期也允许清理本地状态。
  } finally {
    session.clear();
    loggingOut.value = false;
    await router.replace("/supplier/login");
  }
}
</script>

<template>
  <div class="supplier-shell">
    <aside class="supplier-sidebar">
      <router-link class="supplier-brand" to="/supplier/home">
        <BrandLogo :size="30" />
        <span class="supplier-brand__name">Token Operation Platform</span>
      </router-link>

      <div class="supplier-group">业务运营</div>
      <nav class="supplier-nav" aria-label="供应商导航">
        <router-link
          v-for="item in menu"
          :key="item.path"
          :to="isLocked(item.path) ? route.path : item.path"
          class="supplier-nav__item"
          :class="{ 'is-active': isActive(item.path), 'is-locked': isLocked(item.path) }"
          :aria-disabled="isLocked(item.path)"
          :title="isLocked(item.path) ? '平台认领后可用' : ''"
          @click="isLocked(item.path) && $event.preventDefault()"
        >
          <span class="supplier-nav__mark">{{ item.mark }}</span>
          <span>{{ item.label }}</span>
          <small v-if="isLocked(item.path)" class="supplier-nav__badge">待认领</small>
        </router-link>
      </nav>

      <div class="supplier-sidebar__footer">
        <router-link class="supplier-link" to="/internal/login">返回内部登录</router-link>
        <button type="button" class="supplier-logout" :disabled="loggingOut" @click="signOut">退出登录</button>
      </div>
    </aside>

    <div class="supplier-main">
      <header class="supplier-topbar">
        <button type="button" class="supplier-back" @click="goBack">← 返回上一页</button>
        <span class="supplier-topbar__title">供应商报价系统</span>
      </header>
      <main class="supplier-content">
        <el-alert
          v-if="pendingClaim"
          class="supplier-pending"
          type="info"
          show-icon
          :closable="false"
          title="平台正在核对你的企业资料"
          description="认领通过后即可提交申报、管理模型并维护资料。当前可先完善「账户设置」里的联系方式；如需加急，请联系对接的采购人。"
        />
        <router-view />
      </main>
    </div>

    <!-- 首次登录强制改密弹窗：不可关闭，输入新密码与确认密码点确定即完成 -->
    <el-dialog
      :model-value="mustChangePassword"
      title="首次登录请修改初始密码"
      width="min(440px, 92vw)"
      :close-on-click-modal="false"
      :close-on-press-escape="false"
      :show-close="false"
    >
      <p class="first-pwd-hint">当前账号使用内部开户生成的一次性初始密码，为保障账号安全，请设置新的登录密码后继续使用。</p>
      <el-alert v-if="firstPwdError" :title="firstPwdError" type="error" show-icon :closable="false" class="first-pwd-err" />
      <el-form label-position="top" :disabled="firstPwdSaving" @submit.prevent="submitFirstPasswordChange">
        <el-form-item label="新密码" required>
          <el-input v-model="firstPwdForm.password" type="password" show-password autocomplete="new-password" placeholder="8～64 位，同时包含字母和数字" />
        </el-form-item>
        <el-form-item label="确认新密码" required>
          <el-input v-model="firstPwdForm.confirm" type="password" show-password autocomplete="new-password" placeholder="请再次输入新密码" @keyup.enter="submitFirstPasswordChange" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button type="primary" :loading="firstPwdSaving" @click="submitFirstPasswordChange">确定</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.supplier-shell { display: flex; min-height: 100vh; background: var(--app-bg); }
.supplier-sidebar { position: sticky; top: 0; align-self: flex-start; display: flex; flex-direction: column; width: 232px; height: 100vh; box-sizing: border-box; padding: 22px 16px; border-right: 1px solid var(--app-border); background: var(--app-surface); overflow-y: auto; }
.supplier-brand { display: flex; align-items: center; gap: 10px; padding: 0 8px; color: var(--app-text-primary); text-decoration: none; }
.supplier-brand__mark { display: grid; width: 38px; height: 38px; place-items: center; border-radius: 10px; background: var(--app-hover-bg); color: var(--app-accent); font-size: 21px; font-weight: 800; }
.supplier-brand b { display: block; font-size: 19px; letter-spacing: -.02em; }
.supplier-brand small { display: block; margin-top: 2px; color: var(--app-text-muted); font-size: 9px; letter-spacing: .14em; }
.supplier-group { margin: 30px 8px 10px; color: var(--app-text-muted); font-size: 11px; }
.supplier-nav { display: grid; gap: 4px; }
.supplier-nav__item { display: flex; align-items: center; gap: 11px; min-height: 42px; padding: 0 12px; border-radius: 10px; color: var(--app-text-secondary); font-size: 13px; text-decoration: none; }
.supplier-nav__item:hover { background: var(--app-surface-muted); color: var(--app-text-primary); }
.supplier-nav__item.is-active { background: var(--app-hover-bg); color: var(--app-accent); font-weight: 650; }
.supplier-nav__item.is-locked { opacity: .5; cursor: not-allowed; }
.supplier-nav__badge { margin-left: auto; padding: 1px 6px; border-radius: 999px; background: var(--app-surface-muted); color: var(--app-text-muted); font-size: 10px; }
.supplier-pending { margin-bottom: 14px; }
.supplier-nav__mark { display: grid; width: 18px; place-items: center; font-size: 14px; }
.supplier-sidebar__footer { display: grid; gap: 8px; margin-top: auto; padding: 14px 8px 4px; border-top: 1px solid var(--app-border); }
.supplier-link { color: var(--app-text-muted); font-size: 12px; text-decoration: none; }
.supplier-link:hover { color: var(--app-accent); }
.supplier-logout { padding: 0; border: 0; background: transparent; color: var(--app-text-muted); cursor: pointer; font-size: 12px; text-align: left; }
.supplier-logout:hover { color: var(--el-color-danger); }
.supplier-main { flex: 1; min-width: 0; }
.supplier-topbar { display: flex; align-items: center; gap: 16px; height: 60px; padding: 0 28px; border-bottom: 1px solid var(--app-border); background: var(--app-surface); }
.supplier-back { padding: 6px 13px; border: 1px solid var(--app-border); border-radius: 8px; background: var(--app-surface); color: var(--app-text-secondary); cursor: pointer; font-size: 12px; }
.supplier-back:hover { border-color: var(--app-accent); color: var(--app-accent); }
.supplier-topbar__title { color: var(--app-text-muted); font-size: 13px; }
.supplier-content { max-width: 1120px; padding: 28px 32px 40px; }
.first-pwd-hint { margin: 0 0 14px; color: var(--app-text-muted); font-size: 13px; line-height: 1.5; }
.first-pwd-err { margin-bottom: 12px; }
@media (max-width: 760px) { .supplier-sidebar { width: 190px; }.supplier-content { padding: 22px 18px; } }
</style>
