import { apiRequest } from "./http";

/**
 * 客户模型开通申请（2026-12-07 恢复）。
 *
 * 为什么单独一个文件：落库复用 `customer_quote_approval(_row)`，但语义不是「报价审批」——
 * 报价按「导出即定稿」不再审批；这里审批的是「这几个模型能不能开通给这个客户」。
 * 审批通过 → 只对批准的行建开通流程与模型明细（拒项无 Flow）。
 */
export interface OpeningApprovalRowDTO {
  id: string;
  standard_model_id: string;
  model_name: string;
  official_id: string;
  item_count: number;
  result: "PENDING" | "APPROVED" | "REJECTED";
  reason?: string;
}

export interface OpeningApprovalDTO {
  id: string;
  quote_id: string;
  status: "PENDING" | "APPROVED" | "PARTIAL" | "REJECTED" | "WITHDRAWN";
  note?: string;
  submitted_by?: string;
  submitted_at?: string;
  ops_assignee_id?: string;
  business_assignee_id?: string;
  rows: OpeningApprovalRowDTO[];
}

export interface OpeningApprovalSummaryDTO {
  id: string;
  quote_id: string;
  status: string;
  model_count: number;
  customer_name?: string;
  submitted_at?: string;
  submitted_name?: string;
}

export interface OpeningDecisionRow {
  /** 后端是 int64，必须传数字（传字符串会 JSON 解析失败）。 */
  row_id: number;
  result: "APPROVED" | "REJECTED";
  reason?: string;
}

export const customerOpeningApprovalApi = {
  /** 提交开通申请：model_ids 为本次要开通的标准模型。 */
  async submit(customerId: string, modelIds: number[]): Promise<{ id: string; status: string }> {
    const data = { model_ids: modelIds };
    return apiRequest<{ id: string; status: string }>({
      method: "POST",
      url: `/internal/customers/${customerId}/model-opening-applications`,
      data,
      idempotency: { scope: `opening-application:${customerId}`, payload: data },
    });
  },
  /** 该客户待审批的开通申请（没权限时后端返回空列表）。 */
  async pending(customerId: string, signal?: AbortSignal): Promise<OpeningApprovalSummaryDTO[]> {
    const result = await apiRequest<{ list: OpeningApprovalSummaryDTO[] }>({
      url: "/internal/customer-workspace/quote-approvals",
      params: { customer_id: customerId, stage: "pending" },
      signal,
    });
    return Array.isArray(result?.list) ? result.list : [];
  },
  async detail(approvalId: string, signal?: AbortSignal): Promise<OpeningApprovalDTO> {
    const result = await apiRequest<OpeningApprovalDTO>({
      url: `/internal/customer-quote-approvals/${approvalId}`,
      signal,
    });
    if (!result || !Array.isArray(result.rows)) throw new Error("开通申请响应不符合约定，请刷新。");
    return result;
  },
  /** 逐模型批准/拒绝；有批准行时必须给技术办理人。 */
  async decide(
    approvalId: string,
    payload: { rows: OpeningDecisionRow[]; note: string; ops_assignee_id?: number; business_assignee_id?: number },
    lifecycle: string,
  ): Promise<{ id: string; status: string }> {
    return apiRequest<{ id: string; status: string }>({
      method: "POST",
      url: `/internal/customer-quote-approvals/${approvalId}/decision`,
      data: payload,
      idempotency: { scope: `opening-decide:${approvalId}`, payload, lifecycle },
    });
  },
};
