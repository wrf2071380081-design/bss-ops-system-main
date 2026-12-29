import { apiRequest } from "./http";
import { assertContractId } from "../domain/contractId";

export type PlatformAccountSubjectType = "SUPPLIER" | "CUSTOMER";

export type ProductionPlatform =
  | "TOKENHUB_CN"
  | "TOKENHUB_OVERSEAS"
  | "TOKENMALL"
  | "SUPERTOKEN";

export interface ProductionPlatformSpec {
  code: ProductionPlatform;
  label: string;
  supplierFieldLabel: string;
  supplierPlaceholder: string;
  customerFieldLabel: string;
  customerPlaceholder: string;
}

/** 四个实际生产平台及两侧填写口径（0.4.5 PRD 3.3）。 */
export const PRODUCTION_PLATFORMS: readonly ProductionPlatformSpec[] = [
  {
    code: "TOKENHUB_CN",
    label: "TokenHub 国内",
    supplierFieldLabel: "服务商标识",
    supplierPlaceholder: "填写 TokenHub 国内服务商标识（保留原大小写）",
    customerFieldLabel: "账户名称",
    customerPlaceholder: "填写 TokenHub 国内账户名称（保留原大小写）",
  },
  {
    code: "TOKENHUB_OVERSEAS",
    label: "TokenHub 国外",
    supplierFieldLabel: "服务商标识",
    supplierPlaceholder: "填写 TokenHub 国外服务商标识（保留原大小写）",
    customerFieldLabel: "账户名称",
    customerPlaceholder: "填写 TokenHub 国外账户名称（保留原大小写）",
  },
  {
    code: "TOKENMALL",
    label: "TokenMall",
    supplierFieldLabel: "渠道 ID",
    supplierPlaceholder: "填写 TokenMall 渠道 ID（保留原大小写）",
    customerFieldLabel: "用户 ID",
    customerPlaceholder: "填写 TokenMall 用户 ID（保留原大小写）",
  },
  {
    code: "SUPERTOKEN",
    label: "SuperToken",
    supplierFieldLabel: "渠道 ID",
    supplierPlaceholder: "填写 SuperToken 渠道 ID（保留原大小写）",
    customerFieldLabel: "用户 ID",
    customerPlaceholder: "填写 SuperToken 用户 ID（保留原大小写）",
  },
] as const;

export function platformSpecOf(code: string): ProductionPlatformSpec | undefined {
  return PRODUCTION_PLATFORMS.find(item => item.code === code);
}

export function platformLabelOf(code: string): string {
  return platformSpecOf(code)?.label || code;
}

export function platformFieldLabelOf(code: string, subjectType: PlatformAccountSubjectType): string {
  const spec = platformSpecOf(code);
  if (!spec) return "平台标识";
  return subjectType === "CUSTOMER" ? spec.customerFieldLabel : spec.supplierFieldLabel;
}

export function platformPlaceholderOf(code: string, subjectType: PlatformAccountSubjectType): string {
  const spec = platformSpecOf(code);
  if (!spec) return "请填写平台实际使用的标识";
  return subjectType === "CUSTOMER" ? spec.customerPlaceholder : spec.supplierPlaceholder;
}

export interface SubjectPlatformAccountDTO {
  id: string;
  subject_type: PlatformAccountSubjectType;
  subject_id: string;
  platform: ProductionPlatform;
  identifier: string;
  verification_status: "UNVERIFIED" | "VERIFIED";
  created_at?: string;
  updated_at?: string;
}

export interface SavePlatformAccountItem {
  id?: string;
  platform: ProductionPlatform;
  identifier: string;
}

function endpointFor(subjectType: PlatformAccountSubjectType, subjectId: string): string {
  assertContractId(subjectId);
  return subjectType === "CUSTOMER"
    ? `/internal/customers/${subjectId}/platform-accounts`
    : `/internal/suppliers/${subjectId}/platform-accounts`;
}

export const subjectPlatformAccountsApi = {
  list: async (subjectType: PlatformAccountSubjectType, subjectId: string): Promise<SubjectPlatformAccountDTO[]> => {
    const data = await apiRequest<{ list: SubjectPlatformAccountDTO[] }>({
      url: endpointFor(subjectType, subjectId),
      method: "GET",
    });
    return data?.list ?? [];
  },

  save: async (
    subjectType: PlatformAccountSubjectType,
    subjectId: string,
    items: SavePlatformAccountItem[],
    lifecycle: string,
  ): Promise<SubjectPlatformAccountDTO[]> => {
    const body = { items };
    const data = await apiRequest<{ list: SubjectPlatformAccountDTO[] }>({
      url: endpointFor(subjectType, subjectId),
      method: "PUT",
      data: body,
      idempotency: {
        scope: `platform-accounts:${subjectType}:${subjectId}`,
        payload: body,
        lifecycle,
      },
    });
    return data?.list ?? [];
  },
};
