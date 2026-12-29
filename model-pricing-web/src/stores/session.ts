import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { PERMISSIONS } from "../domain/permissions";
import { role as legacyRole } from "../session";
import type { Role as LegacyRole } from "../types";
import { usePermissionStore } from "./permission";
import type { LoginResult } from "../api/auth";
import { assertContractId } from "../domain/contractId";

export type PortalType = "internal" | "supplier" | "customer";
export type DevIdentityKey =
  | "MODEL_OPS"
  | "PURCHASING"
  | "RETRO_OP"
  | "PRICING_OP"
  | "FINANCE_OP"
  | "ADMIN_OP"
  | "VIEWER"
  | "SUPPLIER"
  | "CUSTOMER";

export interface CurrentUser {
  id: string;
  name: string;
  roleLabel: string;
  roleCodes?: string[];
  identityKey?: DevIdentityKey;
  canApproveSupplier?: boolean;
  /** 客户报价审批权：只有超管/领导为 true（销售虽持 M9:A 也不能审）。 */
  canApproveCustomerQuote?: boolean;
  supplierName?: string;
  supplierRegion?: string;
  mustChangePassword?: boolean;
  staffId?: number;
}

interface DevIdentity {
  user: CurrentUser & { identityKey: DevIdentityKey };
  portal: PortalType;
  permissionCodes: string[];
  legacyRole: LegacyRole;
}

const allViewPermissions = Object.entries(PERMISSIONS)
  .filter(([name]) => name.endsWith("_VIEW"))
  .map(([, code]) => code);

export const DEV_IDENTITIES: Record<DevIdentityKey, DevIdentity> = {
  MODEL_OPS: {
    portal: "internal",
    legacyRole: "MODEL_OPS",
    user: {
      id: "dev-model-ops",
      name: "林悦",
      roleLabel: "模型运营",
      identityKey: "MODEL_OPS",
    },
    permissionCodes: [
      PERMISSIONS.MODEL_VIEW,
      PERMISSIONS.MODEL_EDIT,
      PERMISSIONS.MODEL_APPROVE,
      PERMISSIONS.PRICE_SYNC_VIEW,
      PERMISSIONS.PRICE_SYNC_EDIT,
      PERMISSIONS.PRICE_SYNC_APPROVE,
      PERMISSIONS.SUPPLIER_VIEW,
      PERMISSIONS.SUPPLIER_APPROVE,
      PERMISSIONS.AUDIT_VIEW,
      PERMISSIONS.ALERT_VIEW,
      PERMISSIONS.ALERT_HANDLE,
    ],
  },
  PRICING_OP: {
    portal: "internal",
    legacyRole: "PRICING_OP",
    user: {
      id: "dev-pricing-ops",
      name: "周婷",
      roleLabel: "定价运营",
      roleCodes: ["PRICING_OP"],
      identityKey: "PRICING_OP",
    },
    permissionCodes: [
      PERMISSIONS.MODEL_EDIT,
      PERMISSIONS.MODEL_VIEW,
      PERMISSIONS.PRICE_SYNC_VIEW,
      PERMISSIONS.PRICE_SYNC_APPROVE,
      PERMISSIONS.SUPPLIER_QUOTE_VIEW,
      PERMISSIONS.COST_VIEW,
      // 批次 3a：成本参数配置改 M5:C（后端 PUT /cost/params 同步改挂）；
      // M5:E 已收窄为「主供应商锁定」，归 PROCUREMENT，PRICING_OP 不再持有。
      PERMISSIONS.COST_CONFIG,
      PERMISSIONS.PRICING_POLICY_VIEW,
      PERMISSIONS.PRICING_POLICY_EDIT,
      PERMISSIONS.PRICE_BOOK_VIEW,
      PERMISSIONS.PRICE_BOOK_EDIT,
      PERMISSIONS.PRICE_BOOK_APPROVE,
      PERMISSIONS.CUSTOMER_QUOTE_VIEW,
      PERMISSIONS.CUSTOMER_QUOTE_EDIT,
      PERMISSIONS.CUSTOMER_QUOTE_APPROVE,
      PERMISSIONS.CUSTOMER_VIEW,
      PERMISSIONS.ALERT_VIEW,
      PERMISSIONS.ALERT_HANDLE,
    ],
  },
  FINANCE_OP: {
    portal: "internal",
    legacyRole: "VIEWER",
    user: {
      id: "dev-finance-ops",
      name: "许宁",
      roleLabel: "财务运营",
      roleCodes: ["FINANCE"],
      identityKey: "FINANCE_OP",
    },
    permissionCodes: [
      PERMISSIONS.CUSTOMER_VIEW,
      PERMISSIONS.FINANCE_VIEW,
      PERMISSIONS.FINANCE_EDIT,
      PERMISSIONS.AUDIT_VIEW,
      PERMISSIONS.ALERT_VIEW,
      PERMISSIONS.ALERT_HANDLE,
    ],
  },
  ADMIN_OP: {
    portal: "internal",
    legacyRole: "VIEWER",
    user: {
      id: "dev-admin-ops",
      name: "顾言",
      roleLabel: "系统管理员",
      // 账号管理（/internal/accounts）按 ROLE_REQUIREMENTS 只认 PLATFORM_ADMIN 角色 code，
      // 本身份既然是「本地开发等价超管」，就必须带上这个 code，否则本地也进不去。
      roleCodes: ["PLATFORM_ADMIN"],
      identityKey: "ADMIN_OP",
      canApproveSupplier: true,
      // 本地开发身份等价于超管：客户报价审批页签要能进（真实后端靠 000066 标记位）。
      canApproveCustomerQuote: true,
    },
    permissionCodes: [
      PERMISSIONS.CUSTOMER_VIEW,
      PERMISSIONS.CUSTOMER_EDIT,
      PERMISSIONS.ORG_PERMISSION_VIEW,
      PERMISSIONS.ORG_PERMISSION_CONFIGURE,
      PERMISSIONS.AUDIT_VIEW,
      PERMISSIONS.ALERT_VIEW,
    ],
  },
  PURCHASING: {
    portal: "internal",
    legacyRole: "VIEWER",
    user: {
      id: "dev-purchasing",
      name: "陈昊",
      roleLabel: "采购审批",
      identityKey: "PURCHASING",
    },
    permissionCodes: [
      PERMISSIONS.SUPPLIER_VIEW,
      PERMISSIONS.SUPPLIER_QUOTE_VIEW,
      PERMISSIONS.SUPPLIER_QUOTE_APPROVE,
      PERMISSIONS.SUPPLIER_QUOTE_EDIT,
      PERMISSIONS.COST_VIEW,
      PERMISSIONS.ALERT_VIEW,
      PERMISSIONS.ALERT_HANDLE,
    ],
  },
  RETRO_OP: {
    portal: "internal",
    legacyRole: "VIEWER",
    user: {
      id: "dev-retro-op",
      name: "特权补录员",
      roleLabel: "报价补录",
      identityKey: "RETRO_OP",
    },
    permissionCodes: [
      PERMISSIONS.SUPPLIER_QUOTE_VIEW,
      PERMISSIONS.SUPPLIER_QUOTE_PRIVILEGE,
    ],
  },
  VIEWER: {
    portal: "internal",
    legacyRole: "VIEWER",
    user: {
      id: "dev-viewer",
      name: "只读观察员",
      roleLabel: "全模块只读",
      identityKey: "VIEWER",
    },
    permissionCodes: allViewPermissions,
  },
  SUPPLIER: {
    portal: "supplier",
    legacyRole: "VIEWER",
    user: {
      id: "dev-supplier",
      name: "云桥科技",
      roleLabel: "供应商操作员",
      identityKey: "SUPPLIER",
    },
    permissionCodes: [],
  },
  CUSTOMER: {
    portal: "customer",
    legacyRole: "VIEWER",
    user: {
      id: "dev-customer",
      name: "蓝海电商",
      roleLabel: "客户操作员",
      identityKey: "CUSTOMER",
    },
    permissionCodes: [],
  },
};

const STORAGE_KEY = "model-pricing-session-v1";
const authEnabled = import.meta.env.VITE_AUTH_ENABLED !== "false";
export const devAuthBypass = import.meta.env.DEV && !authEnabled;
export const authConfigurationBlocked = !import.meta.env.DEV && !authEnabled;

export const useSessionStore = defineStore("session", () => {
  const token = ref<string | null>(null);
  const user = ref<CurrentUser | null>(null);
  const portal = ref<PortalType | null>(null);
  const permissionCodes = ref<string[]>([]);
  const initialized = ref(false);
  const isDevSession = ref(false);
  const isAuthenticated = computed(() => Boolean(user.value));

  /**
   * 持久化登录态。
   *
   * 之前只持久化 dev 会话，真实 token 只放内存，注释写「等后端支持安全恢复」——
   * 结果是**每次刷新都回登录页**，而供应商登录要收短信，开关 VPN 来回折腾，
   * 体验极差（2026-12-03 反馈）。
   *
   * 现在把 token + 用户快照存 sessionStorage：
   * - 刷新仍在（同一标签页），关闭标签页即失效，比 localStorage 收敛
   * - 不做跨标签页共享，配合服务端 12 小时会话 TTL 使用
   * 真正的安全方案是 httpOnly Cookie，需要后端支持，届时只需替换这一处。
   */
  function persist() {
    if (!user.value || !portal.value) return;
    try {
      sessionStorage.setItem(
        STORAGE_KEY,
        JSON.stringify({
          token: token.value,
          user: user.value,
          portal: portal.value,
          permissionCodes: permissionCodes.value,
          isDevSession: isDevSession.value,
        }),
      );
    } catch { /* 存储不可用（隐私模式）时退化为内存态，不影响本次会话 */ }
  }

  function startDevSession(identityKey: DevIdentityKey) {
    if (!devAuthBypass) return false;
    const identity = DEV_IDENTITIES[identityKey];
    token.value = null;
    user.value = identity.user;
    portal.value = identity.portal;
    permissionCodes.value = [...identity.permissionCodes];
    isDevSession.value = true;
    initialized.value = true;
    // Temporary bridge for the existing model/sync Mock pages during migration.
    legacyRole.value = identity.legacyRole;
    usePermissionStore().rebuild(permissionCodes.value, identity.user.roleCodes);
    persist();
    return true;
  }

  function startDevSessionForPortal(targetPortal: PortalType) {
    const defaults: Record<PortalType, DevIdentityKey> = {
      internal: "MODEL_OPS",
      supplier: "SUPPLIER",
      customer: "CUSTOMER",
    };
    return startDevSession(defaults[targetPortal]);
  }

  function restoreSession() {
    if (initialized.value) return;
    // 先尝试恢复真实登录态（刷新页面时 token 仍在 sessionStorage）。
    try {
      const saved = JSON.parse(sessionStorage.getItem(STORAGE_KEY) || "null") as {
        token?: string | null;
        user?: CurrentUser | null;
        portal?: PortalType | null;
        permissionCodes?: string[];
        isDevSession?: boolean;
      } | null;
      if (saved?.user && saved?.portal && (saved.token || saved.isDevSession)) {
        token.value = saved.token ?? null;
        user.value = saved.user;
        portal.value = saved.portal;
        permissionCodes.value = Array.isArray(saved.permissionCodes) ? saved.permissionCodes : [];
        isDevSession.value = Boolean(saved.isDevSession);
        initialized.value = true;
        usePermissionStore().rebuild(permissionCodes.value, saved.user.roleCodes);
        return;
      }
      if (!saved?.user) sessionStorage.removeItem(STORAGE_KEY);
    } catch {
      sessionStorage.removeItem(STORAGE_KEY);
    }
    if (devAuthBypass) {
      try {
        const saved = JSON.parse(sessionStorage.getItem(STORAGE_KEY) || "null") as {
          identityKey?: DevIdentityKey;
        } | null;
        if (saved?.identityKey && DEV_IDENTITIES[saved.identityKey]) {
          startDevSession(saved.identityKey);
          return;
        }
      } catch {
        sessionStorage.removeItem(STORAGE_KEY);
      }
      startDevSession("MODEL_OPS");
      return;
    }
    // Bearer credentials stay in memory until the backend supports secure restoration.
    initialized.value = true;
  }

  function clear() {
    token.value = null;
    user.value = null;
    portal.value = null;
    permissionCodes.value = [];
    isDevSession.value = false;
    initialized.value = true;
    sessionStorage.removeItem(STORAGE_KEY);
    usePermissionStore().clear();
  }

  function startSession(result: LoginResult, targetPortal: PortalType, loginID: string) {
    const snapshot = result?.snapshot;
    if (!result?.token || typeof result.token !== "string" || !snapshot ||
        snapshot.portal_type !== targetPortal.toUpperCase() ||
        (snapshot.perms !== null && (!Array.isArray(snapshot.perms) || snapshot.perms.some(p => typeof p !== "string"))) ||
        (snapshot.roles !== null && (!Array.isArray(snapshot.roles) || snapshot.roles.some(r => !r || typeof r.code !== "string")))) {
      throw new Error("登录响应不符合约定，请联系管理员。");
    }
    assertContractId(snapshot.account_id);
    assertContractId(snapshot.operator_id);
    clear();
    token.value = result.token;
    portal.value = targetPortal;
    const roleCodes = snapshot.roles?.map(r => r.code) || [];
    // 角色显示名优先取服务端 role.name（领导 / 员工 / 模型运营…），旧服务端没有该字段时退回角色码。
    const roleNames = (snapshot.roles || []).map(r => r.name || r.code).filter(Boolean);
    user.value = { id: String(snapshot.account_id), name: snapshot.staff_name || loginID, roleCodes,
      canApproveSupplier: Boolean(snapshot.can_approve_supplier),
      canApproveCustomerQuote: Boolean(snapshot.can_approve_customer_quote),
      supplierName: snapshot.supplier_name,
      supplierRegion: snapshot.supplier_region,
      mustChangePassword: Boolean(snapshot.must_change_password),
      staffId: snapshot.staff_id ? Number(snapshot.staff_id) : undefined,
      roleLabel: roleNames.join(" / ") || (targetPortal === "internal" ? "内部用户" : targetPortal === "supplier" ? "供应商" : "客户") };
    permissionCodes.value = [...(snapshot.perms || [])];
    legacyRole.value = "VIEWER";
    usePermissionStore().rebuild(permissionCodes.value, roleCodes);
    // 登录成功后落盘，刷新页面可恢复（见 persist 说明）。
    persist();
  }

  function setMustChangePassword(flag: boolean) {
    if (!user.value) return;
    user.value = { ...user.value, mustChangePassword: flag };
    persist();
  }

  return {
    token,
    user,
    portal,
    permissionCodes,
    initialized,
    isDevSession,
    isAuthenticated,
    restoreSession,
    startDevSession,
    startDevSessionForPortal,
    clear,
    startSession,
    setMustChangePassword,
  };
});
