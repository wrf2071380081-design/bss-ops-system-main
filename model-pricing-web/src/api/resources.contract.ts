import Decimal from "decimal.js";
import { emptyStandardModel, modelTypeLabels, standardModelVersion, validateStandardModel } from "./standardModels.contract.ts";
import type { ResourceCache, ResourceGroup, ResourceQuery, ResourceRow } from "./resources.types.ts";

/**
 * 资源「接入状态」文案（2026-12-09 口径）。
 *
 * PENDING_TEST 是**流程内部状态**（还没通过测试/准入），对用户来说就是"还没接进来"，
 * 所以和 PENDING_ACCESS 一样显示「待接入」——「待测试」属于测试进度，不是接入状态，
 * 只应出现在报告/测试任务里。state 值本身不动（状态机照旧）。
 */
export const resourceStateLabels: Record<string, string> = { PENDING_TEST: "待接入", PENDING_ACCESS: "待接入", ADMITTED: "已接入", OFFLINE: "已下架", PENDING_DISABLE: "待停用" };
export const resourceRegionLabels: Record<string, string> = { CN: "国内", OVERSEAS: "海外" };
export const resourceBlockLabels: Record<string, string> = { RESOURCE_NOT_ADMITTED: "资源尚未接入或已下架", SUPPLIER_INACTIVE: "供应商已停用", SUPPLIER_REGION_MISMATCH: "供应商区域不匹配", MODEL_NOT_READY: "标准模型资料或核验尚未就绪", FORMAL_CONFIG_UNAVAILABLE: "正式接口配置尚未就绪", FORMAL_CONFIG_CHANGED: "正式配置已变更，需重新确认绑定", TESTS_REQUIRED: "尚无该资源的有效测试报告", TEST_TARGET_CHANGED: "测试目标已变化，原报告不再适用", TEST_EVIDENCE_INVALID: "测试依据已失效", TESTS_NOT_PASSED: "自身连通测试尚未通过" };
const groupedSort = ["id", "name", "company", "model_type", "supplier_count", "resource_count", "available_count", "coefficient_min", "coefficient_max"];
const flatSort = ["id", "supplier_name", "region", "coefficient", "state", "updated_at", "admitted_at", "connection_ms", "rps", "tps", "cache_hit_rate"];
function invalid(): never { throw new Error("供应资源响应不符合约定，请重新查询。"); }
function object(value: unknown): Record<string, unknown> { if (!value || typeof value !== "object" || Array.isArray(value)) invalid(); return value as Record<string, unknown>; }
function coefficient(value: unknown): string {
  if (typeof value !== "string" || !/^\d+(?:\.\d{1,4})?$/.test(value) || !new Decimal(value).gt(0) || new Decimal(value).gt(1)) invalid();
  return value;
}
function integer(value: unknown): value is number { return Number.isSafeInteger(value) && (value as number) >= 0; }
function version(value: unknown) { return value === "0" ? "0" : standardModelVersion(value); }
export function buildResourceQuery(source: Partial<ResourceQuery>, expand?: { modelID: string; page?: number; size?: number; sort_by?: string; order?: string }): ResourceQuery {
  const view = expand ? "flat" : source.view || "grouped";
  const result: ResourceQuery = { view, page: expand ? expand.page ?? 1 : source.page ?? 1, size: expand ? expand.size ?? 20 : source.size ?? 20, sort_by: expand ? expand.sort_by || "coefficient" : source.sort_by || (view === "flat" ? "coefficient" : "name"), order: expand ? expand.order || "asc" : source.order || "asc" };
  if (view === "flat" && source.include_latest_connectivity) result.include_latest_connectivity = true;
  if (view === "flat" && source.include_supply_connectivity) result.include_supply_connectivity = true;
  if (view === "flat" && source.include_resource_type) result.include_resource_type = true;
  for (const key of ["keyword", "company", "model_type", "supplier_id", "region", "state"] as const) if (source[key]) result[key] = source[key]!.trim();
  for (const [key, single] of [["companies", "company"], ["model_types", "model_type"], ["supplier_ids", "supplier_id"], ["regions", "region"], ["states", "state"]] as const) {
    const values = source[key];
    if (values !== undefined) {
      if (!Array.isArray(values) || values.length > 50 || values.some(value => typeof value !== "string" || !value.trim()) || new Set(values).size !== values.length || (values.length && source[single])) throw new Error("多选筛选参数不正确。");
      result[key] = values.map(value => value.trim());
      for (const value of result[key]!) {
        if (key === "supplier_ids") standardModelVersion(value);
        if ((key === "regions" && !resourceRegionLabels[value]) || (key === "states" && !resourceStateLabels[value]) || (key === "model_types" && !modelTypeLabels[value]) || (key === "companies" && [...value].length > 128)) throw new Error("多选筛选参数不正确。");
      }
    }
  }
  for (const key of ["coefficient", "connection", "rps", "tps"] as const) {
    const min = source[`${key}_min`], max = source[`${key}_max`];
    for (const [bound, value] of [["min", min], ["max", max]] as const) if (value !== undefined && value !== "") {
      if (!/^\d+(?:\.\d+)?$/.test(value) || value.length > 64 || (key === "coefficient" && new Decimal(value).gt(1))) throw new Error("数值区间参数不正确。");
      result[`${key}_${bound}`] = value;
    }
    if (min && max && new Decimal(min).gt(max)) throw new Error("区间下限不能大于上限。");
  }
  if (expand) result.standard_model_id = standardModelVersion(expand.modelID);
  else if (source.standard_model_id) result.standard_model_id = standardModelVersion(source.standard_model_id);
  if (!["grouped", "flat"].includes(view) || !Number.isSafeInteger(result.page) || result.page < 1 || !Number.isSafeInteger(result.size) || result.size < 1 || result.size > 100 || result.page > Math.floor(Number.MAX_SAFE_INTEGER / result.size)) throw new Error("分页参数不正确。");
  if (result.supplier_id) standardModelVersion(result.supplier_id);
  if ((result.region && !resourceRegionLabels[result.region]) || (result.state && !resourceStateLabels[result.state]) || (result.model_type && !modelTypeLabels[result.model_type]) || !["asc", "desc"].includes(result.order) || !(view === "grouped" ? groupedSort : flatSort).includes(result.sort_by)) throw new Error("筛选或排序参数不正确。");
  return result;
}
export function resourceMetricDisplay(value: string | null, status: string): string {
  if (status === "STALE") return "目标已变化";
  if (status === "NOT_TESTED") return "未测试";
  if (value === null) return "未提供";
  if (typeof value !== "string" || !/^\d+(?:\.\d+)?$/.test(value)) invalid();
  return value;
}
export function resourceConnectivityConclusion(result: ResourceRow["latest_connectivity"]): string {
  if (!result) return "未测试";
  if (result.passed === null) return "未记录";
  return result.passed ? "通过" : "未通过";
}
export function resourceConnectivityLatency(result: ResourceRow["latest_connectivity"]): string {
  if (!result) return "未测试";
  return result.connection_ms ?? "未记录";
}
export function resourceCacheDisplay(cache: ResourceCache, testStatus: string): string {
  if (testStatus === "STALE") return "目标已变化";
  if (testStatus === "NOT_TESTED") return "未测试";
  if (cache.status === "NOT_PROVIDED") return "未提供";
  if (cache.status === "NOT_APPLICABLE") return "不适用";
  if (cache.status === "PROVIDED" && !cache.hit_tokens && !cache.input_tokens) {
    if (typeof cache.hit_percent !== "string" || !/^(?:(?:0|[1-9]\d?)(?:\.\d{1,2})?|100(?:\.0{1,2})?)$/.test(cache.hit_percent)) invalid();
    return `${new Decimal(cache.hit_percent).toFixed(2)}%`;
  }
  if (cache.status !== "PROVIDED" || typeof cache.hit_tokens !== "string" || typeof cache.input_tokens !== "string" || !/^\d+$/.test(cache.hit_tokens) || !/^\d+$/.test(cache.input_tokens)) invalid();
  const hit = BigInt(cache.hit_tokens), input = BigInt(cache.input_tokens);
  if (input === 0n || hit > input) invalid();
  const hundredths = (hit * 10000n * 2n + input) / (input * 2n);
  return `${hundredths / 100n}.${String(hundredths % 100n).padStart(2, "0")}%`;
}
export function validateResourceGroup(value: unknown): ResourceGroup {
  const row = object(value); standardModelVersion(row.id);
  for (const key of ["name", "official_id", "company", "model_type"]) if (typeof row[key] !== "string") invalid();
  if (row.model_type && !modelTypeLabels[String(row.model_type)]) invalid();
  for (const key of ["supplier_count", "resource_count", "available_count"]) if (!integer(row[key])) invalid();
  const resourceCount = row.resource_count as number;
  if ((row.supplier_count as number) > resourceCount || (row.available_count as number) > resourceCount) invalid();
  if (!Array.isArray(row.regions) || row.regions.some(region => !resourceRegionLabels[region])) invalid();
  if (!Array.isArray(row.region_coefficients)) invalid();
  const regional = row.region_coefficients as Record<string, unknown>[];
  for (const item of regional) {
    const entry = object(item);
    if (!resourceRegionLabels[String(entry.region)] || new Decimal(coefficient(entry.min)).gt(coefficient(entry.max))) invalid();
  }
  // 没有货源的标准模型也要出现在模型广场（招商清单）：零资源、零供应商、系数与节点全空。
  if (resourceCount === 0) {
    if (row.supplier_count !== 0 || row.available_count !== 0 || row.coefficient_min !== "" || row.coefficient_max !== "" || (row.regions as unknown[]).length || regional.length) invalid();
  } else {
    if (new Decimal(coefficient(row.coefficient_min)).gt(coefficient(row.coefficient_max))) invalid();
    if (!(row.regions as unknown[]).length) invalid();
    if (new Set(regional.map(entry => entry.region)).size !== regional.length || regional.length !== (row.regions as unknown[]).length) invalid();
    if (regional.some(entry => !(row.regions as string[]).includes(String(entry.region)))) invalid();
  }
  const states = object(row.state_counts);
  if (Object.entries(states).some(([key, count]) => !resourceStateLabels[key] || !integer(count)) || Object.values(states).reduce<number>((total, count) => total + (count as number), 0) !== row.resource_count) invalid();
  // issues 是「这条资源读不出来」的展示信息：可选、不计入统计，但字段必须是可读文案。
  if (row.issues !== undefined) {
    if (!Array.isArray(row.issues) || row.issues.length > 200) invalid();
    for (const item of row.issues) {
      const entry = object(item);
      if (typeof entry.code !== "string" || !entry.code || typeof entry.message !== "string" || !entry.message) invalid();
      for (const key of ["resource_id", "supplier_id", "supplier_name"]) if (entry[key] !== undefined && typeof entry[key] !== "string") invalid();
    }
  }
  return structuredClone(row) as unknown as ResourceGroup;
}
export function validateResourceRow(value: unknown, expectedID?: string): ResourceRow {
  const row = object(value);
  for (const key of ["id", "supplier_id", "standard_model_id", "buyer_id", "revision"]) standardModelVersion(row[key]);
  if (expectedID !== undefined && row.id !== expectedID) invalid();
  version(row.formal_config_revision);
  if (row.formal_config_id) standardModelVersion(row.formal_config_id);
  for (const key of ["supplier_name", "model_name", "official_id", "company", "model_type", "supplier_model_id", "created_at", "updated_at"]) if (typeof row[key] !== "string") invalid();
  if (!resourceRegionLabels[String(row.region)] || !resourceStateLabels[String(row.state)] || typeof row.ever_admitted !== "boolean") invalid();
  if (row.admitted_at !== undefined && row.admitted_at !== null && (typeof row.admitted_at !== "string" || !/^\d{4}-\d{2}-\d{2}T/.test(row.admitted_at) || !/(?:Z|[+-]\d{2}:\d{2})$/.test(row.admitted_at) || !Number.isFinite(Date.parse(row.admitted_at)))) invalid();
  if (!row.ever_admitted && row.admitted_at != null) invalid();
  coefficient(row.coefficient);
  const test = object(row.test), cache = object(test.cache_stats), metrics = object(test.metrics), readiness = object(row.quote_readiness), permissions = object(row.permissions);
  if (!["NOT_TESTED", "STALE", "COMPLETED"].includes(String(test.status)) || ["connectivity_passed", "pressure_passed", "valid"].some(key => typeof test[key] !== "boolean") || typeof permissions.can_edit !== "boolean" || typeof readiness.eligible !== "boolean" || !Array.isArray(readiness.blocked_reasons) || readiness.blocked_reasons.some(reason => typeof reason !== "string")) invalid();
  if (test.report_id) { standardModelVersion(test.report_id); if (cache.report_id !== test.report_id || readiness.test_evidence_ref !== test.report_id) invalid(); }
  else if (test.status !== "NOT_TESTED" || cache.report_id || readiness.test_evidence_ref) invalid();
  if (test.status === "NOT_TESTED" && cache.status !== "NOT_TESTED") invalid();
  if (test.status === "COMPLETED" && !["PROVIDED", "NOT_PROVIDED", "NOT_APPLICABLE"].includes(String(cache.status))) invalid();
  if (readiness.resource_revision !== row.revision || readiness.formal_config_revision !== row.formal_config_revision) invalid();
  standardModelVersion(readiness.model_version_no);
  // 压力测试只作为事实返回，不再参与「能不能报价」的判定（平台对 stress 不返回 verdict）。
  // 2026-11-25：可报价判定以后端 eligible 为唯一口径。
  // 不再要求 test.valid/connectivity_passed —— 有些资源的证据是压测报告，
  // 连通证据为空，但后端已按业务规则放行；前端再卡一次会把整行判为非法。
  if (readiness.eligible && (readiness.blocked_reasons.length || row.state !== "ADMITTED" || !row.ever_admitted)) invalid();
  if (readiness.warnings !== undefined && (!Array.isArray(readiness.warnings) || readiness.warnings.some(reason => typeof reason !== "string"))) invalid();
  resourceCacheDisplay(cache as unknown as ResourceCache, String(test.status));
  for (const key of ["connection_ms", "rps", "tps"]) resourceMetricDisplay(metrics[key] as string | null, String(test.status));
  if (row.latest_connectivity !== undefined) {
    const connectivity = object(row.latest_connectivity);
    if (connectivity.passed !== null && typeof connectivity.passed !== "boolean") invalid();
    resourceMetricDisplay(connectivity.connection_ms as string | null, "COMPLETED");
  }
  if (row.supply_connectivity !== undefined) {
    const { passed_count, min_ms, max_ms } = object(row.supply_connectivity);
    if (!integer(passed_count) || (min_ms === null) !== (max_ms === null)) invalid();
    if (min_ms !== null) {
      const low = resourceMetricDisplay(min_ms as string, "COMPLETED");
      const high = resourceMetricDisplay(max_ms as string, "COMPLETED");
      if (!passed_count || new Decimal(low).gt(high)) invalid();
    }
  }
  if (row.resource_type !== undefined && typeof row.resource_type !== "string") invalid();
  if (!Array.isArray(row.official_price_items)) invalid();
  const officialPrices = row.official_price_items.map(value => {
    const price = object(value);
    return { ...price, dimensions: price.dimensions == null ? {} : object(price.dimensions) };
  });
  if (validateStandardModel({ ...emptyStandardModel(), price_items: officialPrices as ResourceRow["official_price_items"] }).length) invalid();
  return structuredClone({ ...row, official_price_items: officialPrices }) as unknown as ResourceRow;
}

export function resourceQueryWire(query: ResourceQuery): Record<string, unknown> {
  const result: Record<string, unknown> = { ...query };
  for (const key of ["companies", "model_types", "supplier_ids", "regions", "states"] as const) {
    if (query[key]?.length) result[key] = JSON.stringify(query[key]); else delete result[key];
  }
  return result;
}
