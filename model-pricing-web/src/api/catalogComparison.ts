import type { CatalogEvent, Evidence, ReviewField } from "./agentCatalog.ts";
import { modelParameterLabel } from "./standardModelPresentation.ts";
import { abilityLabels, modelTypeLabels, dimensionLabels, unitLabels } from "./standardModels.contract.ts";

export const filters = {
  all: "全部字段", changed: "仅看变化", added: "新增资料", verify: "待核实", missing: "缺少证据", selected: "已选",
};
export type ComparisonFilter = keyof typeof filters;
export const kindLabels = {
  changed: "资料变化", added: "新增资料", unchanged: "一致", evidence: "证据待补齐",
  conflict: "待核实", incompatible: "仅供参考", missing: "本轮未取得",
};
const groups: Record<string, string> = {
  身份: "基本信息", 模态: "输入与输出模态", 规格: "技术规格", 专属规格: "专属规格", 能力: "核心能力",
  计费: "官方计费", API: "API 与访问条件", 生命周期: "生命周期", 来源: "官方来源",
};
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
  if (field.kind) return field.kind;
  if (!field.canAdopt && field.status === "pending") return "conflict";
  return field.current ? "changed" : "added";
}
export function reviewFieldReason(field: ReviewField) {
  switch (fieldKind(field)) {
    case "evidence":
      if (field.reason === "本轮没有读取该来源的证据") return "本轮未取得该来源的文档证据，可重新采集。";
      return field.reason && !["缺少可核对的官方证据", "证据不完整，请重新采集核对"].includes(field.reason)
        ? field.reason : "已取得候选值，缺少能核对到该型号及字段的官方原文。";
    case "incompatible":
      if (field.reason === "官网按系列定价，适用版本需核实") return "已取得系列报价，待核实适用的具体型号。";
      if (field.reason === "已取得计费原文，金额或计费公式待解析") return "已读取官网计费原文，待解析金额或计费公式。";
      return field.reason || "正式模型库的字段无法完整记录这项资料。";
    case "missing":
      return field.reason === "保留原有资料" ? undefined : field.reason;
    default:
      return field.reason || (!field.canAdopt && field.status === "pending" ? "依据不足，暂不能确认。" : undefined);
  }
}
export function reviewKindLabel(field: ReviewField) {
  switch (field.reason) {
    case "本轮没有读取该来源的证据": return "来源证据待补";
    case "已取得计费原文，金额或计费公式待解析": return "计费待解析";
    case "官网按系列定价，适用版本需核实": return "适用版本待核实";
    default: return kindLabels[fieldKind(field)];
  }
}
export function fieldLabel(field: ReviewField) {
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
export function comparisonValue(field: ReviewField, evidence?: Evidence) {
  const value = evidence?.value;
  if (!value) return "—";
  if (field.path === "model_type" || /模态|能力/.test(field.group))
    return value.split(" · ").map(item => item.split("、").map(translate).join("、")).join(" · ");
  if (/价|费/.test(field.group)) return value.replace(/(\s\/\s)(\d+) ([A-Z_]+)$/, (_, separator, quantity, unit) =>
    separator + (quantity === "1000000" ? "百万" : quantity) + " " + (unitLabels[unit] || unit));
  return value;
}
function groupTitle(field: ReviewField) {
  const group = groups[field.group] || field.group;
  if (group !== "官方计费") return group;
  const price = field.kind === "missing" || !field.candidate?.value ? field.current : field.candidate;
  const currency = price?.currency || price?.value.match(/\b([A-Z]{3})\s*\//)?.[1];
  return currency ? group + " · " + currency : group;
}

export function comparisonRows(row: CatalogEvent, filter: ComparisonFilter, selected: string[]) {
  const all = [...row.fields, ...(row.contextFields || [])];
  const byGroup = new Map<string, ReviewField[]>();
  const order = Object.values(groups);
  for (const field of all) {
    const kind = fieldKind(field);
    const matches = {
      all: true, changed: kind === "changed" || kind === "added", added: kind === "added",
      verify: ["conflict", "evidence", "incompatible"].includes(kind),
      missing: kind === "missing" || kind === "evidence", selected: field.status === "pending" && selected.includes(field.id),
    };
    if (!matches[filter]) continue;
    const title = groupTitle(field);
    if (!byGroup.has(title)) byGroup.set(title, []);
    byGroup.get(title)!.push(field);
  }
  const rank = (name: string) => {
    const index = order.indexOf(name.split(" · ")[0]);
    return index === -1 ? order.length : index;
  };
  return [...byGroup.entries()].sort(([a], [b]) => rank(a) - rank(b))
    .map(([title, fields]) => ({ title, fields }));
}
