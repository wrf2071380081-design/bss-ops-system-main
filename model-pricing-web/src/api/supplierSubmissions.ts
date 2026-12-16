import { standardModelVersion } from "./standardModels.contract";
import { apiFileRequest, apiRequest } from "./http";
import type {
  SupplierBatchTestResultDTO, SupplierImportPreviewDTO, SupplierModelOptionDTO,
  SupplierSubmissionDTO, SupplierSubmissionFilterOptionsDTO, SupplierSubmissionListParams,
  SupplierSubmissionPageDTO, SupplierSubmissionRowDTO, SupplierSubmissionTestDTO, SupplierSubmissionWrite,
  SupplierTestCategory, SupplierTestJobDTO, SupplierTestProgressDTO,
} from "./supplierSubmissions.types";

const base = "/supplier/submissions";
// 发起测试要真的去调外部测试平台（探测 + 建任务 + 回填任务号），耗时远高于普通查询。
// 沿用全局 15s 会让浏览器先放弃：请求被中断后后端那条任务可能停在「排队中」，
// 用户再点又会被去重挡掉（2026-11-11 供应商 6 就是这么卡住的）。这里单独放宽。
const TEST_START_TIMEOUT_MS = 60_000;
interface SupplierRowConfigWrite {
  standard_model_id: string;
  interface_model_id: string;
  base_url: string;
  api_key: string;
  coefficient: string;
  resource_type: string;
  region: "CN" | "OVERSEAS";
  use_protocol_fixture?: boolean;
  submission_id?: string;
}

function submissionID(value: string) { standardModelVersion(value); return encodeURIComponent(value); }
function validatePage(value: SupplierSubmissionPageDTO, params: SupplierSubmissionListParams): SupplierSubmissionPageDTO {
  if (!value || !Array.isArray(value.list) || !Number.isSafeInteger(value.total) || value.total < 0 || value.page !== params.page || value.size !== params.size || value.list.length > value.size) throw new Error("申报列表响应不符合约定，请重新加载。");
  return value;
}
function validateTest(value: SupplierSubmissionTestDTO | undefined, category: SupplierTestCategory) {
  if (value && (value.category !== category || typeof value.status !== "string" || typeof value.tested !== "boolean" || typeof value.passed !== "boolean")) throw new Error("测试状态响应不符合约定，请重新查询。");
}

export const supplierSubmissionsApi = {
  async list(params: SupplierSubmissionListParams, signal?: AbortSignal) {
    return validatePage(await apiRequest<SupplierSubmissionPageDTO>({ url: base, params, signal }), params);
  },
  async get(id: string, signal?: AbortSignal) {
    return apiRequest<SupplierSubmissionDTO>({ url: `${base}/${submissionID(id)}`, signal });
  },
  saveRowConfig(rowKey: string, data: SupplierRowConfigWrite) {
    return apiRequest<{ id: string; protocols: SupplierSubmissionRowDTO["protocols"] }>({ method: "PUT", url: `${base}/row-configs/${encodeURIComponent(rowKey)}`, data });
  },
  getRowConfig(rowKey: string) {
    return apiRequest<Pick<SupplierSubmissionRowDTO, "interface_model_id" | "protocols" | "test_api_key_configured">>({ url: `${base}/row-configs/${encodeURIComponent(rowKey)}` });
  },
  async getRowConfigAPIKey(rowKey: string) {
    const result = await apiRequest<{ api_key: string }>({ url: `${base}/row-configs/${encodeURIComponent(rowKey)}/api-key` });
    return result.api_key;
  },
  deleteRowConfig(rowKey: string) {
    return apiRequest({ method: "DELETE", url: `${base}/row-configs/${encodeURIComponent(rowKey)}` });
  },
  deleteAttachedRowConfig(id: string, rowID: string, expectedRevision: string) {
    return apiRequest<{ revision: string }>({
      method: "DELETE", url: `${base}/${submissionID(id)}/rows/${submissionID(rowID)}`,
      params: { expected_revision: expectedRevision },
    });
  },
  async modelOptions(keyword: string, signal?: AbortSignal) {
    const response = await apiRequest<{ list: SupplierModelOptionDTO[] }>({ url: `${base}/model-options`, params: { keyword: keyword.trim(), page: 1, size: 20 }, signal });
    if (!response || !Array.isArray(response.list)) throw new Error("标准模型目录响应不符合约定，请重新查询。");
    for (const item of response.list) {
      standardModelVersion(item.id);
      // Incomplete official data may be saved and used for resource handling.
      // Identity remains mandatory; missing metadata must not reject the list.
      if (typeof item.name !== 'string' || typeof item.official_id !== 'string' || typeof item.company !== 'string') throw new Error("标准模型目录字段不完整，请重新查询。");
    }
    return response.list;
  },
  create(data: SupplierSubmissionWrite, lifecycle: string) {
    return apiRequest<SupplierSubmissionDTO>({ method: "POST", url: base, data, idempotency: { scope: "supplier:submission:create", payload: data, lifecycle } });
  },
  update(id: string, data: SupplierSubmissionWrite, lifecycle: string) {
    const url = `${base}/${submissionID(id)}`;
    return apiRequest<SupplierSubmissionDTO>({ method: "PUT", url, data, idempotency: { scope: url, payload: data, lifecycle } });
  },
  submit(id: string, expectedRevision: string, reason: string, lifecycle: string) {
    const url = `${base}/${submissionID(id)}/submit`;
    const data = { expected_revision: expectedRevision, reason: reason.trim() };
    return apiRequest<SupplierSubmissionDTO>({ method: "POST", url, data, idempotency: { scope: url, payload: data, lifecycle } });
  },
  withdraw(id: string, expectedRevision: string, reason: string, lifecycle: string) {
    const url = `${base}/${submissionID(id)}/withdraw`;
    const data = { expected_revision: expectedRevision, reason: reason.trim() };
    return apiRequest<SupplierSubmissionDTO>({ method: "POST", url, data, idempotency: { scope: url, payload: data, lifecycle } });
  },
  async startTest(id: string, rowID: string, category: SupplierTestCategory, lifecycle: string) {
    const url = `${base}/${submissionID(id)}/rows/${submissionID(rowID)}/test`;
    const data = { category };
    const result = await apiRequest<SupplierTestJobDTO>({ method: "POST", url, data, timeout: TEST_START_TIMEOUT_MS, keepServerMessage: true, idempotency: { scope: `${url}:${category}`, payload: data, lifecycle } });
    standardModelVersion(result.job_id);
    validateTest(result, category);
    return result;
  },
  async batchTest(id: string, categories: SupplierTestCategory[], lifecycle: string, groupID?: string) {
    const url = `${base}/${submissionID(id)}/tests`;
    const data: { categories: SupplierTestCategory[]; group_id?: number } = { categories };
    if (groupID) data.group_id = Number(groupID);
    const result = await apiRequest<SupplierBatchTestResultDTO>({
      method: "POST", url, data, timeout: TEST_START_TIMEOUT_MS, keepServerMessage: true, idempotency: { scope: `${url}:${categories.join("+")}`, payload: data, lifecycle },
    });
    if (!result || !Array.isArray(result.items) || typeof result.started !== "number") {
      throw new Error("批量测试响应不符合约定，请重新查询进度。");
    }
    return result;
  },
  async filterOptions(signal?: AbortSignal) {
    const result = await apiRequest<SupplierSubmissionFilterOptionsDTO>({ url: `${base}/filter-options`, signal });
    if (!result || !Array.isArray(result.companies)) throw new Error("筛选选项响应不符合约定。");
    return result;
  },
  importTemplate() {
    return apiFileRequest({ url: `${base}/import/template` });
  },
  /**
   * 下载自己申报行所属任务的压测报告（平台 performance-report.xlsx）。
   *
   * 2026-12-03：供应商不再只看到「报告编号」，可直接取平台原件。
   * 出站由后端代理（供应商没有平台凭据），归属按「报告 → 任务 → 申报行 → 供应商」校验。
   */
  performanceReport(id: string, reportID: string) {
    return apiFileRequest({
      url: `${base}/${submissionID(id)}/reports/${standardModelVersion(reportID)}/performance-report`,
      keepServerMessage: true,
    });
  },
  async parseImport(file: File) {
    const form = new FormData();
    form.append("file", file);
    const result = await apiRequest<SupplierImportPreviewDTO>({ method: "POST", url: `${base}/import/parse`, data: form });
    if (!result || !Array.isArray(result.rows)) throw new Error("导入解析响应不符合约定。");
    return result;
  },
  async testStatus(id: string, rowID: string, category: SupplierTestCategory, signal?: AbortSignal) {
    const result = await apiRequest<SupplierTestJobDTO>({ url: `${base}/${submissionID(id)}/rows/${submissionID(rowID)}/test`, params: { category }, signal });
    // 查进度是只读的：这一行还没有任务时后端回 job_id=""，不能拿去做正整数字符串校验。
    if (result.job_id) standardModelVersion(result.job_id);
    validateTest(result, category);
    return result;
  },
  /** 批量查整张单子的测试进度（只读），页面等结果时用它轮询。 */
  async testProgress(id: string, signal?: AbortSignal) {
    const result = await apiRequest<SupplierTestProgressDTO>({ url: `${base}/${submissionID(id)}/test-progress`, signal });
    if (!result || !Array.isArray(result.rows)) throw new Error("测试进度响应不符合约定，请重新查询。");
    return result;
  },
};
