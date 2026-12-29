import { apiFileDownloadRequest, apiRequest } from "./http";
import { normalizeF12Contracts, normalizeF12Credits, normalizeF12CreditInput, normalizeF12LatestContract } from "./f12SupplierRecords.contract";
import type { F12ContractRecord, F12CreditRecord, F12Platform, F12SubjectType } from "./f12SupplierRecords.contract";
import { normalizeF12Readiness } from "./f12Readiness.contract";

const defaultPage = 1, defaultSize = 20;
const contractsURL = "/internal/contracts", creditsURL = "/internal/credits", attachmentsURL = "/internal/f12/attachments", readinessURL = "/internal/f12/readiness";

export interface F12FlowWriteContext {
  flowID: string;
  moduleKey: string;
  expectedRevision: number;
}

function flowFields(context?: F12FlowWriteContext) {
  if (!context) return {};
  if (!/^[1-9]\d*$/.test(context.flowID) || !context.moduleKey.trim() || !Number.isSafeInteger(context.expectedRevision) || context.expectedRevision < 1 || context.expectedRevision > 2147483647) {
    throw new Error("流程资料缺少有效的主体流程、办理模块或当前修订号。");
  }
  return { source_flow_id: context.flowID, source_module_key: context.moduleKey.trim(), expected_flow_revision: String(context.expectedRevision) };
}

async function fileBase64(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  for (let offset = 0; offset < bytes.length; offset += 0x8000) binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
  return btoa(binary);
}

/**
 * 合同附件 file_id 的合法形状（2026-12-09 起）：`contracts/YYYY/MM/<32hex>[.<ext>]`。
 *
 * 必须与后端 `supplyfiles/f12_attachment_key.go` 的 `f12AttachmentRefPattern` 一致：
 *   - 年月补零；hex 恰好 32 位小写；
 *   - 扩展名只允许 pdf/doc/docx/png/jpg/jpeg（后端白名单），不带也可；
 *   - **绝不允许** `..` 或反斜杠（后端 pathOf 也会挡，前端先挡一层）。
 *
 * 旧格式（不透明引用）已随合同 key 迁移废弃，这里不再兼容。
 */
const F12_FILE_ID_PATTERN = /^contracts\/\d{4}\/\d{2}\/[a-f0-9]{32}(\.(pdf|doc|docx|png|jpe?g))?$/;

function normalizeAttachment(value: unknown, type: F12SubjectType, subjectID: string, purpose: "CONTRACT" | "CREDIT") {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("附件响应格式不正确。");
  const row = value as Record<string, unknown>;
  if (typeof row.file_id !== "string" || !F12_FILE_ID_PATTERN.test(row.file_id) || row.subject_type !== type || row.subject_id !== subjectID || row.purpose !== purpose ||
      typeof row.file_name !== "string" || !row.file_name || typeof row.uploaded_by !== "string" || !/^[1-9]\d*$/.test(row.uploaded_by) ||
      !["application/pdf", "image/png", "image/jpeg", "application/msword", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"].includes(String(row.content_type)) || !Number.isSafeInteger(row.size) || Number(row.size) < 1 || Number(row.size) > 2 * 1024 * 1024) {
    throw new Error("附件响应与当前主体或文件类型不匹配。");
  }
  return { id: row.file_id, name: row.file_name };
}

function assertF12WriteReceipt(value: unknown, expected: { subjectType: F12SubjectType; subjectID: string; version: number; status?: string; key?: string }) {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("合同/授信写入回执格式不正确。");
  const row = value as Record<string, unknown>;
  if (row.subject_type !== expected.subjectType || row.subject_id !== expected.subjectID || typeof row.created_by !== "string" || !/^[1-9]\d*$/.test(row.created_by) || String(row.version) !== String(expected.version) ||
      (expected.status && row.status !== expected.status) || (expected.key && row.contract_key !== expected.key)) throw new Error("合同/授信写入回执与当前操作不匹配。");
}

export const f12SubjectRecordsApi = {
  async readiness(subjectType: F12SubjectType, subjectID: string, context: Pick<F12FlowWriteContext, "flowID" | "moduleKey">, signal?: AbortSignal) {
    const validBigint = (value: string) => /^[1-9]\d{0,18}$/.test(value) && (value.length < 19 || value <= "9223372036854775807");
    if (!validBigint(subjectID) || !validBigint(context.flowID) || !context.moduleKey.trim()) {
      throw new Error("资料齐备查询缺少有效的主体或办理流程。");
    }
    const expected = { subjectType, subjectID, flowID: context.flowID, moduleKey: context.moduleKey.trim() };
    const value = await apiRequest<unknown>({ url: readinessURL, params: {
      subject_type: subjectType, subject_id: subjectID, flow_id: expected.flowID, module_key: expected.moduleKey,
    }, signal });
    return normalizeF12Readiness(value, expected);
  },
  async contracts(subjectType: F12SubjectType, subjectID: string, signal?: AbortSignal, page = defaultPage, size = defaultSize) {
    const value = await apiRequest<unknown>({ url: contractsURL, params: { subject_type: subjectType, subject_id: subjectID, page, size }, signal });
    return normalizeF12Contracts(value, page, size, subjectType, subjectID);
  },
  async latestContract(subjectType: F12SubjectType, subjectID: string, contractKey: string, signal?: AbortSignal) {
    const value = await apiRequest<unknown>({ url: contractsURL, params: {
      subject_type: subjectType, subject_id: subjectID, contract_key: contractKey, latest_only: "true", page: 1, size: 2,
    }, signal });
    return normalizeF12LatestContract(value, subjectType, subjectID, contractKey);
  },
  async credits(subjectType: F12SubjectType, subjectID: string, signal?: AbortSignal, page = defaultPage, size = defaultSize) {
    const value = await apiRequest<unknown>({ url: creditsURL, params: { subject_type: subjectType, subject_id: subjectID, page, size }, signal });
    return normalizeF12Credits(value, page, size, subjectType, subjectID);
  },
  async uploadAttachment(subjectType: F12SubjectType, subjectID: string, purpose: "CONTRACT" | "CREDIT", file: File, reason: string, lifecycle: string, flowContext?: F12FlowWriteContext) {
    if (file.size < 1 || file.size > 2 * 1024 * 1024) throw new Error("附件必须在 1 字节到 2 MiB 之间。");
    const body = { subject_type: subjectType, subject_id: subjectID, purpose, ...flowFields(flowContext),
      file_name: file.name, content_base64: await fileBase64(file), reason: reason.trim() };
    return normalizeAttachment(await apiRequest<unknown>({ method: "POST", url: attachmentsURL, data: body,
      idempotency: { scope: attachmentsURL, payload: body, lifecycle },
    }), subjectType, subjectID, purpose);
  },
  attachmentFile(subjectType: F12SubjectType, subjectID: string, fileID: string, purpose: "CONTRACT" | "CREDIT") {
    return apiFileDownloadRequest({ url: `${attachmentsURL}/${encodeURIComponent(fileID)}`, params: { subject_type: subjectType, subject_id: subjectID, purpose } });
  },
  async createContract(input: { subjectType: F12SubjectType; subjectID: string; documentName: string; documentNo: string; fileID: string; reason: string; appliesToPlatforms?: F12Platform[]; settlementCurrency?: string; amount?: string }, lifecycle: string, flowContext?: F12FlowWriteContext) {
    const body = { subject_type: input.subjectType, subject_id: input.subjectID, document_name: input.documentName.trim(), document_no: input.documentNo.trim(), file_id: input.fileID,
      // 不选平台就不传该字段（后端把空当作「未登记适用范围」），不要送空数组以外的占位。
      ...(input.appliesToPlatforms && input.appliesToPlatforms.length ? { applies_to_platforms: input.appliesToPlatforms } : {}),
      // 需求 10：不选币种就不传 = 币种未记录（不推断成 CNY）。
      ...(input.settlementCurrency ? { settlement_currency: input.settlementCurrency.trim().toUpperCase() } : {}),
      ...(input.amount !== undefined ? { amount: input.amount.trim() } : {}),
      ...flowFields(flowContext), reason: input.reason.trim() };
    const row = await apiRequest<unknown>({ method: "POST", url: contractsURL, data: body, idempotency: { scope: contractsURL, payload: body, lifecycle } });
    assertF12WriteReceipt(row, { subjectType: input.subjectType, subjectID: input.subjectID, version: 1, status: "PROCESSING" });
  },
  async reviseContract(contractKey: string, expectedVersion: number, input: { subjectType: F12SubjectType; subjectID: string; documentName: string; documentNo: string; fileID: string; reason: string; appliesToPlatforms?: F12Platform[]; settlementCurrency?: string; amount?: string }, lifecycle: string, flowContext?: F12FlowWriteContext) {
    const url = `${contractsURL}/${contractKey}/versions`;
    const body = { subject_type: input.subjectType, subject_id: input.subjectID, document_name: input.documentName.trim(), document_no: input.documentNo.trim(), file_id: input.fileID,
      // 续版显式带上平台；不带时后端会沿用上一版本，不会清空。
      ...(input.appliesToPlatforms && input.appliesToPlatforms.length ? { applies_to_platforms: input.appliesToPlatforms } : {}),
      // 合同币种不沿用上一版：不传就是「未记录」（空是合法状态，见设计 §3.2）。
      ...(input.settlementCurrency ? { settlement_currency: input.settlementCurrency.trim().toUpperCase() } : {}),
      ...(input.amount !== undefined ? { amount: input.amount.trim() } : {}),
      ...flowFields(flowContext), expected_latest_version: String(expectedVersion), reason: input.reason.trim() };
    const row = await apiRequest<unknown>({ method: "POST", url, data: body, idempotency: { scope: url, payload: body, lifecycle } });
    assertF12WriteReceipt(row, { subjectType: input.subjectType, subjectID: input.subjectID, version: expectedVersion + 1, key: contractKey });
  },
  async archiveContract(record: F12ContractRecord, reason: string, lifecycle: string, flowContext?: F12FlowWriteContext) {
    if (!record.contract_key) throw new Error("当前旧结构没有稳定合同档案键，暂不能归档。");
    const url = `${contractsURL}/${record.contract_key}/archive`;
    const body = { ...flowFields(flowContext), expected_latest_version: String(record.version), reason: reason.trim() };
    const row = await apiRequest<unknown>({ method: "POST", url, data: body, idempotency: { scope: url, payload: body, lifecycle } });
    assertF12WriteReceipt(row, { subjectType: record.subject_type, subjectID: record.subject_id, version: record.version + 1, status: "ARCHIVED", key: record.contract_key });
  },
  async addCreditVersion(input: { subjectType: F12SubjectType; subjectID: string; direction: string; amount: string; currency: string; documentName: string; documentNo: string; fileID: string; expectedVersion: number; reason: string; platform?: F12Platform }, lifecycle: string, flowContext?: F12FlowWriteContext) {
    const credit = normalizeF12CreditInput(input.amount, input.currency);
    const body = { subject_type: input.subjectType, subject_id: input.subjectID, direction: input.direction, ...credit,
      ...(input.platform ? { platform: input.platform } : {}),
      document_name: input.documentName.trim(), document_no: input.documentNo.trim(), file_id: input.fileID, ...flowFields(flowContext), expected_latest_version: String(input.expectedVersion), reason: input.reason.trim() };
    const row = await apiRequest<unknown>({ method: "POST", url: creditsURL, data: body, idempotency: { scope: creditsURL, payload: body, lifecycle } });
    assertF12WriteReceipt(row, { subjectType: input.subjectType, subjectID: input.subjectID, version: input.expectedVersion + 1 });
  },
  /**
   * 作废一份授信（需求 10）：只把「该链当前最新版」置 ARCHIVED，不新增版本、版本号不变。
   *
   * 必须带 expected_latest_version（乐观锁）：别人已追加新版时服务端回 409，
   * 不能"我看着 v2 点作废，结果作废的是 v3"。
   */
  async archiveCredit(record: F12CreditRecord, reason: string, lifecycle: string, flowContext?: F12FlowWriteContext) {
    if (!/^[1-9]\d*$/.test(record.id)) throw new Error("授信 ID 不合法，暂不能作废。");
    if (!record.version) throw new Error("缺少授信版本号，暂不能作废。");
    const url = `${creditsURL}/${record.id}/archive`;
    const body = { ...flowFields(flowContext), expected_latest_version: String(record.version), reason: reason.trim() };
    const row = await apiRequest<unknown>({ method: "POST", url, data: body, idempotency: { scope: url, payload: body, lifecycle } });
    // 回执：版本号不变、状态必须是 ARCHIVED，主体/ID 与目标一致——否则视为写坏了，不能提示成功。
    if (!row || typeof row !== "object" || Array.isArray(row)) throw new Error("授信作废回执格式不正确。");
    const receipt = row as Record<string, unknown>;
    if (String(receipt.id) !== record.id || receipt.subject_type !== record.subject_type || receipt.subject_id !== record.subject_id ||
        String(receipt.version) !== String(record.version) || receipt.status !== "ARCHIVED") {
      throw new Error("授信作废回执与当前操作不匹配。");
    }
  },
};

// Keep the supplier-named facade for existing callers while F12 is shared with CUSTOMER.
export const f12SupplierRecordsApi = {
  contracts: (supplierID: string, signal?: AbortSignal) => f12SubjectRecordsApi.contracts("SUPPLIER", supplierID, signal),
  credits: (supplierID: string, signal?: AbortSignal) => f12SubjectRecordsApi.credits("SUPPLIER", supplierID, signal),
};
