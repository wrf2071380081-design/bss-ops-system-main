import { apiRequest } from "./http";
import type { PortalType } from "../stores/session";

export interface LoginResult {
  token: string;
  snapshot: {
    account_id: number | string;
    portal_type: string;
    operator_id: number | string;
    can_approve_supplier?: boolean;
    /** 客户报价审批权（迁移 000066）：超管/领导 true。有 M9:A 的销售为 false。 */
    can_approve_customer_quote?: boolean;
    /** 内部人员姓名（顶栏展示用，如「林舟」）。 */
    staff_name?: string;
    supplier_name?: string;
    supplier_region?: string;
    must_change_password?: boolean;
    staff_id?: number | string;
    roles: { code: string; name?: string }[] | null;
    perms: string[] | null;
  };
}

export const login = (portal: PortalType, loginID: string, password: string) =>
  apiRequest<LoginResult>({ url: `/${portal}/auth/login`, method: "POST",
    data: { login_id: loginID, password }, anonymous: true });

export const logout = (portal: PortalType) =>
  apiRequest<void>({ url: `/${portal}/auth/logout`, method: "POST", noContent: true });

// 供应商：手机号 + 验证码（当前阶段验证码固定 1234）。
export const loginSupplierMobile = (mobile: string, code: string) =>
  apiRequest<LoginResult>({
    url: "/supplier/auth/login-mobile",
    method: "POST",
    data: { mobile, code },
    anonymous: true,
  });

export interface SupplierProofUploadPayload {
  file_name: string;
  content_base64: string;
}

export interface SupplierRegisterPayload {
  mobile: string;
  code: string;
  password: string;
  company_name: string;
  registration_country: string;
  deployment_node: "CN" | "OVERSEAS";
  credit_code: string;
  contact: string;
  contact_title?: string;
  proofs: SupplierProofUploadPayload[];
  agreement: boolean;
}

export const registerSupplier = (payload: SupplierRegisterPayload) =>
  apiRequest<LoginResult>({
    url: "/supplier/auth/register",
    method: "POST",
    data: payload,
    anonymous: true,
  });

/**
 * 发送短信验证码。
 *
 * 2026-12-03：验证码由 BSS 生成并校验，短信平台只负责发送。
 * 返回 retry_after 供前端做重发倒计时（后端同号冷却也是这个值）。
 */
/**
 * 图形验证码（2026-12-09）：发短信前必须先过它。
 *
 * 返回的 image 是 data:image/png;base64,...，直接塞 <img src>；captcha_id 与用户输入的
 * 图形码一起提交给发码接口，后端校验后立即作废（一次性）。
 */
export const fetchCaptcha = (portal: PortalType) =>
  apiRequest<{ captcha_id: string; image: string }>({
    url: `/${portal}/auth/captcha`,
    method: "GET",
    anonymous: true,
  });

export const sendSupplierOtp = (payload: {
  mobile: string;
  scene: "login" | "register";
  /** 图形验证码：见 fetchCaptcha。 */
  captcha_id: string;
  captcha_code: string;
}) =>
  apiRequest<{ expires_in: number; retry_after: number }>({
    url: "/supplier/auth/otp/send",
    method: "POST",
    data: payload,
    anonymous: true,
  });
