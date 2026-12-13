import { apiRequest } from "./http";
import { isOfficialURL } from "./standardModels.contract";

export const catalogVendors = {
  deepseek: "DeepSeek", openai: "OpenAI", google: "Google",
  aliyun: "阿里云", zhipu: "智谱", anthropic: "Anthropic",
} as const;
export type Vendor = keyof typeof catalogVendors;
export type Run = { runId: string; status: string; run?: { startedAt?: string; finishedAt?: string }; pendingModelIds: string[] };
export type Task = { status: string; result: Run | { runs: { vendor: Vendor; crawl: Run | null }[] } | null };
export type Source = { vendor: Vendor; runId: string };
export type ModelCrawlStatus = {state:'COMPLETE'|'PARTIAL'|'UNAVAILABLE'|'NOT_OBSERVED'|'RUNNING'|'UNKNOWN'; attemptedAt?:string; lastCompleteAt?:string};
export type Plan = { revision?:number;
  id: string; active: boolean; localTime: string; recurrence: string; validFrom: string | null; validUntil: string | null;
  history: { vendor: Vendor; at: string; run: string }[];
};
export type ReviewRow = { id: string; name: string; pending: boolean; change?: string };
export type Difference = { field: string; old: unknown; new: unknown; kind?: string };
export type ReviewDetail = {
  pendingModelIds: string[]; canReview?: boolean;
  latestAttempt?: { id: string; result?: { models: {
    id: string; name: string; coverage?:string; bss: Record<string, unknown>; draft?: { overrides?: Record<string, unknown> };
    specEvidence?: Record<string, { state?: string; sourceUrl?: string; quote?: string }>;
    fieldEvidence?: Record<string, { state?: string; sourceUrl?: string; quote?: string }>;
    reviewDiff?: { baseline?: { kind: string; startedAt: string }; previous_batch?: { status: string; fields?: Difference[] } };
  }[] } };
  liveBss?: {
    id?: string; revision?: string; status: string; fields: Difference[]; checkedAt?: string;
    current?: Record<string, unknown>; official?: Record<string, unknown>;
  };
};
const url = "/internal/agent-catalog";
export const agentCatalog = {
  modelStatus: (ids:string[], signal?:AbortSignal) => apiRequest<Record<string,ModelCrawlStatus>>({url:url+'/model-status',params:{ids:ids.join(',')},signal}),
  start: (requestId: string, vendors: Vendor[], signal?: AbortSignal) =>
    apiRequest<{ sessionId: string }>({ url: url + "/tasks", method: "POST", data: { kind: "start", action: "deepseek-crawl", requestId, vendors }, signal }),
  task: (session: string, signal?: AbortSignal) =>
    apiRequest<{ task: Task | null }>({ url: url + "/tasks", params: { session }, signal }),
  plans: (signal?: AbortSignal) =>
    apiRequest<{ canManage: boolean; plans: Plan[] }>({ url: url + "/schedules", signal }),
  savePlan: (data: Record<string, string>) =>
    apiRequest({ url: url + "/schedules", method: "POST", data: new URLSearchParams(data), headers: { "Content-Type": "application/x-www-form-urlencoded" } }),
  index: (source: Source, page: number, signal: AbortSignal) =>
    apiRequest<{ rows: ReviewRow[]; pagination?: { total: number; pageSize: number } }>({
      url: url + "/review", params: { ...source, view: "index", page }, signal,
    }),
  detail: (source: Source, modelId: string, signal: AbortSignal) =>
    apiRequest<ReviewDetail>({ url: url + "/review", params: { ...source, view: "model", modelId }, signal }),
  review: (source: Source, modelId: string, action: "approve" | "draft", values: Record<string, unknown>, expected?: { id: string | null; revision: string | null }) =>
    apiRequest<{ bssSync?: { model_id: string; status: string }[] }>({
      url: url + "/review", method: "POST",
      data: { ...source, modelId, action, overrides: values, ...(expected ? { partial: true, expected } : {}) },
    }),
};

// 一次发布只连接一套审核接口。失败后由原接口重试，避免重复启动抓取或入库。
export const modelCaptureEnabled = import.meta.env.VITE_BSS_MODEL_CAPTURE_ENABLED === "true";
const captureUrl = modelCaptureEnabled ? "/internal/model-capture" : url;
const updateProtocol = "catalog-update-v1";
export type UpdateScope = { kind: "all" } | { kind: "model"; modelId: string } | { kind: "vendors"; vendors: string[] };
export type CatalogVendor = { id: string; label: string };
export type ReviewDecision = "approve" | "reject" | "recollect";
export type CrawlSource = "manual" | "scheduled";
export interface Evidence {
  sourceType?: string;
  currency?: string;
  dimensions?: Record<string, string>;
  value: string;
  scope?: string;
  sourceUrl?: string;
  quote?: string;
}
export interface ReviewField {
  path?: string;
  kind?: "changed" | "added" | "evidence" | "conflict" | "incompatible" | "unchanged" | "missing";
  editor?: { kind: "tokens" | "text" | "name" | "amount" | "state"; value: string };
  correction?: string;
  id: string;
  label: string;
  group: string;
  current?: Evidence;
  candidate: Evidence;
  canAdopt: boolean;
  reason?: string;
  status: "pending" | "approved" | "synced" | "rejected" | "reference";
  reviewer?: string;
  note?: string;
  reviewedAt?: string;
}
export interface CatalogEvent {
  baseline?: "new" | "live" | "snapshot" | "changed";
  id: string;
  version: string;
  modelName: string;
  officialId: string;
  vendor?: string;
  createdAt: string;
  source: CrawlSource;
  batchId: string;
  summary: string;
  pending: boolean;
  status: "pending" | "partial" | "approved" | "rejected" | "synced" | "stale" | "observed";
  syncStatus: "none" | "pending" | "synced" | "failed" | "unknown" | "blocked";
  syncReady?: boolean;
  syncMessage?: string;
  fields: ReviewField[];
  contextFields?: ReviewField[];
  assistFieldIds?: string[];
  assistance?: ReviewAssistance[];
  reviewer?: string;
  reviewedAt?: string;
}
export interface ReviewAssistance {
  fieldId: string;
  condition: string;
  questions: string[];
  references: { id: "current" | "candidate"; quote: string; sourceUrl: string }[];
}
export interface ReviewBatch {
  id: string;
  source: CrawlSource;
  createdAt: string;
  completedAt?: string;
  status: string;
  summary: string;
  vendorRuns?: { vendor: string; status: string; summary: string }[];
}
export interface ReviewQueue {
  protocol: string;
  page: number;
  total: number;
  rows: CatalogEvent[];
  pendingCount: number;
  running: boolean;
  canStart: boolean;
  canSync: boolean;
  vendors?: CatalogVendor[];
  batches: ReviewBatch[];
}
export type QueueQuery = { page: number; size: number; status: "pending" | "all"; source?: CrawlSource; batchId?: string; vendor?: string };
export type DecisionItem = Pick<CatalogEvent, "id" | "version"> & { fieldIds: string[]; edits?: { fieldId: string; value: string }[] };
export type Receipt = { id: string; ok: boolean; message: string; syncVersion?: string };

function present(value: unknown): value is string {
  return typeof value === "string" && !!value.trim();
}
function checkProtocol(value: { protocol: string }) {
  if (value?.protocol !== updateProtocol) throw Error("当前采集服务尚未支持共享审核。");
}
function validEvent(row: CatalogEvent) {
  return row && present(row.id) && present(row.version) && present(row.batchId)
    && ["manual", "scheduled"].includes(row.source) && typeof row.pending === "boolean"
    && Array.isArray(row.fields) && row.fields.every(f => present(f?.id) && present(f.label)
      && typeof f.candidate?.value === "string" && typeof f.canAdopt === "boolean");
}
function receipt(id: string, results: Receipt[]): Receipt {
  const result = results?.find(r => r.id === id);
  return result && typeof result.ok === "boolean" && present(result.message)
    ? result : { id, ok: false, message: "未收到有效回执，请刷新后核对。" };
}
export const catalogUpdates = {
  async queue(params: QueueQuery, signal: AbortSignal) {
    const result = await apiRequest<ReviewQueue>({ url: captureUrl + "/queue", params, signal });
    checkProtocol(result);
    if (result.page !== params.page || !Array.isArray(result.rows) || !result.rows.every(validEvent)
      || !Number.isSafeInteger(result.total) || !Array.isArray(result.batches)
      || typeof result.canStart !== "boolean" || typeof result.canSync !== "boolean"
      || (result.vendors !== undefined && (!Array.isArray(result.vendors)
        || !result.vendors.every(vendor => present(vendor?.id) && present(vendor.label))
        || new Set(result.vendors.map(vendor => vendor.id)).size !== result.vendors.length))) {
      throw Error("审核记录格式异常，请重新加载。");
    }
    return result;
  },
  async start(scope: UpdateScope, requestId: string, signal: AbortSignal) {
    const result = await apiRequest<{ protocol: string; requestId: string; taskId: string }>({
      url: captureUrl + "/tasks", method: "POST", signal,
      data: { kind: "start", action: "standard-model-update", protocol: updateProtocol, requestId, scope },
    });
    if (result?.protocol !== updateProtocol || result.requestId !== requestId || !present(result.taskId)) {
      throw Error("未取得更新任务回执，请到「模型抓取审核」确认任务状态。");
    }
    return result.taskId;
  },
  async detail(id: string, signal: AbortSignal) {
    const result = await apiRequest<{ protocol: string; event: CatalogEvent }>({
      url: captureUrl + "/queue", params: { id }, signal,
    });
    checkProtocol(result);
    const context = result.event?.contextFields;
    if (!validEvent(result.event) || result.event.id !== id ||
        (context !== undefined && (!Array.isArray(context) || !context.every(field =>
          field?.status === "reference" && present(field.id) && present(field.label) && !field.canAdopt)))) {
      throw Error("核对资料不完整，请刷新重试。");
    }
    return result.event;
  },
  async decide(items: DecisionItem[], decision: ReviewDecision, reason: string | undefined, requestId: string) {
    const result = await apiRequest<{ results: Receipt[] }>({
      url: captureUrl + "/decisions", method: "POST", data: { requestId, decision, reason, items },
    });
    return items.map(({ id }) => receipt(id, result?.results));
  },
  async assist({ id, version }: Pick<CatalogEvent, "id" | "version">, fieldId: string, signal: AbortSignal) {
    const note = await apiRequest<ReviewAssistance>({
      url: captureUrl + "/assist", method: "POST", data: { id, version, fieldId }, signal,
      keepServerMessage: true,
    });
    if (note?.fieldId !== fieldId || !present(note.condition) || !Array.isArray(note.questions) ||
      !Array.isArray(note.references) || !note.references.length) {
      throw Error("辅助核对结果暂不可用");
    }
    return note;
  },
  async sync({ id, version }: Pick<CatalogEvent, "id" | "version">, requestId: string) {
    const result = await apiRequest<Receipt>({
      url: captureUrl + "/sync", method: "POST", data: { requestId, id, version },
      ...(modelCaptureEnabled ? { headers: { "Idempotency-Key": requestId } } : {}),
    });
    return receipt(id, result ? [result] : []);
  },
};

export function evidenceLink(value?: string) {
  if (present(value) && /^https:\/\//i.test(value) && isOfficialURL(value)) return value;
}
