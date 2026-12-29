import type { IsoDateTime } from "../domain/common";
import type {
  QualificationStatus,
  QualificationSubmissionStatus,
  SupplierStatus,
} from "../domain/status";

/** 供应商主体地域（对齐 `supplier.region`）。原型文案：国内 / 海外。 */
export type SupplierRegion = "CN" | "OVERSEAS";

/** 企业证明（只增不删，按上传时间倒序）。落库 `supplier_qualification`。 */
export interface SupplierLicenseDTO {
  id?: string;
  name: string;
  fileRef: string;
  uploadedBy?: string;
  uploadedAt?: IsoDateTime;
}

/** 供应商门户「账户设置」（GET /api/supplier/account）。 */
export interface SupplierAccountDTO {
  id: string;
  /** 平台还没认领这家企业（自助注册后的初始状态）：门户据此给引导、禁用暂不可用入口。 */
  pendingClaim: boolean;
  name: string;
  registrationNo: string;
  registrationCountry?: string;
  deploymentNode?: string;
  subjectAttribute?: string;
  settlementCurrency?: string;
  taxRate?: string | null;
  contact: string;
  phone: string;
  region: SupplierRegion;
  regionLocked: boolean;
  regionLockReason?: string;
  contactTitle: string;
  contactEmail: string;
  defaultSettlement: string;
  defaultPayment: string;
  invoicePreference: string;
  minConsumption: string;
  dataTrainingPolicy: string;
  logRetentionPolicy: string;
  defaultSla: string;
  license: SupplierLicenseDTO | null;
  licenses?: SupplierLicenseDTO[];
  updatedAt: IsoDateTime;
}

/** PUT /api/supplier/account 请求体。 */
export interface UpdateSupplierAccountRequest {
  name: string;
  registrationNo: string;
  contact: string;
  contactTitle: string;
  contactEmail: string;
  defaultSettlement: string;
  defaultPayment: string;
  invoicePreference: string;
  minConsumption: string;
  dataTrainingPolicy: string;
  logRetentionPolicy: string;
  defaultSla: string;
}

/** 账户操作留痕（GET /api/supplier/account/operation-logs）。 */
export interface SupplierOperationLogDTO {
  id: string;
  action: string;
  object: string;
  operator: string;
  operatedAt: IsoDateTime;
  payload?: Record<string, unknown>;
}

export interface SupplierOperationLogPage {
  list: SupplierOperationLogDTO[];
  total: number;
  page: number;
  size: number;
}

export interface SupplierQualificationSubmissionDTO {
  id: string;
  qualificationType: string;
  qualificationName: string;
  documentNoMasked: string;
  validFrom?: IsoDateTime;
  validTo?: IsoDateTime;
  status: QualificationSubmissionStatus;
  attachmentName: string;
  submittedAt: IsoDateTime;
  reviewedAt?: IsoDateTime;
  reviewComment?: string;
}

export interface CreateSupplierQualificationRequest {
  qualificationType: string;
  qualificationName: string;
  documentNo: string;
  validFrom?: IsoDateTime;
  validTo?: IsoDateTime;
  attachmentName: string;
  remark?: string;
}

/** 供应商门户「账号安全」状态（GET /api/supplier/account/security）。 */
export interface SupplierAccountSecurityDTO {
  account_id: number;
  phone: string;
  email: string;
  has_password: boolean;
  must_change_password: boolean;
  auth_method_count: number;
}

export type { QualificationStatus, SupplierStatus };
