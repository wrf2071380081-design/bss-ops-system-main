import { apiFileRequest, apiRequest } from "./http";
import type { SupplierProofUploadPayload } from "./auth";
import type { SupplierLicenseDTO } from "./supplierAccount.types";
import { buildSupplierEntitySave, normalizeSupplierEntity, normalizeSupplierEntityPage, normalizeSupplierQualification, normalizeSupplierQualificationPage, normalizeSupplierTestConfig, type SupplierEntityDTO, type SupplierEntityForm, type SupplierQualificationDTO, type SupplierQualificationMetadata, type SupplierTestConfigDTO } from "./supplierEntities.contract";
import { normalizeSupplierMergePreview } from "./supplierMerge.contract";

const base = "/internal/supplier-entities";

export interface InternalSupplierOnboardPayload {
  name: string;
  registration_country: string;
  registration_no: string;
  deployment_node: "CN" | "OVERSEAS";
  internal_remark?: string;
  contact: string;
  contact_title?: string;
  phone: string;
  code: string;
  proofs: SupplierProofUploadPayload[];
  auth_confirmed: boolean;
}

export interface InternalSupplierOnboardResult {
  id: string;
  account_id: string;
  name: string;
  registration_country: string;
  registration_no: string;
  deployment_node: "CN" | "OVERSEAS";
  subject_attribute: string;
  settlement_currency: string;
  tax_rate: string | null;
  internal_remark: string;
  contact: string;
  contact_title: string;
  login_id: string;
  phone: string;
  initial_password: string;
  must_change_password: boolean;
  auth_confirmed: boolean;
  auth_operator_id: string;
  auth_operator_name: string;
  auth_confirmed_at: string;
}

async function qualificationFileBase64(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  const chunkSize = 0x8000;
  for (let index = 0; index < bytes.length; index += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(index, index + chunkSize));
  }
  return btoa(binary);
}

export const supplierEntitiesApi = {
  async list(params: { page: number; size: number; keyword?: string; region?: string; pendingClaim?: boolean; sortBy?: "region" | "registration_country" | "subject_attribute" | "name" | "id"; sortOrder?: "asc" | "desc" }, signal?: AbortSignal) {
    // 待认领筛选走服务端（pending_claim=1），不在前端过滤整页。
    // 需求 11：组合列两个排序键也走服务端——本列表是分页的，前端排序只排得到当前页。
    const { pendingClaim, sortBy, sortOrder, ...rest } = params;
    const query = {
      ...rest,
      ...(pendingClaim ? { pending_claim: 1 } : {}),
      ...(sortBy ? { sort_by: sortBy } : {}),
      ...(sortOrder ? { sort_order: sortOrder } : {}),
    };
    return normalizeSupplierEntityPage(await apiRequest<unknown>({ url: base, params: query, signal }), params.page, params.size);
  },
  /**
   * 变更归属采购人。assignment_log 是只追加的流水，这里只发「新人」，
   * 旧人由后端读最新一条得出，前端不参与。
   */
  async changeBuyer(id: string, staffID: string, reason: string, lifecycle: string) {
    const url = `${base}/${id}/buyer`;
    const body = { staff_id: staffID, reason: reason.trim() };
    return apiRequest<{ buyer_id: string; buyer_name: string; revision: string }>({
      method: "POST", url, data: body, idempotency: { scope: url, payload: body, lifecycle },
    });
  },
  async get(id: string, signal?: AbortSignal) {
    return normalizeSupplierEntity(await apiRequest<unknown>({ url: `${base}/${id}`, signal }));
  },
  async qualifications(id: string, page = 1, size = 20, signal?: AbortSignal) {
    const value = await apiRequest<unknown>({ url: `${base}/${id}/qualifications`, params: { page, size }, signal });
    return normalizeSupplierQualificationPage(value, id, page, size);
  },
  async testConfig(id: string, signal?: AbortSignal): Promise<SupplierTestConfigDTO> {
    return normalizeSupplierTestConfig(await apiRequest<unknown>({ url: `${base}/${id}/test-config`, signal }), id);
  },
  async saveTestConfig(id: string, input: { baseURL: string; apiKey: string; expectedRevision: string; reason: string }, lifecycle: string): Promise<SupplierTestConfigDTO> {
    const url = `${base}/${id}/test-config`;
    const body = { base_url: input.baseURL.trim(), api_key: input.apiKey, expected_revision: input.expectedRevision, reason: input.reason.trim() };
    return normalizeSupplierTestConfig(await apiRequest<unknown>({ method: "PUT", url, data: body,
      idempotency: { scope: url, payload: body, lifecycle },
    }), id);
  },
  async uploadQualification(id: string, input: { name: string; file: File; reason: string; metadata?: SupplierQualificationMetadata }, lifecycle: string) {
    const url = `${base}/${id}/qualifications`;
    const body = { name: input.name.trim(), file_name: input.file.name, content_base64: await qualificationFileBase64(input.file), reason: input.reason.trim(),
      ...(input.metadata ? { qualification_type: input.metadata.qualification_type, valid_from: input.metadata.valid_from || "", valid_to: input.metadata.valid_to || "" } : {}) };
    return normalizeSupplierQualification(await apiRequest<unknown>({ method: "POST", url, data: body,
      idempotency: { scope: url, payload: body, lifecycle },
    }), id);
  },
  async updateQualification(id: string, qualificationID: string, input: SupplierQualificationMetadata & { name: string; expected_revision: string; reason: string }, lifecycle: string): Promise<SupplierQualificationDTO> {
    const url = `${base}/${id}/qualifications/${qualificationID}`;
    const body = { name: input.name.trim(), qualification_type: input.qualification_type, valid_from: input.valid_from || "", valid_to: input.valid_to || "",
      expected_revision: input.expected_revision, reason: input.reason.trim() };
    return normalizeSupplierQualification(await apiRequest<unknown>({ method: "PUT", url, data: body,
      idempotency: { scope: url, payload: body, lifecycle },
    }), id);
  },
  async qualificationFile(id: string, qualificationID: string) {
    return apiFileRequest({ url: `${base}/${id}/qualifications/${qualificationID}/file` });
  },
  async licenses(id: string, signal?: AbortSignal): Promise<SupplierLicenseDTO[]> {
    const res = await apiRequest<{ list?: SupplierLicenseDTO[] }>({ url: `${base}/${id}/licenses`, signal });
    return Array.isArray(res?.list) ? res.list : [];
  },
  async fetchLicenseFile(id: string, licenseID: string, inline = false): Promise<Blob> {
    return apiFileRequest({
      url: `${base}/${id}/licenses/${encodeURIComponent(licenseID)}/file`,
      params: inline ? { inline: 1 } : undefined,
    });
  },
  async mergePreview(sourceID: string, targetID: string, signal?: AbortSignal) {
    const value = await apiRequest<unknown>({ method: "POST", url: `${base}/${sourceID}/merge-preview`, data: { target_supplier_id: targetID }, signal });
    return normalizeSupplierMergePreview(value, sourceID, targetID);
  },
  async sendOnboardOtp(phone: string) {
    return apiRequest<{ expires_in: number; retry_after: number }>({
      method: "POST",
      url: `${base}/otp/send`,
      data: { phone: phone.trim() },
    });
  },

  async onboard(payload: InternalSupplierOnboardPayload, lifecycle: string) {
    return apiRequest<InternalSupplierOnboardResult>({
      method: "POST",
      url: base,
      data: payload,
      idempotency: { scope: base, payload, lifecycle },
    });
  },

  async save(form: SupplierEntityForm, reason: string, lifecycle: string, current?: SupplierEntityDTO) {
    const body = buildSupplierEntitySave(form, reason, current?.revision);
    const url = current ? `${base}/${current.id}` : base;
    return normalizeSupplierEntity(await apiRequest<unknown>({ method: current ? "PUT" : "POST", url, data: body,
      idempotency: { scope: url, payload: body, lifecycle },
    }));
  },
};
