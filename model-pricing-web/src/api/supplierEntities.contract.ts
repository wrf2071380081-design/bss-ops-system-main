import Decimal from "decimal.js";
import { assertContractId } from "../domain/contractId.ts";

export interface SupplierEntityForm {
  registration_country?: string;
  name: string;
  /** 商务主体属性（v2）：必选、不预选。它决定区域与结算币种，后两者不再由表单独立决定。 */
  subject_attribute: "" | "DOMESTIC" | "OVERSEAS";
  region: "CN" | "OVERSEAS";
  registration_no: string;
  contact: string;
  phone: string;
  tax_rate_percent: string;
  /** 主体档案备注（原型「基础资料」最后一行）。 */
  remark: string;
  /** 内部备注名（0.4.5 需求 3.2）：仅内部可见与搜索，允许重复与清空，与资料备注 remark 分开保存。 */
  internal_remark?: string;
  /** 以下 9 项对应 v0.2.1 原型的联系人信息与「主体默认商务与合规条款」。
   * 全部可选自由文本，空串表示未填写（原型里的示例只是 placeholder，不入库）。 */
  contact_title: string;
  contact_email: string;
  default_settlement: string;
  default_payment: string;
  invoice_preference: string;
  min_consumption: string;
  data_training_policy: string;
  log_retention_policy: string;
  default_sla: string;
}

export interface SupplierEntitySaveBody {
  name: string;
  registration_country?: string;
  subject_attribute?: "DOMESTIC" | "OVERSEAS";
  region?: "CN" | "OVERSEAS";
  registration_no: string;
  contact: string;
  phone: string;
  tax_rate?: string | null;
  /**
   * @deprecated 需求 10：结算币种由后端按主体属性派生，前端不再上送。
   * 传了就得与属性一致（否则 400），所以干脆不传，避免两处口径。
   */
  settlement_currency?: "CNY" | "USD";
  remark: string;
  internal_remark: string;
  contact_title: string;
  contact_email: string;
  default_settlement: string;
  default_payment: string;
  invoice_preference: string;
  min_consumption: string;
  data_training_policy: string;
  log_retention_policy: string;
  default_sla: string;
  reason: string;
  expected_revision?: string;
}

export interface SupplierEntityDTO {
  id: string;
  /** 空串表示尚未分配采购人（自助注册后待分配）。 */
  buyer_id: string;
  /** 归属采购人姓名，由后端带出；空串=未分配（不要拿 buyer_id 自己猜）。 */
  buyer_name: string;
  /** 自助注册后尚未被认领（无归属流水 + 审计不完整）。由后端判定，前端不自己拼条件。 */
  pending_claim: boolean;
  name: string;
  aliases: string[];
  aliases_supported: boolean;
  region: "CN" | "OVERSEAS";
  registration_no: string;
  contact: string;
  phone: string;
  tax_rate: string | null;
  settlement_currency: "" | "CNY" | "USD";
  registration_country?: string;
  deployment_node?: "" | "CN" | "OVERSEAS";
  /** settlement_currency 的同值别名（v2 契约名）。 */
  settle_currency: "" | "CNY" | "USD";
  /** 商务主体属性；空串表示历史未登记（展示为「待核对」）。 */
  subject_attribute: "" | "DOMESTIC" | "OVERSEAS";
  remark: string;
  internal_remark: string;
  contact_title: string;
  contact_email: string;
  default_settlement: string;
  default_payment: string;
  invoice_preference: string;
  min_consumption: string;
  data_training_policy: string;
  log_retention_policy: string;
  default_sla: string;
  established: boolean;
  status: "ACTIVE" | "FROZEN";
  /** "0" 表示审计信息不完整、无可用修订号，此时不可编辑。 */
  revision: string;
  created_at: string;
  updated_at: string;
  can_edit: boolean;
  /** INCOMPLETE 表示档案可读但缺少可信的建档/变更流水。 */
  audit_status: "" | "INCOMPLETE";
}

export interface SupplierQualificationDTO {
  id: string;
  supplier_id: string;
  name: string;
  qualification_type?: string;
  valid_from?: string;
  valid_to?: string;
  review_status?: string;
  revision?: string;
  created_by?: string;
  has_attachment: boolean;
  can_download: boolean;
  file_name?: string;
  uploaded_at: string;
}

export interface SupplierQualificationPageDTO {
  list: SupplierQualificationDTO[];
  total: number;
  page: number;
  size: number;
  metadata_supported: boolean;
}

export interface SupplierQualificationMetadata {
  qualification_type: string;
  valid_from: string;
  valid_to: string;
}

export interface SupplierTestConfigDTO {
  supplier_id: string;
  configured: boolean;
  base_url: string;
  has_api_key: boolean;
  reference?: string;
  revision: string;
}

export function normalizeSupplierTestConfig(value: unknown, supplierID: string): SupplierTestConfigDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("供应商测试配置响应格式不正确。");
  const row = value as Record<string, unknown>;
  if ("api_key" in row || "key" in row || "secret" in row || "storage_path" in row || row.supplier_id !== supplierID ||
      typeof row.configured !== "boolean" || typeof row.base_url !== "string" || typeof row.has_api_key !== "boolean" ||
      typeof row.revision !== "string" || !/^(0|[1-9]\d*)$/.test(row.revision) ||
      (row.reference !== undefined && (typeof row.reference !== "string" || row.reference.length > 256))) {
    throw new Error("供应商测试配置响应不符合安全字段契约。");
  }
  if (!row.configured) {
    if (row.revision !== "0" || row.base_url !== "" || row.has_api_key || row.reference) throw new Error("未配置状态包含已有凭据数据。");
    return { supplier_id: supplierID, configured: false, base_url: "", has_api_key: false, revision: "0" };
  }
  let parsed: URL;
  try { parsed = new URL(row.base_url); } catch { throw new Error("供应商测试URL格式不正确。"); }
  if (!(parsed.protocol === "https:" || parsed.protocol === "http:") || !parsed.hostname || parsed.username || parsed.password || parsed.hash || !row.has_api_key || !/^[1-9]\d*$/.test(row.revision)) {
    throw new Error("供应商测试配置不符合约定。");
  }
  return { supplier_id: supplierID, configured: true, base_url: row.base_url, has_api_key: true,
    ...(typeof row.reference === "string" && row.reference ? { reference: row.reference } : {}), revision: row.revision };
}

const positiveBigint = (value: unknown): string => {
  assertContractId(value);
  const result = String(value);
  if (typeof value !== "string" || !/^[1-9]\d*$/.test(result)) throw new Error("供应商 ID 需以字符串返回。");
  return result;
};

/** 可选的自由文本字段：只 trim + 拦超长（对齐后端列宽），不做格式校验。
 * 邮箱按业务口径暂时也是自由文本，**不要**在这里加正则。 */
function freeText(value: string | undefined, max: number, label: string): string {
  const text = (value ?? "").trim();
  if ([...text].length > max) throw new Error(`${label}不能超过 ${max} 个字符。`);
  return text;
}

export function buildSupplierEntitySave(form: SupplierEntityForm, reason: string, revision?: string): SupplierEntitySaveBody {
  const name = form.name.trim();
  if (!name) throw new Error("请填写供应商名称。");
  if (!reason.trim()) throw new Error("请填写操作说明。");
  const taxInput = revision === undefined ? form.tax_rate_percent.trim() : "";
  let taxRate: string | null = null;
  if (taxInput) {
    let percent: Decimal;
    try { percent = new Decimal(taxInput); } catch { throw new Error("税率需填写 0～100 之间的百分比。"); }
    if (!percent.isFinite() || percent.isNegative() || percent.greaterThan(100)) throw new Error("税率需填写 0～100 之间的百分比。");
    if (percent.decimalPlaces() > 2) throw new Error("当前数据库最多支持 0.01 个百分点精度。");
    // 库是 numeric(6,4) 的比率：上送 4 位，和后端 canonicalSupplierData / 读侧一致。
    taxRate = percent.div(100).toFixed(4);
  }
  const body: SupplierEntitySaveBody = {
    name, registration_no: form.registration_no.trim(), contact: form.contact.trim(), phone: form.phone.trim(),
    remark: form.remark.trim(), internal_remark: freeText(form.internal_remark, 128, "内部备注名"), reason: reason.trim(),
    contact_title: freeText(form.contact_title, 64, "联系人职务"),
    contact_email: freeText(form.contact_email, 128, "联系人邮箱"),
    default_settlement: freeText(form.default_settlement, 128, "默认账期"),
    default_payment: freeText(form.default_payment, 128, "默认付款方式"),
    invoice_preference: freeText(form.invoice_preference, 128, "发票偏好"),
    min_consumption: freeText(form.min_consumption, 128, "最低消费"),
    data_training_policy: freeText(form.data_training_policy, 128, "数据训练政策"),
    log_retention_policy: freeText(form.log_retention_policy, 128, "日志留存与删除策略"),
    default_sla: freeText(form.default_sla, 128, "默认 SLA"),
  };
  // revision "0" = 档案审计链不可信（自助注册/历史数据），后端按「重建基线」处理，
  // 必须原样透传 0，不能当成非法 ID 拒掉。
  if (revision !== undefined) {
    body.expected_revision = revision === "0" ? "0" : positiveBigint(revision);
    body.registration_country = form.registration_country;
  } else {
    if (form.subject_attribute !== "DOMESTIC" && form.subject_attribute !== "OVERSEAS") throw new Error("请选择商务主体属性（国内/海外）。");
    body.subject_attribute = form.subject_attribute;
    body.region = form.subject_attribute === "OVERSEAS" ? "OVERSEAS" : "CN";
    body.tax_rate = taxRate;
  }
  return body;
}

export function normalizeSupplierEntity(value: unknown): SupplierEntityDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("供应商主体响应格式不正确。");
  const row = value as Record<string, unknown>;
  const id = positiveBigint(row.id);
  // 自助注册的供应商在「分配采购人」之前没有归属人，后端会返回空串；
  // 审计不完整时后端也给不出可用修订号（返回 "0"）。两者都是合法状态，
  // 由 audit_status / can_edit 表达「只读」，不能当解析错误处理。
  const buyerID = row.buyer_id === "" ? "" : positiveBigint(row.buyer_id);
  const revision = String(row.revision) === "0" ? "0" : positiveBigint(row.revision);
  const auditStatus = row.audit_status === undefined ? "" : row.audit_status;
  const aliases = row.aliases === undefined ? [] : row.aliases;
  // 老响应/老 mock 可能没有 subject_attribute（历史档案），按「未登记」处理，前端显示「待核对」。
  const subjectAttribute = row.subject_attribute === undefined ? "" : row.subject_attribute;
  if (subjectAttribute !== "" && subjectAttribute !== "DOMESTIC" && subjectAttribute !== "OVERSEAS") throw new Error("供应商主体响应 subject_attribute 格式不正确。");
  if (typeof row.name !== "string" || !row.name.trim() || (row.region !== "CN" && row.region !== "OVERSEAS") ||
      typeof row.aliases_supported !== "boolean" ||
      (row.settlement_currency !== "" && row.settlement_currency !== "CNY" && row.settlement_currency !== "USD") ||
      typeof row.registration_no !== "string" || typeof row.contact !== "string" || typeof row.phone !== "string" || typeof row.remark !== "string" ||
      !(row.tax_rate === null || (typeof row.tax_rate === "string" && /^(0|1)(\.\d{1,8})?$/.test(row.tax_rate) && !new Decimal(row.tax_rate).greaterThan(1))) ||
      !Array.isArray(aliases) || aliases.some(alias => typeof alias !== "string" || !alias.trim()) ||
      typeof row.established !== "boolean" || (row.status !== "ACTIVE" && row.status !== "FROZEN") ||
      typeof row.can_edit !== "boolean" || (auditStatus !== "" && auditStatus !== "INCOMPLETE") ||
      typeof row.created_at !== "string" || typeof row.updated_at !== "string" ||
      Number.isNaN(Date.parse(row.created_at)) || Number.isNaN(Date.parse(row.updated_at)) || Date.parse(row.updated_at) < Date.parse(row.created_at)) {
    throw new Error("供应商主体响应不符合字段契约。");
  }
  // 9 个可选自由文本字段：老响应/老 mock 可能不带这些键，缺省按「未填写」处理；
  // 但一旦出现就必须是字符串，别把 undefined 静默渲染进输入框。
  const optionalText = (key: string): string => {
    const value = row[key];
    if (value === undefined) return "";
    if (typeof value !== "string") throw new Error(`供应商主体响应 ${key} 格式不正确。`);
    return value;
  };
  // 老响应可能没有 buyer_name：缺省按空串（配合 buyer_id 判「未分配」），不报错。
  const buyerName = typeof row.buyer_name === "string" ? row.buyer_name : "";
  const pendingClaim = row.pending_claim === true;
  return { id, buyer_id: buyerID, buyer_name: buyerName, pending_claim: pendingClaim, name: row.name, aliases: [...aliases], aliases_supported: row.aliases_supported, region: row.region, registration_no: row.registration_no,
    contact: row.contact, phone: row.phone, tax_rate: row.tax_rate === null ? null : new Decimal(row.tax_rate).toFixed(4),
    settlement_currency: row.settlement_currency,
    settle_currency: row.settlement_currency,
    registration_country: optionalText("registration_country"),
    deployment_node: row.deployment_node === "CN" || row.deployment_node === "OVERSEAS" ? row.deployment_node : "",
    subject_attribute: subjectAttribute, remark: row.remark, internal_remark: optionalText("internal_remark"),
    contact_title: optionalText("contact_title"), contact_email: optionalText("contact_email"),
    default_settlement: optionalText("default_settlement"), default_payment: optionalText("default_payment"),
    invoice_preference: optionalText("invoice_preference"), min_consumption: optionalText("min_consumption"),
    data_training_policy: optionalText("data_training_policy"), log_retention_policy: optionalText("log_retention_policy"),
    default_sla: optionalText("default_sla"),
    established: row.established, status: row.status,
    revision, created_at: row.created_at, updated_at: row.updated_at, can_edit: row.can_edit,
    audit_status: auditStatus as "" | "INCOMPLETE" };
}

export function normalizeSupplierEntityPage(value: unknown, page: number, size: number) {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("供应商主体列表响应格式不正确。");
  const result = value as Record<string, unknown>;
  if (typeof result.aliases_supported !== "boolean" || !Array.isArray(result.list) || !Number.isSafeInteger(result.total) || Number(result.total) < 0 || result.page !== page || result.size !== size) {
    throw new Error("供应商主体列表分页信息不符合约定。");
  }
  const list = result.list.map(row => {
    const normalized = normalizeSupplierEntity(row);
    if (normalized.aliases_supported !== result.aliases_supported) throw new Error("供应商曾用名结构状态不一致。");
    return normalized;
  });
  return { list, total: Number(result.total), page, size, aliases_supported: result.aliases_supported };
}

function normalizeSupplierQualificationRow(value: unknown, supplierID: string): SupplierQualificationDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("供应商资质记录格式不正确。");
  const row = value as Record<string, unknown>;
  const optionalText = (key: string) => {
    const value = row[key];
    if (value !== undefined && value !== null && typeof value !== "string") throw new Error(`供应商资质 ${key} 格式不正确。`);
    return typeof value === "string" && value.trim() ? value : undefined;
  };
  const validFrom = optionalText("valid_from"), validTo = optionalText("valid_to");
  const validDate = (date: string) => {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return false;
    const parsed = new Date(`${date}T00:00:00.000Z`);
    return !Number.isNaN(parsed.valueOf()) && parsed.toISOString().slice(0, 10) === date;
  };
  if ((validFrom && !validDate(validFrom)) || (validTo && !validDate(validTo)) ||
      (validFrom && validTo && validFrom > validTo)) throw new Error("供应商资质有效期格式不正确。");
  const revision = optionalText("revision"), createdBy = optionalText("created_by"), qualificationType = optionalText("qualification_type"), reviewStatus = optionalText("review_status");
  if ((revision && !/^[1-9]\d*$/.test(revision)) || (createdBy && !/^[1-9]\d*$/.test(createdBy))) throw new Error("供应商资质版本或登记人格式不正确。");
  if ("file_ref" in row || "storage_path" in row || "file_path" in row ||
      typeof row.id !== "string" || !/^[1-9]\d*$/.test(row.id) || row.supplier_id !== supplierID ||
      typeof row.name !== "string" || !row.name.trim() || typeof row.has_attachment !== "boolean" ||
      typeof row.can_download !== "boolean" || (row.can_download && !row.has_attachment) ||
      (row.file_name !== undefined && (typeof row.file_name !== "string" || !row.file_name.trim() || /[\\/\u0000-\u001f\u007f]/.test(row.file_name))) ||
      (row.can_download && typeof row.file_name !== "string") ||
      typeof row.uploaded_at !== "string" || Number.isNaN(Date.parse(row.uploaded_at))) {
    throw new Error("供应商资质记录不符合字段契约。");
  }
  return { id: row.id, supplier_id: row.supplier_id, name: row.name,
    ...(qualificationType ? { qualification_type: qualificationType } : {}), ...(validFrom ? { valid_from: validFrom } : {}), ...(validTo ? { valid_to: validTo } : {}),
    ...(reviewStatus ? { review_status: reviewStatus } : {}), ...(revision ? { revision } : {}), ...(createdBy ? { created_by: createdBy } : {}),
    has_attachment: row.has_attachment, can_download: row.can_download,
    ...(typeof row.file_name === "string" ? { file_name: row.file_name } : {}), uploaded_at: row.uploaded_at };
}

export function normalizeSupplierQualificationPage(value: unknown, supplierID: string, page: number, size: number) {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("供应商资质响应格式不正确。");
  const result = value as Record<string, unknown>;
  if (typeof result.metadata_supported !== "boolean") throw new Error("供应商资质结构能力状态不符合字段契约。");
  if (!Array.isArray(result.list) || !Number.isSafeInteger(result.total) || Number(result.total) < 0 || result.page !== page || result.size !== size) {
    throw new Error("供应商资质分页信息不符合约定。");
  }
  const list = result.list.map(item => normalizeSupplierQualificationRow(item, supplierID));
  return { list, total: Number(result.total), page, size, metadata_supported: result.metadata_supported };
}

export function normalizeSupplierQualification(value: unknown, supplierID: string): SupplierQualificationDTO {
  return normalizeSupplierQualificationRow(value, supplierID);
}
