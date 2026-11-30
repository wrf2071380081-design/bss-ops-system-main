/**
 * 后端查重命中时回的形状（internal/domain/subject/dedupe.go: Conflict）：
 *
 *   400 { code: 10001, message: "该供应商名称已存在…", data: { candidates: [{ id, name, registration_no, status }] } }
 *
 * 前端**只消费、不预判**：不自己归一化名称/编号，也不在前端判断"像不像重复"。
 * 只有后端明确回 400 + 非空 candidates 时才走进「主体已存在」出口；
 * 其余情况一律退回纯文案错误。
 */
export interface SubjectConflict {
  id: string;
  name: string;
  registration_no: string;
  status: string;
}

export type SubjectPool = "SUPPLIER" | "CUSTOMER";

/** 后端候选上限，前端再截一次防御（结构被改坏时不要把整页撑爆）。 */
const CANDIDATE_LIMIT = 5;

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/**
 * 从请求异常里解析候选。
 *
 * 返回空数组表示「不是查重命中」或「结构不符」，调用方应退回原来的文案错误，
 * 不要抛异常、不要白屏（并发删除、历史脏数据都会造成结构不符）。
 */
export function subjectConflictsFrom(error: unknown): SubjectConflict[] {
  // 结构化判断，不用 instanceof：仓库里 ApiError 有两份定义（domain/common.ts 与 types.ts），
  // instanceof 在跨入口/测试环境下会误判。这里只认「httpStatus === 400 且 details.candidates 是数组」。
  const status = (error as { httpStatus?: unknown } | null | undefined)?.httpStatus;
  if (status !== 400) return [];
  const data = (error as { details?: unknown }).details;
  if (!data || typeof data !== "object") return [];
  const raw = (data as { candidates?: unknown }).candidates;
  if (!Array.isArray(raw)) return [];
  const out: SubjectConflict[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const row = item as Record<string, unknown>;
    const id = text(row.id);
    const name = text(row.name);
    // id 必须是后端给的 bigint 字符串：前端要用它拼档案路由，格式不对宁可丢掉。
    if (!/^[1-9]\d*$/.test(id) || !name) continue;
    if (seen.has(id)) continue;
    seen.add(id);
    out.push({ id, name, registration_no: text(row.registration_no), status: text(row.status) });
    if (out.length >= CANDIDATE_LIMIT) break;
  }
  return out;
}

/** 状态字典只有 ACTIVE / FROZEN 两种；未知值原样展示，别静默吞掉。 */
export function subjectStatusLabel(status: string): string {
  if (status === "ACTIVE") return "正常";
  if (status === "FROZEN") return "已冻结";
  return status || "未记录";
}
