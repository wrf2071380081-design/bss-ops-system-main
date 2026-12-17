import { apiFileRequest, apiRequest } from "./http";
import { buildSupplierEntitySave, normalizeSupplierEntity, normalizeSupplierEntityPage, normalizeSupplierQualification, normalizeSupplierQualificationPage, normalizeSupplierTestConfig, type SupplierEntityDTO, type SupplierEntityForm, type SupplierQualificationDTO, type SupplierQualificationMetadata, type SupplierTestConfigDTO } from "./supplierEntities.contract";
import { normalizeSupplierMergePreview } from "./supplierMerge.contract";

const base = "/internal/supplier-entities";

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
  async list(params: { page: number; size: number; keyword?: string; region?: string; pendingClaim?: boolean; sortBy?: "region" | "subject_attribute" | "name" | "id"; sortOrder?: "asc" | "desc" }, signal?: AbortSignal) {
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
  async mergePreview(sourceID: string, targetID: string, signal?: AbortSignal) {
    const value = await apiRequest<unknown>({ method: "POST", url: `${base}/${sourceID}/merge-preview`, data: { target_supplier_id: targetID }, signal });
    return normalizeSupplierMergePreview(value, sourceID, targetID);
  },
  /**
   * 维护税率（需求 10 §4.3）：留空=未登记（落 NULL），填 0=明确零税率，两者不能合并。
   *
   * taxRate 传 null 表示清空；带 expected_revision 做乐观锁（供应商档案是版本化实体）。
   */
  async updateTaxRate(id: string, input: { taxRate: string | null; note: string; expectedRevision: string }, lifecycle: string) {
    const url = `${base}/${id}/tax-rate`;
    const body = { tax_rate: input.taxRate, expected_revision: input.expectedRevision, note: input.note.trim() };
    return apiRequest<{ tax_rate: string; tax_meta: { by: string; at: string } }>({
      method: "PUT", url, data: body, idempotency: { scope: url, payload: body, lifecycle },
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
