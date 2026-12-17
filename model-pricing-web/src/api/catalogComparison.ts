import type { CatalogEvent, Evidence, ReviewField } from "./agentCatalog.ts";
import { modelColumn, modelFieldPath, modelGroups, standardModelFields, type ModelGroup } from "./standardModelFieldSchema.ts";
import { modelParameterLabel } from "./standardModelPresentation.ts";
import { abilityLabels, modelTypeLabels, dimensionLabels, unitLabels } from "./standardModels.contract.ts";

export const filters = {
  all: "全部字段", changed: "仅看变化", added: "新增资料", verify: "待核实", missing: "缺少证据", unavailable: "本次未取得", selected: "已选",
};
export type ComparisonFilter = keyof typeof filters;
export const kindLabels = {
  changed: "资料变化", added: "新增资料", unchanged: "一致", evidence: "证据待补齐",
  conflict: "待核实", incompatible: "仅供参考", missing: "本次未取得",
};
const groups: Record<string, ModelGroup> = {
  身份: "identity", 模态: "modalities", 输入与输出模态:"modalities", 规格: "capacity", 技术规格:"capacity",
  专属规格: "capacity", 能力: "abilities", 计费: "price_items", 官方计费:"price_items", API: "api_access",
  生命周期: "lifecycle", 来源: "sources", 官方来源:"sources",
};
function fieldGroup(field: ReviewField): ModelGroup {
  if (field.path?.startsWith("agent.price.")) return "price_items";
  const key = field.path?.split(".")[0];
  if (key && Object.hasOwn(modelGroups, key)) return key as ModelGroup;
  return modelColumn(key || field.label)?.group ?? groups[field.group] ??
    (Object.keys(modelGroups) as ModelGroup[]).find(group => modelGroups[group] === field.group) ?? "other";
}
function columnFor(field: ReviewField) {
  const group = fieldGroup(field);
  const [key, item] = field.path?.split(".") ?? [];
  if (group === "price_items" || group === "sources") return modelColumn(group);
  return modelColumn(key === group ? item : key, group) ?? modelColumn(field.label,group);
}
export const isPrice = (field: ReviewField) => fieldGroup(field) === "price_items";
export const reviewable = (field: ReviewField) => field.status === "pending" && fieldKind(field) !== "missing";
const hasValue = (evidence?: Evidence) => String(evidence?.value ?? "").trim() !== "";
const labels: Record<string, string> = {
  reasoning: "深度推理", thinking: "思考模式", structured_outputs: "结构化输出", function_calling: "函数调用",
  streaming: "流式输出", prompt_caching: "提示词缓存", batch_processing: "批量处理", fine_tuning: "模型微调",
  rpm: "每分钟请求限制", tpm: "每分钟 Token 限制", rpd: "每日请求限制", embedding_dimensions: "向量维度",
  knowledge_cutoff: "知识截止时间", sample_rate: "采样率", max_documents: "最大文档数", aspect_ratio: "宽高比",
};
const terms: Record<string, string> = {
  ...abilityLabels, ...modelTypeLabels, UNVERIFIED: "待核实", CONDITIONAL: "条件支持",
  CONDITIONALLY_SUPPORTED: "条件支持", FILE: "文件", EMBEDDING: "向量", RERANK: "重排",
  SHARED_WINDOW: "输入输出共享窗口", SEPARATE_INPUT_OUTPUT: "输入输出分别计限", INPUT_ONLY: "仅公布输入上限",
  NATIVE: "原生窗口", EXTENDED: "扩展窗口", WEIGHTS: "开放权重", TOKEN: "Token",
  PEAK: "高峰时段", OFF_PEAK: "空闲时段", HIT: "缓存命中", MISS: "缓存未命中",
  WRITE: "缓存写入", READ: "缓存读取", STORAGE: "缓存存储", BATCH: "批处理",
};
const translate = (term: string) => Object.hasOwn(terms, term) ? terms[term] : term;

export function fieldKind(field: ReviewField) {
  if (!hasValue(field.candidate)) return "missing";
  if (field.kind) return field.kind;
  if (!field.canAdopt && field.status === "pending") return "conflict";
  return hasValue(field.current) ? "changed" : "added";
}
export function reviewFieldReason(field: ReviewField) {
  if (fieldKind(field) === "missing") return field.reason === "保留原有资料" ? undefined : field.reason;
  if (field.requiresConfirmation && field.canAdopt && field.status === "pending") {
    return "已取得候选值，原文证据未自动核齐。请查看官方来源并人工确认后采纳。";
  }
  switch (fieldKind(field)) {
    case "evidence":
      if (field.reason === "本轮没有读取该来源的证据") return "本轮未取得该来源的文档证据，可重新采集。";
      return field.reason && !["缺少可核对的官方证据", "证据不完整，请重新采集核对"].includes(field.reason)
        ? field.reason : "已取得候选值，缺少能核对到该型号及字段的官方原文。";
    case "incompatible":
      if (field.reason === "官网按系列定价，适用版本需核实") return "已取得系列报价，待核实适用的具体型号。";
      if (field.reason === "已取得计费原文，金额或计费公式待解析") return "已读取官网计费原文，待解析金额或计费公式。";
      return field.reason || "正式模型库的字段无法完整记录这项资料。";
    default:
      return field.reason || (!field.canAdopt && field.status === "pending" ? "依据不足，暂不能确认。" : undefined);
  }
}
export function reviewKindLabel(field: ReviewField) {
  if (field.requiresConfirmation && field.canAdopt && field.status === "pending") return "请人工核对";
  switch (field.reason) {
    case "本轮没有读取该来源的证据": return "来源证据待补";
    case "已取得计费原文，金额或计费公式待解析": return "计费待解析";
    case "官网按系列定价，适用版本需核实": return "适用版本待核实";
    default: return kindLabels[fieldKind(field)];
  }
}
export function fieldLabel(field: ReviewField) {
  const col = columnFor(field);
  if (col && col.group !== "price_items" && col.group !== "sources") return col.label;
  if (!/^[a-z_0-9]+$/.test(field.label)) return field.label;
  return Object.hasOwn(labels, field.label) ? labels[field.label] : modelParameterLabel(field.label);
}
export function comparisonScope(scope = "") {
  const parts = scope.split(" · ").map(part => {
    if (/^时段 (OFF_PEAK|PEAK)$/.test(part)) return translate(part.slice(3));
    const pair = /^([a-z_]+)=(.+)$/.exec(part);
    if (!pair) return translate(part);
    const [, key, value] = pair;
    if ((key === "period" || key === "cache_type") && translate(value) !== value) return translate(value);
    return (dimensionLabels[key] || modelParameterLabel(key)) + " " + translate(value);
  });
  return [...new Set(parts)].join(" · ");
}
export function comparisonPriceScope(field: ReviewField, evidence?: Evidence) {
  const scope = evidence?.scope || "";
  if (!evidence?.value || !isPrice(field)) return comparisonScope(scope);
  const source = evidence.sourceUrl ?? "";
  const defaultChannel = /^https:\/\/developers\.openai\.com\/api\/docs\/(?:pricing|guides\/data-residency)(?:[/?#]|$)/.test(source) ? "OpenAI API"
    : /^https:\/\/platform\.claude\.com\/docs\/en\/about-claude\/pricing(?:\.md)?(?:[/?#]|$)/.test(source) ? "Claude API"
    : /^https:\/\/(?:aistudio\.google\.com\/docs\/pricing|ai\.google\.dev\/gemini-api\/docs\/pricing)(?:[/?#]|$)/.test(source) ? "Gemini Developer API"
    : /^https:\/\/cloud\.google\.com\/model-garden\/pricing(?:[/?#]|$)/.test(source) ? "Google Cloud / Vertex AI" : "";
  const parts = scope.split(" · ");
  const channel = parts.find(part => part.startsWith("channel="))?.slice(8) || defaultChannel;
  if (!channel) return comparisonScope(scope);
  const region = evidence.dimensions?.region || parts.find(part => part.startsWith("region="))?.slice(7);
  const regions: Record<string, string> = { "US-only":"仅美国推理", "Global":"全球路由", "Non-global":"区域部署（Non-global）" };
  const geography = region ? regions[region] || "适用地区 " + region
    : defaultChannel === "Claude API" ? "全球路由" : "部署地域未注明";
  const rest = parts.filter(part => part && !/^(channel|region)=/.test(part)).join(" · ");
  return [channel, geography, comparisonScope(rest)].filter(Boolean).join(" · ");
}
export function comparisonValue(field: ReviewField, evidence?: Evidence) {
  if (!hasValue(evidence) || (evidence === field.candidate && fieldKind(field) === "missing")) return "—";
  const value = String(evidence?.value);
  if (field.path === "model_type" || ["modalities","abilities"].includes(fieldGroup(field)))
    return value.split(" · ").map(item => item.split("、").map(translate).join("、")).join(" · ");
  if (isPrice(field)) return value.replace(/(\s\/\s)(\d+) ([A-Z_]+)$/, (_, separator, quantity, unit) =>
    separator + (quantity === "1000000" ? "百万" : quantity) + " " + (unitLabels[unit] || unit));
  return value;
}
function groupTitle(field: ReviewField) {
  const group = modelGroups[fieldGroup(field)];
  if (!isPrice(field)) return group;
  const price = fieldKind(field) === "missing" ? field.current : field.candidate;
  const currency = price?.currency || String(price?.value).match(/\b([A-Z]{3})\s*\//)?.[1];
  return currency ? group + " · " + currency : group;
}

/** Placeholders exist only in this view. Real IDs, including separate prices and sources, are kept intact. */
export function comparisonFields(row: CatalogEvent) {
  const byId = new Map<string, ReviewField>();
  for (const f of row.fields) if (!row.priceOnly || isPrice(f)) byId.set(f.id, f);
  for (const f of row.contextFields ?? []) {
    if (!byId.has(f.id) && (!row.priceOnly || isPrice(f))) byId.set(f.id, f.status === "reference" ? f : {...f, status:"reference", canAdopt:false});
  }
  // A rejected observation can share its path with an existing, retained BSS value.
  const retained = new Map<string, ReviewField>();
  for (const field of byId.values()) {
    if (field.path && field.current && fieldKind(field) === "missing") retained.set(field.path, field);
  }
  for (const field of byId.values()) {
    const saved = field.path && retained.get(field.path);
    if (!saved || field.current || fieldKind(field) !== "missing") continue;
    if (field.reason) byId.set(saved.id, { ...saved, reason: field.reason });
    byId.delete(field.id);
  }
  const all = [...byId.values()];
  const type = all.find(f => columnFor(f)?.path === "model_type");
  const modelType = type && fieldKind(type) !== "missing" ? type.candidate.value : type?.current?.value;
  const schema = standardModelFields(modelType).filter(col => !row.priceOnly || col.group === "price_items");
  const fields: ReviewField[] = [];
  for (const group of Object.keys(modelGroups) as ModelGroup[]) {
    const real = all.filter(f => fieldGroup(f) === group);
    const cols = schema.filter(col => col.group === group);
    for (const col of cols) {
      const matches = real.filter(f => columnFor(f) === col);
      if (matches.length) fields.push(...matches);
      else if (col.path === "rate_limit" && real.some(f => /^api_access\.(rpm|tpm|rpd|concurrency_limit)$/.test(f.path ?? "") && fieldKind(f) !== "missing")) continue;
      else fields.push({ id:"empty:" + modelFieldPath(col), path:modelFieldPath(col), label:col.label, group:modelGroups[group],
        status:"reference", kind:"missing", canAdopt:false, candidate:{value:""} });
    }
    fields.push(...real.filter(f => !cols.some(col => columnFor(f) === col)));
  }
  return fields;
}

export function comparisonRows(row: CatalogEvent, filter: ComparisonFilter, selected: string[], all = comparisonFields(row)) {
  const byGroup = new Map<string, ReviewField[]>();
  for (const field of all) {
    const kind = fieldKind(field);
    const matches = {
      all: true, changed: kind === "changed" || kind === "added", added: kind === "added",
      verify: ["conflict", "evidence", "incompatible"].includes(kind) || (kind !== "missing" && !!field.requiresConfirmation),
      missing: kind === "evidence" || (kind !== "missing" && !!field.requiresConfirmation),
      unavailable: kind === "missing", selected: reviewable(field) && selected.includes(field.id),
    };
    if (!matches[filter]) continue;
    const title = groupTitle(field);
    if (!byGroup.has(title)) byGroup.set(title, []);
    byGroup.get(title)!.push(field);
  }
  return [...byGroup].map(([title, fields]) => ({ title, fields, obtained: fields.filter(f => fieldKind(f) !== "missing").length }));
}
