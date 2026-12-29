import { apiFileRequest, apiRequest } from "./http";
import {
  validateOperationLogPage,
  validateSupplierAccount,
  validateSupplierAccountUpdate,
} from "./supplierAccount.contract";
import type {
  SupplierAccountDTO,
  SupplierAccountSecurityDTO,
  SupplierLicenseDTO,
  SupplierOperationLogPage,
  UpdateSupplierAccountRequest,
} from "./supplierAccount.types";

// 账户设置只走 `/supplier/account`（读 A/B 线共用的 supplier 表，明文、可写）。
// v0.2.3 原型里没有「主体档案」也没有「资质提交」：这两块的门户接口调用与类型
// 已按任务 09 §2.3 删除，不再保留兼容分支。
export const supplierAccountApi = {
  // 所有响应都过一遍契约校验：regionLocked 缺失必须报错，不能静默渲染成可编辑。
  getAccount: async (): Promise<SupplierAccountDTO> =>
    validateSupplierAccount(await apiRequest<unknown>({ url: "/supplier/account", method: "GET" })),
  updateAccount: async (payload: UpdateSupplierAccountRequest): Promise<SupplierAccountDTO> => {
    const body = validateSupplierAccountUpdate(payload);
    return validateSupplierAccount(
      await apiRequest<unknown>({
        url: "/supplier/account",
        method: "PUT",
        data: body,
        // 写操作挂幂等（项目红线）；scope 固定，payload 变化由后端按幂等键拦截。
        idempotency: { scope: "supplier:account:update", payload: body },
      }),
    );
  },
  listOperationLogs: async (query: { page?: number; size?: number } = {}): Promise<SupplierOperationLogPage> => {
    const page = query.page ?? 1;
    const size = query.size ?? 20;
    return validateOperationLogPage(
      await apiRequest<unknown>({
        url: "/supplier/account/operation-logs",
        method: "GET",
        params: { page, size },
      }),
      page,
      size,
    );
  },
  /** 上传/替换企业证明。文件单独走一条接口（multipart），返回落库后的 fileRef。 */
  uploadLicense: async (file: File, operatorName?: string): Promise<SupplierLicenseDTO> => {
    const form = new FormData();
    form.append("file", file);
    if (operatorName?.trim()) form.append("operator_name", operatorName.trim());
    const result = (await apiRequest<unknown>({
      url: "/supplier/account/license",
      method: "POST",
      data: form,
    })) as Partial<SupplierLicenseDTO> | null;
    if (!result || typeof result.name !== "string" || typeof result.fileRef !== "string") {
      throw new Error("企业证明上传响应不符合约定，请重新上传。");
    }
    return {
      ...(typeof result.id === "string" && result.id ? { id: result.id } : {}),
      name: result.name,
      fileRef: result.fileRef,
      ...(typeof result.uploadedBy === "string" && result.uploadedBy ? { uploadedBy: result.uploadedBy } : {}),
      ...(result.uploadedAt ? { uploadedAt: result.uploadedAt } : {}),
    };
  },
  fetchLicenseFile: async (licenseId: string, inline = false) =>
    apiFileRequest({
      url: `/supplier/account/licenses/${encodeURIComponent(licenseId)}/file`,
      params: inline ? { inline: 1 } : undefined,
    }),
  getSecurity: async (): Promise<SupplierAccountSecurityDTO> =>
    apiRequest<SupplierAccountSecurityDTO>({ url: "/supplier/account/security", method: "GET" }),
  changePassword: async (payload: { old_password?: string; new_password: string }): Promise<{ must_change_password: boolean }> =>
    apiRequest<{ must_change_password: boolean }>({
      url: "/supplier/account/security/password",
      method: "POST",
      data: payload,
    }),
  sendSecurityOtp: async (payload: {
    scene: "reset_password" | "verify_identity" | "bind_phone";
    phone?: string;
  }): Promise<{ expires_in: number; retry_after: number }> =>
    apiRequest<{ expires_in: number; retry_after: number }>({
      url: "/supplier/account/security/otp/send",
      method: "POST",
      data: payload,
    }),
  resetPasswordByOtp: async (payload: { code: string; new_password: string }): Promise<{ must_change_password: boolean }> =>
    apiRequest<{ must_change_password: boolean }>({
      url: "/supplier/account/security/password/reset",
      method: "POST",
      data: payload,
    }),
  rebindPhone: async (payload: { old_code: string; new_phone: string; new_code: string }): Promise<{ phone: string }> =>
    apiRequest<{ phone: string }>({
      url: "/supplier/account/security/phone/rebind",
      method: "POST",
      data: payload,
    }),
};
