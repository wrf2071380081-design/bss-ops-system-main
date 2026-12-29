import { apiRequest } from "./http";
import type { ResourceRow } from "./resources.types";

// 客户报价的资源口径：候选来自供应域已接入且可报价的资源。
// 成本口径 = 官方价项金额 × 采购系数；服务端据此算 floor，低于 floor 会被拒（409）。

export interface ResourceQuotePriceItem {
  item_key: string;
  label: string;
  task_type: string;
  condition: string;
  amount: string;
  currency: string;
  unit_code: string;
  unit_quantity: string;
  unit_cost: string;
}

export interface ResourceQuoteCandidate {
  standard_model_id: string;
  resource_type: string;
  rating?: string;
  resource_id: number;
  model_name: string;
  official_id: string;
  company: string;
  model_type: string;
  supplier_id: number;
  supplier_name: string;
  region: string;
  supplier_model_id: string;
  coefficient: string;
  /** 来源最近一次测试结果（原型报价行直接展示）；没有报告时缺省，前端显示「未记录」。 */
  test_connection_ms?: string;
  test_rps?: string;
  test_tps?: string;
  test_cache_hit_rate?: string;
  test_cache_status?: string;
  connectivity?: ResourceRow["latest_connectivity"];
  blocked_reasons?: string[];
  price_items: ResourceQuotePriceItem[];
}

export interface ResourceQuoteCandidatePage {
  list: ResourceQuoteCandidate[];
  total: number;
  page: number;
  size: number;
}

export interface ResourceQuoteItemInput {
  resource_id: number;
  price_item_key: string;
  unit_price: string;
}

export interface AffectedQuote {
  quote_id: number;
  version_no: number;
  status: string;
  quote_type: string;
  valid_until?: string;
  price_item_key: string;
  unit_price: string;
  currency: string;
}

export interface AffectedCustomer {
  customer_id: number;
  customer_name: string;
  level_code: string;
  owner_sales_operator_id: number;
  quotes: AffectedQuote[];
}

export interface AffectedCustomerResult {
  resource_id: number;
  list: AffectedCustomer[];
  total: number;
}

function num(value: unknown): number {
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 0;
}

function validateCandidate(value: unknown): ResourceQuoteCandidate {
  const row = (value ?? {}) as Record<string, unknown>;
  const items = Array.isArray(row.price_items) ? row.price_items : [];
  const connectivity = row.connectivity && typeof row.connectivity === "object"
    ? row.connectivity as Record<string, unknown>
    : undefined;
  return {
    standard_model_id: String(row.standard_model_id ?? ""),
    resource_type: String(row.resource_type ?? ""),
    rating: optionalText(row.rating),
    resource_id: num(row.resource_id),
    model_name: String(row.model_name ?? ""),
    official_id: String(row.official_id ?? ""),
    company: String(row.company ?? ""),
    model_type: String(row.model_type ?? ""),
    supplier_id: num(row.supplier_id),
    supplier_name: String(row.supplier_name ?? ""),
    region: String(row.region ?? ""),
    supplier_model_id: String(row.supplier_model_id ?? ""),
    coefficient: String(row.coefficient ?? ""),
    // 来源最近一次测试结果：原型报价行/对比来源要直接摆出来。
    // 这几个字段之前漏映射了，接口明明有值，界面上却一律显示「未测试」。
    test_connection_ms: optionalText(row.test_connection_ms),
    test_rps: optionalText(row.test_rps),
    test_tps: optionalText(row.test_tps),
    test_cache_hit_rate: optionalText(row.test_cache_hit_rate),
    test_cache_status: optionalText(row.test_cache_status),
    connectivity: connectivity ? {
      passed: typeof connectivity.passed === "boolean" ? connectivity.passed : null,
      connection_ms: optionalText(connectivity.connection_ms) ?? null,
    } : undefined,
    blocked_reasons: Array.isArray(row.blocked_reasons) ? row.blocked_reasons.map(String) : [],
    price_items: items.map(item => {
      const price = (item ?? {}) as Record<string, unknown>;
      return {
        item_key: String(price.item_key ?? ""),
        label: String(price.label ?? ""),
        condition: String(price.condition ?? ""),
        task_type: String(price.task_type ?? ""),
        amount: String(price.amount ?? ""),
        currency: String(price.currency ?? ""),
        unit_code: String(price.unit_code ?? ""),
        unit_quantity: String(price.unit_quantity ?? ""),
        unit_cost: String(price.unit_cost ?? ""),
      };
    }),
  };
}

/** 可空文本：后端用 omitempty，缺字段与空串都当「未记录」，不要变成字符串 "undefined"。 */
function optionalText(value: unknown): string | undefined {
  if (value === null || value === undefined || value === "") return undefined;
  return String(value);
}

export const quoteCandidatesApi = {
  // 候选资源（可报价）：供应域已判定 ADMITTED + 正式配置已确认 + 测试证据有效 + 模型就绪。
  // region 按客户所在区域传入（CN / OVERSEAS）：海外客户只应看到海外资源，反之亦然。
  list: (keyword = "", page = 1, size = 20, region = "") => apiRequest<ResourceQuoteCandidatePage>({
    url: "/internal/quote-candidates", method: "GET",
    params: { keyword: keyword || undefined, region: region || undefined, page, size },
  }).then(data => ({
    list: (data?.list ?? []).map(validateCandidate),
    total: Number(data?.total ?? 0),
    page: Number(data?.page ?? page),
    size: Number(data?.size ?? size),
  })),

  // 这条资源影响哪些客户（改价/上下架前的影响面）。
  affectedCustomers: (resourceId: number) => apiRequest<AffectedCustomerResult>({
    url: `/internal/resources/${resourceId}/affected-customers`, method: "GET",
  }).then(data => ({
    resource_id: Number(data?.resource_id ?? resourceId),
    total: Number(data?.total ?? 0),
    list: (data?.list ?? []).map(customer => ({
      customer_id: num(customer.customer_id),
      customer_name: String(customer.customer_name ?? ""),
      level_code: String(customer.level_code ?? ""),
      owner_sales_operator_id: num(customer.owner_sales_operator_id),
      quotes: (customer.quotes ?? []).map(quote => ({
        quote_id: num(quote.quote_id),
        version_no: Number(quote.version_no ?? 0),
        status: String(quote.status ?? ""),
        quote_type: String(quote.quote_type ?? ""),
        valid_until: quote.valid_until ? String(quote.valid_until) : undefined,
        price_item_key: String(quote.price_item_key ?? ""),
        unit_price: String(quote.unit_price ?? ""),
        currency: String(quote.currency ?? ""),
      })),
    })),
  })),
};

// 先跨页收齐同一平台的来源，再按模型分组。否则筛选、全选和系数范围都只覆盖第一页。
export async function listQuoteSources(keyword: string, region: string) {
  const sources: ResourceQuoteCandidate[] = [];
  for (let page = 1; ; page++) {
    const result = await quoteCandidatesApi.list(keyword, page, 200, region);
    sources.push(...result.list);
    if (!result.list.length || sources.length >= result.total) return sources;
  }
}
