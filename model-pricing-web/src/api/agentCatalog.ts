import { apiRequest } from "./http";
import { isOfficialURL } from "./standardModels.contract";

const captureUrl = "/internal/model-capture";
const updateProtocol = "catalog-update-v1";
export type UpdateScope = { kind: "all" } | { kind: "model"; modelId: string } | { kind: "vendors"; vendors: string[] }
  | { kind: "trial"; vendorName: string; officialUrl: string; catalogUrl?: string; pricingUrl?: string };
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
  requiresConfirmation?: boolean;
  reason?: string;
  status: "pending" | "approved" | "synced" | "rejected" | "reference";
  reviewer?: string;
  note?: string;
  reviewedAt?: string;
}
export interface CatalogEvent {
  priceOnly?: boolean;
  internalInfo?: { standardModelId: string; checkedAt?: string; pricingBasis?: string };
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
export interface CatalogProgress {
  changed?: number; reused?: number;
  models: number; specs: number; prices: number; references: number; pending: number; pages: number;
  access: number; parse: number; analysis: number; unpublished: number; unverified: number; newIds: number; unmatched: number;
}
export interface InventoryPreview {
  total: number;
  locatable: number;
  skipped: number;
  reasons: { code: string; reason: string; count: number }[];
}
export interface InventoryCoverage {
  target: number;
  succeeded: number;
  unmatched: number;
  failed: number;
}
export type CatalogPriceRegion = "CN_MAINLAND" | "INTERNATIONAL";
export interface CatalogSourceProfile {
  confirmed?: boolean;
  priceRegion?: CatalogPriceRegion | "UNKNOWN";
  sources: {
    url: string;
    kind: "catalog" | "pricing" | "release" | "api" | "detail" | "docs" | "mcp";
    verified: boolean;
    identityEvidence?: boolean;
    tools?: string[];
  }[];
}
export interface ReviewBatch {
  id: string;
  source: CrawlSource;
  createdAt: string;
  completedAt?: string;
  status: string;
  summary: string;
  inventoryPreview?: InventoryPreview;
  coverage?: InventoryCoverage;
  vendorRuns?: { vendor: string; label?: string; status: string; summary: string; canEnable?: boolean;
    sourceProfile?: CatalogSourceProfile;
    enriching?: boolean; autoRetried?: boolean; progress?: CatalogProgress | null; coverage?: InventoryCoverage }[];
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
  inventoryPreview?: InventoryPreview;
  batches: ReviewBatch[];
}
export type QueueQuery = { page: number; size: number; status: "pending" | "all"; source?: CrawlSource; batchId?: string; vendor?: string };
export type DecisionItem = Pick<CatalogEvent, "id" | "version"> & {
  fieldIds: string[];
  acknowledgedFieldIds?: string[];
  edits?: { fieldId: string; value: string }[];
};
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
  async enableVendor(vendorId: string, urls: string[], priceRegion: CatalogPriceRegion) {
    const result = await apiRequest<{ vendorId: string }>({
      url: captureUrl + "/vendors/enable", method: "POST", data: { vendorId, urls, priceRegion }, keepServerMessage: true,
    });
    if (result?.vendorId !== vendorId) throw Error("未取得厂商启用回执，请刷新后核对。");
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
      headers: { "Idempotency-Key": requestId },
    });
    return receipt(id, result ? [result] : []);
  },
};

export function evidenceLink(value?: string) {
  if (present(value) && /^https:\/\//i.test(value) && isOfficialURL(value)) return value;
}
