/**
 * 供应商「针对已接入资源」的申请（改价 / 上下架）的前端前置校验。
 *
 * 后端 `buildAppliedRows` 已经逐条校验：资源属于本主体、曾准入、状态允许、同一次申请同节点。
 * 这里不复制它的全部规则，只把**用户最容易踩的两条**提前拦住，给一句能照做的提示：
 *   ① 同一次改价申请必须同部署节点（CN / OVERSEAS）；
 *   ② 同一次上下架申请必须同状态（已接入一起下架、已下架一起上架）。
 * 两处都做是有意的：前端拦是为了别让人点出一个必然 400 的表单，后端拦才是真相。
 */

/** 可改价的资源状态（与 appliedResourceRejection 的 PRICE_CHANGE 分支一致）。 */
export const PRICE_CHANGEABLE_STATES = ["ADMITTED", "OFFLINE"];

/** 申请下架只能选「已接入」，申请上架只能选「已下架」。 */
export function stateApplyTarget(kind: "OFFLINE" | "ONLINE"): string {
  return kind === "OFFLINE" ? "ADMITTED" : "OFFLINE";
}

export interface PriceRowLike {
  resource_id: string;
  region: string;
  model_name?: string;
  new_coefficient: string;
}

/**
 * 改价表单校验；返回空串表示通过，否则返回一句可直接展示的错误。
 * coefficientValid 由调用方传入（组件里已有 `coefficientIsValid`）。
 */
export function priceApplicationIssue(
  rows: PriceRowLike[],
  coefficientValid: (value: string) => boolean,
): string {
  if (!rows.length) return "没有可改价的资源，请从模型管理页面重新发起。";
  const regions = new Set(rows.map(row => row.region).filter(Boolean));
  if (regions.size > 1) return "同一次改价申请只能选择同一部署节点的资源，请分开提交。";
  for (const row of rows) {
    const value = row.new_coefficient.trim();
    const name = row.model_name || `资源 ${row.resource_id}`;
    if (!value) return `请填写「${name}」的新采购系数。`;
    if (!coefficientValid(value)) return `「${name}」的采购系数须大于 0 且不超过 1。`;
  }
  return "";
}

export interface StateRowLike {
  state: string;
  model_name?: string;
  id?: string;
}

/** 上下架校验：混状态直接拦（前端提示，后端仍会再拒一次）。 */
export function stateApplicationIssue(kind: "OFFLINE" | "ONLINE", rows: StateRowLike[]): string {
  if (!rows.length) return "请先勾选资源。";
  const wanted = stateApplyTarget(kind);
  const bad = rows.filter(row => row.state !== wanted);
  if (!bad.length) return "";
  return kind === "OFFLINE"
    ? `只能对「已接入」的资源一起申请下架；当前混选了 ${bad.length} 个其他状态的资源。`
    : `只能对「已下架」的资源一起申请上架；当前混选了 ${bad.length} 个其他状态的资源。`;
}

/** 批量改价的同节点校验（只勾选了符合条件的行之后才调用）。 */
export function priceBatchIssue(rows: Array<{ region: string }>): string {
  if (!rows.length) return "请先勾选可改价的资源（已接入 / 已下架）。";
  if (new Set(rows.map(row => row.region)).size > 1) return "同一次改价申请只能选择同一部署节点的资源，请分开提交。";
  return "";
}
