import { apiFileRequest, apiRequest } from "./http";
import { standardModelVersion } from "./standardModels.contract";
import { resourceCacheDisplay, resourceMetricDisplay } from "./resources.contract";
import type { ResourceCache } from "./resources.types";

export type ReportTarget = string | { submissionId: string; rowId: string };

// Safe report projection: never copy a provider payload or storage URL into A.
export interface ResourceReport {
  id: string; resource_id: string; status: "RUNNING" | "COMPLETED" | "FAILED" | "NO_RESULT";
  test_job_id?: string; test_report_id?: string;
  created_at: string; tested_at: string | null; test_item: string; operator_name: string;
  source: "" | "SUPPLIER" | "INTERNAL" | "UPLOADED"; scene: string;
  access_line_name?: string;
  access_line_setup?: boolean;
  finished_at: string | null; target_matches: boolean;
  connectivity_passed: boolean | null; pressure_passed: boolean | null;
  metrics: { connection_ms: string | null; rps: string | null; tps: string | null };
  cache_stats: ResourceCache;
  /**
   * 压测结论（2026-12-09）：只对 test_item=stress 有值。
   *
   * 通过与否由后端按平台回传的 pressure_passed 给出，前端**不做阈值判定**；
   * message 已经是人话（含指标全名、实际值、阈值与分子分母），直接展示即可。
   */
  stress?: {
    passed: boolean;
    /** 判不了（平台没回有效成功率）：界面用 ⚠️ 待确认，不要写「未通过」。 */
    pending?: boolean;
    /** 平台自己的综合判定（含 RPS 目标），只做参考：与我们的口径不一致时给灰字说明。 */
    platform_passed?: boolean;
    /** 「平台综合判定未通过（可能因 RPS 未达目标 10，实际 6.72）；本平台按有效成功率判定」 */
    platform_note?: string;
    message: string;
    availability_percent?: string;
    threshold_percent?: string;
    success_count?: number;
    sample_count?: number;
  };
  /** 平台承认本次数据不完整：界面要提示"结论仅供参考"。 */
  data_complete?: boolean;
  /** 目标 RPS（只做展示；平台没给就是 undefined，界面不编造）。 */
  target_rps?: string;
  /** 稳态 RPS（只做展示）。 */
  steady_rps?: string;
}
export interface ResourceReportDetail extends ResourceReport {
  files: { id: string; name: string; can_download: boolean; unavailable_reason?: string }[];
  diagnostics?: {
    duration_ms?: number;
    error?: string;
    errors?: { label: string; count: number }[];
    probes?: {
      protocol: string;
      verdict: "pass" | "fail" | "inconclusive";
      http_status?: number;
      latency_ms?: number;
      error?: string;
    }[];
  };
}
function invalid(): never { throw new Error("报告响应与资源不匹配或字段不完整，请重新加载。"); }
export function validateResourceReport(value: unknown, resourceID: string): ResourceReport {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const row = value as ResourceReport;
  standardModelVersion(row.id);
  if (row.test_job_id !== undefined && row.test_job_id !== row.id) invalid();
  if (row.test_report_id !== undefined) standardModelVersion(row.test_report_id);
  if (row.resource_id !== resourceID || !["RUNNING", "COMPLETED", "FAILED", "NO_RESULT"].includes(row.status) || typeof row.target_matches !== "boolean") invalid();
  const time = (value: unknown) => typeof value === "string" && /^\d{4}-\d{2}-\d{2}T/.test(value) && /(?:Z|[+-]\d{2}:\d{2})$/.test(value) && Number.isFinite(Date.parse(value));
  if (!time(row.created_at) || (row.tested_at !== null && !time(row.tested_at)) || (row.finished_at !== null && !time(row.finished_at)) || (row.status === "COMPLETED" && (row.finished_at === null || row.tested_at === null))) invalid();
  if (typeof row.test_item !== "string" || !row.test_item.trim() || typeof row.operator_name !== "string" || typeof row.scene !== "string" || !["", "SUPPLIER", "INTERNAL", "UPLOADED"].includes(row.source)) invalid();
  if (![row.connectivity_passed, row.pressure_passed].every(value => value === null || typeof value === "boolean")) invalid();
  if (row.stress !== undefined) {
    const stress = row.stress;
    if (!stress || typeof stress !== "object" || typeof stress.passed !== "boolean" || typeof stress.message !== "string" || !stress.message.trim()) invalid();
    if (stress.pending !== undefined && typeof stress.pending !== "boolean") invalid();
    if (stress.pending && stress.passed) invalid();
    if (stress.platform_passed !== undefined && typeof stress.platform_passed !== "boolean") invalid();
    if (stress.platform_note !== undefined && typeof stress.platform_note !== "string") invalid();
    for (const key of ["availability_percent", "threshold_percent"] as const) {
      const value = stress[key];
      if (value !== undefined && (typeof value !== "string" || !/^(?:0|[1-9][0-9]?)(?:\.[0-9]{1,2})?$|^100(?:\.0{1,2})?$/.test(value))) invalid();
    }
    for (const key of ["success_count", "sample_count"] as const) {
      const value = stress[key];
      if (value !== undefined && (!Number.isSafeInteger(value) || value < 0)) invalid();
    }
  }
  if (row.data_complete !== undefined && typeof row.data_complete !== "boolean") invalid();
  for (const key of ["target_rps", "steady_rps"] as const) {
    const metric = row[key];
    if (metric !== undefined && (typeof metric !== "string" || !/^\d+(?:\.\d+)?$/.test(metric))) invalid();
  }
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
    ...(typeof row.access_line_name === "string" && row.access_line_name ? { access_line_name: row.access_line_name } : {}),
    ...(row.access_line_setup === true ? { access_line_setup: true } : {}),
    connectivity_passed: row.connectivity_passed, pressure_passed: row.pressure_passed,
    ...(row.stress ? { stress: { passed: row.stress.passed, ...(row.stress.pending ? { pending: true } : {}), ...(row.stress.platform_passed !== undefined ? { platform_passed: row.stress.platform_passed } : {}), ...(row.stress.platform_note ? { platform_note: row.stress.platform_note } : {}), message: row.stress.message.trim(), ...(row.stress.availability_percent ? { availability_percent: row.stress.availability_percent } : {}), ...(row.stress.threshold_percent ? { threshold_percent: row.stress.threshold_percent } : {}), ...(row.stress.success_count !== undefined ? { success_count: row.stress.success_count } : {}), ...(row.stress.sample_count !== undefined ? { sample_count: row.stress.sample_count } : {}) } } : {}),
    ...(row.data_complete !== undefined ? { data_complete: row.data_complete } : {}),
    ...(row.target_rps ? { target_rps: row.target_rps } : {}),
    ...(row.steady_rps ? { steady_rps: row.steady_rps } : {}),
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
    const diagnostics = result.diagnostics;
    if (!diagnostics) return { ...report, files };
    const validDuration = (value: number | undefined) => value === undefined || Number.isFinite(value) && value >= 0;
    const validError = (value: string | undefined) => value === undefined || typeof value === "string";
    if (!validDuration(diagnostics.duration_ms) || !validError(diagnostics.error) ||
      (diagnostics.probes !== undefined && !Array.isArray(diagnostics.probes)) ||
      (diagnostics.errors !== undefined && !Array.isArray(diagnostics.errors))) invalid();
    const probes = diagnostics.probes?.map(probe => {
      if (!probe || typeof probe.protocol !== "string" || !["pass", "fail", "inconclusive"].includes(probe.verdict) ||
        !validDuration(probe.latency_ms) || !validError(probe.error) ||
        (probe.http_status !== undefined && (!Number.isInteger(probe.http_status) || probe.http_status < 100 || probe.http_status > 599))) invalid();
      return { protocol: probe.protocol, verdict: probe.verdict, latency_ms: probe.latency_ms,
        http_status: probe.http_status, error: probe.error };
    });
    const errors = diagnostics.errors?.map(issue => {
      if (!issue || typeof issue.label !== "string" || !issue.label.trim() || !Number.isSafeInteger(issue.count) || issue.count <= 0) invalid();
      return { label: issue.label, count: issue.count };
    });
    return { ...report, files, diagnostics: { duration_ms: diagnostics.duration_ms, error: diagnostics.error, probes, errors } };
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
  async embedTicket(target: ReportTarget, testJobID: string, signal: AbortSignal) {
    const scope = typeof target === "string"
      ? `resources/${standardModelVersion(target)}`
      : `submissions/${standardModelVersion(target.submissionId)}/rows/${standardModelVersion(target.rowId)}`;
    const data = await apiRequest<{ src: string; expires_at: string }>({
      method: "POST",
      url: `/internal/${scope}/test-jobs/${standardModelVersion(testJobID)}/embed-ticket`,
      signal,
    });
    if (typeof data?.src !== "string" || !(Date.parse(data.expires_at) > Date.now())) invalid();
    const src = new URL(data.src);
    if (!["http:", "https:"].includes(src.protocol) || src.username || src.password || src.hash ||
        !/^\/embed\/jobs\/j_[a-zA-Z0-9_-]+$/.test(src.pathname) || !src.searchParams.get("ticket")) invalid();
    return src;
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
