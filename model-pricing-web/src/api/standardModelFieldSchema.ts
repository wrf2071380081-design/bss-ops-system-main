/** Shared order and names for manual completion and field-level review. */
export const modelGroups = {
  identity: "基本信息", modalities: "输入／输出模态", capacity: "容量与规格", abilities: "核心能力",
  api_access: "API、限流与访问条件", lifecycle: "发布日期、版本与生命周期",
  price_items: "官方价格与计费条件", sources: "原厂官方资料 URL", other: "其他官方资料",
};
export type ModelGroup = keyof typeof modelGroups;
export const internalLabels = { checkedAt: "核验日期", pricingBasis: "有效商业计价依据" };
export const identityLabels = { company: "厂商", model_type: "模型类型", name: "官方标准名称", official_id: "官方 Model ID／版本" };
export interface ModelColumn { group: ModelGroup; path: string; label: string; aliases?: string[]; types?: string[] }
const text = ["TEXT"];
const columns: ModelColumn[] = [
  ...Object.entries(identityLabels).map(([path,label]) => ({ group: "identity" as const, path, label })),
  { group:"modalities", path:"input_modalities", label:"输入模态" },
  { group:"modalities", path:"output_modalities", label:"输出模态" },
  { group:"capacity", path:"context_window", label:"上下文长度", aliases:["context_length","context","上下文"], types:text },
  { group:"capacity", path:"max_input_tokens", label:"最大输入", aliases:["max_input"], types:text },
  { group:"capacity", path:"max_output_tokens", label:"最大输出", aliases:["max_output"], types:text },
  { group:"capacity", path:"resolution", label:"分辨率", types:["IMAGE","VIDEO"] },
  { group:"capacity", path:"aspect_ratio", label:"宽高比", types:["IMAGE"] },
  { group:"capacity", path:"duration_seconds", label:"时长（秒）", aliases:["duration"], types:["VIDEO","AUDIO"] },
  { group:"capacity", path:"frame_rate", label:"帧率", aliases:["fps"], types:["VIDEO"] },
  { group:"capacity", path:"sample_rate", label:"采样率", types:["AUDIO"] },
  { group:"abilities", path:"thinking", label:"Thinking", aliases:["reasoning"], types:text },
  { group:"abilities", path:"tool_call", label:"Function Calling", aliases:["tool_calling","function_call","function_calling","tool_calls"], types:text },
  { group:"abilities", path:"streaming", label:"Streaming", types:text },
  { group:"api_access", path:"endpoint", label:"API 接口", aliases:["api","api_endpoint","API 端点"] },
  { group:"api_access", path:"access_conditions", label:"访问条件", aliases:["access"] },
  { group:"api_access", path:"rate_limit", label:"限流", aliases:["rate_limits"] },
  { group:"lifecycle", path:"release_date", label:"发布日期", aliases:["release","released_at"] },
  { group:"lifecycle", path:"status", label:"状态", aliases:["lifecycle_status"] },
  { group:"lifecycle", path:"retirement_date", label:"退役日期", aliases:["retired_at","retirement"] },
  { group:"price_items", path:"price_items", label:"官方计费" },
  { group:"sources", path:"sources", label:modelGroups.sources },
];
export function standardModelFields(type = "") {
  const key = ["IMAGE","VIDEO","AUDIO"].includes(type) ? type : "TEXT";
  return columns.filter(col => !col.types || col.types.includes(key));
}
export function modelColumn(key: string, group?: ModelGroup) {
  return columns.find(col => (!group || col.group === group) &&
    (key === col.path || key === col.label || col.aliases?.includes(key)));
}
export function modelFieldPath(col: ModelColumn) {
  return ["capacity","abilities","api_access","lifecycle"].includes(col.group) ? col.group + "." + col.path : col.path;
}
export function orderedFacts<T extends {key:string}>(rows: T[], group: ModelGroup, type: string) {
  const fields = standardModelFields(type).filter(col => col.group === group);
  const rank = (row: T) => {
    const col = modelColumn(row.key, group);
    return col && fields.includes(col) ? fields.indexOf(col) : fields.length;
  };
  return [...rows].sort((a,b) => rank(a) - rank(b));
}
