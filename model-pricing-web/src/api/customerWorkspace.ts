import type { SubjectCreditTotal, SubjectCreditUnrecorded } from "./subjectCreditLine";
import { apiRequest } from "./http";

// 客户管理合并页（客户列表 / 报价 / 审批记录）的只读接口。
// 后端实现：internal/api/customer_workspace.go（纯只读 SQL，不写库）。

export interface CustomerWorkspaceRow {
  credit_totals?: SubjectCreditTotal[];
  credit_unrecorded?: SubjectCreditUnrecorded[];
  credit_needs_review?: boolean;
  id: number;
  name: string;
  internal_remark?: string;
  level_code: string;
  /** customer_profile 无来源列，后端恒返回空串，前端显示「—」 */
  source: string;
  owner_name: string;
  owner_sales_operator_id: number;
  region: "CN" | "OVERSEAS" | string;
  /** 商务主体属性；历史 NULL 时后端已按 region 回退，两者都空才是空串（前端显示「待核对」）。 */
  registration_country?: string;
  subject_attribute: "" | "DOMESTIC" | "OVERSEAS" | string;
  settlement_currency: "CNY" | "USD" | string;
  /** settlement_currency 的同值别名（v2 契约名）。 */
  settle_currency?: string;
  /** NULL 时后端返回空串，前端显示「未填写」 */
  tax_rate: string;
  /** 000037 落库：待记录 / 办理中 / 已归档 */
  contract_status: string;
  /** 派生：服务中 / 接入中 / 潜在客户 */
  service_status: string;
  /** 派生：已有 / 潜在 */
  cooperation_stage: string;
  handling_status: string;
  status: string;
  credit_limit: string;
  credit_used: string;
  active_quotes: number;
  pending_quotes: number;
  /**
   * 已开通模型数：后端按 standard_model_id 去重、且只算当前生效（state='ACTIVE'）的绑定。
   * 口径 = 原型「已开通模型数」：禁用/待处理/停供不计入（"现在能用"而不是"曾经有过关系"）。
   * 无绑定是合法值 `0`（不是 null），展示时不要用 `?? "—"`。
   */
  opened_model_count: number;
  /** 0.4.5 PRD 3.10：当前有效开通记录涉及的实际生产平台去重列表（TOKENHUB_CN / TOKENHUB_OVERSEAS / TOKENMALL / SUPERTOKEN）。 */
  opened_platforms?: string[];
  /** 是否存在缺少 actual_platform 的当前有效开通记录（前端在保留已知平台的同时标「待核对」）。 */
  has_unrecorded_platform?: boolean;
}

export interface CustomerQuoteRow {
  created_by_name?: string;
  id: number;
  customer_id: number;
  customer_name: string;
  version_no: number;
  quote_type: string;
  status: string;
  price_book_version: number;
  valid_until: string;
  owner_name: string;
  item_count: number;
  /** 我方签约主体：报价时手填的那个，用于「继续编辑」回填（老单可能为空串）。 */
  our_company?: string;
  /** 最后导出时间（原型「导出即定稿」）：空串 = 还没导出过。 */
  exported_at?: string;
  created_at: string;
  /** 对外报价单号（需求 07）：草稿为空，正式导出后形如 CQ-20261218-0001。 */
  quote_no?: string;
  /** 导出人姓名（需求 07：列表要显示"谁出的单"）。 */
  exported_by_name?: string;
}

export interface CustomerApprovalRow {
  id: number;
  quote_id: number;
  customer_name: string;
  status: string;
  reason: string;
  created_by: string;
  created_at: string;
}

export interface CustomerWorkspaceQuery {
  keyword?: string;
  page?: number;
  size?: number;
}

/**
 * 重新报价上下文（需求 09，设计 §4.1）。字段名与后端一一对应，别改名。
 *
 * 它只**读**：拿到的是"编辑器该预填什么"，调用它不会创建报价单、审批或办理任务，
 * 也不会改现价与服务状态。
 */
export interface RepriceContextDTO {
  customer_id: string;
  customer_name: string;
  standard_model_id: string;
  model_name: string;
  /** 部署节点：CN / OVERSEAS。币种由它派生，编辑器里只读。 */
  platform: string;
  currency: string;
  /** 当前生效系数（取报价时记录的值）。 */
  current_coefficient: string;
  current_quote_id?: string;
  current_quote_no: string;
  /**
   * 上次用的供货来源，**只是建议**。
   * 需求明确「仍需选择本次适用采购参考来源」，编辑器不能把它当成已选中。
   */
  suggested_resource_id?: string;
  suggested_supplier_name: string;
  has_pending_reprice: boolean;
}

export const customerWorkspaceApi = {
  customers: async (query: CustomerWorkspaceQuery = {}): Promise<{ list: CustomerWorkspaceRow[]; total: number }> => {
    const data = await apiRequest<{ list: CustomerWorkspaceRow[]; total: number }>({
      url: "/internal/customer-workspace/customers",
      method: "GET",
      params: {
        keyword: query.keyword || undefined,
        page: query.page ?? 1,
        size: query.size ?? 20,
      },
    });
    return { list: data.list, total: data.total };
  },

  quotes: async (query: CustomerWorkspaceQuery & { customer_id?: number; status?: string } = {}): Promise<{ list: CustomerQuoteRow[]; total: number }> => {
    const data = await apiRequest<{ list: CustomerQuoteRow[]; total: number }>({
      url: "/internal/customer-workspace/quotes",
      method: "GET",
      params: {
        keyword: query.keyword || undefined,
        customer_id: query.customer_id || undefined,
        status: query.status || undefined,
        page: query.page ?? 1,
        size: query.size ?? 20,
      },
    });
    return { list: data.list, total: data.total };
  },

  /**
   * 重新报价上下文（需求 09）：按绑定 id 取客户/模型/平台/旧价参照。
   *
   * 409 = 该行状态不支持 / 已有进行中改价 / 无历史报价；403 = 不在你的数据域（改按责任）。
   */
  repriceContext: async (linkId: string): Promise<RepriceContextDTO> =>
    apiRequest<RepriceContextDTO>({
      url: `/internal/resource-links/${encodeURIComponent(linkId)}/reprice-context`,
      method: "GET",
    }),

  approvals: async (): Promise<CustomerApprovalRow[]> => {
    const data = await apiRequest<{ list: CustomerApprovalRow[] }>({
      url: "/internal/customer-workspace/approvals",
      method: "GET",
    });
    return data.list;
  },
};

// 客户管理的筛选、组合排序及报价记录都在本地执行，需要完整列表。
export async function allWorkspaceRows<T>(fetchPage: (page: number, size: number) => Promise<{ list: T[]; total: number }>) {
  const rows: T[] = [];
  for (let page = 1; ; page++) {
    const { list, total } = await fetchPage(page, 200);
    rows.push(...list);
    if (!list.length || !total || rows.length >= total) return rows;
  }
}
