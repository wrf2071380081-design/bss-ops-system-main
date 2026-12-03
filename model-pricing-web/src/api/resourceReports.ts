import { apiFileRequest, apiRequest } from "./http";
import { standardModelVersion } from "./standardModels.contract";
import { resourceCacheDisplay, resourceMetricDisplay } from "./resources.contract";
import type { ResourceCache } from "./resources.types";

// Safe report projection: never copy a provider payload or storage URL into A.
export interface ResourceReport {
  id: string; resource_id: string; status: "RUNNING" | "COMPLETED" | "FAILED";
  test_job_id?: string; test_report_id?: string;
  created_at: string; tested_at: string | null; test_item: string; operator_name: string;
  source: "" | "SUPPLIER" | "INTERNAL" | "UPLOADED"; scene: string;
  finished_at: string | null; target_matches: boolean;
  connectivity_passed: boolean | null; pressure_passed: boolean | null;
  metrics: { connection_ms: string | null; rps: string | null; tps: string | null };
  cache_stats: ResourceCache;
}
export interface ResourceReportDetail extends ResourceReport {
	files: { id: string; name: string; can_download: boolean; unavailable_reason?: string }[];
}
function invalid(): never { throw new Error("报告响应与资源不匹配或字段不完整，请重新加载。"); }
export function validateResourceReport(value: unknown, resourceID: string): ResourceReport {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const row = value as ResourceReport;
  standardModelVersion(row.id);
  if (row.test_job_id !== undefined && row.test_job_id !== row.id) invalid();
  if (row.test_report_id !== undefined) standardModelVersion(row.test_report_id);
  if (row.resource_id !== resourceID || !["RUNNING", "COMPLETED", "FAILED"].includes(row.status) || typeof row.target_matches !== "boolean") invalid();
  const time = (value: unknown) => typeof value === "string" && /^\d{4}-\d{2}-\d{2}T/.test(value) && /(?:Z|[+-]\d{2}:\d{2})$/.test(value) && Number.isFinite(Date.parse(value));
  if (!time(row.created_at) || (row.tested_at !== null && !time(row.tested_at)) || (row.finished_at !== null && !time(row.finished_at)) || (row.status === "COMPLETED" && (row.finished_at === null || row.tested_at === null))) invalid();
  if (typeof row.test_item !== "string" || !row.test_item.trim() || typeof row.operator_name !== "string" || typeof row.scene !== "string" || !["", "SUPPLIER", "INTERNAL", "UPLOADED"].includes(row.source)) invalid();
  if (![row.connectivity_passed, row.pressure_passed].every(value => value === null || typeof value === "boolean")) invalid();
  if (!row.metrics || !row.cache_stats || row.cache_stats.report_id !== row.id) invalid();
  for (const key of ["connection_ms", "rps", "tps"] as const) {
    const metric = row.metrics[key];
    if (metric !== null && (typeof metric !== "string" || !/^\d+(?:\.\d+)?$/.test(metric))) invalid();
    resourceMetricDisplay(metric, "COMPLETED");
  }
  if (!["PROVIDED", "NOT_PROVIDED", "NOT_APPLICABLE", "NOT_TESTED"].includes(row.cache_stats.status)) invalid();
  if (row.cache_stats.scene !== undefined && typeof row.cache_stats.scene !== "string") invalid();
  resourceCacheDisplay(row.cache_stats, row.cache_stats.status === "NOT_TESTED" ? "NOT_TESTED" : "COMPLETED");
  // Explicit safe projection. Never forward credentials or provider payloads.
  return { id: row.id, ...(row.test_job_id ? { test_job_id: row.test_job_id } : {}), ...(row.test_report_id ? { test_report_id: row.test_report_id } : {}), resource_id: resourceID, status: row.status, created_at: row.created_at, tested_at: row.tested_at, test_item: row.test_item.trim(), operator_name: row.operator_name.trim(), source: row.source, scene: row.scene.trim(), finished_at: row.finished_at, target_matches: row.target_matches,
    connectivity_passed: row.connectivity_passed, pressure_passed: row.pressure_passed,
    metrics: { connection_ms: row.metrics.connection_ms, rps: row.metrics.rps, tps: row.metrics.tps },
    cache_stats: { status: row.cache_stats.status, report_id: row.id, ...(row.cache_stats.status === "PROVIDED" ? { hit_tokens: row.cache_stats.hit_tokens, input_tokens: row.cache_stats.input_tokens, hit_percent: row.cache_stats.hit_percent } : {}), scene: row.cache_stats.scene },
  };
}
const base = (resourceID: string) => `/internal/resources/${standardModelVersion(resourceID)}/test-reports`;
export const resourceReportsApi = {
  async list(resourceID: string, page: number, signal?: AbortSignal) {
    const result = await apiRequest<{ list: unknown[]; total: number; page: number; size: number }>({ url: base(resourceID), params: { page, size: 10 }, signal });
    if (!result || !Array.isArray(result.list) || result.page !== page || result.size !== 10 || !Number.isSafeInteger(result.total) || result.total < result.list.length || result.list.length > 10) invalid();
    const list = result.list.map(value => validateResourceReport(value, resourceID));
    if (new Set(list.map(row => row.id)).size !== list.length) invalid();
    return { ...result, list };
  },
  async detail(resourceID: string, reportID: string, signal?: AbortSignal): Promise<ResourceReportDetail> {
    const result = await apiRequest<ResourceReportDetail>({ url: `${base(resourceID)}/${standardModelVersion(reportID)}`, signal });
    const report = validateResourceReport(result, resourceID);
    if (report.id !== reportID || !Array.isArray(result.files)) invalid();
    const seen = new Set<string>();
    const files = result.files.map(file => {
      standardModelVersion(file.id);
      if (seen.has(file.id) || typeof file.name !== "string" || !file.name.trim() || typeof file.can_download !== "boolean" || (file.unavailable_reason !== undefined && typeof file.unavailable_reason !== "string")) invalid();
      seen.add(file.id);
      return { id: file.id, name: file.name, can_download: file.can_download, ...(file.unavailable_reason ? { unavailable_reason: file.unavailable_reason } : {}) };
    });
    return { ...report, files };
  },
  async file(resourceID: string, reportID: string, fileID: string) {
    return apiFileRequest({ url: `${base(resourceID)}/${standardModelVersion(reportID)}/files/${standardModelVersion(fileID)}` });
  },
  /**
   * 压测报告原件（平台 performance-report.xlsx）。
   *
   * 2026-12-03：对外只交付这一份平台原件，不再给 JSON 摘要。
   * 服务端实时向平台取，不落我们的库，所以这里没有缓存语义。
   */
  async performanceReport(resourceID: string, reportID: string) {
    return apiFileRequest({ url: `${base(resourceID)}/${standardModelVersion(reportID)}/performance-report`, keepServerMessage: true });
  },
  /** 该报告对应的平台任务详情地址（内部侧「查看平台任务」用）。 */
  async platformLink(resourceID: string, reportID: string) {
    const result = await apiRequest<{ external_job_id: string; url: string }>({
      url: `${base(resourceID)}/${standardModelVersion(reportID)}/platform-link`, keepServerMessage: true,
    });
    if (!result || typeof result.external_job_id !== "string" || typeof result.url !== "string" || !/^https?:\/\//.test(result.url)) invalid();
    return result;
  },
  // 原型「上传专项报告」：外部报告只留档，不参与准入判定。
  async upload(resourceID: string, body: {
    file_name: string; content_base64: string; scene?: string;
    /** 专项报告元数据（000073）：类型必填，其余选填。 */
    test_type?: string; test_name?: string; tested_at?: string; tester?: string; note?: string;
  }, lifecycle: string) {
    const payload = { ...body };
    const result = await apiRequest<{ report_id: string; source: string }>({ method: "POST", url: base(resourceID), data: payload,
      idempotency: { scope: `report-upload:${resourceID}`, payload, lifecycle } });
    if (!result || typeof result.report_id !== "string" || (result.source !== undefined && result.source !== "UPLOADED")) invalid();
    standardModelVersion(result.report_id);
    return { report_id: result.report_id };
  },
};
