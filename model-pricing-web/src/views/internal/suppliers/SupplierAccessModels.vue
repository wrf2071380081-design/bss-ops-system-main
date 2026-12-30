<script setup lang="ts">
import SubjectRegistrationFields from "../subjects/SubjectRegistrationFields.vue";
import { registrationCountryLabel } from "../../../domain/registrationCountries";
import { computed, h, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { supplierResourceActionsApi } from "../../../api/supplierResourceActions";
import { resourceOperationsApi } from "../../../api/resourceOperations";
import { canAdmitResource } from "../../../api/resourceOperations.contract";
import { ElMessage, ElMessageBox, type UploadFile } from "element-plus";
import { useRoute, useRouter } from "vue-router";
import { supplierEntitiesApi } from "../../../api/supplierEntities";
import SupplierPlatformServicesCard from "./SupplierPlatformServicesCard.vue";
import type { SupplierEntityDTO, SupplierEntityForm, SupplierQualificationDTO } from "../../../api/supplierEntities.contract";
import type { SupplierLicenseDTO } from "../../../api/supplierAccount.types";
import { resourcesApi } from "../../../api/resources";
import { buildResourceQuery, resourceConnectivityConclusion, resourceConnectivityLatency, resourceRegionLabels, resourceStateLabels } from "../../../api/resources.contract";
import {submissionFlowsApi,type SubmissionFlowView,type SupplierProgressNode} from '../../../api/submissionFlows';
import type { F12FlowWriteContext } from "../../../api/f12SupplierRecords";
import { supplierSourceOperationsApi } from "../../../api/supplierSourceOperations";
import type { SourceOperation } from "../../../api/sourceOperations.contract";
import { sourceOperationLocation, supplierOperationCategories, supplierOperationCategoryLabels, supplierOperationLabel, type SourceOperationType } from "../../../api/sourceOperations.contract";
import { modelTypeLabels, standardModelVersion } from "../../../api/standardModels.contract";
import type { ResourceRow } from "../../../api/resources.types";
import { ApiError } from "../../../domain/common";
import { formatDateTime } from "../../../domain/date";
import ResourceDetailDrawer from "../resources/ResourceDetailDrawer.vue";
import ResourceOperationsPanel from "../resources/ResourceOperationsPanel.vue";
import ResourceStateRegisterDialog from "../resources/ResourceStateRegisterDialog.vue";
import ResourceAccessLinesDialog from "./ResourceAccessLinesDialog.vue";
import F12SubjectPanel from "../subjects/F12SubjectPanel.vue";
import SupplierAccessBatchPanel from './SupplierAccessBatchPanel.vue';
import SubmissionFlowDialog from '../workbench/SubmissionFlowDialog.vue';
const batchSelected=ref<ResourceRow[]>([]);
// 原型「接入模型」的四个筛选：模型公司 / 模型类型 / 状态 + 关键词（平台模型名称或接口模型 ID）。
const modelFilters=reactive({ company: "", modelType: "", state: "", keyword: "" });
const modelCompanies=computed(()=>[...new Set(rows.value.map(row=>row.company).filter(Boolean))].sort((a,b)=>a.localeCompare(b,"zh-CN")));
const filteredRows=computed(()=>{
  const keyword=modelFilters.keyword.trim().toLowerCase();
  return rows.value.filter(row=>
    (!modelFilters.company||row.company===modelFilters.company)
    &&(!modelFilters.modelType||row.model_type===modelFilters.modelType)
    &&(!modelFilters.state||accessState(row)===modelFilters.state)
    &&(!keyword||`${row.model_name} ${row.supplier_model_id} ${row.official_id||""}`.toLowerCase().includes(keyword)));
});
function resetModelFilters(){ Object.assign(modelFilters,{company:"",modelType:"",state:"",keyword:""}); }
// 系数按有效位展示（1.0000 → 1），与模型广场一致。
const coefficientText = (raw: string) => raw && raw.includes(".") ? raw.replace(/0+$/, "").replace(/\.$/, "") : raw;
function isPendingAccess(state: string) {
  return state === "PENDING_TEST" || state === "PENDING_ACCESS";
}
function deploymentPlatform(row: ResourceRow) {
  const area = resourceRegionLabels[row.region];
  if (!area) return "待核对";
  const pending = isPendingAccess(row.state) && accessState(row) !== "CANCELED";
  return `${area}／${area}平台${pending ? "（待接入）" : ""}`;
}

const route = useRoute();
const router = useRouter();
const supplierID = computed(() => String(route.params.supplierId || ""));
const rows = ref<ResourceRow[]>([]);
/**
 * 资源详情面板开关。
 *
 * 本版暂不展示：办理资源接入所需的动作（接入/上架/下架、接口配置、测试与报告）
 * 都已经在表格按钮和两个弹窗里，面板承载的是阻断原因、正式配置明细、报告历史、
 * 公告、计划与操作记录，属于「深挖」用途，当前业务不需要。
 *
 * 组件引用、URL 上下文参数、selected 状态都保持完整；后续要恢复时把这里改成 true
 * 即可，不需要改动其它代码。
 */
const resourceDetailPanelEnabled = false;
const selectedID = ref("");
const loading = ref(false);
// ---- 测试结果自动刷新（2026-11-25）----
// 原地更新每行的测试数据，保留当前行和批量选择。
let metricsTimer: number | undefined;
const isTestRunning = (row: { test?: { status?: string } }) =>
  ["QUEUED", "RUNNING"].includes(String(row.test?.status || "").toUpperCase());
function stopMetricsPoll() { if (metricsTimer !== undefined) { window.clearTimeout(metricsTimer); metricsTimer = undefined; } }
function scheduleMetricsPoll(delay = 3000) {
  stopMetricsPoll();
  if (!active) return;
  metricsTimer = window.setTimeout(() => { void pollMetrics(); }, delay);
}
async function pollMetrics() {
  if (!active) return;
  if (document.visibilityState === "hidden") { scheduleMetricsPoll(10000); return; }
  try {
    const supplier = standardModelVersion(supplierID.value);
    const region = queryString(route.query.region);
    const query = buildResourceQuery({ view: "flat", page: 1, size: 100, sort_by: "supplier_name", order: "asc", supplier_id: supplier, region, include_latest_connectivity: true, include_resource_type: true });
    const next = await resourcesApi.allRows(query);
    for (const item of next) {
      const row = rows.value.find(entry => entry.id === item.id);
      if (row) {
        Object.assign(row.test, item.test);
        row.latest_connectivity = item.latest_connectivity;
        row.resource_type = item.resource_type;
      }
    }
  } catch { /* 轮询失败不打扰用户 */ }
  if (rows.value.some(isTestRunning)) scheduleMetricsPoll();
  else stopMetricsPoll();
}
const error = ref("");
const activeTab = ref("models");
const accessLinesRow = ref<ResourceRow>();
function closeAccessLines() { accessLinesRow.value = undefined; void load(); }
const profile = ref<SupplierEntityDTO>();
const profileFormOpen = ref(false), profileSaving = ref(false), reloadingProfileConflict = ref(false), profileSaveError = ref(""), profileSaveConflict = ref(false), profileReloadKey = ref(0);
// 档案改成页面内表单（原型样式）：编辑内容先落在草稿里，点「保存修改」才入库并写审计。
const profileDraft = ref<SupplierEntityForm>({
  registration_country: "", name: "", subject_attribute: "", region: "CN", registration_no: "", contact: "", phone: "", tax_rate_percent: "", remark: "", internal_remark: "",
  contact_title: "", contact_email: "", default_settlement: "", default_payment: "", invoice_preference: "",
  min_consumption: "", data_training_policy: "", log_retention_policy: "", default_sla: "",
});
watch(() => profile.value, (value) => {
  if (!value) return;
  profileDraft.value = {
    name: value.name,
    registration_country: value.registration_country || "",
    subject_attribute: value.subject_attribute,
    // 区域已从档案里摘掉（原型如此）：仍然回填原值，保存时原样带回，保证 supplier.region 不被改动。
    region: value.region,
    registration_no: value.registration_no,
    contact: value.contact,
    phone: value.phone,
    // 库里是比率（0.06），表单按百分数展示（6）。
    tax_rate_percent: value.tax_rate === null || value.tax_rate === undefined || value.tax_rate === ""
      ? "" : String(Number(value.tax_rate) * 100),
    remark: value.remark ?? "",
    internal_remark: value.internal_remark ?? "",
    contact_title: value.contact_title ?? "",
    contact_email: value.contact_email ?? "",
    default_settlement: value.default_settlement ?? "",
    default_payment: value.default_payment ?? "",
    invoice_preference: value.invoice_preference ?? "",
    min_consumption: value.min_consumption ?? "",
    data_training_policy: value.data_training_policy ?? "",
    log_retention_policy: value.log_retention_policy ?? "",
    default_sla: value.default_sla ?? "",
  };
}, { immediate: true, deep: true });
const profileLoading = ref(false), profileError = ref("");
const qualifications = ref<SupplierQualificationDTO[]>([]), qualificationTotal = ref(0), qualificationPage = ref(1), qualificationLoading = ref(false), qualificationError = ref(""), qualificationMetadataSupported = ref<boolean | null>(null);
const licenses = ref<SupplierLicenseDTO[]>([]), licenseLoading = ref(false), licenseError = ref(""), licenseActionBusyId = ref("");
const qualificationDialogOpen = ref(false), qualificationSaving = ref(false), qualificationSubmittingError = ref(""), qualificationDownloading = ref("");
const qualificationConflict = ref(false), qualificationConflictReady = ref(false), qualificationReloading = ref(false);
const qualificationName = ref(""), qualificationType = ref(""), qualificationValidFrom = ref(""), qualificationValidTo = ref(""), qualificationFileDraft = ref<File>(), qualificationReason = ref("补充供应商资质"), editingQualification = ref<SupplierQualificationDTO>();
const operationRows = ref<SourceOperation[]>([]), operationPage = ref(1), operationTotal = ref(0), operationLoading = ref(false), operationError = ref("");
const operationCategory = ref<SourceOperationType | "">("");
const operationDetail = ref<SourceOperation>(), operationDetailOpen = ref(false);
const profileAnchor = ref<HTMLElement>(), qualificationsAnchor = ref<HTMLElement>(), f12Anchor = ref<HTMLElement>();
// 两张表两份数据：待审核走单状态接口且不分页（待办必须一次看全），
// 审批记录走分页接口并排除待审批（否则总数与每页条数都对不上）。
const pendingQuotes = ref<SubmissionFlowView[]>([]), quoteRows = ref<SubmissionFlowView[]>([]);
const quotePage = ref(1), quoteTotal = ref(0), quoteLoading = ref(false), quoteError = ref("");
const progress=ref<SupplierProgressNode[]>([]),progressError=ref('');
const nodeLabels:Record<string,string>={CONFIG:'测试与资源配置',CONTRACT:'合同与授信'};
let progressSequence=0;
const nodeStatusLabels:Record<string,string>={WAITING_PREDECESSOR:'等待前序',IN_PROGRESS:'办理中',COMPLETED:'已完成',CANCELED:'已取消',CANCELLED:'已取消'};
const submissionStatusLabels:Record<string,string>={DRAFT:'草稿',PENDING_APPROVAL:'待审批',REJECTED:'已驳回',PROCESSING:'办理中',COMPLETED:'已完成',WITHDRAWN:'已撤回'};
// 原型「申报与审批记录」：申报类型 / 处理状态 / 提交时间 三个筛选，
// 并按状态拆成「待审核」与「审批记录」两张表。
// 原型「操作记录」的筛选：操作人 + 时间区间（左闭右开）。
const operationOperator = ref(""), operationRange = ref<string[]>([]);
function operationRangeParams() {
  const params: { from?: string; to?: string } = {};
  if (operationRange.value[0]) params.from = new Date(`${operationRange.value[0]}T00:00:00`).toISOString();
  if (operationRange.value[1]) { const end = new Date(`${operationRange.value[1]}T00:00:00`); end.setDate(end.getDate() + 1); params.to = end.toISOString(); }
  return params;
}
function resetOperationFilters() { operationOperator.value = ""; operationRange.value = []; operationPage.value = 1; void loadOperations(); }
const quoteFilters = reactive({ kind: "", status: "", range: [] as string[] });
const quoteKindLabel = (kind: string) => kind === "PRICE_CHANGE" ? "价格变更" : "模型新增";
// 状态下拉用固定全集：拆分数据源后单看某一页会缺状态选项。
const quoteStatusOptions = Object.keys(submissionStatusLabels);
function matchQuoteFilters(row: SubmissionFlowView) {
  if (quoteFilters.kind && quoteKindLabel(row.kind) !== quoteFilters.kind) return false;
  if (quoteFilters.status && row.status !== quoteFilters.status) return false;
  const submitted = row.submitted_at ? row.submitted_at.slice(0, 10) : "";
  if (quoteFilters.range[0] && (!submitted || submitted < quoteFilters.range[0])) return false;
  if (quoteFilters.range[1] && (!submitted || submitted > quoteFilters.range[1])) return false;
  return true;
}
// 待审核只放真正等审批的；草稿与已撤回连同已出结论的一起进「审批记录」，
// 否则草稿会把待审核列表占满（原型也是这么分的）。
const pendingQuoteRows = computed(() => pendingQuotes.value.filter(matchQuoteFilters));
const decidedQuoteRows = computed(() => quoteRows.value.filter(matchQuoteFilters));
const quoteStatusLabel = (status: string) => submissionStatusLabels[status] || status || "未记录";
/** 原型只展示一份企业证明：取最近上传的那条。 */
const latestQualification = computed(() => {
  const rows = [...qualifications.value].sort((a, b) => (Date.parse(b.uploaded_at) || 0) - (Date.parse(a.uploaded_at) || 0));
  return rows[0];
});
const latestQualificationText = computed(() => {
  const row = latestQualification.value;
  if (!row) return "未上传企业证明";
  const extra = qualifications.value.length > 1 ? `（共 ${qualifications.value.length} 份，仅显示最新）` : "";
  return `${row.file_name || row.name} · ${formatDateTime(row.uploaded_at)}${extra}`;
});
function resetQuoteFilters() { Object.assign(quoteFilters, { kind: "", status: "", range: [] }); }
const canceledResourceIDs = computed(() => new Set(progress.value
  .filter(node => node.key === "CONFIG" && node.row_status === "CANCELED")
  .map(node => node.resource_id)));
const businessPendingResourceIDs = computed(() => new Set(progress.value
  .filter(node => node.key === "CONFIG" && node.row_status === "PENDING_BUSINESS")
  .map(node => node.resource_id)));
function accessState(row: ResourceRow) {
  if (!row.ever_admitted && isPendingAccess(row.state)) {
    if (canceledResourceIDs.value.has(row.id)) return "CANCELED";
    if (businessPendingResourceIDs.value.has(row.id)) return "PENDING_BUSINESS";
  }
  return row.state;
}
// 原型「接口配置」是页内弹窗（两段配置 + 复制 + 完成当前模型技术登记），
// 不再跳走单条资源的详情抽屉——那样看不到同批其他模型，也没法对照办理进度。
// 三个字段与「完成当前模型技术登记」都由 ResourceOperationsPanel 渲染，这里只维护开关与当前行。
const ifaceOpen = ref(false), ifaceRow = ref<ResourceRow>();
/**
 * 资源操作里的「登记接入」/「取消接入」——原型 `registeredAction` 的等价实现。
 *
 * 原型条件：资源处于「待接入」、未接入过、流程进行中、且操作人是该流程的 CONFIG 办理人。
 * 登记接入还要求已绑定正式配置，办理人由服务端校验。
 */
const accessBusyID = ref("");
/**
 * 登记接入后的"刚刚变化"提示（3 秒淡背景，随后自动消失）。
 *
 * 接入结果显示在「接入状态」列。
 */
const flashRowID = ref("");
let flashTimer: number | undefined;
function flashRow(id: string) {
  flashRowID.value = id;
  if (flashTimer) window.clearTimeout(flashTimer);
  flashTimer = window.setTimeout(() => { flashRowID.value = ""; flashTimer = undefined; }, 3000);
}
function rowClassName({ row }: { row: ResourceRow }) {
  return flashRowID.value && row.id === flashRowID.value ? "row-just-changed" : "";
}
function stateTagType(state: string) {
  if (state === "CANCELED") return "danger";
  if (state === "ADMITTED") return "success";
  if (state === "OFFLINE" || state === "PENDING_BUSINESS") return "warning";
  return "info";
}
function accessStateLabel(row: ResourceRow) {
  const state = accessState(row);
  if (state === "PENDING_BUSINESS") return "待商务办理";
  return state === "CANCELED" ? "已取消" : resourceStateLabels[state] || state || "—";
}
function canRegisterAccess(row: ResourceRow) {
  return isPendingAccess(accessState(row)) && canAdmitResource(row);
}
function canCancelAccess(row: ResourceRow) {
  return !row.ever_admitted && isPendingAccess(row.state) && accessState(row) !== "CANCELED";
}

async function registerAccess(selectedRow: ResourceRow) {
  if (accessBusyID.value) return;
  accessBusyID.value = selectedRow.id;
  try {
    const row = await resourcesApi.get(selectedRow.id, selectedRow.region);
    const workflow = await resourceOperationsApi.workflow(row.id);
    const line = workflow.prepared_access_line;
    if (!line?.internal_connectivity_passed) {
      ElMessage.warning("请先在「正式配置」选择当前配置已通过内部连通性测试的线路。");
      return;
    }
    const fields = [
      ["供应商", row.supplier_name], ["标准模型", row.model_name], ["资源 ID", `#${row.id}`],
      ["接入线路", line.name], ["接口模型 ID", line.supplier_model_id], ["平台", resourceRegionLabels[row.region] || row.region],
      ["采购系数", coefficientText(row.coefficient)], ["生产 Base URL", line.base_url], ["API Key", "已设置（脱敏）"],
      ...(line.protocols?.length ? [["接口协议", line.protocols.map(item => item.path ? `${item.id} ${item.path}` : item.id).join("，")]] : []),
      ["内部连通性测试", "已通过"],
    ];
    let productionConfirmed = false;
    const message = h("div", [
      h("dl", { style: { display: "grid", gridTemplateColumns: "max-content minmax(0, 1fr)", gap: "6px 16px", margin: "12px 0 0" } },
        fields.flatMap(([label, value]) => [h("dt", label), h("dd", { style: { margin: 0, overflowWrap: "anywhere" } }, value || "—")]),
      ),
      line.has_stress_report ? null : h("p", { style: { color: "var(--el-color-danger)" } }, "这条线路的当前配置暂无压测记录。"),
      h("label", { style: { display: "flex", gap: "8px", marginTop: "16px" } }, [
        h("input", { type: "checkbox", onChange: (event: Event) => {
          productionConfirmed = (event.target as HTMLInputElement).checked;
        } }),
        "我已核对线路信息，并在生产平台完成配置",
      ]),
    ]);
    try {
      await ElMessageBox.confirm(message, "登记接入", {
        confirmButtonText: "确认登记", cancelButtonText: "取消", type: "warning",
        beforeClose(action, _instance, done) {
          if (action === "confirm" && !productionConfirmed) {
            ElMessage.warning("请勾选确认已在生产平台完成配置。");
            return;
          }
          done();
        },
      });
    } catch { return; }
    const result = await resourceOperationsApi.admit(row, {
      reason: `登记 ${row.model_name} 接入`,
      externalConfirmed: true,
      completionNote: `已核对 ${row.model_name} 的生产配置`,
    }, crypto.randomUUID());
    ElMessage.success(result.state === "PENDING_BUSINESS" ? "已确认生产配置，商务办理完成后自动接入。" : "已登记接入");
    flashRow(row.id);
    await load();
  } catch (value) {
    ElMessage.error(value instanceof Error ? value.message : "登记接入失败，请重试。");
  } finally {
    accessBusyID.value = "";
  }
}

async function cancelAccess(row: ResourceRow) {
  let reason = "";
  try {
    const input = await ElMessageBox.prompt("取消接入后该资源不再进入接入，请填写原因。", "取消接入", {
      confirmButtonText: "确认取消", cancelButtonText: "关闭", inputPlaceholder: "取消原因", inputValidator: v => Boolean(v && v.trim()) || "请填写取消原因",
    });
    reason = input.value.trim();
  } catch { return; }
  try {
    const results = await supplierResourceActionsApi.apply(supplierID.value, {
      action: "CANCEL",
      items: [{ resource_id: row.id, expected_revision: row.revision }],
      reason,
    }, crypto.randomUUID());
    const failed = results.find(item => item.status !== 0 && !item.receipt);
    if (failed) throw new Error(failed.message || "取消接入失败，请刷新后重试。");
    ElMessage.success("已取消接入");
    await load();
  } catch (value) {
    ElMessage.error(value instanceof Error ? value.message : "取消接入失败，请重试。");
  }
}

function openInterfaceConfig(row: ResourceRow) { ifaceRow.value = row; ifaceOpen.value = true; }
/** 配置登记/接入完成后刷新列表与进度（弹窗不关，方便接着看下一项）。 */
function afterInterfaceChange() { void load(); }
// 原型：勾选行 → 顶部「上架 / 下架」。与模型广场用同一张登记单（一次点击即登记完成）。
const registerVisible = ref(false), registerKind = ref<"down" | "up">("down"), registerRows = ref<ResourceRow[]>([]);
function openRegister(kind: "down" | "up") {
  const chosen = batchSelected.value;
  if (!chosen.length) { ElMessage.warning("请先勾选要上架或下架的模型"); return; }
  const targets = chosen.filter(row => kind === "down" ? row.state !== "OFFLINE" : row.state === "OFFLINE");
  if (!targets.length) {
    ElMessage.warning(kind === "down" ? "所选模型均不在架，无需下架" : "所选模型均不是已下架状态，无需上架");
    return;
  }
  registerKind.value = kind;
  registerRows.value = targets;
  registerVisible.value = true;
}
function registerDone() { registerVisible.value = false; registerRows.value = []; batchSelected.value = []; void load(); void loadStateHistory(); }
// 原型在这张表下面还有一块「上下架登记历史」：模型 / 接口模型 ID / 操作 / 时间 / 操作人 / 备注。
const stateHistory = ref<SourceOperation[]>([]), stateHistoryLoading = ref(false);
async function loadStateHistory() {
  stateHistoryLoading.value = true;
  try {
    const page = await supplierSourceOperationsApi.list(supplierID.value, 1, 100, undefined, "resource");
    // 上下架在库里记成 PLAN_ONLINE / PLAN_OFFLINE（计划执行）；老数据可能直接是 ONLINE / OFFLINE。
    stateHistory.value = page.list.filter(row => ["ONLINE", "OFFLINE", "PLAN_ONLINE", "PLAN_OFFLINE"].includes(row.action));
  } catch { stateHistory.value = []; }
  finally { stateHistoryLoading.value = false; }
}
const stateActionLabel = (action: string) => action === "ONLINE" || action === "PLAN_ONLINE" ? "上架" : action === "OFFLINE" || action === "PLAN_OFFLINE" ? "下架" : action;
// 原型「未完成申请」：还在办理中的开通流程要在这页露出来（技术 x/y · 已接入 x/y · 商务）。
const openNode = computed(() => progress.value.find(node => node.status !== "COMPLETED" && node.status !== "CANCELED"));
const hasOpenOnboarding = computed(() => Boolean(openNode.value));
// 原型：首次接入的两个模块没办完之前，「新增」只提示不给开单。
const addBlockedReason = computed(() => hasOpenOnboarding.value ? "请先在首次接入流程完成两个模块，再新增后续资料" : "");
// 「合同与授信」办理上下文：从工作台待办点「详情」进来时带 ?contract_flow=<节点 id>。
// 原型 20261104 的路径是 详情 → 本页「档案与办理」→ 页面底部「当前办理范围」→ 办理弹窗，
// 这里就落在同一个位置；资料写入仍由办理弹窗的 flowContext 绑定到本批次。
/**
 * 本批次唯一适用的业务平台：取该供应商现有资源的部署节点。
 *
 * 依据 12-page §228「平台沿用原办理或原资料；存在多个已核对的适用平台时新增须明确选择」，
 * 01 §4.2「主体属性 ≠ 业务平台 ≠ 资源部署节点」——所以默认取**部署节点**（资源 region），
 * 不取主体属性。只有一个平台时上传资料直接锁定；多平台时交给用户选。
 */
const batchPlatform = computed<"CN" | "OVERSEAS" | "">(() => {
  const set = new Set<string>();
  for (const row of rows.value) {
    const region = String((row as { region?: string }).region || "").toUpperCase();
    if (region === "CN" || region === "OVERSEAS") set.add(region);
  }
  return set.size === 1 ? ([...set][0] as "CN" | "OVERSEAS") : "";
});

const contractFlowID = ref("");
const contractFlow = ref<SubmissionFlowView>();
const contractFlowLoading = ref(false), contractFlowError = ref("");
const contractDialogOpen = ref(false);
const contractAnchor = ref<HTMLElement>();
let contractSequence = 0;
// 与办理弹窗同一套字段：flowID + moduleKey + expectedRevision，缺一不可，
// 缺了写库就不带流程锚点，资料会被记到主体档案而不是本批次。
const contractFlowContext = computed<F12FlowWriteContext | undefined>(() => {
  const view = contractFlow.value;
  if (!view?.flow_id || !view.flow_revision) return undefined;
  const revision = Number(view.flow_revision);
  if (!Number.isSafeInteger(revision) || revision <= 0 || revision > 2147483647) return undefined;
  return { flowID: view.flow_id, moduleKey: "CONTRACT", expectedRevision: revision };
});
const contractNode = computed(() => contractFlow.value?.nodes?.find(node => node.key === "CONTRACT"));
const contractDone = computed(() => ["COMPLETED", "DONE"].includes(contractNode.value?.status || ""));
const contractAssignee = computed(() => contractNode.value?.assignee_name || flowSummary.value.contractAssignee || "");
const contractCanHandle = computed(() => Boolean(contractFlow.value?.can_handle_contract));
/** API Key 一律不回显：库里只有密文，界面只能告诉你"设没设"。 */
// 原型那条进度：技术完成 x/y · 已取消 · 尚待配置 · 当前可办理 · 商务待完成 · 办理人
const flowSummary=computed(()=>{
  const total=rows.value.length;
  const admitted=rows.value.filter(r=>r.state==='ADMITTED').length;
  const canceled=rows.value.filter(r=>accessState(r)==='CANCELED').length;
  const pending=rows.value.filter(r=>isPendingAccess(accessState(r))).length;
  const contractNode=progress.value.find(n=>n.key==='CONTRACT');
  return {total,admitted,canceled,pending,contractDone:contractNode?['COMPLETED','DONE'].includes(contractNode.status):false,contractAssignee:contractNode?.assignee_name||'',configAssignee:progress.value.find(n=>n.key==='CONFIG')?.assignee_name||''};
});
async function loadProgress(){const id=supplierID.value,epoch=supplierEpoch,sequence=++progressSequence;progressError.value='';try{const result=await submissionFlowsApi.supplierProgress(id);if(isCurrentSupplier(id,epoch)&&sequence===progressSequence){if(result.supplier_id!==id)throw new Error('办理主体不匹配');progress.value=result.list;}}catch(e){if(isCurrentSupplier(id,epoch)&&sequence===progressSequence){progress.value=[];progressError.value=e instanceof Error?e.message:'办理进度加载失败';}}}

/** 拉取这条合同授信待办的节点视图：供应商、批次进度、能否办理、流程版本都在里面。 */
async function loadContractFlow() {
  const id = contractFlowID.value;
  if (!id) { contractFlow.value = undefined; contractFlowError.value = ""; contractFlowLoading.value = false; return; }
  const epoch = supplierEpoch, sequence = ++contractSequence;
  contractFlowLoading.value = true; contractFlowError.value = "";
  try {
    const view = await submissionFlowsApi.get(id, true);
    if (!isCurrentSupplier(supplierID.value, epoch) || sequence !== contractSequence) return;
    if (view.supplier_id !== supplierID.value) throw new Error("该办理事项不属于当前供应商，请从工作台重新进入。");
    contractFlow.value = view;
  } catch (value) {
    if (!isCurrentSupplier(supplierID.value, epoch) || sequence !== contractSequence) return;
    contractFlow.value = undefined;
    contractFlowError.value = value instanceof Error ? value.message : "办理事项加载失败。";
  } finally {
    if (isCurrentSupplier(supplierID.value, epoch) && sequence === contractSequence) contractFlowLoading.value = false;
  }
}

/** 办理弹窗关掉之后：批次状态、页签进度、档案都可能变了，一起刷新。 */
function onContractChanged() {
  void loadContractFlow();
  void load();
  void loadProfile();
}

/** 从工作台跳进来时把视线送到「当前办理范围」。 */
async function focusContractScope() {
  activeTab.value = "profile";
  await nextTick();
  await Promise.all([loadProfile(), loadQualifications(), loadProgress(), loadContractFlow()]);
  await nextTick();
  contractAnchor.value?.scrollIntoView({ behavior: "smooth", block: "start" });
}
let request: AbortController | undefined;
let profileRequest: AbortController | undefined, qualificationRequest: AbortController | undefined, operationRequest: AbortController | undefined, quoteRequest: AbortController | undefined;
let active = true;
let supplierEpoch = 0;

function isCurrentSupplier(id: string, epoch: number) {
  return active && supplierEpoch === epoch && supplierID.value === id;
}

const selected = computed(() => rows.value.find(row => row.id === selectedID.value));
const supplierName = computed(() => rows.value[0]?.supplier_name || profile.value?.name || queryString(route.query.supplier_name) || `供应商 ${supplierID.value}`);
const backLabel = computed(() => queryString(route.query.return_to) === "suppliers"
  ? "← 返回供应商列表"
  : queryString(route.query.from_model_id) ? "← 返回模型详情" : "← 返回模型广场");
const stateLabel = (state: string) => resourceStateLabels[state] || state;
const regionLabel = (region: string) => resourceRegionLabels[region] || region;

function queryString(value: unknown) {
  if (typeof value === "string") return value;
  if (Array.isArray(value) && typeof value[0] === "string") return value[0];
  return "";
}

const returnContextKeys = [
  "return_filters", "source_filters", "source_page", "source_size",
  "return_keyword", "return_company", "return_model_type", "return_supplier_id", "return_supplier_name", "return_supplier_region",
  "return_region", "return_state", "return_page", "return_size", "return_sort_by", "return_order",
  "source_keyword", "source_state", "source_coefficient_min", "source_coefficient_max", "source_connection_max", "source_rps_min", "source_tps_min", "source_sort_by", "source_order",
];
function preservedReturnContext() {
  return Object.fromEntries(returnContextKeys.flatMap(key => {
    const value = queryString(route.query[key]);
    return value ? [[key, value]] : [];
  }));
}

function back() {
  if (queryString(route.query.return_to) === "suppliers") {
    const supplierFilters: Record<string, string> = {
      keyword: "supplier_keyword", deployment_node: "supplier_deployment_node", contract: "supplier_contract",
      stage: "supplier_stage", handling: "supplier_handling",
      page: "supplier_page", size: "supplier_size", sort_by: "supplier_sort_by", sort_order: "supplier_sort_order",
    };
    const query = Object.fromEntries(Object.entries(supplierFilters).flatMap(([target, source]) => {
      const value = queryString(route.query[source]);
      return value ? [[target, value]] : [];
    }));
    void router.push({ path: "/internal/suppliers", query });
    return;
  }
  const modelID = queryString(route.query.from_model_id);
  if (modelID) {
    try { void router.push({ path: `/internal/model-detail/${standardModelVersion(modelID)}`, query: preservedReturnContext() }); return; }
    catch { /* invalid return context falls back to model plaza */ }
  }
  void router.push({ path: "/internal/model-plaza", query: preservedReturnContext() });
}

function focus(row: ResourceRow) {
  selectedID.value = row.id;
  // 面板关闭时只保留行高亮，不再把资源上下文写进 URL：
  // 否则刷新后会走「带资源进入」的校验分支，对操作者是个无意义的副作用。
  if (!resourceDetailPanelEnabled) return;
  void router.replace({ query: { ...route.query, resource_id: row.id, model_id: row.standard_model_id, region: row.region } });
}

async function loadProfile() {
  const id = supplierID.value, epoch = supplierEpoch;
  profileRequest?.abort(); const current = profileRequest = new AbortController();
  profileLoading.value = true; profileError.value = "";
  try {
    const entityID = standardModelVersion(id);
    const entity = await supplierEntitiesApi.get(entityID, current.signal);
    if (!isCurrentSupplier(id, epoch) || current.signal.aborted) return;
    if (entity.id !== entityID) throw new Error("档案与当前供应商不匹配。");
    profile.value = entity;
  } catch (value) { if (isCurrentSupplier(id, epoch) && !current.signal.aborted) profileError.value = value instanceof Error ? value.message : "供应商档案暂时无法加载。"; }
  finally { if (isCurrentSupplier(id, epoch) && !current.signal.aborted) profileLoading.value = false; }
}

async function loadLicenses() {
  const id = supplierID.value;
  if (!id) return;
  licenseLoading.value = true;
  licenseError.value = "";
  try {
    licenses.value = await supplierEntitiesApi.licenses(id);
  } catch (value) {
    licenses.value = [];
    licenseError.value = value instanceof Error ? value.message : "企业证明加载失败，请重试。";
  } finally {
    licenseLoading.value = false;
  }
}

async function openInternalLicenseFile(item: SupplierLicenseDTO, mode: "view" | "download") {
  const id = supplierID.value;
  if (!id || !item.id || licenseActionBusyId.value) return;
  licenseActionBusyId.value = `${item.id}:${mode}`;
  try {
    const blob = await supplierEntitiesApi.fetchLicenseFile(id, item.id, mode === "view");
    const url = URL.createObjectURL(blob);
    if (mode === "view") {
      window.open(url, "_blank", "noopener");
      window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
    } else {
      const a = document.createElement("a");
      a.href = url;
      a.download = item.name || "企业证明";
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
    }
  } catch (value) {
    ElMessage.error(value instanceof Error ? value.message : (mode === "view" ? "查看企业证明失败，请重试。" : "下载企业证明失败，请重试。"));
  } finally {
    licenseActionBusyId.value = "";
  }
}

async function loadQualifications(page = qualificationPage.value) {
  void loadLicenses();
  const id = supplierID.value, epoch = supplierEpoch;
  qualificationRequest?.abort(); const current = qualificationRequest = new AbortController();
  qualificationPage.value = page;
  qualificationLoading.value = true; qualificationError.value = ""; qualificationMetadataSupported.value = null;
  try {
    const result = await supplierEntitiesApi.qualifications(id, page, 20, current.signal);
    if (isCurrentSupplier(id, epoch) && !current.signal.aborted) { qualifications.value = result.list; qualificationTotal.value = result.total; qualificationMetadataSupported.value = result.metadata_supported; }
  } catch (value) {
    if (isCurrentSupplier(id, epoch) && !current.signal.aborted) {
      qualifications.value = []; qualificationTotal.value = 0; qualificationMetadataSupported.value = null;
      qualificationError.value = value instanceof Error ? value.message : "供应商资质暂时无法加载。";
    }
  } finally { if (isCurrentSupplier(id, epoch) && !current.signal.aborted) qualificationLoading.value = false; }
}

function openQualificationUpload() {
  if (qualificationMetadataSupported.value === null || !profile.value?.can_edit || qualificationSaving.value || qualificationReloading.value) return;
  qualificationConflict.value = false; qualificationConflictReady.value = false;
  editingQualification.value = undefined;
  qualificationName.value = "";
  qualificationType.value = ""; qualificationValidFrom.value = ""; qualificationValidTo.value = "";
  qualificationFileDraft.value = undefined;
  qualificationReason.value = "补充供应商资质";
  qualificationSubmittingError.value = "";
  qualificationDialogOpen.value = true;
}

function openQualificationEdit(row: SupplierQualificationDTO) {
  if (!qualificationMetadataSupported.value || !profile.value?.can_edit || !row.revision || qualificationSaving.value || qualificationReloading.value) return;
  qualificationConflict.value = false; qualificationConflictReady.value = false;
  editingQualification.value = row;
  qualificationName.value = row.name;
  qualificationType.value = row.qualification_type || "";
  qualificationValidFrom.value = row.valid_from || "";
  qualificationValidTo.value = row.valid_to || "";
  qualificationFileDraft.value = undefined;
  qualificationReason.value = "维护供应商资质资料";
  qualificationSubmittingError.value = "";
  qualificationDialogOpen.value = true;
}

function chooseQualificationFile(upload: UploadFile) {
  const file = upload.raw;
  if (!file) return;
  if (file.size < 1 || file.size > 2 * 1024 * 1024) {
    qualificationFileDraft.value = undefined;
    qualificationSubmittingError.value = "资质文件大小须为 1 字节至 2 MiB。";
    return;
  }
  if (!/\.(pdf|png|jpe?g)$/i.test(file.name)) {
    qualificationFileDraft.value = undefined;
    qualificationSubmittingError.value = "仅支持 PDF、PNG 或 JPEG 文件。";
    return;
  }
  qualificationFileDraft.value = file;
  qualificationSubmittingError.value = "";
}

async function saveQualification() {
  if (!profile.value?.can_edit || qualificationSaving.value || qualificationReloading.value || qualificationConflict.value && !qualificationConflictReady.value) return;
  const id = supplierID.value, epoch = supplierEpoch;
  if (qualificationMetadataSupported.value === null) { qualificationSubmittingError.value = "资质结构支持状态尚未确认，请先重新加载资质列表。"; return; }
  if (editingQualification.value && qualificationMetadataSupported.value !== true) { qualificationSubmittingError.value = "资质资料维护暂不可用，请重新加载列表确认。"; return; }
  if (!qualificationName.value.trim() || (!editingQualification.value && !qualificationFileDraft.value) || !qualificationReason.value.trim() || (qualificationMetadataSupported.value && !qualificationType.value.trim())) {
    qualificationSubmittingError.value = editingQualification.value ? "请填写资质名称、类型和操作说明。" : (qualificationMetadataSupported.value ? "请填写资质名称、类型、选择文件并填写操作说明。" : "请填写资质名称、选择文件并填写操作说明。");
    return;
  }
  if (qualificationValidFrom.value && qualificationValidTo.value && qualificationValidFrom.value > qualificationValidTo.value) {
    qualificationSubmittingError.value = "有效期截止日期不能早于起始日期。";
    return;
  }
  qualificationSaving.value = true;
  qualificationSubmittingError.value = "";
  try {
    if (editingQualification.value) {
      await supplierEntitiesApi.updateQualification(id, editingQualification.value.id, {
        name: qualificationName.value, qualification_type: qualificationType.value, valid_from: qualificationValidFrom.value,
        valid_to: qualificationValidTo.value, expected_revision: editingQualification.value.revision!, reason: qualificationReason.value,
      }, crypto.randomUUID());
    } else {
      const input = { name: qualificationName.value, file: qualificationFileDraft.value!, reason: qualificationReason.value,
        ...(qualificationMetadataSupported.value ? { metadata: { qualification_type: qualificationType.value, valid_from: qualificationValidFrom.value, valid_to: qualificationValidTo.value } } : {}) };
      await supplierEntitiesApi.uploadQualification(id, input, crypto.randomUUID());
    }
    if (!isCurrentSupplier(id, epoch)) return;
    qualificationDialogOpen.value = false;
    ElMessage.success(editingQualification.value ? "资质资料已保存为新修订。" : "资质资料已保存。");
    editingQualification.value = undefined;
    await loadQualifications(1);
    if (!isCurrentSupplier(id, epoch)) return;
  } catch (value) {
    if (isCurrentSupplier(id, epoch)) {
      qualificationSubmittingError.value = value instanceof Error ? value.message : "资质保存失败，请重试。";
      qualificationConflict.value = value instanceof ApiError && value.httpStatus === 409;
      qualificationConflictReady.value = false;
    }
  } finally {
    if (isCurrentSupplier(id, epoch)) qualificationSaving.value = false;
  }
}

async function refreshQualificationConflict() {
  if (qualificationSaving.value || qualificationReloading.value || !editingQualification.value) return;
  const id = supplierID.value, epoch = supplierEpoch, qualificationID = editingQualification.value.id;
  qualificationReloading.value = true; qualificationConflictReady.value = false;
  try {
    await Promise.all([loadProfile(), loadQualifications()]);
    if (!isCurrentSupplier(id, epoch)) return;
    if (profileError.value || qualificationError.value) throw new Error(profileError.value || qualificationError.value);
    if (!profile.value?.can_edit) throw new Error("当前账号已无维护权限，请关闭表单后核对采购归属。");
    const latest = qualifications.value.find(row => row.id === qualificationID);
    if (qualificationMetadataSupported.value !== true || !latest?.revision) throw new Error("当前页未找到可维护的最新资质，请关闭表单后在列表核对。草稿仍保留。");
    editingQualification.value = latest;
    qualificationConflictReady.value = true;
    qualificationSubmittingError.value = `已读取修订 R${latest.revision}：${latest.name}；类型：${latest.qualification_type || '未记录'}；有效期：${latest.valid_from || '未记录'} 至 ${latest.valid_to || '未记录'}。草稿保留，请核对差异后重试。`;
  } catch (value) {
    if (isCurrentSupplier(id, epoch)) qualificationSubmittingError.value = value instanceof Error ? value.message : "刷新失败，草稿仍保留。";
  } finally { if (isCurrentSupplier(id, epoch)) qualificationReloading.value = false; }
}

async function downloadQualification(row: SupplierQualificationDTO) {
  if (!profile.value?.can_edit || !row.can_download || !row.file_name || qualificationDownloading.value) return;
  const id = supplierID.value, epoch = supplierEpoch;
  qualificationDownloading.value = row.id;
  try {
    const blob = await supplierEntitiesApi.qualificationFile(id, row.id);
    if (!isCurrentSupplier(id, epoch)) return;
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = row.file_name;
    link.rel = "noopener";
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (value) {
    if (isCurrentSupplier(id, epoch)) ElMessage.error(value instanceof Error ? value.message : "资质文件暂时无法下载。");
  } finally {
    if (isCurrentSupplier(id, epoch)) qualificationDownloading.value = "";
  }
}

/** 页面内保存：先收操作说明（审计要求），再走既有的档案保存接口。 */
async function saveProfileInline() {
  if (!profile.value?.can_edit || profileSaving.value) return;
  let reason = "";
  try {
    const result = await ElMessageBox.prompt("说明本次档案调整原因，会写入操作记录。", "保存档案", {
      confirmButtonText: "保存", cancelButtonText: "取消",
      inputPlaceholder: "例如：更新联系人电话",
      inputValidator: (value: string) => (value && value.trim() ? true : "请填写操作说明"),
    });
    reason = String(result.value || "").trim();
  } catch { return; }
  await saveProfile({ ...profileDraft.value }, reason);
  if (profileSaveError.value) ElMessage.error(profileSaveError.value);
  else ElMessage.success("档案已保存");
}

async function saveProfile(form: SupplierEntityForm, reason: string) {
  if (!profile.value?.can_edit || profileSaving.value || reloadingProfileConflict.value || profileSaveConflict.value) return;
  const id = supplierID.value, epoch = supplierEpoch;
  profileSaving.value = true;
  profileSaveError.value = "";
  profileSaveConflict.value = false;
  try {
    const saved = await supplierEntitiesApi.save(form, reason, crypto.randomUUID(), profile.value);
    if (!isCurrentSupplier(id, epoch)) return;
    profile.value = saved;
    profileFormOpen.value = false;
    await loadProfile();
  } catch (value) {
    if (isCurrentSupplier(id, epoch)) {
      profileSaveError.value = value instanceof Error ? value.message : "供应商档案保存失败，请稍后重试。";
      profileSaveConflict.value = value instanceof ApiError && value.httpStatus === 409;
    }
  } finally {
    if (isCurrentSupplier(id, epoch)) profileSaving.value = false;
  }
}

async function reloadProfileAfterConflict() {
  if (!profile.value || reloadingProfileConflict.value) return;
  const id = supplierID.value, epoch = supplierEpoch;
  reloadingProfileConflict.value = true;
  try {
    const latest = await supplierEntitiesApi.get(profile.value.id);
    if (!isCurrentSupplier(id, epoch)) return;
    if (latest.id !== id) throw new Error("刷新结果与当前供应商不匹配。");
    profile.value = latest;
    if (!latest.can_edit) { profileFormOpen.value = false; profileSaveConflict.value = false; return; }
    profileReloadKey.value += 1;
    profileSaveError.value = ""; profileSaveConflict.value = false;
  } catch (value) { if (isCurrentSupplier(id, epoch)) profileSaveError.value = value instanceof Error ? value.message : "无法读取最新供应商档案。"; }
  finally { if (isCurrentSupplier(id, epoch)) reloadingProfileConflict.value = false; }
}

async function loadOperations() {
  const id = supplierID.value, epoch = supplierEpoch;
  operationRequest?.abort(); const current = operationRequest = new AbortController();
  operationLoading.value = true; operationError.value = "";
  try {
    const result = await supplierSourceOperationsApi.list(id, operationPage.value, 20, current.signal, operationCategory.value || undefined,
      { operator: operationOperator.value.trim() || undefined, ...operationRangeParams() });
    if (isCurrentSupplier(id, epoch) && !current.signal.aborted) { operationRows.value = result.list; operationTotal.value = result.total; }
  } catch (value) { if (isCurrentSupplier(id, epoch) && !current.signal.aborted) { operationRows.value = []; operationTotal.value = 0; operationError.value = value instanceof Error ? value.message : "供应商操作记录暂时无法加载。"; } }
  finally { if (isCurrentSupplier(id, epoch) && !current.signal.aborted) operationLoading.value = false; }
}

async function loadQuotes() {
  const routeID = supplierID.value, epoch = supplierEpoch;
  quoteRequest?.abort(); const current = quoteRequest = new AbortController();
  quoteLoading.value = true; quoteError.value = "";
  try {
    const id = standardModelVersion(routeID);
    const [decided, pending] = await Promise.all([
      submissionFlowsApi.supplierHistory(id,quotePage.value,20,current.signal,{exclude_status:"PENDING_APPROVAL"}),
      submissionFlowsApi.supplierHistory(id,1,20,current.signal,{status:"PENDING_APPROVAL"}),
    ]);
    if (!isCurrentSupplier(routeID, epoch) || current.signal.aborted) return;
    for (const item of [...decided.list, ...pending.list]) {
      if (String(item.supplier_id) !== id) throw new Error("报价结果包含其他供应商数据，已停止显示。");
    }
    quoteRows.value = decided.list; quoteTotal.value = decided.total;
    pendingQuotes.value = pending.list;
  } catch (value) {
    if (isCurrentSupplier(routeID, epoch) && !current.signal.aborted) {
      quoteRows.value = [];
      pendingQuotes.value = [];
      quoteTotal.value = 0;
      quoteError.value = value instanceof Error ? value.message : "该供应商报价暂时无法加载。";
    }
  }
  finally { if (isCurrentSupplier(routeID, epoch) && !current.signal.aborted) quoteLoading.value = false; }
}

function onTabChange(tab: string | number) {
  if (tab === "profile") { void loadProfile(); void loadQualifications(); void loadProgress(); }
  else if (tab === "operations") void loadOperations();
  else if (tab === "quotes") void loadQuotes();
}

const operationLabel = supplierOperationLabel;
function changeOperationCategory() { operationPage.value = 1; void loadOperations(); }

// 原型里「详情」是一张独立页（可筛选模型、逐模型勾选审批）。
function openQuote(quote: SubmissionFlowView) { void router.push({ path: `/internal/submissions/${quote.id}` }); }
function openOperation(row: SourceOperation) {
  operationDetail.value = row; operationDetailOpen.value = true;
}
async function openOperationBusiness(row: SourceOperation) {
  operationDetailOpen.value = false;
  const location = sourceOperationLocation(row);
  if (row.resource_id) { void router.push(location); return; }
  await router.replace({ query: { ...route.query, ...location.query } });
  await showBusinessSection(row.entity_type);
}
async function showBusinessSection(section: string) {
  const id = supplierID.value, epoch = supplierEpoch;
  activeTab.value = "profile";
  await nextTick();
  if (!isCurrentSupplier(id, epoch)) return;
  await Promise.all([loadProfile(), loadQualifications(),loadProgress()]);
  if (!isCurrentSupplier(id, epoch)) return;
  await nextTick();
  const anchor = section === "supplier_qualification" ? qualificationsAnchor.value : section === "contract" || section === "credit_line" ? f12Anchor.value : profileAnchor.value;
  anchor?.scrollIntoView({ behavior: "smooth", block: "start" });
}

async function load() {
  request?.abort();
  const current = request = new AbortController();
  loading.value = true;
  error.value = "";
  rows.value = [];
  batchSelected.value=[];
  selectedID.value = "";
  try {
    const supplier = standardModelVersion(supplierID.value);
    const resourceValue = queryString(route.query.resource_id);
    const modelValue = queryString(route.query.model_id);
    const region = queryString(route.query.region);
    const hasResourceContext = Boolean(resourceValue || modelValue || region);
    const query = buildResourceQuery({ view: "flat", page: 1, size: 100, sort_by: "supplier_name", order: "asc", supplier_id: supplier, region, include_latest_connectivity: true, include_resource_type: true });
    const [result] = await Promise.all([resourcesApi.allRows(query, current.signal), loadProgress()]);
    if (!active || current.signal.aborted) return;
    if (result.some(isTestRunning)) scheduleMetricsPoll();
    if (hasResourceContext) {
      const resource = standardModelVersion(resourceValue);
      const model = standardModelVersion(modelValue);
      const selectedRow = result.find(row => row.id === resource);
      if (!selectedRow || selectedRow.supplier_id !== supplier || selectedRow.standard_model_id !== model || selectedRow.region !== region) {
        throw new Error("当前供应来源已变化或与供应商不匹配，请从模型广场重新打开。");
      }
      selectedID.value = selectedRow.id;
    }
    rows.value = result;
    if (ifaceRow.value) ifaceRow.value = result.find(row => row.id === ifaceRow.value?.id) ?? ifaceRow.value;
    // 从工作台「供应资源接入」进来时带 ?highlight=<资源 ID>：落到对应行，省得再找。
    // 注意：参数缺省时不能拿空串去解析（standardModelVersion("") 会直接抛校验错）。
    const highlightRaw = queryString(route.query.highlight);
    if (highlightRaw) {
      const highlight = standardModelVersion(highlightRaw);
      if (result.some(row => row.id === highlight)) selectedID.value = highlight;
    }
    void loadStateHistory();
  } catch (value) {
    if (!active || current.signal.aborted) return;
    error.value = value instanceof Error ? value.message : "供应商模型列表暂时无法加载，请重试。";
  } finally {
    if (active && !current.signal.aborted) loading.value = false;
  }
}

function clearSelected() { selectedID.value = ""; }
function onSupplierChanged() {
  ++supplierEpoch;
  request?.abort(); profileRequest?.abort(); qualificationRequest?.abort(); operationRequest?.abort(); quoteRequest?.abort();
  profile.value = undefined; profileLoading.value = false; profileError.value = "";
  progress.value=[];progressError.value='';
  profileFormOpen.value = false; profileSaving.value = false; reloadingProfileConflict.value = false; profileSaveError.value = ""; profileSaveConflict.value = false;
  qualifications.value = []; qualificationTotal.value = 0; qualificationPage.value = 1; qualificationLoading.value = false; qualificationError.value = ""; qualificationMetadataSupported.value = null;
  qualificationDialogOpen.value = false; qualificationSaving.value = false; qualificationSubmittingError.value = ""; qualificationDownloading.value = "";
  qualificationConflict.value = false; qualificationConflictReady.value = false; qualificationReloading.value = false;
  qualificationName.value = ""; qualificationType.value = ""; qualificationValidFrom.value = ""; qualificationValidTo.value = ""; qualificationFileDraft.value = undefined; qualificationReason.value = "补充供应商资质"; editingQualification.value = undefined;
  operationRows.value = []; operationPage.value = 1; operationTotal.value = 0; operationLoading.value = false; operationError.value = "";
  operationCategory.value = ""; operationDetail.value = undefined; operationDetailOpen.value = false;
  pendingQuotes.value = []; quoteRows.value = []; quotePage.value = 1; quoteTotal.value = 0; quoteLoading.value = false; quoteError.value = "";
  contractFlow.value = undefined; contractFlowError.value = ""; contractFlowLoading.value = false; contractDialogOpen.value = false;
  void load();
  if (activeTab.value === "profile") { void loadProfile(); void loadQualifications(1); void loadContractFlow(); }
  else if (activeTab.value === "operations") void loadOperations();
  else if (activeTab.value === "quotes") void loadQuotes();
}
onMounted(() => {
  // 审批页审批完会回到 ?tab=quotes：这里要把页签落到「申报与审批记录」并把数据拉起来，
  // 否则用户回到供应商页看到的是「接入模型」，会以为审批没生效。
  const tab = queryString(route.query.tab);
  if (["models", "profile", "quotes", "operations"].includes(tab)) {
    activeTab.value = tab;
    if (tab === "quotes") void loadQuotes();
    if (tab === "profile") void loadProfile();
    if (tab === "operations") void loadOperations();
  }
  void load();
  // 工作台「合同与授信」详情跳进来：落到档案与办理并滚到「当前办理范围」。
  const contractFlowParam = queryString(route.query.contract_flow);
  if (contractFlowParam) {
    contractFlowID.value = contractFlowParam;
    void focusContractScope();
    return;
  }
  if (tab === "profile") void showBusinessSection(queryString(route.query.section));
});
watch(supplierID, onSupplierChanged);
// 同一供应商可能有多批合同授信待办：只换 query 不换路由参数时也要重新定位。
watch(
  () => queryString(route.query.contract_flow),
  (value) => {
    const next = value || "";
    if (next === contractFlowID.value) return;
    contractFlowID.value = next;
    contractDialogOpen.value = false;
    if (next) void focusContractScope();
    else { contractFlow.value = undefined; contractFlowError.value = ""; }
  },
);
onBeforeUnmount(() => { active = false; stopMetricsPoll(); if (flashTimer) window.clearTimeout(flashTimer); request?.abort(); profileRequest?.abort(); qualificationRequest?.abort(); operationRequest?.abort(); quoteRequest?.abort(); --contractSequence; });
</script>

<template>
  <section class="supplier-access-page">
    <el-button text class="back-button" @click="back">{{ backLabel }}</el-button>
    <header class="page-heading">
      <div>
        <div class="eyebrow">SUPPLIER / ACCESS MODELS</div>
        <h1 class="heading-title-row">
          <span>{{ supplierName }}</span>
          <el-tag v-if="profile?.internal_remark" size="small" type="info" effect="plain">备注名：{{ profile.internal_remark }}</el-tag>
          <el-tag v-if="profile?.registration_country" size="small" type="info" effect="plain">{{ registrationCountryLabel(profile.registration_country) }}</el-tag>
          <el-tag v-if="profile" size="small" :type="profile.established ? 'success' : 'info'" :effect="profile.established ? 'light' : 'plain'">{{ profile.established ? "合作" : "潜在" }}</el-tag>
        </h1>
        <p>供应商接入模型与档案详情</p>
      </div>
      <el-button :loading="loading" @click="load">刷新</el-button>
    </header>

    <el-alert
      v-if="flowSummary.pending > 0 || (!flowSummary.contractDone && flowSummary.total > 0)"
      type="warning"
      show-icon
      :closable="false"
      style="margin-bottom: 12px"
      :title="`当前存在未完成办理事项：尚待配置 ${flowSummary.pending} 个${!flowSummary.contractDone ? '，商务待完成' : ''}。`"
    />

    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false"><el-button text @click="load">重新加载</el-button></el-alert>

    <section class="panel supplier-model-panel" v-loading="loading">
      <el-tabs v-model="activeTab" @tab-change="onTabChange">
        <el-tab-pane label="接入模型" name="models">
          <p v-if="rows.length" class="flow-summary">
            <span>技术完成 {{ flowSummary.admitted }}/{{ flowSummary.total }}</span>
            <span v-if="flowSummary.canceled">已取消 {{ flowSummary.canceled }} 个</span>
            <span>尚待配置 {{ flowSummary.pending }} 个</span>
            <span>当前可办理 {{ flowSummary.pending }} 个</span>
            <span>商务：{{ flowSummary.contractDone ? '已完成' : '待完成' }}<template v-if="!flowSummary.contractDone && flowSummary.contractAssignee"> · {{ flowSummary.contractAssignee }}</template></span>
            <span v-if="flowSummary.configAssignee">技术办理 · {{ flowSummary.configAssignee }}</span>
          </p>
          <!-- 原型没有顶部「接入 / 上架 / 下架」批量按钮：这三个动作已收进每行「资源操作」。 -->
          <div class="model-filters">
            <label>模型公司<el-select v-model="modelFilters.company" clearable placeholder="全部" aria-label="模型公司" style="width:150px"><el-option v-for="company in modelCompanies" :key="company" :label="company" :value="company"/></el-select></label>
            <label>模型类型<el-select v-model="modelFilters.modelType" clearable placeholder="全部" aria-label="模型类型" style="width:130px"><el-option v-for="(name,key) in modelTypeLabels" :key="key" :label="name" :value="key"/></el-select></label>
            <el-input v-model="modelFilters.keyword" clearable placeholder="搜索平台模型名称 / 供应商接口模型 ID" aria-label="搜索模型名称或接口模型 ID" style="width:280px" />
            <el-button @click="resetModelFilters">重置</el-button>
            <span v-if="rows.length" class="muted">共 {{ filteredRows.length }} / {{ rows.length }} 条</span>
          </div>
          <el-table :data="filteredRows" row-key="id" highlight-current-row :current-row-key="selectedID" :row-class-name="rowClassName" style="width:100%" @selection-change="batchSelected=$event" @row-click="focus">
            <el-table-column type="selection" width="45"/>
            <el-table-column label="标准模型 / 官方 ID" min-width="190"><template #default="{ row }"><strong>{{ row.model_name }}</strong><span class="muted">{{ row.official_id }}</span></template></el-table-column>
            <el-table-column label="模型公司" min-width="130"><template #default="{ row }">{{ row.company || "未记录" }}</template></el-table-column>
            <el-table-column label="模型类型" min-width="110"><template #default="{ row }">{{ modelTypeLabels[row.model_type] || row.model_type || "未记录" }}</template></el-table-column>
            <el-table-column label="供应商接口模型 ID" min-width="180"><template #default="{ row }"><code>{{ row.supplier_model_id }}</code></template></el-table-column>
            <el-table-column label="部署区域／上架平台" min-width="180"><template #default="{ row }">{{ deploymentPlatform(row) }}</template></el-table-column>
            <el-table-column label="资源类型" min-width="120"><template #default="{ row }">{{ row.resource_type || "未填写" }}</template></el-table-column>
            <el-table-column label="采购系数" width="110"><template #default="{ row }">{{ coefficientText(row.coefficient) }}</template></el-table-column>
            <el-table-column label="连通结论" width="110"><template #default="{ row }">{{ resourceConnectivityConclusion(row.latest_connectivity) }}</template></el-table-column>
            <el-table-column label="连通耗时（ms）" width="130" align="left"><template #default="{ row }">{{ resourceConnectivityLatency(row.latest_connectivity) }}</template></el-table-column>
            <el-table-column label="评级" width="90"><template #default>未评级</template></el-table-column>
            <el-table-column label="最近上架时间" width="170"><template #default="{ row }">{{ row.admitted_at ? formatDateTime(row.admitted_at) : "未记录" }}</template></el-table-column>
            <el-table-column label="接入状态" width="110" fixed="right">
              <template #default="{ row }">
                <el-tag size="small" :type="stateTagType(accessState(row))">{{ accessStateLabel(row) }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="接入信息与测试" width="140" fixed="right">
              <template #default="{ row }">
                <el-button size="small" class="resource-action resource-action-neutral" @click.stop="accessLinesRow = row">接入信息与测试</el-button>
              </template>
            </el-table-column>
            <el-table-column label="资源操作" width="272" fixed="right">
              <template #default="{ row }">
                <div class="resource-actions">
                  <el-button size="small" class="resource-action resource-action-neutral" @click.stop="openInterfaceConfig(row)">正式配置</el-button>
                  <el-button v-if="canRegisterAccess(row)" size="small" class="resource-action resource-action-neutral"
                    :loading="accessBusyID === row.id" @click.stop="registerAccess(row)">登记接入</el-button>
                  <el-button v-if="canCancelAccess(row)" size="small" class="resource-action" type="danger" plain
                    @click.stop="cancelAccess(row)">取消接入</el-button>
                </div>
              </template>
            </el-table-column>
            <template #empty><el-empty description="该供应商暂无接入模型" :image-size="64" /></template>
          </el-table>

          <!-- 原型接入模型表下方没有「上下架登记历史」区块，按产品口径移除。 -->
        </el-tab-pane>
        <el-tab-pane label="档案与办理" name="profile" lazy>
          <div v-loading="profileLoading" class="supplier-tab-content">
            <el-alert v-if="profileError" :title="profileError" type="error" :closable="false"><el-button text @click="loadProfile">重试</el-button></el-alert>
            <template v-if="profile">
              <!-- 基础资料按原型做成两列表单：字段直接可编辑，保存时才入库（并记操作说明）。 -->
              <div ref="profileAnchor" class="supplier-profile-heading">
                <h3>基础资料</h3>
                <el-button v-if="profile.can_edit" type="primary" plain size="small" :loading="profileSaving" @click="saveProfileInline">保存修改</el-button>
              </div>
              <el-alert v-if="profile.audit_status === 'INCOMPLETE'" type="warning" :closable="false" show-icon
                :title="profile.can_edit ? '该供应商档案缺少建档／变更流水' : '该供应商档案缺少建档／变更流水，当前仅可查看'"
                :description="profile.can_edit
                  ? '档案内容本身完好。你具备维护权限，可以直接编辑；保存会自动重建一条基线流水。'
                  : '档案内容本身完好，当前账号仅可查看，需要具备维护权限的内部成员编辑保存后重建基线流水。'" />
              <el-alert v-else-if="!profile.can_edit" type="info" :closable="false" show-icon title="当前账号暂无供应商维护权限，档案为只读。" />
              <el-form label-position="top" class="profile-grid" :disabled="!profile.can_edit || profileSaving">
                <el-form-item label="公司名称"><el-input v-model="profileDraft.name" maxlength="128" /></el-form-item>
                <el-form-item label="内部备注名"><el-input v-model="profileDraft.internal_remark" maxlength="128" clearable placeholder="选填，仅内部查找与区分使用，门户不可见，可清空" /></el-form-item>
                <el-form-item label="统一社会信用代码"><el-input v-model="profileDraft.registration_no" maxlength="64" /></el-form-item>
                <el-form-item label="联系人（由供应商门户维护，内部仅查看）"><el-input :model-value="profileDraft.contact || '未填写'" disabled /></el-form-item>
                <el-form-item label="联系电话（由供应商门户维护，内部仅查看）"><el-input :model-value="profileDraft.phone || '未绑定'" disabled /></el-form-item>
                <el-form-item label="联系人职务（由供应商门户维护，内部仅查看）"><el-input :model-value="profileDraft.contact_title || '未填写'" disabled /></el-form-item>
                <el-form-item label="联系人邮箱（由供应商门户维护，内部仅查看）"><el-input :model-value="profileDraft.contact_email || '未绑定'" disabled /></el-form-item>
                <SubjectRegistrationFields v-model="profileDraft.registration_country" :deployment-node="profile?.deployment_node || ''" />
                <el-form-item label="备注" class="span-2"><el-input v-model="profileDraft.remark" type="textarea" :rows="2" maxlength="500" placeholder="选填，例如合作背景或特殊约定" /></el-form-item>
              </el-form>

              <!-- 主体默认商务与合规条款：原型是独立一块，全部可选自由文本，
                   占位文案只是提示（产品口径：示例不入库）。 -->
              <div class="supplier-profile-heading"><h3>主体默认商务与合规条款</h3></div>
              <p class="muted" style="margin:0 0 6px;font-size:12px">以下条款均可留空，填写后随主体档案保存；与合同、授信及正式采购价格相互独立。</p>
              <el-form label-position="top" class="profile-grid" :disabled="!profile.can_edit || profileSaving">
                <el-form-item label="默认账期"><el-input v-model="profileDraft.default_settlement" maxlength="128" placeholder="预付 / 月结 / T+30" /></el-form-item>
                <el-form-item label="默认付款方式"><el-input v-model="profileDraft.default_payment" maxlength="128" placeholder="银行转账 / 在线支付 / 其他" /></el-form-item>
                <el-form-item label="发票偏好"><el-input v-model="profileDraft.invoice_preference" maxlength="128" placeholder="专用发票 / 普通发票 / 其他" /></el-form-item>
                <el-form-item label="最低消费"><el-input v-model="profileDraft.min_consumption" maxlength="128" placeholder="无 / 金额 + 币种 + 周期" /></el-form-item>
                <el-form-item label="数据训练政策"><el-input v-model="profileDraft.data_training_policy" maxlength="128" placeholder="不用于训练 / 经授权使用 / 按协议约定" /></el-form-item>
                <el-form-item label="日志留存与删除策略"><el-input v-model="profileDraft.log_retention_policy" maxlength="128" placeholder="不留存 / 留存 X 天 / 按协议删除" /></el-form-item>
                <el-form-item label="默认 SLA"><el-input v-model="profileDraft.default_sla" maxlength="128" placeholder="99.9% / 按合同约定" /></el-form-item>
              </el-form>
              <el-alert v-if="profileSaveError" :title="profileSaveError" type="error" :closable="false" />
              <!-- 营业执照／企业证明：原型就是一个文件控件 + 当前状态，不放表格。 -->
              <SupplierPlatformServicesCard :supplier-id="supplierID" :can-manage="Boolean(profile?.can_edit)" />
              <div ref="qualificationsAnchor" class="supplier-qualification-heading"><h3>企业证明（只增不删，新证明按上传时间排在前面）</h3></div>
              <div v-loading="licenseLoading">
                <el-alert v-if="licenseError" :title="licenseError" type="error" :closable="false">
                  <el-button text @click="loadLicenses">重试</el-button>
                </el-alert>
                <el-table v-else-if="licenses.length" :data="licenses" size="small" class="license-table">
                  <el-table-column label="文件名" min-width="200" prop="name" />
                  <el-table-column label="上传人员" width="130">
                    <template #default="{ row }">{{ row.uploadedBy || "—" }}</template>
                  </el-table-column>
                  <el-table-column label="上传时间" width="170">
                    <template #default="{ row }">{{ row.uploadedAt ? formatDateTime(row.uploadedAt) : "—" }}</template>
                  </el-table-column>
                  <el-table-column label="操作" width="130">
                    <template #default="{ row }">
                      <el-button
                        v-if="row.id"
                        link
                        type="primary"
                        size="small"
                        :loading="licenseActionBusyId === `${row.id}:view`"
                        @click="openInternalLicenseFile(row, 'view')"
                      >查看</el-button>
                      <el-button
                        v-if="row.id"
                        link
                        type="primary"
                        size="small"
                        :loading="licenseActionBusyId === `${row.id}:download`"
                        @click="openInternalLicenseFile(row, 'download')"
                      >下载</el-button>
                      <span v-if="!row.id" class="muted">—</span>
                    </template>
                  </el-table-column>
                </el-table>
                <p v-else class="muted">暂无已上传的企业证明</p>
              </div>
              <!-- 合同与授信紧跟基础资料（原型顺序）；接入模型与办理状态在「接入模型」页签，这里不再重复。
                   从工作台合同授信待办进来时带上 flowContext：此时这里上传的资料绑定本批次，
                   并对非本批办理人自动转为只读（权限由 F12 面板按 flowContext 判定）。 -->
              <!-- 说明：这张表是供应商**档案级**的合同/授信历史，不是本批次办理记录。
                 本批次要在下方「当前办理范围」里新增，别在这里改历史。 -->
            <p class="muted" style="margin:0 0 8px;font-size:12px">以下是该供应商的历史合同与授信记录（档案）；本次申报的办理请在下方「当前办理范围」中新增。</p>
            <div ref="f12Anchor"><F12SubjectPanel v-if="profile" subject-type="SUPPLIER" :subject-id="profile.id" :can-manage="profile.can_edit" :flow-context="contractFlowContext" :flow-can-manage="contractCanHandle" :deployment-node="profile?.deployment_node || ''" :batch-platform="batchPlatform" layout="merged" :add-blocked-reason="addBlockedReason" @changed="loadProfile" /></div>

              <!-- 原型页脚的「未完成申请」：还在办理中的开通流程，可跳审批记录与操作流水。 -->
              <template v-if="hasOpenOnboarding">
                <h3 class="open-flow-title">未完成申请</h3>
                <div class="open-flow">
                  <span class="open-flow-text">
                    申请 {{ openNode?.submission_id ? `S${String(openNode.submission_id).padStart(8, "0")}` : "—" }}
                    · 技术 {{ flowSummary.admitted }}/{{ flowSummary.total }}
                    · 已接入 {{ flowSummary.admitted }}/{{ flowSummary.total }}
                    · 已取消 {{ flowSummary.canceled }}
                    · 商务：{{ flowSummary.contractDone ? "已完成" : "待完成" }}<template v-if="!flowSummary.contractDone && flowSummary.contractAssignee"> · {{ flowSummary.contractAssignee }}</template>
                  </span>
                  <span class="open-flow-actions">
                    <el-button link type="primary" @click="router.push({ path: `/internal/suppliers/${supplierID}/models`, query: { tab: 'quotes' } })">查看申请与审批</el-button>
                    <el-button link type="primary" @click="router.push({ path: `/internal/suppliers/${supplierID}/models`, query: { tab: 'operations' } })">查看办理历史</el-button>
                  </span>
                </div>
              </template>
            </template>
            <!-- 档案接口异常时的兜底：合同与授信是按主体 id 独立取数的，
                 不该被基础资料的加载失败连坐——从待办进来的人要的是先把商务办完。 -->
            <template v-else-if="contractFlowID">
              <div ref="f12Anchor">
                <F12SubjectPanel
                  v-if="contractFlow"
                  subject-type="SUPPLIER"
                  :subject-id="contractFlow.supplier_id || supplierID"
                  :can-manage="false"
                  :flow-context="contractFlowContext"
                  :flow-can-manage="contractCanHandle"
                  :batch-platform="batchPlatform"
                  layout="merged"
                  @changed="loadContractFlow"
                />
              </div>
            </template>

            <!-- 原型的「当前办理范围」：从工作台合同授信待办进来的落点，也是办理入口。
                 放在档案模板之外：档案接口异常时办理入口仍要在，否则待办点进来是一片错误提示。 -->
            <template v-if="contractFlowID">
              <h3 ref="contractAnchor" class="open-flow-title">当前办理范围</h3>
              <div v-loading="contractFlowLoading" class="contract-scope">
                <el-alert v-if="contractFlowError" :title="contractFlowError" type="error" show-icon :closable="false">
                  <el-button text @click="loadContractFlow">重试</el-button>
                </el-alert>
                <template v-else-if="contractFlow">
                  <p class="contract-scope-text">
                    申请 {{ contractFlow.id }}
                    · 技术 {{ flowSummary.admitted }}/{{ flowSummary.total }}
                    · 已接入 {{ flowSummary.admitted }}/{{ flowSummary.total }}
                    · 已取消 {{ flowSummary.canceled }}
                    · 商务：{{ contractDone ? "已完成" : "待完成" }}<template v-if="!contractDone && contractAssignee"> · 办理人 {{ contractAssignee }}</template>
                  </p>
                  <p class="contract-scope-hint">
                    本平台只登记办理结果：合同签署与授信开立在主体侧完成后，在这里上传资料并登记完成。
                    <template v-if="contractFlowContext">资料会记录到本批次（流程 R{{ contractFlowContext.expectedRevision }}）。</template>
                  </p>
                  <div class="contract-scope-actions">
                    <el-button v-if="!contractDone" type="primary" :disabled="!contractCanHandle" @click="contractDialogOpen = true">办理原商务事项</el-button>
                    <el-button v-else type="success" plain disabled>商务已完成</el-button>
                    <el-button link type="primary" @click="router.push({ path: `/internal/suppliers/${supplierID}/models`, query: { tab: 'operations' } })">查看办理记录</el-button>
                  </div>
                  <p v-if="!contractDone && !contractCanHandle" class="contract-scope-hint">
                    当前账号不是本批次商务办理人，只读查看；办理入口只对指定办理人开放。
                  </p>
                </template>
              </div>
            </template>
          </div>
        </el-tab-pane>
        <el-tab-pane label="申报与审批记录" name="quotes" lazy>
          <div v-loading="quoteLoading" class="supplier-tab-content">
            <p class="muted">当前主体的全部模型申报与改价记录，包含草稿、待审批、驳回、办理及已完成状态。</p>
            <div class="quote-record-filters">
              <label>申报类型<el-select v-model="quoteFilters.kind" clearable placeholder="全部" aria-label="申报类型" style="width:130px"><el-option label="模型新增" value="模型新增" /><el-option label="价格变更" value="价格变更" /></el-select></label>
              <label>处理状态<el-select v-model="quoteFilters.status" clearable placeholder="全部" aria-label="处理状态" style="width:150px"><el-option v-for="status in quoteStatusOptions" :key="status" :label="quoteStatusLabel(status)" :value="status" /></el-select></label>
              <label>提交时间<el-date-picker v-model="quoteFilters.range" type="daterange" value-format="YYYY-MM-DD" start-placeholder="开始" end-placeholder="结束" aria-label="提交时间" style="width:250px" /></label>
              <el-button @click="resetQuoteFilters">重置</el-button>
            </div>
            <el-alert v-if="quoteError" :title="quoteError" type="error" :closable="false"><el-button text @click="loadQuotes">重试</el-button></el-alert>
            <div v-else>
              <h3>待审核</h3>
              <!-- 列宽用 min-width：容器变宽时由各列分摊剩余空间，避免右侧留一大片空白。 -->
              <el-table :data="pendingQuoteRows" empty-text="暂无待审核申报" style="width:100%">
                <el-table-column prop="id" label="申报编号" min-width="120" />
                <el-table-column label="类型" min-width="120"><template #default="{ row }">{{ quoteKindLabel(row.kind) }}</template></el-table-column>
                <el-table-column label="模型数量" min-width="90"><template #default="{ row }">{{ row.rows.length }}</template></el-table-column>
                <el-table-column label="提交时间" min-width="160"><template #default="{ row }">{{ formatDateTime(row.submitted_at) }}</template></el-table-column>
                <el-table-column label="状态" min-width="120"><template #default="{ row }">{{ quoteStatusLabel(row.status) }}</template></el-table-column>
                <el-table-column label="审批结果" min-width="120"><template #default>—</template></el-table-column>
                <el-table-column label="操作" width="90" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="openQuote(row)">详情</el-button></template></el-table-column>
              </el-table>
              <h3>审批记录</h3>
              <el-table :data="decidedQuoteRows" empty-text="暂无审批记录" style="width:100%">
                <el-table-column prop="id" label="申请编号" min-width="120" />
                <el-table-column label="类型" min-width="110"><template #default="{ row }">{{ quoteKindLabel(row.kind) }}</template></el-table-column>
                <el-table-column label="模型数量" min-width="90"><template #default="{ row }">{{ row.rows.length }}</template></el-table-column>
                <el-table-column label="申请时间" min-width="160"><template #default="{ row }">{{ formatDateTime(row.submitted_at) }}</template></el-table-column>
                <el-table-column label="审批时间" min-width="160"><template #default="{ row }">{{ row.approved_at ? formatDateTime(row.approved_at) : '未记录' }}</template></el-table-column>
                <el-table-column label="审批结果" min-width="120"><template #default="{ row }">{{ row.approval_result || (["PROCESSING", "COMPLETED"].includes(row.status) ? "未记录" : "—") }}</template></el-table-column>
                <el-table-column label="审批人" min-width="110"><template #default="{ row }">{{ row.approver || '未记录' }}</template></el-table-column>
                <el-table-column label="操作" width="90" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="openQuote(row)">详情</el-button></template></el-table-column>
              </el-table>
            </div>
            <el-pagination v-if="quoteTotal" v-model:current-page="quotePage" :page-size="20" :total="quoteTotal" layout="total, prev, pager, next" @current-change="loadQuotes" />
          </div>
        </el-tab-pane>
        <el-tab-pane label="操作记录" name="operations" lazy>
          <div v-loading="operationLoading" class="supplier-tab-content">
            <p class="muted">汇总主体、资质、正式配置、合同、授信、资源及计划的操作摘要。</p>
            <div class="operation-filters">
              <label>操作人<el-select v-model="operationOperator" clearable filterable allow-create default-first-option placeholder="全部" aria-label="操作人" style="width:150px" @change="operationPage = 1; loadOperations()"><el-option v-for="name in [...new Set(operationRows.map(row => row.operator_name).filter(Boolean))]" :key="name" :label="name" :value="name" /></el-select></label>
              <label>操作类型<el-select v-model="operationCategory" clearable placeholder="全部" aria-label="操作记录业务分类" style="width:160px" @change="changeOperationCategory"><el-option v-for="category in supplierOperationCategories" :key="category" :value="category" :label="supplierOperationCategoryLabels[category]" /></el-select></label>
              <label>操作时间<el-date-picker v-model="operationRange" type="daterange" value-format="YYYY-MM-DD" start-placeholder="开始" end-placeholder="结束" aria-label="操作时间" style="width:250px" @change="operationPage = 1; loadOperations()" /></label>
              <el-button @click="resetOperationFilters">重置</el-button><el-button :loading="operationLoading" @click="loadOperations">刷新</el-button>
            </div>
            <el-alert v-if="operationError" :title="operationError" type="error" :closable="false"><el-button text @click="loadOperations">重试</el-button></el-alert>
            <el-table v-else :data="operationRows" empty-text="暂无操作记录"><el-table-column label="操作" min-width="170"><template #default="{ row }">{{ operationLabel(row) }}</template></el-table-column><el-table-column label="关联对象" min-width="210"><template #default="{ row }"><template v-if="row.resource_id"><strong>{{ row.supplier_model_id }}</strong><div class="muted">资源 {{ row.resource_id }} · {{ regionLabel(row.region) }}</div></template><template v-else><strong>{{ supplierOperationCategoryLabels[row.entity_type as SourceOperationType] }}</strong><div class="muted">对象 {{ row.entity_id }} · {{ row.supplier_name }}</div></template></template></el-table-column><el-table-column prop="operator_name" label="操作人" min-width="120"><template #default="{ row }">{{ row.operator_name || '未记录姓名' }}</template></el-table-column><el-table-column label="时间" min-width="170"><template #default="{ row }">{{ formatDateTime(row.created_at) }}</template></el-table-column><el-table-column prop="reason" label="说明" min-width="180"/><el-table-column label="详情" width="90"><template #default="{ row }"><el-button link type="primary" @click="openOperation(row)">查看</el-button></template></el-table-column></el-table>
            <el-pagination v-if="operationTotal" v-model:current-page="operationPage" :page-size="20" :total="operationTotal" layout="total, prev, pager, next" @current-change="loadOperations" />
          </div>
        </el-tab-pane>
      </el-tabs>
    </section>

  <el-dialog v-model="operationDetailOpen" append-to-body title="操作记录详情" width="min(600px, 94vw)">
    <el-descriptions v-if="operationDetail" :column="1" border>
      <el-descriptions-item label="操作">{{ operationLabel(operationDetail) }}</el-descriptions-item>
      <el-descriptions-item label="供应商">{{ operationDetail.supplier_name }} · {{ operationDetail.supplier_id }}</el-descriptions-item>
      <el-descriptions-item label="业务对象">{{ operationDetail.entity_id }}</el-descriptions-item>
      <el-descriptions-item label="操作人">{{ operationDetail.operator_name || '未记录姓名' }}</el-descriptions-item>
      <el-descriptions-item label="时间">{{ formatDateTime(operationDetail.created_at) }}</el-descriptions-item>
      <el-descriptions-item label="说明">{{ operationDetail.reason || '未记录' }}</el-descriptions-item>
    </el-descriptions>
    <p v-if="operationDetail?.entity_type === 'supplier_formal_config'" class="muted">正式配置维护请从接入模型的配置入口进入。</p>
    <template #footer><el-button @click="operationDetailOpen = false">关闭</el-button><el-button v-if="operationDetail && operationDetail.entity_type !== 'supplier_formal_config'" type="primary" @click="openOperationBusiness(operationDetail)">{{ operationDetail.resource_id ? '查看关联资源 / 计划' : '查看业务资料' }}</el-button></template>
  </el-dialog>
  <!-- 原型的「办理原商务事项」弹窗：上传合同/授信资料 + 完成说明 + 登记完成，
       与工作台原来的办理弹窗是同一个组件，保证两条入口的行为一致。 -->
  <SubmissionFlowDialog
    v-if="contractDialogOpen && contractFlowID"
    :key="`${contractFlowID}:${contractFlowContext?.expectedRevision ?? 0}`"
    :id="contractFlowID"
    node
    @close="contractDialogOpen = false"
    @changed="onContractChanged"
  />
  <el-dialog v-model="qualificationDialogOpen" append-to-body :title="editingQualification ? '维护供应商资质' : '上传供应商资质'" width="min(560px, 94vw)" :close-on-click-modal="false" :close-on-press-escape="!qualificationSaving && !qualificationReloading" :show-close="!qualificationSaving && !qualificationReloading">
    <el-form label-position="top" :disabled="qualificationSaving || qualificationReloading">
      <el-form-item label="资质名称"><el-input v-model="qualificationName" maxlength="128" :disabled="qualificationSaving" /></el-form-item>
      <template v-if="qualificationMetadataSupported">
        <el-form-item label="资质类型"><el-input v-model="qualificationType" maxlength="128" placeholder="按产品/审核口径填写" :disabled="qualificationSaving" /></el-form-item>
        <div class="qualification-validity"><el-form-item label="有效期起始"><el-input v-model="qualificationValidFrom" type="date" :disabled="qualificationSaving" /></el-form-item><el-form-item label="有效期截止"><el-input v-model="qualificationValidTo" type="date" :disabled="qualificationSaving" /></el-form-item></div>
        <el-alert title="审核状态由审核能力维护，此表单不会将新上传资料标记为通过。维护只追加修订号，不替换历史附件。" type="info" :closable="false" />
      </template>
      <el-form-item v-if="!editingQualification" label="资质附件"><el-upload accept=".pdf,.png,.jpg,.jpeg" :auto-upload="false" :show-file-list="false" :disabled="qualificationSaving" :on-change="chooseQualificationFile"><el-button :disabled="qualificationSaving">选择文件</el-button></el-upload><span class="muted">{{ qualificationFileDraft ? `${qualificationFileDraft.name} · ${(qualificationFileDraft.size / 1024).toFixed(0)} KiB` : "尚未选择文件" }}</span></el-form-item>
      <el-form-item label="操作说明"><el-input v-model="qualificationReason" maxlength="500" :disabled="qualificationSaving" /></el-form-item>
      <el-alert v-if="qualificationSubmittingError" :title="qualificationSubmittingError" :type="qualificationConflict ? 'warning' : 'error'" :closable="false">
        <el-button v-if="qualificationConflict && editingQualification" text :loading="qualificationReloading" :disabled="qualificationSaving" @click="refreshQualificationConflict">刷新最新修订并保留草稿</el-button>
      </el-alert>
    </el-form>
    <template #footer><el-button :disabled="qualificationSaving || qualificationReloading" @click="qualificationDialogOpen = false">取消</el-button><el-button type="primary" :loading="qualificationSaving" :disabled="qualificationSaving || qualificationReloading || qualificationConflict && !qualificationConflictReady" @click="saveQualification">{{ qualificationConflictReady ? '按最新修订重试' : '保存资质' }}</el-button></template>
  </el-dialog>

    <!-- 原型「接口配置 · 模型名」：三个字段与登记动作都由下面的面板渲染，弹窗只负责标题与证据入口。 -->
    <el-dialog v-if="ifaceRow" v-model="ifaceOpen" class="iface-dialog" :title="`正式配置 · ${ifaceRow.model_name}`" width="min(940px, 96vw)" top="6vh" append-to-body destroy-on-close :close-on-click-modal="false">
      <ResourceOperationsPanel :key="ifaceRow.id" :resource="ifaceRow" variant="plain" @updated="afterInterfaceChange" />
      <template #footer>
        <!-- 原型底部只有「关闭」+「完成当前模型技术登记」（后者在面板内），
             不再放「历史版本与证据」入口。 -->
        <el-button @click="ifaceOpen = false">关闭</el-button>
      </template>
    </el-dialog>

    <ResourceStateRegisterDialog v-if="registerVisible && registerRows.length" :key="`${registerKind}:${registerRows.map(row => row.id).join(',')}`" :rows="registerRows" :kind="registerKind" @close="registerVisible = false" @done="registerDone" />

    <ResourceAccessLinesDialog v-if="accessLinesRow && accessLinesRow.supplier_id === supplierID"
      :key="accessLinesRow.id" :resource="accessLinesRow" @close="closeAccessLines" />
    <ResourceDetailDrawer v-if="resourceDetailPanelEnabled && selected && activeTab === 'models'" :key="`${selected.id}:${selected.region}`" :id="selected.id" :region="selected.region" presentation="page" :expected-supplier-i-d="selected.supplier_id" :expected-model-i-d="selected.standard_model_id" initial-tab="profile" @close="clearSelected" @changed="load" />
  </section>
</template>

<style scoped>
.resource-actions { display: flex; align-items: center; gap: 6px; }
.resource-action { flex: 0 0 auto; height: 30px; padding-inline: 10px; border-radius: 6px; }
.resource-actions .resource-action { margin-left: 0; }
.resource-action-neutral {
  --el-button-hover-text-color: var(--el-text-color-primary);
  --el-button-hover-border-color: var(--el-border-color-darker);
  --el-button-hover-bg-color: var(--el-fill-color-light);
  --el-button-active-text-color: var(--el-text-color-primary);
  --el-button-active-border-color: var(--el-border-color-darker);
  --el-button-active-bg-color: var(--el-fill-color);
}
.flow-summary{display:flex;flex-wrap:wrap;gap:14px;margin:0 0 12px;padding:10px 12px;border:1px solid #e6ebee;border-radius:6px;background:#f8fafb;font-size:12px;color:#5b6270}
.supplier-access-page{color:var(--app-text-primary)}.back-button{margin-bottom:10px}.page-heading{display:flex;justify-content:space-between;align-items:flex-start;gap:20px;margin-bottom:18px}.page-heading h1{margin:7px 0;font-size:26px}.heading-title-row{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.page-heading p,.muted{color:var(--app-text-muted);font-size:12px}.eyebrow{color:var(--app-text-muted);font-size:11px;letter-spacing:.14em}.supplier-model-panel{padding:18px 20px}.muted{display:block;margin-top:4px}.supplier-tab-content{min-height:220px;padding:12px 0}.supplier-tab-content h3{margin:20px 0 10px;font-size:16px}.supplier-tab-content h4{margin:18px 0 8px}.supplier-profile{display:grid;grid-template-columns:160px minmax(0,1fr);gap:10px 20px;padding:12px 0}.supplier-profile dt{color:var(--app-text-muted)}.supplier-profile dd{margin:0;overflow-wrap:anywhere}.el-pagination{margin-top:18px;justify-content:flex-end}code{font-family:ui-monospace,SFMono-Regular,Consolas,monospace}@media(max-width:640px){.page-heading{align-items:flex-start}.supplier-model-panel{padding:12px}.supplier-profile{grid-template-columns:1fr;gap:6px}.supplier-profile dd{margin-bottom:10px}}
.supplier-profile-heading{display:flex;align-items:center;justify-content:space-between;gap:12px}.supplier-profile-heading h3{margin:20px 0 2px}
/* 基础资料：原型是两列表单，字段宽度随容器收缩。 */
.profile-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:0 24px;padding:10px 0 0}
.profile-grid :deep(.el-form-item){margin-bottom:14px}
.profile-grid :deep(.el-select),.profile-grid :deep(.el-input){width:100%}
.profile-grid .span-2{grid-column:1 / -1}
@media(max-width:820px){.profile-grid{grid-template-columns:1fr}}.qualification-validity{display:grid;grid-template-columns:1fr 1fr;gap:12px}
.supplier-qualification-heading{display:flex;align-items:baseline;justify-content:space-between;gap:12px;margin-top:24px}.supplier-qualification-heading h3{margin:0 0 10px}.qualification-list{min-height:90px}
.iface-form { margin-top: 14px; }
.state-history-title { margin: 22px 0 10px; font-size: 14px; }
.open-flow-title { margin: 26px 0 10px; font-size: 14px; }
.open-flow { display: flex; align-items: center; justify-content: space-between; gap: 16px; flex-wrap: wrap; padding: 14px 16px; border: 1px solid var(--el-border-color-light); border-radius: 8px; background: var(--el-fill-color-lighter); }
.open-flow-text { font-size: 13px; color: var(--app-text-muted); }
.open-flow-actions { display: flex; gap: 6px; }
/* 「当前办理范围」：工作台合同授信待办的落地块，样式沿用上面的未完成申请，避免又一套观感。 */
.contract-scope { padding: 14px 16px; border: 1px solid var(--el-border-color-light); border-radius: 8px; background: var(--el-fill-color-lighter); }
.contract-scope-text { margin: 0 0 8px; font-size: 13px; color: var(--app-text-muted); }
.contract-scope-hint { margin: 0 0 10px; font-size: 12px; color: var(--el-text-color-secondary); }
.contract-scope-actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.qualification-inline{display:flex;align-items:center;gap:12px;flex-wrap:wrap;min-height:44px;padding:4px 0}
/* 合同与授信是独立区块，和上方营业执照留出间距（原型也是分开的两块）。 */
.supplier-access-page :deep(.f12-subject-panel){margin-top:28px}
.qualification-file{color:var(--app-text-muted);font-size:13px}
.operation-filters{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:12px 0}.operation-filters label{display:flex;align-items:center;gap:8px;font-size:12px;white-space:nowrap}.quote-record-filters{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:12px 0}.quote-record-filters label{display:flex;align-items:center;gap:8px;font-size:12px;white-space:nowrap}.model-filters{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:0 0 12px}.model-filters label{display:flex;align-items:center;gap:8px;font-size:12px;white-space:nowrap}.operation-filters .el-select{max-width:220px}
</style>

<style>
/* 接口配置弹窗内嵌了配置与接入面板：限制高度、内部滚动（弹窗被 teleport 到 body，需全局选择器）。 */
.iface-dialog .el-dialog__body { max-height: 68vh; overflow-y: auto; }
/* 刚登记接入的行：3 秒淡绿底，随后自动恢复（只是"刚刚变化"的提示，不是状态） */
:deep(.el-table .row-just-changed > td) { background: var(--el-color-success-light-9, #f0f9eb) !important; transition: background-color .6s ease; }
</style>
