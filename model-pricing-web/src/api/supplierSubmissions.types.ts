export type SupplierSubmissionKind = "MODEL_NEW" | "PRICE_CHANGE" | "OFFLINE" | "ONLINE";
export type SupplierTestCategory = "CONNECTIVITY" | "STRESS";

export interface SupplierModelOptionDTO {
  id: string;
  name: string;
  official_id: string;
  company: string;
}

export interface SupplierSubmissionTestDTO {
  category: SupplierTestCategory;
  status: string;
  tested: boolean;
  passed: boolean;
  /** 平台判定：pass / pass_with_warnings / fail；压力测试无判定时为空 */
  verdict?: string;
  /** 测试目标变化后旧结果失效 */
  stale?: boolean;
  job_id?: string;
  report_id?: string;
  /** 平台中止原因（无报告时给供应商看） */
  failure?: string;
  connection_ms?: string | null;
  rps?: string | null;
  tps?: string | null;
  /** 任务建单时间（RFC3339）；页面用它算「已用 N 秒」 */
  started_at?: string;
  /** 该类测试的预估耗时（秒） */
  eta_seconds?: number;
}

export interface SupplierSubmissionRowDTO {
  protocols?: { id: string; path?: string }[];
  client_row_id?: string;
  resource_type?: string;
  id: string;
  /** 该行指向的已接入资源（改价 / 上下架申请有值，模型新增审批前为空串）——续编草稿靠它对齐行。 */
  resource_id?: string;
  interface_model_id: string;
  standard_model_id: string;
  standard_model_name: string;
  official_id: string;
  coefficient: string;
  test_base_url: string;
  test_api_key_configured?: boolean;
  /**
   * 该行挂的准入配置组（000052）。未挂组时为空串（历史数据可能出现）。
   * name/enabled 是服务端带出的快照，用于「准入配置组」列与「该组已停用」标注。
   */
  test_config_group_id?: string;
  test_config_group_name?: string;
  test_config_group_enabled?: boolean;
  row_status: string;
  /** 压力测试勾选（原型「压力测试」列） */
  participate_test?: boolean;
  /** 已提交但该行仍未通过，前端显示「待补」 */
  supplement_required?: boolean;
  connectivity_tested: boolean;
  connectivity_passed: boolean;
  stress_tested: boolean;
  stress_passed: boolean;
  /** 提交时的连通性探测结果：PASS / FAIL / 空串=未探测（000071） */
  probe_status?: string;
  /** 后端给出的唯一权威连通性结论：PASS / FAIL / TESTING / NOT_TESTED */
  connectivity_state?: "PASS" | "FAIL" | "TESTING" | "STALE" | "NOT_TESTED";
  /** 数据库连通性状态：PASS / FAIL / STALE / 空。 */
  connectivity_status?: string;
  probe_note?: string;
  /** 该行的审批决定：PENDING / APPROVED / REJECTED */
  decision?: string;
  decided_at?: string;
  decided_by_name?: string;
  connectivity_job?: SupplierSubmissionTestDTO;
  stress_job?: SupplierSubmissionTestDTO;
}

export interface SupplierSubmissionDTO {
  public_rejection_reason?: string;
  id: string;
  /** 对外内部编号，形如 S00000003 */
  submission_no?: string;
  submitter_name?: string;
  region?: string;
  row_count?: number;
  model_names?: string[];
  /** 提交后仍未通过的行数 */
  pending_row_count?: number;
  /** 批次结果派生（2026-11）：IN_PROGRESS / APPROVED / PARTIAL / REJECTED */
  result?: string;
  kind: SupplierSubmissionKind;
  status: string;
  revision: string;
  reason: string;
  rows: SupplierSubmissionRowDTO[];
  permissions: { can_edit: boolean; can_submit: boolean; can_withdraw: boolean };
  created_at: string;
  updated_at: string;
  submitted_at?: string | null;
}

export interface SupplierSubmissionPageDTO {
  list: SupplierSubmissionDTO[];
  total: number;
  page: number;
  size: number;
}

export interface SupplierSubmissionWriteRow {
  id?: string;
  participate_test?: boolean;
  /**
   * 改价 / 上下架申请指向的已接入资源（后端按登录主体校验归属）。
   * 模型新增不需要它：资源要等审批通过才建。
   */
  resource_id?: string;
  interface_model_id?: string;
  standard_model_id?: string;
  coefficient?: string;
  /** 历史申报使用组 ID，新申报直接保存每行的配置。 */
  test_config_group_id?: string;
  client_row_id?: string;
  resource_type?: string;
  test_base_url?: string;
  protocols?: SupplierSubmissionRowDTO["protocols"];
  /** 已关联的模型行不传 Key 时保留原值。 */
  test_api_key?: string;
}

export interface SupplierSubmissionWrite {
  region?: "CN" | "OVERSEAS";
  kind: SupplierSubmissionKind;
  expected_revision?: string;
  reason: string;
  rows: SupplierSubmissionWriteRow[];
}

export interface SupplierSubmissionListParams {
  page: number;
  size: number;
  status?: string;
  kind?: SupplierSubmissionKind;
  company?: string;
  model_type?: string;
  region?: string;
  submitter?: string;
}

/** 列表筛选项（按供应商已有数据收窄） */
export interface SupplierSubmissionFilterOptionsDTO {
  companies: string[];
  model_types: string[];
  regions: string[];
  submitters: string[];
  statuses: string[];
  kinds: string[];
}

/** 批量测试的逐项动作 */
export type SupplierTestAction = "STARTED" | "SKIPPED" | "RETRIED" | "NOT_SELECTED" | "FAILED";

export interface SupplierTestItemDTO {
  row_id: string;
  category: SupplierTestCategory;
  action: SupplierTestAction;
  job_id?: string;
  reason?: string;
}

export interface SupplierBatchTestResultDTO {
  categories: SupplierTestCategory[];
  items: SupplierTestItemDTO[];
  started: number;
  skipped: number;
  retried: number;
  not_selected: number;
  failed: number;
}

/** Excel 导入的逐行结果 */
export interface SupplierImportRowDTO {
  line: number;
  ok: boolean;
  errors: string[];
  standard_model: string;
  interface_model_id: string;
  coefficient: string;
  participate_test: boolean;
  /** 「准入配置组」列解析出的组名（000052）；后端已按主体组名校验，匹不上该行 ok=false。 */
  test_config_group_name?: string;
  standard_model_id?: number;
  standard_model_name?: string;
  official_id?: string;
  company?: string;
  model_type?: string;
}

export interface SupplierImportPreviewDTO {
  total: number;
  ok_count: number;
  error_count: number;
  rows: SupplierImportRowDTO[];
}

export interface SupplierTestJobDTO {
  job_id: string;
  category: SupplierTestCategory;
  status: string;
  tested: boolean;
  passed: boolean;
  /** 平台判定：pass / pass_with_warnings / fail；压力测试无判定时为空 */
  verdict?: string;
  /** 测试目标变化后旧结果失效 */
  stale?: boolean;
  connection_ms?: string | null;
  rps?: string | null;
  tps?: string | null;
  report_id?: string;
  /** 任务建单时间（RFC3339）；页面用它算「已用 N 秒」 */
  started_at?: string;
  /** 该类测试的预估耗时（秒），用来给用户一个等待预期 */
  eta_seconds?: number;
}

/** 单行的两类测试进度（批量查进度接口）。 */
export interface SupplierTestProgressRowDTO {
  row_id: string;
  connectivity: SupplierTestJobDTO;
  stress: SupplierTestJobDTO;
}

export interface SupplierTestProgressDTO {
  rows: SupplierTestProgressRowDTO[];
}
