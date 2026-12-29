import type { SubjectCreditTotal, SubjectCreditUnrecorded } from "./subjectCreditLine";
import { apiRequest } from "./http";

export interface SupplierModelOption {
  id: string;
  name: string;
  company: string;
  model_type: string;
  official_id: string;
}

export interface ApprovalRow {
  id: number;
  supplier_id: number;
  supplier_name: string;
  region: string;
  status: string;
  row_count: number;
  first_model: boolean;
  submitted_at: string;
  submitter: string;
  kind: string;
  /** 驳回时的乐观锁版本 */
  revision: number;
}

export interface SupplierWorkspaceRow {
  credit_totals?: SubjectCreditTotal[];
  credit_unrecorded?: SubjectCreditUnrecorded[];
  credit_needs_review?: boolean;
  registration_country?: string;
  deployment_node?: string;
  access_operators?: string[];
  id: number;
  name: string;
  internal_remark?: string;
  aliases?: string[];
  region: string;
  phone: string;
  resource_count: number;
  credit_amount: string;
  /** MULTI_CURRENCY：该主体有多条不同币种的当前授信，单一金额无法表达（需求 10）。 */
  credit_status: "AVAILABLE" | "NOT_RECORDED" | "AMBIGUOUS_VERSION" | "INVALID_LEGACY_AMOUNT" | "MULTI_CURRENCY";
  /** 当前授信所在链的币种（需求 10）：单链时有值，多链为空。 */
  credit_currency?: string;
  settlement_currency: string;
  /** settlement_currency 的同值别名（v2 契约名）。 */
  settle_currency?: string;
  /** 商务主体属性；空串表示历史未登记（前端显示「待核对」）。 */
  subject_attribute?: "" | "DOMESTIC" | "OVERSEAS";
  tax_rate: string;
  contract_status: "办理中" | "已归档" | "未登记";
  cooperation_stage: string;
  handling_status: string;
  /** 平台／资源覆盖（2026-11）：已登记的平台，如「国内、海外」；未登记为空串。 */
  platform_coverage?: string;
}

export interface SupplierWorkspaceQuery {
  page: number;
  size: number;
  keyword?: string;
  region?: string;
  deployment_node?: string;
  contract_status?: "办理中" | "已归档" | "未登记";
  cooperation_stage?: string;
  handling_status?: string;
  sort_by?: "id" | "name" | "region" | "registration_country" | "deployment_node" | "resource_count" | "access_operators" | "tax_rate" | "subject_classification" | "contract_status" | "cooperation_stage" | "handling_status";
  sort_order?: "asc" | "desc";
}

export interface SupplierWorkspacePage {
  list: SupplierWorkspaceRow[];
  total: number;
  page: number;
  size: number;
}

export interface ApprovalHistoryRow {
  id: number;
  supplier_id: number;
  supplier_name: string;
  kind: string;
  status: string;
  region: string;
  row_count: number;
  approver: string;
  approved_at: string;
  result: string;
  note: string;
}

export interface CreateSubmissionPayload {
  model_id: number;
  supplier_model_name: string;
  coefficient: string;
}

export interface ApprovePayload {
  test_assignee_id: number;
  contract_assignee_id?: number;
  reason: string;
}

export const supplyChainApi = {
  standardModels: async (): Promise<SupplierModelOption[]> => {
    const data = await apiRequest<{ list: SupplierModelOption[] }>({ url: "/supplier/standard-models", method: "GET" });
    return data.list;
  },

  createSubmission: async (payload: CreateSubmissionPayload): Promise<number> => {
    const data = await apiRequest<{ submission_id: number }>({
      url: "/supplier/submissions",
      method: "POST",
      data: payload,
      idempotency: { scope: "supplier:submission", payload },
    });
    return data.submission_id;
  },

  suppliers: async (query: SupplierWorkspaceQuery): Promise<SupplierWorkspacePage> => {
    return apiRequest<SupplierWorkspacePage>({ url: "/internal/supply/suppliers", method: "GET", params: query });
  },

  approvalHistory: async (signal?: AbortSignal): Promise<ApprovalHistoryRow[]> => {
    const data = await apiRequest<{ list: ApprovalHistoryRow[] }>({ url: "/internal/approvals/history", method: "GET", signal });
    return data.list;
  },

  approvals: async (signal?: AbortSignal): Promise<ApprovalRow[]> => {
    const data = await apiRequest<{ list: ApprovalRow[] }>({ url: "/internal/approvals/submissions", method: "GET", signal });
    return data.list;
  },

  approve: async (id: number, payload: ApprovePayload): Promise<void> => {
    await apiRequest({
      url: `/internal/approvals/submissions/${id}/approve`,
      method: "POST",
      data: payload,
      idempotency: { scope: `approval:approve:${id}`, payload },
    });
  },

  reject: async (id: number, expectedRevision: number, reason: string): Promise<void> => {
    const data = { expected_revision: expectedRevision, reason: reason.trim() };
    await apiRequest({
      url: `/internal/approvals/submissions/${id}/reject`,
      method: "POST",
      data,
      idempotency: { scope: `approval:reject:${id}`, payload: data },
    });
  },
};
