import {apiRequest} from './http';
import {standardModelVersion} from './standardModels.contract';
export interface SubmissionFlowView {
 id:string;supplier_id:string;supplier_name:string;revision:string;status:string;kind:string;region:string;first_model:boolean;needs_contract?:boolean;can_approve:boolean;can_handle:boolean;
 rows:Array<{id:string;model_id:string;model_name:string;interface_model_id:string;coefficient:string;/** 价格变更：该模型现有资源当前生效的系数（新增单为空串）。 */current_coefficient?:string;status:string;resource_id:string;decision?:'PENDING'|'APPROVED'|'REJECTED';company?:string;model_type?:string;
  /** 该行供应资源最近一次测试（原型审批页四列指标）；无报告时 test_status=NOT_TESTED。 */
  test_status?:'NOT_TESTED'|'PASSED'|'FAILED'|'INCOMPLETE';connection_ms?:string;rps?:string;tps?:string;cache_hit_rate?:string;cache_available?:boolean;
  /** 最近一次测试的两项结论：四列有数值但结论未通过时，审批人要能看出来。 */
  connection_passed?:boolean|null;stress_passed?:boolean|null;tested_at?:string;report_count?:number;probe_status?:string|null;
  connectivity_job_id?:string;stress_job_id?:string;test_report_id?:string;
  submission_config?:{test_base_url?:string;test_api_key_configured:boolean;resource_type?:string;protocols?:{id:string;path?:string}[]}}>;
 nodes:Array<{id:string;key:string;status:string;assignee_id:string;assignee_name:string}>;
 flow_id:string;flow_revision:string;selected_node_id:string;can_handle_contract:boolean;can_complete_contract:boolean;
 created_at:string;submitted_at:string|null;
  /** 申报人（供应商侧联系人）；历史单据可能为空。 */
  submitter?:string;
  /** 审批结论时间与审批人：仅供应商申报历史返回（取 APPROVE/REJECT 操作记录）。 */
  approved_at?:string|null;approver?:string;
  /** 逐模型决定的派生结论：通过 / 部分通过 / 不通过；未决策时为空。 */
  approval_result?:string;
 internal_handling_note?:string;
 public_rejection_reason?:string;
}
export type SubmissionReviewDecision = 'APPROVED' | 'REJECTED';
export function canViewRowReports(view: SubmissionFlowView, row: SubmissionFlowView["rows"][number]) {
  return Boolean(row.resource_id || (view.kind === "MODEL_NEW" && view.submitted_at &&
    ["PENDING_APPROVAL", "APPROVED", "PROCESSING", "COMPLETED", "WITHDRAWN", "REJECTED"].includes(view.status)));
}
export interface SupplierProgressNode {resource_id:string;submission_id:string;node_id:string;key:string;status:string;assignee_id:string;assignee_name:string;row_status:string}
export const submissionFlowsApi={
  /**
   * 手工登记一次测试结果（临时：LLM 测试平台未接入）。
   * 后端写 test_job + test_report，source=MANUAL_SIMULATED，并回填资源的最新报告 id，
   * 使准入门禁能读到证据；等测试平台可用后退役。
   */
  async recordManualTest(rowID: string, payload: { category: string; connection_ms?: string; rps?: string; tps?: string; verdict: string; note: string }) {
    const url = `/internal/submission-rows/${rowID}/manual-test-report`;
    return apiRequest<{ report_id: number; verdict: string; source: string }>({ method: "POST", url, data: payload, idempotency: { scope: url, payload } });
  },
 async supplierProgress(id:string,signal?:AbortSignal){return apiRequest<{supplier_id:string;list:SupplierProgressNode[]}>({url:`/internal/flows/suppliers/${standardModelVersion(id)}/progress`,signal});},
 /** status 非空时服务端不分页（待办清单要一次看全）；exclude_status 用于「审批记录」排除待审批。 */
 async supplierHistory(id:string,page=1,size=20,signal?:AbortSignal,filter?:{status?:string;exclude_status?:string}){return apiRequest<{list:SubmissionFlowView[];total:number;page:number;size:number}>({url:`/internal/flows/suppliers/${standardModelVersion(id)}/submissions`,params:{page,size,...(filter??{})},signal});},
 async get(id:string,node=false,signal?:AbortSignal){
  const result=await apiRequest<SubmissionFlowView>({url:`/internal/flows/${node?'nodes':'submissions'}/${standardModelVersion(id)}`,signal});
  standardModelVersion(result.id);standardModelVersion(result.revision);
  if(typeof result.can_approve!=='boolean'||typeof result.can_handle!=='boolean'||!Array.isArray(result.rows))throw new Error('办理信息不完整，请刷新。');return result;
 },
 /**
  * decisions 是原型「逐模型决定」：key=申报行 id，true=通过、false=不通过。
  * 未出现在 map 里的行后端按「不勾=不通过」处理。
  */
 async approve(current:SubmissionFlowView,test:string,contract:string,reason:string,lifecycle:string,decisions:Record<string,boolean>){
  if(!current.can_approve||((current.needs_contract ?? current.first_model)&&!contract))throw new Error('请选择办理人。');
  const rows=current.rows.map(row=>({id:standardModelVersion(row.id),decision:decisions[row.id]?'APPROVED':'REJECTED'}));
  if(rows.length&&!rows.some(row=>row.decision==='APPROVED'))throw new Error('请至少勾选一个模型通过，否则请用「驳回申报」。');
  const data={expected_revision:standardModelVersion(current.revision),test_assignee_id:standardModelVersion(test),...(contract?{contract_assignee_id:standardModelVersion(contract)}:{}),...(reason.trim()?{reason:reason.trim()}:{}),rows};
  return apiRequest<{submission_id:string;revision:string;status:string}>({method:'POST',url:`/internal/flows/submissions/${standardModelVersion(current.id)}/approve`,data,idempotency:{scope:`submission-approve:${current.id}`,payload:data,lifecycle}});
 },
 async completeModelReview(current: SubmissionFlowView, decisions: Partial<Record<string, SubmissionReviewDecision>>,
   internalNote: string, publicReason: string, test: string, contract: string, lifecycle: string) {
   const rows = current.rows.filter(row => row.status !== 'CANCELED' && row.status !== 'REJECTED')
     .map(row => ({ id: standardModelVersion(row.id), decision: decisions[row.id] }));
   if (!rows.length || rows.some(row => !row.decision)) throw new Error('请逐行选择通过或不通过。');
   const data = {
     expected_revision: standardModelVersion(current.revision),
     rows,
     internal_handling_note: internalNote.trim(),
     public_rejection_reason: publicReason.trim(),
     ...(test ? { test_assignee_id: standardModelVersion(test) } : {}),
     ...(contract ? { contract_assignee_id: standardModelVersion(contract) } : {}),
   };
   return apiRequest<{submission_id:string;revision:string;status:string}>({
     method: 'POST', url: `/internal/flows/submissions/${standardModelVersion(current.id)}/approve`, data,
     idempotency: { scope: `submission-approve:${current.id}`, payload: data, lifecycle },
   });
 },
 async reject(current:SubmissionFlowView,reason:string,lifecycle:string){
  if(!current.can_approve)throw new Error('当前账号没有审批权限。');
  const data={expected_revision:standardModelVersion(current.revision),...(reason.trim()?{reason:reason.trim()}:{})};
  return apiRequest<{submission_id:string;revision:string;status:string}>({method:'POST',url:`/internal/flows/submissions/${standardModelVersion(current.id)}/reject`,data,idempotency:{scope:`submission-reject:${current.id}`,payload:data,lifecycle}});
 },
 async completeContract(current:SubmissionFlowView,reason:string,lifecycle:string){
  if(!current.can_handle_contract||!reason.trim())throw new Error('只有当前合同授信办理人可以登记，请填写完成说明。');
  const data={expected_flow_revision:standardModelVersion(current.flow_revision),reason:reason.trim()};
  return apiRequest<{node_id:string;status:string}>({method:'POST',url:`/internal/flows/nodes/${standardModelVersion(current.selected_node_id)}/complete-contract`,data,idempotency:{scope:`contract-complete:${current.selected_node_id}`,payload:data,lifecycle}});
 },
 /**
  * 上下架申请的实际完成登记（kind=OFFLINE/ONLINE 专用）。
  *
  * 只有审批时指定的办理人能调（后端按 CONFIG 节点 assignee 校验）；后端会为每条已批准
  * 的资源生成一条 plan 并当场执行，所以资源状态是真的变了，不是只改申报单状态。
  * completion_note 是「已完成操作」的依据，必填（与计划页的登记完成同口径）。
  */
 async completeStateChange(current:SubmissionFlowView,reason:string,note:string,lifecycle:string){
  if(!current.can_handle||!reason.trim()||!note.trim())throw new Error('只有当前办理人可以登记，且需填写办理说明与完成依据。');
  const body={reason:reason.trim(),completion_note:note.trim()};
  return apiRequest<{id:string;status:string;kind:string;handled:number}>({method:'POST',url:`/internal/submissions/${standardModelVersion(current.id)}/state-change`,data:body,idempotency:{scope:`submission-state-change:${current.id}`,payload:body,lifecycle}});
 }
};
