/**
 * 授信凭证的读取与作废封装（需求 10 §9.2 C）。
 *
 * 为什么单独一个模块，而不是塞进 `f12SupplierRecords.ts`：
 *   - `f12SupplierRecords` 是「F12 合同/授信写入通道」的封装，读写混在一个对象里已经偏大；
 *   - 授信在原 F12 契约上多了两样东西：**按币种分别累计**（不同币种绝不相加）和
 *     **作废**（只改状态、不追加版本）。这两件事是需求 10 的业务语义，
 *     放在领域命名的模块里，比在「供应商记录」里翻更不容易用错。
 *   - 写入（新增/续版）仍然走 `f12SubjectRecordsApi.addCreditVersion`，这里不重复实现。
 *
 * 口径提醒（踩过的坑）：
 *   - 累计的键是「币种 + 适用平台」，不是 document_no；同一链换签合同会换编号。
 *   - 归档只作废「当前最新版」一行，版本号不变；归档后整条链没有当前授信，
 *     但历史版本仍要能看到（列表里 status=ARCHIVED）。
 */
import { apiRequest } from "./http";
import {
  normalizeF12Credits,
  type F12CreditRecord,
  type F12CurrentCredit,
  type F12SubjectType,
} from "./f12SupplierRecords.contract";
import { f12SubjectRecordsApi, type F12FlowWriteContext } from "./f12SupplierRecords";

const creditsURL = "/internal/credits";
const defaultPage = 1;
const defaultSize = 20;

/** 一个币种的当前授信合计（后端算好，前端不再自己累加）。 */
export interface SubjectCreditTotal {
  currency: string;
  amount: string;
}

export interface SubjectCreditUnrecorded {
  id: string;
  amount: string;
}

export interface SubjectCreditPage {
  list: F12CreditRecord[];
  current: F12CurrentCredit[];
  /** 按币种分别累计；不同币种不相加。 */
  totals: SubjectCreditTotal[];
  /** 币种未记录的当前授信：单独展示，不参与任何币种合计。 */
  unrecorded: F12CreditRecord[];
  total: number;
  page: number;
  size: number;
}

function readTotals(value: unknown): SubjectCreditTotal[] {
  if (!Array.isArray(value)) return [];
  return value.map(item => {
    if (!item || typeof item !== "object" || Array.isArray(item)) throw new Error("授信币种合计格式不正确。");
    const row = item as Record<string, unknown>;
    if (typeof row.currency !== "string" || !/^[A-Z]{3}$/.test(row.currency) ||
        typeof row.amount !== "string" || !/^-?(0|[1-9]\d*)(\.\d{1,2})?$/.test(row.amount)) {
      throw new Error("授信币种合计格式不正确。");
    }
    return { currency: row.currency, amount: row.amount };
  });
}

/**
 * 读授信列表 + 当前授信 + 按币种合计。
 *
 * 老后端（未含 totals 字段）也能用：缺字段按空数组处理，页面只是不显示合计行，
 * 不会整页报错——需求 10 的后端与前端不是同一个发布窗口的机会很大。
 */
export async function fetchSubjectCredits(input: {
  subjectType: F12SubjectType; subjectID: string; signal?: AbortSignal; page?: number; size?: number;
}): Promise<SubjectCreditPage> {
  const page = input.page ?? defaultPage, size = input.size ?? defaultSize;
  const value = await apiRequest<unknown>({
    url: creditsURL,
    params: { subject_type: input.subjectType, subject_id: input.subjectID, page, size },
    signal: input.signal,
  });
  const normalized = normalizeF12Credits(value, page, size, input.subjectType, input.subjectID);
  const raw = value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};
  return {
    list: normalized.list,
    current: normalized.current,
    totals: readTotals(raw.totals),
    // 币种未记录桶：后端只在有脏数据时给内容，缺字段按空处理（常态为空）。
    unrecorded: Array.isArray(raw.unrecorded_currency) ? raw.unrecorded_currency as F12CreditRecord[] : [],
    total: normalized.total,
    page: normalized.page,
    size: normalized.size,
  };
}

/**
 * 作废一份授信（只改状态，不追加版本）。
 *
 * 必须在 reason 里写清依据；服务端会用 expected_latest_version 做乐观锁，
 * 版本过期返回 409，调用方应刷新后让用户确认再重试（与合同归档同一套冲突处理）。
 */
export async function archiveSubjectCredit(input: {
  record: F12CreditRecord; reason: string; lifecycle: string; flowContext?: F12FlowWriteContext;
}): Promise<void> {
  await f12SubjectRecordsApi.archiveCredit(input.record, input.reason, input.lifecycle, input.flowContext);
}
