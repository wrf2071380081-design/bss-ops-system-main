import type { StandardPrice } from "./standardModels.types";
export interface ResourceQuery {
  companies?: string[]; model_types?: string[]; supplier_ids?: string[]; regions?: string[]; states?: string[];
  coefficient_min?: string; coefficient_max?: string; connection_min?: string; connection_max?: string; rps_min?: string; rps_max?: string; tps_min?: string; tps_max?: string;
  view: string; page: number; size: number; sort_by: string; order: string;
  keyword?: string; company?: string; model_type?: string; supplier_id?: string; standard_model_id?: string; region?: string; state?: string;
  include_latest_connectivity?: boolean;
  include_supply_connectivity?: boolean;
  include_resource_type?: boolean;
}
export interface RegionCoefficient { region: string; min: string; max: string }
// 模型行上的「这条资源为什么读不出来」：不计入统计，但必须显示给用户，避免货源凭空消失。
export interface ResourceIssue { code: string; message: string; resource_id?: string; supplier_id?: string; supplier_name?: string }
export interface ResourceGroup {
  id: string; name: string; official_id: string; company: string; model_type: string;
  supplier_count: number; resource_count: number; available_count: number;
  coefficient_min: string; coefficient_max: string; regions: string[]; region_coefficients: RegionCoefficient[]; state_counts: Record<string, number>;
  issues?: ResourceIssue[];
}
export interface ResourceCache {
  status: string; report_id?: string; hit_tokens?: string; input_tokens?: string; hit_rate?: string; hit_percent?: string; scene?: string;
}
export interface ResourceRow {
  id: string; supplier_id: string; supplier_name: string; standard_model_id: string; model_name: string; official_id: string; company: string; model_type: string;
  region: string; supplier_model_id: string; coefficient: string; buyer_id: string; state: string; ever_admitted: boolean;
  revision: string; formal_config_id?: string; formal_config_revision: string;
  test: { report_id?: string; status: string; connectivity_passed: boolean; pressure_passed: boolean; valid: boolean; cache_stats: ResourceCache; metrics: { connection_ms: string | null; rps: string | null; tps: string | null } };
  latest_connectivity?: { passed: boolean | null; connection_ms: string | null };
  supply_connectivity?: { passed_count: number; min_ms: string | null; max_ms: string | null };
  resource_type?: string;
  quote_readiness: { eligible: boolean; blocked_reasons: string[]; warnings?: string[]; resource_revision: string; model_version_no: string; formal_config_revision: string; test_evidence_ref?: string };
  official_price_items: StandardPrice[]; permissions: { can_edit: boolean }; created_at: string; updated_at: string; admitted_at?: string | null;
}
export interface ResourcePage<T> { view: string; list: T[]; total: number; page: number; size: number }
export interface ResourceFilterOptions { companies: string[]; suppliers: { id: string; name: string; region: string }[]; has_more: boolean }
