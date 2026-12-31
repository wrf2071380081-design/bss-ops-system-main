<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from "vue";
import Decimal from "decimal.js";
import { ElMessage } from "element-plus";
import SubjectCreditSummary from "./SubjectCreditSummary.vue";
import { supplierEntitiesApi } from "../../../api/supplierEntities";
import { formatDateTime } from "../../../domain/date";
import { formatAmount } from "../../../utils/format";
import { f12SubjectRecordsApi } from "../../../api/f12SupplierRecords";
import { fetchSubjectCredits, archiveSubjectCredit, type SubjectCreditTotal, type SubjectCreditUnrecorded } from "../../../api/subjectCreditLine";
import type { F12FlowWriteContext } from "../../../api/f12SupplierRecords";
import type { F12ContractRecord, F12CreditRecord, F12CurrentCredit, F12Platform, F12SubjectType } from "../../../api/f12SupplierRecords.contract";
import { normalizeF12CreditInput } from "../../../api/f12SupplierRecords.contract";
import type { F12ReadinessSnapshot } from "../../../api/f12Readiness.contract";
import { ApiError } from "../../../domain/common";
import { f12ErrorMessage } from "../../../domain/f12Errors";
import { canManageF12Subject } from "../../../domain/f12Permissions";

const props = defineProps<{
  subjectType: F12SubjectType; subjectId: string; canManage: boolean; flowContext?: F12FlowWriteContext;
  operators?: Array<{ id: number; name: string }>;
  flowCanManage?: boolean; readinessContext?: F12FlowWriteContext; layout?: "full" | "merged"; addBlockedReason?: string; deploymentNode?: string;
  /**
   * 本批次唯一适用的业务平台。由父组件按「该批次资源部署节点」算出：
   * 只有一个平台时传入 → 新增资料默认使用且锁定；多平台时传空 → 下拉可选（必选）。
   * 依据 12-page §228「平台沿用原办理或原资料；存在多个已核对的适用平台时新增须明确选择」，
   * 以及 01 §4.2「主体属性 ≠ 业务平台 ≠ 资源部署节点」——默认取部署节点，不取主体属性。
   */
  batchPlatform?: F12Platform | "";
}>();
const emit = defineEmits<{ (event: "refresh-flow-context"): void; (event: "changed"): void; (event: "readiness-change", ready: boolean): void }>();
// These flags only control the UI. Every write and attachment read is authorized again by the server.
const readinessContext = computed(() => props.readinessContext ?? props.flowContext);
const canManage = computed(() => canManageF12Subject(props.canManage, Boolean(props.flowContext), props.flowCanManage));
/**
 * 原型口径：按钮始终可见，无权限时点击给出明确提示（而不是整块消失）。
 * 之前 v-if="canManage" 把「新增/上传」整个藏掉，产品同事看到的就是「没有新增按钮」。
 */
function requireManage(): boolean {
  if (canManage.value) return true;
  ElMessage.warning("当前账号没有合同与授信维护权限（需主体责任人或当前办理人）；查看与下载不受限制。");
  return false;
}
/**
 * 附件下载：本版内部员工均可下载查看，不再跟随「维护权限」。
 * 服务端已同步放开读权限（supplypg.AuthorizeF12Read）；如需收紧，两端一起改回。
 */
const canDownloadAttachment = true;
const customerArchive = computed(() => props.subjectType === "CUSTOMER" && props.layout === "merged" && !props.flowContext);
const historyPageSize = 20;
const editingCredit = ref<F12CreditRecord | null>(null);
const attachmentNames = reactive(new Map<string, string>());
function attachmentName(fileID: string) {
  // 列表仅返回附件 ID。当前浏览器会话内可复用上传或下载时服务端确认过的原文件名。
  if (attachmentNames.has(fileID)) return attachmentNames.get(fileID);
  try { return sessionStorage.getItem("customer-attachment:" + fileID); } catch { return null; }
}
function rememberAttachment(fileID: string, name: string) {
  attachmentNames.set(fileID, name);
  try { sessionStorage.setItem("customer-attachment:" + fileID, name); } catch { /* 存储被禁用时仍可下载 */ }
}
const loading = ref(false), saving = ref(false), downloading = ref("");
const error = ref("");
const contractError = ref(""), creditError = ref(""), archiveError = ref(""), creditArchiveError = ref("");
const contractConflict = ref(false), contractConflictReady = ref(false);
const creditConflict = ref(false), creditConflictReady = ref(false);
const archiveConflict = ref(false), archiveConflictReady = ref(false);
const creditArchiveConflict = ref(false), creditArchiveConflictReady = ref(false);
const contractDataRefreshed = ref(false), archiveDataRefreshed = ref(false), creditArchiveDataRefreshed = ref(false);
const contracts = ref<F12ContractRecord[]>([]), contractPage = ref(1), contractTotal = ref(0);
const credits = ref<F12CreditRecord[]>([]), creditPage = ref(1), creditTotal = ref(0);
const currentCredits = ref<F12CurrentCredit[]>([]);
/** 按币种分别累计（需求 10）：不同币种绝不相加，所以是数组不是单值。 */
const creditTotals = ref<SubjectCreditTotal[]>([]);
const unrecordedCredit = ref<SubjectCreditUnrecorded[]>([]);
const loadedDeploymentNode = ref("");
const contractNodeCurrency = computed(() => {
  const node = props.deploymentNode ?? loadedDeploymentNode.value;
  return node === "CN" ? "CNY" : node === "OVERSEAS" ? "USD" : "";
});
const hasCreditForReview = computed(() => currentCredits.value.some(item => item.status !== "AVAILABLE"));
const readiness = ref<F12ReadinessSnapshot | null>(null), readinessError = ref("");
const contractDialog = ref(false), creditDialog = ref(false), archiveDialog = ref(false), creditArchiveDialog = ref(false);
const editingContract = ref<F12ContractRecord | null>(null), archiveTarget = ref<F12ContractRecord | null>(null);
/** 待作废的授信（当前最新版那一行）。 */
const creditArchiveTarget = ref<F12CreditRecord | null>(null);
const refreshedContract = ref<F12ContractRecord | null>(null);
const contractFile = ref<File | null>(null), creditFile = ref<File | null>(null);
const uploadedContractFile = ref<{ id: string; name: string } | null>(null), uploadedCreditFile = ref<{ id: string; name: string } | null>(null);
const contractUploadLifecycle = ref(""), contractWriteLifecycle = ref(""), creditUploadLifecycle = ref(""), creditWriteLifecycle = ref(""), archiveWriteLifecycle = ref(""), creditArchiveWriteLifecycle = ref("");
const contractForm = reactive({ amount: "", documentName: "", documentNo: "", reason: "", platforms: [] as F12Platform[], settlementCurrency: "" });
// 授信平台必选但不预选（国内/海外二选一）；历史数据为空表示未登记，只能看不能猜。
const creditForm = reactive({ amount: "", currency: "", documentName: "", documentNo: "", reason: "", platform: "" as F12Platform | "" });
const platformLabel = (value?: string) => value === "CN" ? "国内平台" : value === "OVERSEAS" ? "海外平台" : "未登记";
const platformsLabel = (values?: F12Platform[]) => (values && values.length ? values.map(platformLabel).join(" + ") : "未登记");
// 原型：币种不在表单里选，跟着主体走（国内人民币、海外美元），只在标签上体现。
// 原型里「备注」是可选的；留空时用默认说明，保证审计里不会出现空原因。
const contractReason = () => contractForm.reason.trim() || (editingContract.value ? "修订合同资料" : "上传合同资料");
const creditReason = () => creditForm.reason.trim() || "上传授信资料";
const archiveReason = ref("");
/** 授信作废原因（与合同归档分开存，避免共用 ref 把两边输入串掉）。 */
const creditArchiveReason = ref("");
let request: AbortController | undefined;
let sequence = 0;
let subjectEpoch = 0;

type SubjectSnapshot = { subjectType: F12SubjectType; subjectID: string; epoch: number; flowContext?: F12FlowWriteContext };

function captureSubject(): SubjectSnapshot {
  return {
    subjectType: props.subjectType,
    subjectID: props.subjectId,
    epoch: subjectEpoch,
    flowContext: props.flowContext ? { ...props.flowContext } : undefined,
  };
}

function isCurrentSubject(snapshot: SubjectSnapshot) {
  const current = props.flowContext;
  return snapshot.epoch === subjectEpoch && snapshot.subjectType === props.subjectType && snapshot.subjectID === props.subjectId &&
    snapshot.flowContext?.flowID === current?.flowID && snapshot.flowContext?.moduleKey === current?.moduleKey &&
    snapshot.flowContext?.expectedRevision === current?.expectedRevision;
}

function clearSubjectDrafts() {
  contractDialog.value = false; creditDialog.value = false; archiveDialog.value = false; creditArchiveDialog.value = false;
  contractFile.value = null; creditFile.value = null; uploadedContractFile.value = null; uploadedCreditFile.value = null;
  editingContract.value = null; editingCredit.value = null; archiveTarget.value = null; creditArchiveTarget.value = null;
  refreshedContract.value = null;
  contractError.value = ""; creditError.value = ""; archiveError.value = ""; creditArchiveError.value = "";
  clearContractConflict(); clearCreditConflict(); clearArchiveConflict(); clearCreditArchiveConflict();
  saving.value = false; downloading.value = "";
  readiness.value = null; readinessError.value = "";
}

function clearSubjectProjection() {
  contracts.value = []; contractTotal.value = 0; contractPage.value = 1;
  credits.value = []; creditTotal.value = 0; creditPage.value = 1; currentCredits.value = []; creditTotals.value = []; unrecordedCredit.value = []; loadedDeploymentNode.value = "";
  error.value = "";
}

function newLifecycle(prefix: string) {
  const token = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  return `${prefix}:${props.subjectType}:${props.subjectId}:${token}`;
}

function isRevisionConflict(value: unknown) {
  return value instanceof ApiError && value.httpStatus === 409;
}

function clearContractConflict() { contractConflict.value = false; contractConflictReady.value = false; refreshedContract.value = null; contractDataRefreshed.value = false; }
function clearCreditConflict() { creditConflict.value = false; creditConflictReady.value = false; }
function clearArchiveConflict() { archiveConflict.value = false; archiveConflictReady.value = false; archiveDataRefreshed.value = false; }
function clearCreditArchiveConflict() { creditArchiveConflict.value = false; creditArchiveConflictReady.value = false; creditArchiveDataRefreshed.value = false; }

watch(() => [readinessContext.value?.flowID, readinessContext.value?.moduleKey, readinessContext.value?.expectedRevision] as const, ([flowID, moduleKey, revision], previous) => {
  if (flowID === previous[0] && moduleKey === previous[1] && revision === previous[2]) return;
  readiness.value = null; readinessError.value = "";
  if (flowID !== previous[0] || moduleKey !== previous[1]) clearSubjectDrafts();
  if (!flowID || !moduleKey || !revision) { void load(); return; }
  if (contractConflict.value) {
    contractConflictReady.value = contractDataRefreshed.value;
    contractWriteLifecycle.value = newLifecycle(editingContract.value ? "contract-revision" : "contract-create");
    contractError.value = `办理上下文已刷新到 R${revision}。草稿仍保留，请核对后再次保存。`;
  }
  if (creditConflict.value) {
    creditConflictReady.value = true;
    creditWriteLifecycle.value = newLifecycle("credit-version");
    creditError.value = `办理上下文已刷新到 R${revision}。草稿仍保留，请核对后再次保存。`;
  }
  if (archiveConflict.value) {
    archiveConflictReady.value = archiveDataRefreshed.value;
    archiveWriteLifecycle.value = newLifecycle("contract-archive");
    archiveError.value = `办理上下文已刷新到 R${revision}。请核对合同状态后再次归档。`;
  }
  void load();
});

async function load() {
  emit('readiness-change',false);
  request?.abort();
  const current = request = new AbortController();
  const currentSequence = ++sequence;
  loading.value = true;
  error.value = "";
  try {
    const [contractResult, creditResult, supplier] = await Promise.all([
      f12SubjectRecordsApi.contracts(props.subjectType, props.subjectId, current.signal, contractPage.value, historyPageSize),
      fetchSubjectCredits({ subjectType: props.subjectType, subjectID: props.subjectId, signal: current.signal, page: creditPage.value, size: historyPageSize }),
      props.subjectType === "SUPPLIER" && props.deploymentNode === undefined
        ? supplierEntitiesApi.get(props.subjectId, current.signal).catch(() => undefined)
        : undefined,
    ]);
    if (currentSequence !== sequence || current.signal.aborted) return;
    // 合并页要能找到被历史版本挤到后页的有效合同，以及已作废授信的末版号。
    const collectPages = async <T,>(first: { list: T[]; total: number }, fetchPage: (page: number) => Promise<{ list: T[] }>) => {
      if (!customerArchive.value) return first.list;
      const rows = [...first.list];
      for (let page = 2; rows.length < first.total && !current.signal.aborted; page++) {
        const next = await fetchPage(page);
        if (!next.list.length) break;
        rows.push(...next.list);
      }
      return rows;
    };
    const [contractList, creditList] = await Promise.all([
      collectPages(contractResult, page => f12SubjectRecordsApi.contracts(props.subjectType, props.subjectId, current.signal, page, historyPageSize)),
      collectPages(creditResult, page => fetchSubjectCredits({ subjectType: props.subjectType, subjectID: props.subjectId, signal: current.signal, page, size: historyPageSize })),
    ]);
    if (currentSequence !== sequence || current.signal.aborted) return;
    contracts.value = contractList;
    contractTotal.value = contractResult.total;
    credits.value = creditList;
    creditTotal.value = creditResult.total;
    currentCredits.value = creditResult.current;
    creditTotals.value = creditResult.totals;
    unrecordedCredit.value = creditResult.unrecorded;
    loadedDeploymentNode.value = supplier?.deployment_node || "";
    readiness.value = null;
    readinessError.value = "";
    const flowContext = readinessContext.value;
    if (flowContext) {
      try {
        const result = await f12SubjectRecordsApi.readiness(props.subjectType, props.subjectId, flowContext, current.signal);
        if (currentSequence !== sequence || current.signal.aborted) return;
        if (result.source_flow_revision !== flowContext.expectedRevision) {
          readinessError.value = `办理流程已更新到 R${result.source_flow_revision}，当前页面为 R${flowContext.expectedRevision}；请从待办重新进入。`;
          emit("refresh-flow-context");
        } else {
          readiness.value = result;
          emit('readiness-change',result.ready);
        }
      } catch (value) {
        if (currentSequence === sequence && !current.signal.aborted) readinessError.value = value instanceof Error ? value.message : "办理资料齐备状态暂时无法加载。";
      }
    }
  } catch (value) {
    if (currentSequence === sequence && !current.signal.aborted) error.value = value instanceof Error ? value.message : "合同与授信暂时无法加载。";
  } finally {
    if (currentSequence === sequence && !current.signal.aborted) loading.value = false;
  }
}

function openCreateContract() {
  if (!canManage.value || saving.value || loading.value || error.value) return;
  contractError.value = ""; clearContractConflict();
  editingContract.value = null; editingCredit.value = null;
  contractForm.amount = ""; contractForm.documentName = ""; contractForm.documentNo = ""; contractForm.reason = "";
  contractForm.settlementCurrency = props.subjectType === "SUPPLIER" ? contractNodeCurrency.value : "";
  // 本批次只有一个平台时沿用并锁定（多个平台才需要明确选择）。
  contractForm.platforms = props.batchPlatform ? [props.batchPlatform] : [];
  contractFile.value = null; uploadedContractFile.value = null;
  contractUploadLifecycle.value = newLifecycle("contract-attachment"); contractWriteLifecycle.value = newLifecycle("contract-create"); contractDialog.value = true;
}
function openReviseContract(row: F12ContractRecord) {
  if (!canManage.value || saving.value || loading.value || error.value || !row.contract_key || row.is_latest !== true || row.status === "ARCHIVED") return;
  contractError.value = ""; clearContractConflict();
  editingCredit.value = null;
  editingContract.value = row;
  contractForm.amount = row.amount ?? ""; contractForm.documentName = row.document_name || ""; contractForm.documentNo = row.document_no || ""; contractForm.reason = "";
  contractForm.settlementCurrency = row.settlement_currency || "";
  // 续版默认沿用上一版的适用范围（后端也会兜底继承，这里只是让界面如实显示）。
  contractForm.platforms = [...(row.applies_to_platforms ?? [])];
  contractFile.value = null; uploadedContractFile.value = null;
  contractUploadLifecycle.value = newLifecycle("contract-attachment"); contractWriteLifecycle.value = newLifecycle("contract-revision"); contractDialog.value = true;
}
function onContractFileChange(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0] || null;
  contractFile.value = file; uploadedContractFile.value = null;
  contractUploadLifecycle.value = newLifecycle("contract-attachment");
  contractWriteLifecycle.value = newLifecycle(editingContract.value ? "contract-revision" : "contract-create");
  if (file && (file.size < 1 || file.size > 2 * 1024 * 1024)) {
    contractFile.value = null;
    (event.target as HTMLInputElement).value = "";
    contractError.value = "附件必须在 1 字节到 2 MiB 之间。";
  } else if (file && !/\.(docx?|pdf|png|jpe?g)$/i.test(file.name)) {
    contractFile.value = null; (event.target as HTMLInputElement).value = "";
    contractError.value = "仅支持 Word（.doc、.docx）、PDF、PNG 或 JPEG 附件。";
  } else {
    contractError.value = "";
  }
}
function onCreditFileChange(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0] || null;
  creditFile.value = file; uploadedCreditFile.value = null;
  creditUploadLifecycle.value = newLifecycle("credit-attachment");
  creditWriteLifecycle.value = newLifecycle("credit-version");
  if (file && (file.size < 1 || file.size > 2 * 1024 * 1024)) {
    creditFile.value = null;
    (event.target as HTMLInputElement).value = "";
    creditError.value = "附件必须在 1 字节到 2 MiB 之间。";
  } else if (file && !/\.(docx?|pdf|png|jpe?g)$/i.test(file.name)) {
    creditFile.value = null; (event.target as HTMLInputElement).value = "";
    creditError.value = "仅支持 Word（.doc、.docx）、PDF、PNG 或 JPEG 附件。";
  } else {
    creditError.value = "";
  }
}

function openCreditDialog() {
  if (!canManage.value || saving.value || loading.value || error.value) return;
  editingCredit.value = null;
  creditError.value = ""; clearCreditConflict();
  creditForm.amount = ""; creditForm.currency = ""; creditForm.documentName = ""; creditForm.documentNo = ""; creditForm.reason = "";
  creditForm.platform = props.batchPlatform || "";
  creditFile.value = null; uploadedCreditFile.value = null;
  creditUploadLifecycle.value = newLifecycle("credit-attachment"); creditWriteLifecycle.value = newLifecycle("credit-version"); creditDialog.value = true;
}

async function getContractFileID(snapshot: SubjectSnapshot): Promise<string | null> {
  if (!isCurrentSubject(snapshot)) return null;
  if (uploadedContractFile.value) return uploadedContractFile.value.id;
  if (contractFile.value) {
    const uploaded = await f12SubjectRecordsApi.uploadAttachment(snapshot.subjectType, snapshot.subjectID, "CONTRACT", contractFile.value, contractReason(), contractUploadLifecycle.value, snapshot.flowContext);
    if (!isCurrentSubject(snapshot)) return null;
    uploadedContractFile.value = uploaded;
    return uploaded.id;
  }
  if (editingContract.value?.file_id) return editingContract.value.file_id;
  throw new Error("首次登记合同必须上传 Word、PDF、PNG 或 JPEG 附件。");
}

async function saveContract() {
  if (!canManage.value || saving.value || loading.value || error.value) return;
  if (contractConflict.value && !contractConflictReady.value) return;
  if (!contractForm.documentName.trim() || !contractForm.documentNo.trim()) {
    contractError.value = "请填写资料名称和资料编号。"; return;
  }
  if (!editingContract.value && !contractForm.settlementCurrency) {
    contractError.value = props.subjectType === "SUPPLIER" ? "供应商部署节点待核对，无法确定新合同币种。" : "请选择合同实际约定的币种。";
    return;
  }
  const amount = contractForm.amount.trim();
  if (amount && !/^(0|[1-9]\d{0,17})(\.\d{1,2})?$/.test(amount)) {
    contractError.value = "合同金额须为非负数，整数最多 18 位，小数最多两位。";
    return;
  }
  const snapshot = captureSubject();
  const lifecycle = contractWriteLifecycle.value;
  saving.value = true; contractError.value = "";
  try {
    const fileID = await getContractFileID(snapshot);
    if (!fileID || !isCurrentSubject(snapshot)) return;
    const input = { subjectType: snapshot.subjectType, subjectID: snapshot.subjectID, documentName: contractForm.documentName, documentNo: contractForm.documentNo, fileID, reason: contractReason(), appliesToPlatforms: [...contractForm.platforms], settlementCurrency: contractForm.settlementCurrency, amount };
    if (editingContract.value) {
      await f12SubjectRecordsApi.reviseContract(editingContract.value.contract_key!, editingContract.value.version, input, lifecycle, snapshot.flowContext);
    } else {
      await f12SubjectRecordsApi.createContract(input, lifecycle, snapshot.flowContext);
    }
    if (!isCurrentSubject(snapshot)) return;
    if (customerArchive.value && uploadedContractFile.value) rememberAttachment(fileID, uploadedContractFile.value.name);
    contractDialog.value = false; contractPage.value = 1; emit("changed"); await load();
    if (!isCurrentSubject(snapshot)) return;
    ElMessage.success("合同资料已保存为新版本。");
  } catch (value) {
    if (!isCurrentSubject(snapshot)) return;
    contractError.value = f12ErrorMessage(value, "合同资料保存失败。");
    if (isRevisionConflict(value)) { contractConflict.value = true; contractConflictReady.value = false; contractDataRefreshed.value = false; refreshedContract.value = null; }
    else clearContractConflict();
  } finally { if (isCurrentSubject(snapshot)) saving.value = false; }
}

async function refreshContractConflict() {
  if (loading.value || saving.value) return;
  const snapshot = captureSubject();
  const contractKey = editingContract.value?.contract_key;
  contractConflictReady.value = false;
  contractDataRefreshed.value = false;
  let latest: F12ContractRecord | null = null;
  try { if (contractKey) latest = await loadLatestContract(contractKey); else await load(); }
  catch (value) { if (isCurrentSubject(snapshot)) contractError.value = f12ErrorMessage(value, "刷新最新合同失败，草稿仍保留。"); return; }
  if (!isCurrentSubject(snapshot)) return;
  if (error.value) { contractError.value = `刷新失败：${error.value}；当前草稿仍保留。`; return; }
  if (contractKey) {
    if (!latest || latest.status === "ARCHIVED") {
      contractConflictReady.value = false;
      contractError.value = "该合同已变化或归档。草稿已保留，请取消后核对最新历史记录。";
      return;
    }
    editingContract.value = latest;
    if (props.subjectType === "SUPPLIER") contractForm.settlementCurrency = latest.settlement_currency || "";
    refreshedContract.value = latest;
    contractError.value = `已刷新到合同版本 V${latest.version}；草稿及已上传附件均保留。核对后可按新版本重试。`;
  } else {
    contractError.value = "合同列表已刷新；草稿及已上传附件均保留，请核对是否已有相同资料。";
  }
  contractWriteLifecycle.value = newLifecycle(editingContract.value ? "contract-revision" : "contract-create");
  contractDataRefreshed.value = true;
  if (props.flowContext) {
    emit("refresh-flow-context");
    contractError.value += " 已请求办理入口刷新流程版本；收到新版本前不能重试。";
  } else {
    contractConflictReady.value = true;
  }
}

async function loadLatestContract(contractKey: string) {
  request?.abort();
  const current = request = new AbortController(), currentSequence = ++sequence;
  const snapshot = captureSubject();
  loading.value = true;
  try {
    return await f12SubjectRecordsApi.latestContract(snapshot.subjectType, snapshot.subjectID, contractKey, current.signal);
  } finally { if (currentSequence === sequence && !current.signal.aborted) loading.value = false; }
}

function openArchive(row: F12ContractRecord) {
  if (!canManage.value || saving.value || loading.value || error.value || !row.contract_key || row.is_latest !== true || row.status === "ARCHIVED") return;
  archiveError.value = ""; clearArchiveConflict(); archiveTarget.value = row; archiveReason.value = ""; archiveWriteLifecycle.value = newLifecycle("contract-archive"); archiveDialog.value = true;
}
async function archiveContract() {
  const row = archiveTarget.value;
  if (!canManage.value || loading.value || error.value) return;
  if (archiveConflict.value && !archiveConflictReady.value) return;
  if (!row || !archiveReason.value.trim() || saving.value) { archiveError.value = "请填写归档原因。"; return; }
  const snapshot = captureSubject();
  const lifecycle = archiveWriteLifecycle.value;
  saving.value = true; archiveError.value = "";
  try {
    await f12SubjectRecordsApi.archiveContract(row, archiveReason.value, lifecycle, snapshot.flowContext);
    if (!isCurrentSubject(snapshot)) return;
    archiveDialog.value = false; emit("changed"); await load();
    if (!isCurrentSubject(snapshot)) return;
    ElMessage.success("合同已归档，历史版本已保留。");
  } catch (value) {
    if (!isCurrentSubject(snapshot)) return;
    archiveError.value = f12ErrorMessage(value, "合同归档失败。");
    if (isRevisionConflict(value)) { archiveConflict.value = true; archiveConflictReady.value = false; archiveDataRefreshed.value = false; }
    else clearArchiveConflict();
  }
  finally { if (isCurrentSubject(snapshot)) saving.value = false; }
}

async function refreshArchiveConflict() {
  if (loading.value || saving.value || !archiveTarget.value?.contract_key) return;
  const snapshot = captureSubject();
  const key = archiveTarget.value.contract_key;
  archiveConflictReady.value = false;
  archiveDataRefreshed.value = false;
  let latest: F12ContractRecord | null;
  try { latest = await loadLatestContract(key); }
  catch (value) { if (isCurrentSubject(snapshot)) archiveError.value = f12ErrorMessage(value, "刷新最新合同失败，归档原因仍保留。"); return; }
  if (!isCurrentSubject(snapshot)) return;
  if (!latest || latest.status === "ARCHIVED") {
    archiveConflictReady.value = false;
    archiveError.value = "该合同已变化或归档，请关闭弹窗后核对最新记录。";
    return;
  }
  archiveTarget.value = latest;
  archiveDataRefreshed.value = true;
  archiveWriteLifecycle.value = newLifecycle("contract-archive");
  if (props.flowContext) {
    archiveConflictReady.value = false;
    emit("refresh-flow-context");
    archiveError.value = `已刷新到合同版本 V${latest.version}；归档原因保留。已请求办理入口刷新流程版本，收到新版本前不能重试。`;
  } else {
    archiveConflictReady.value = true;
    archiveError.value = `已刷新到合同版本 V${latest.version}；归档原因保留。核对后可按新版本重试。`;
  }
}

/**
 * 打开「作废授信」弹窗。
 *
 * 只允许作废「当前有效」的那一行：status=AVAILABLE 且拿得到 record.id。
 * 作废是改状态而不是加版本，所以必须带当前 version 做乐观锁（后端 409 时代价最小）。
 */
function openCreditArchive(row: F12CurrentCredit) {
  const record = row.record;
  if (!canManage.value || saving.value || loading.value || error.value || !record || row.status !== "AVAILABLE") return;
  creditArchiveError.value = ""; clearCreditArchiveConflict();
  creditArchiveTarget.value = record; creditArchiveReason.value = ""; creditArchiveWriteLifecycle.value = newLifecycle("credit-archive"); creditArchiveDialog.value = true;
}

/**
 * 作废当前授信（需求 10）。
 *
 * 401/409 与合同归档同一套处理：409 = 版本已变（别人追加了新版），
 * 必须让用户先刷新核对再决定，不能自动重试——否则作废的可能不是他看见的那一版。
 */
async function archiveCredit() {
  const record = creditArchiveTarget.value;
  if (!canManage.value || loading.value || error.value || !record) return;
  if (creditArchiveConflict.value && !creditArchiveConflictReady.value) return;
  if (!creditArchiveReason.value.trim() || saving.value) { creditArchiveError.value = "请填写作废原因。"; return; }
  const snapshot = captureSubject();
  const lifecycle = creditArchiveWriteLifecycle.value;
  saving.value = true; creditArchiveError.value = "";
  try {
    await archiveSubjectCredit({ record, reason: creditArchiveReason.value, lifecycle, flowContext: snapshot.flowContext });
    if (!isCurrentSubject(snapshot)) return;
    creditArchiveDialog.value = false; emit("changed"); await load();
    if (!isCurrentSubject(snapshot)) return;
    ElMessage.success("授信已作废，历史版本仍可查看。");
  } catch (value) {
    if (!isCurrentSubject(snapshot)) return;
    creditArchiveError.value = f12ErrorMessage(value, "授信作废失败。");
    if (isRevisionConflict(value)) { creditArchiveConflict.value = true; creditArchiveConflictReady.value = false; creditArchiveDataRefreshed.value = false; }
    else clearCreditArchiveConflict();
  } finally { if (isCurrentSubject(snapshot)) saving.value = false; }
}

/** 409 之后刷新当前额度：拿最新 version 覆盖目标，让用户确认后再点一次。 */
async function refreshCreditArchiveConflict() {
  if (loading.value || saving.value || !creditArchiveTarget.value) return;
  const snapshot = captureSubject();
  await load();
  if (!isCurrentSubject(snapshot)) return;
  if (error.value) { creditArchiveError.value = `刷新失败：${error.value}；作废原因保留。`; return; }
  const target = creditArchiveTarget.value;
  const latest = currentCredit(target.currency, target.platform);
  if (!latest || latest.status !== "AVAILABLE" || !latest.record) {
    creditArchiveConflictReady.value = false;
    creditArchiveError.value = "该授信已变化或已作废，请关闭弹窗后核对最新记录。";
    return;
  }
  creditArchiveTarget.value = latest.record;
  creditArchiveDataRefreshed.value = true;
  creditArchiveWriteLifecycle.value = newLifecycle("credit-archive");
  if (props.flowContext) {
    creditArchiveConflictReady.value = false;
    emit("refresh-flow-context");
    creditArchiveError.value = `已刷新到 ${latest.currency} · ${platformLabel(latest.platform || undefined)} 版本 V${latest.latest_version ?? latest.record.version}；作废原因保留，收到流程新版本前不能重试。`;
  } else {
    creditArchiveConflictReady.value = true;
    creditArchiveError.value = `已刷新到 ${latest.currency} · ${platformLabel(latest.platform || undefined)} 版本 V${latest.latest_version ?? latest.record.version}；作废原因保留，核对后可重试。`;
  }
}

// 授信的唯一键是「币种 + 平台」：同主体国内/海外是两份，不能只按币种取。
function currentCredit(currency: string, platform?: F12Platform | "") {
  return currentCredits.value.find(row => row.currency === currency && (row.platform ?? "") === (platform ?? ""));
}
function creditStatusLabel(status: F12CurrentCredit["status"]) {
  if (status === "AVAILABLE") return "有效";
  if (status === "AMBIGUOUS_VERSION") return "版本不明确，需核对";
  return "历史金额无效，需核对";
}
function contractAmount(row: F12ContractRecord) {
  const currency = row.settlement_currency || "币种未记录";
  return row.amount ? formatAmount(row.amount) + " " + currency : currency;
}
function creditAmount(record?: F12CreditRecord) { return record ? `${record.amount} ${record.currency}` : "不可确认"; }

// ---- 合并视图（原型「档案与办理 → 合同与授信」是一张表）----
// 客户与供应商的档案页使用合并布局，历史维护保留完整布局。
const isMerged = computed(() => props.layout === "merged");
type MergedRow = {
  key: string; kind: "CONTRACT" | "CREDIT"; name: string; documentName: string; documentNo: string;
  quota: string; createdAt: string; operator: string; note: string; fileID?: string;
  /** 适用业务平台文案；空值统一显示「未登记」，不允许留白（否则看起来像漏填）。 */
  platform: string;
  version: number; latest: boolean; versions: number;
  contract?: F12ContractRecord; credit?: F12CreditRecord;
};
const latestCreditVersion = (currency: string, platform?: F12Platform) =>
  Math.max(0, ...credits.value.filter(row => row.currency === currency && (row.platform ?? "") === (platform ?? "")).map(row => row.version));
function expectedCreditVersion(currency: string, platform: F12Platform | "") {
  const current = currentCredit(currency, platform);
  // 作废后 current_credit 不再返回该条，但后端要求以上次作废的版本号续版。
  return current?.latest_version ?? current?.record?.version ??
    (props.subjectType === "CUSTOMER" ? latestCreditVersion(currency, platform || undefined) : 0);
}
const mergedRows = computed<MergedRow[]>(() => {
  const rows: MergedRow[] = [];
  for (const row of contracts.value) {
    rows.push({
      key: `contract-${row.id}`, kind: "CONTRACT", name: `合同 · ${row.document_name || "未记录名称"}`,
      documentName: row.document_name || "contract.pdf", documentNo: row.document_no || "—", quota: contractAmount(row),
      createdAt: row.created_at, operator: row.created_by || "—", note: row.reason || "未记录",
      fileID: row.file_id, version: row.version, latest: row.is_latest === true,
      platform: platformsLabel(row.applies_to_platforms),
      versions: contracts.value.filter(item => (item.document_no || item.id) === (row.document_no || row.id)).length,
      contract: row,
    });
  }
  const creditRows = customerArchive.value
    ? currentCredits.value.flatMap(item => item.record ? [item.record] : [])
    : credits.value;
  for (const row of creditRows) {
    rows.push({
      key: `credit-${row.id}`, kind: "CREDIT", name: props.subjectType === "CUSTOMER" ? "授信 · " + (row.document_name || "未记录名称") : `授信 · ${row.currency}${row.platform ? ` · ${platformLabel(row.platform)}` : ""}`,
      documentName: row.document_name || "credit.pdf", documentNo: row.document_no || "—",
      quota: creditAmount(row), createdAt: row.created_at, operator: row.created_by || "—",
      note: row.reason || "未记录", fileID: row.file_id, version: row.version,
      platform: platformLabel(row.platform),
      latest: props.subjectType === "CUSTOMER"
        ? currentCredit(row.currency, row.platform)?.record?.id === row.id && row.status !== "ARCHIVED"
        : row.version === latestCreditVersion(row.currency, row.platform),
      versions: credits.value.filter(item => item.currency === row.currency && (item.platform ?? "") === (row.platform ?? "")).length,
      credit: row,
    });
  }
  return rows.sort((a, b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0));
});
// 客户档案只陈列当前有效资料。全部版本仍可从历史与维护查看。
const sortKey = ref<"name" | "documentNo" | "quota" | "createdAt" | "operator" | "note">();
const sortAscending = ref(true);
const documentHeaders = [
  ["name", "类型 / 名称"], ["documentNo", "资料编号"], ["quota", "金额 / 币种"],
  ["createdAt", "时间"], ["operator", "操作人"], ["note", "备注"],
] as const;
function sortDocuments(key: typeof sortKey.value) {
  if (sortKey.value !== key) { sortKey.value = key; sortAscending.value = true; }
  else if (sortAscending.value) sortAscending.value = false;
  else sortKey.value = undefined;
}
const activeDocuments = computed(() => {
  const rows = mergedRows.value.filter(row => row.latest && row.contract?.status !== "ARCHIVED").map(row => ({
    ...row,
    quota: row.credit ? formatAmount(row.credit.amount) + " " + row.credit.currency : row.quota,
    operator: props.operators?.find(person => String(person.id) === row.operator)?.name || row.operator,
    note: ["上传授信资料", "上传合同资料", "修订合同资料"].includes(row.note) ? "未记录" : row.note,
  }));
  const key = sortKey.value;
  if (!key) return rows;
  return rows.sort((a, b) => {
    if (key === "quota") {
      const currency = (row: MergedRow) => row.credit?.currency || row.contract?.settlement_currency || "";
      const amount = (row: MergedRow) => new Decimal(row.credit?.amount || row.contract?.amount || "-1");
      return (currency(a).localeCompare(currency(b)) || amount(a).cmp(amount(b))) * (sortAscending.value ? 1 : -1);
    }
    return a[key].localeCompare(b[key], "zh-CN", { numeric: true }) * (sortAscending.value ? 1 : -1);
  });
});

const documentVisible = computed({
  get: () => contractDialog.value || creditDialog.value,
  set: visible => { if (!visible) { contractDialog.value = false; creditDialog.value = false; } },
});
const documentEditing = computed(() => creditDialog.value ? editingCredit.value : editingContract.value);
const documentForm = computed(() => creditDialog.value ? creditForm : contractForm);
const documentCurrency = computed({
  get: () => creditDialog.value ? creditForm.currency : contractForm.settlementCurrency,
  set: value => { if (creditDialog.value) creditForm.currency = value; else contractForm.settlementCurrency = value; },
});
const documentPlatform = computed<F12Platform | "">({
  get: () => creditDialog.value ? creditForm.platform : contractForm.platforms[0] || "",
  set: value => { if (creditDialog.value) creditForm.platform = value; else contractForm.platforms = value ? [value] : []; },
});
function switchDocument(event: Event) {
  if (documentEditing.value || saving.value) return;
  const toCredit = (event.target as HTMLSelectElement).value === "CREDIT";
  if (toCredit === creditDialog.value) return;
  const { amount, documentName, documentNo, reason } = documentForm.value;
  const currency = documentCurrency.value, platform = documentPlatform.value;
  const file = creditDialog.value ? creditFile.value : contractFile.value;
  if (toCredit) {
    openCreditDialog();
    contractDialog.value = false;
    creditFile.value = file;
  } else {
    openCreateContract();
    creditDialog.value = false;
    contractFile.value = file;
  }
  Object.assign(documentForm.value, { amount, documentName, documentNo, reason });
  documentCurrency.value = currency;
  documentPlatform.value = platform;
}
function editDocument(row: MergedRow) {
  if (!requireManage() || saving.value || loading.value) return;
  if (row.contract) {
    openReviseContract(row.contract);
    contractForm.reason = row.note === "未记录" ? "" : row.note;
  } else if (row.credit) {
    openCreditDialog();
    editingCredit.value = row.credit;
    Object.assign(creditForm, {
      amount: row.credit.amount, currency: row.credit.currency, platform: row.credit.platform || "",
      documentName: row.credit.document_name || "", documentNo: row.credit.document_no || "",
      reason: row.note === "未记录" ? "" : row.note,
    });
  }
}
function removeDocument(row: MergedRow) {
  if (!requireManage()) return;
  if (row.contract) {
    openArchive(row.contract);
    archiveReason.value = "客户档案删除合同资料";
  }
  else if (row.credit) {
    const current = currentCredit(row.credit.currency, row.credit.platform);
    if (current) {
      openCreditArchive(current);
      creditArchiveReason.value = "客户档案删除授信资料";
    }
  }
}
function submitDocument() {
  if (!documentPlatform.value && !documentEditing.value) { ElMessage.error("请选择业务平台"); return; }
  if (!documentForm.value.documentName.trim() || !documentForm.value.documentNo.trim()) { ElMessage.error("资料名称和资料编号必填"); return; }
  if (!documentEditing.value && !(creditDialog.value ? creditFile.value : contractFile.value)) { ElMessage.error("请选择资料附件"); return; }
  if (creditDialog.value) {
    const taken = credits.value.find(row => row.platform === creditForm.platform && row.currency !== creditForm.currency);
    if (creditForm.currency && taken && !currentCredit(creditForm.currency, creditForm.platform)) {
      creditError.value = `该平台已有 ${taken.currency} 授信，请沿用原币种续版。`;
      return;
    }
    void saveCreditVersion();
  } else if (!editingContract.value && activeDocuments.value.some(row => row.contract && (props.subjectType !== "CUSTOMER" || row.contract.applies_to_platforms?.some(platform => contractForm.platforms.includes(platform))))) {
    contractError.value = props.subjectType === "CUSTOMER" ? "该平台已有未归档合同，请编辑原合同。" : "该主体已有未归档合同，请编辑原合同或先删除后再新增。";
  } else void saveContract();
}

const historyTarget = ref<MergedRow | null>(null);
const historyRows = computed(() => {
  const target = historyTarget.value;
  if (!target) return [] as MergedRow[];
  return mergedRows.value.filter(row => row.kind === target.kind &&
    (target.kind === "CONTRACT"
      ? props.subjectType === "CUSTOMER"
        ? (row.contract?.contract_key || row.contract?.id) === (target.contract?.contract_key || target.contract?.id)
        : (row.contract?.document_no || row.contract?.id) === (target.contract?.document_no || target.contract?.id)
      : row.credit?.currency === target.credit?.currency && (row.credit?.platform ?? "") === (target.credit?.platform ?? "")));
});
function openHistory(row: MergedRow) { historyTarget.value = row; }
function createFromMenu(command: string) {
  // 原型：按钮常显，权限不足时点击提示，入口不隐藏。
  if (!requireManage()) return;
  // 原型：首次接入的两个模块没办完之前，「新增」只提示不给开单。
  if (props.addBlockedReason) { ElMessage.warning(props.addBlockedReason); return; }
  if (command === "contract") openCreateContract();
  else openCreditDialog();
}
function readinessReasonLabel(reason: string) {
  if (reason === "CONTRACT_REQUIRED") return "缺少有效合同资料";
  if (reason === "CREDIT_REQUIRED") return "缺少有效授信资料";
  if (reason.startsWith("CREDIT_REQUIRED:")) return `缺少 ${reason.split(":")[1]} 授信资料`;
  return "存在未满足的办理资料条件";
}
function formatDate(value: string | null) { if (props.subjectType === "CUSTOMER") return formatDateTime(value, "未登记", true); return value ? new Date(value).toLocaleString("zh-CN", { hour12: false }) : "未登记"; }
function changeContractPage(page: number) { contractPage.value = page; void load(); }
function changeCreditPage(page: number) { creditPage.value = page; void load(); }

function safeDownloadFilename(value: string, fallback = "attachment") {
  const safe = value.replace(/[\\/\u0000-\u001f\u007f]/g, "_").trim().slice(0, 180);
  return safe || fallback;
}

function downloadFilename(contentDisposition: string | undefined, fallback: string) {
  fallback = safeDownloadFilename(fallback);
  if (!contentDisposition) return fallback;
  const extended = contentDisposition.match(/(?:^|;)\s*filename\*\s*=\s*([^;]+)/i)?.[1]?.trim().replace(/^"|"$/g, "");
  const quoted = contentDisposition.match(/(?:^|;)\s*filename\s*=\s*"((?:\\.|[^"])*)"/i)?.[1]?.replace(/\\([\\"])/g, "$1");
  const plain = contentDisposition.match(/(?:^|;)\s*filename\s*=\s*([^;]+)/i)?.[1]?.trim().replace(/^"|"$/g, "");
  let name = extended || quoted || plain || fallback;
  const encodedName = name.match(/^[^']*''(.*)$/)?.[1];
  if (encodedName) { try { name = decodeURIComponent(encodedName); } catch { name = fallback; } }
  return safeDownloadFilename(name, fallback);
}

async function saveCreditVersion() {
  if (!canManage.value || saving.value || loading.value || error.value) return;
  if (creditConflict.value && !creditConflictReady.value) return;
  if (!creditForm.documentName.trim() || !creditForm.documentNo.trim() || !creditForm.amount.trim()) {
    creditError.value = "请填写资料名称、资料编号和授信额度。"; return;
  }
  // 平台必选：同主体国内/海外是两份独立授信，选错平台会建到错误维度上。
  if (!creditForm.platform) { creditError.value = "请选择适用业务平台（国内/海外）。"; return; }
  let credit: ReturnType<typeof normalizeF12CreditInput>;
  try { credit = normalizeF12CreditInput(creditForm.amount, creditForm.currency); }
  catch (value) { creditError.value = value instanceof Error ? value.message : "请检查额度和币种。"; return; }
  const platform = creditForm.platform;
  const existing = currentCredit(credit.currency, platform);
  if (existing?.status === "AMBIGUOUS_VERSION") { creditError.value = "当前维度存在重复版本，需先核对历史记录后再维护。"; return; }
  const snapshot = captureSubject();
  const uploadLifecycle = creditUploadLifecycle.value;
  const writeLifecycle = creditWriteLifecycle.value;
  saving.value = true; creditError.value = "";
  try {
    const retainedFile = customerArchive.value && editingCredit.value?.currency === credit.currency && editingCredit.value.platform === platform
      ? editingCredit.value.file_id : undefined;
    if (!creditFile.value && !uploadedCreditFile.value && !retainedFile) throw new Error("请选择资料附件。");
    if (creditFile.value && !uploadedCreditFile.value) {
      const uploaded = await f12SubjectRecordsApi.uploadAttachment(snapshot.subjectType, snapshot.subjectID, "CREDIT", creditFile.value!, creditReason(), uploadLifecycle, snapshot.flowContext);
      if (!isCurrentSubject(snapshot)) return;
      uploadedCreditFile.value = uploaded;
    }
    if (!isCurrentSubject(snapshot)) return;
    const direction = snapshot.subjectType === "CUSTOMER" ? "US_TO_CUSTOMER" : "SUPPLIER_TO_US";
    await f12SubjectRecordsApi.addCreditVersion({ subjectType: snapshot.subjectType, subjectID: snapshot.subjectID, direction, ...credit,
      platform,
      documentName: creditForm.documentName, documentNo: creditForm.documentNo, fileID: uploadedCreditFile.value?.id || retainedFile!, expectedVersion: expectedCreditVersion(credit.currency, platform), reason: creditReason() }, writeLifecycle, snapshot.flowContext);
    if (!isCurrentSubject(snapshot)) return;
    if (customerArchive.value && uploadedCreditFile.value) rememberAttachment(uploadedCreditFile.value.id, uploadedCreditFile.value.name);
    creditDialog.value = false; creditPage.value = 1; emit("changed"); await load();
    if (!isCurrentSubject(snapshot)) return;
    ElMessage.success("授信已保存为新版本。");
  } catch (value) {
    if (!isCurrentSubject(snapshot)) return;
    creditError.value = f12ErrorMessage(value, "授信保存失败。");
    if (isRevisionConflict(value)) { creditConflict.value = true; creditConflictReady.value = false; }
    else clearCreditConflict();
  }
  finally { if (isCurrentSubject(snapshot)) saving.value = false; }
}

async function refreshCreditConflict() {
  if (loading.value || saving.value) return;
  const snapshot = captureSubject();
  await load();
  if (!isCurrentSubject(snapshot)) return;
  if (error.value) { creditError.value = `刷新失败：${error.value}；授信草稿及附件均保留。`; return; }
  const currency = creditForm.currency.trim().toUpperCase();
  const latest = currentCredit(currency, creditForm.platform);
  if (latest?.status === "AMBIGUOUS_VERSION") {
    creditConflictReady.value = false;
    creditError.value = "刷新后仍发现重复授信版本，不能自动重试；请先核对历史记录。";
    return;
  }
  const version = expectedCreditVersion(currency, creditForm.platform);
  creditError.value = `已刷新 ${currency} · ${platformLabel(creditForm.platform || undefined)} 当前版本（V${version}）；授信草稿及已上传附件均保留。核对后可重试。`;
  creditWriteLifecycle.value = newLifecycle("credit-version");
  if (props.flowContext) {
    emit("refresh-flow-context");
    creditError.value += " 已请求办理入口刷新流程版本；收到新版本前不能重试。";
  } else {
    creditConflictReady.value = true;
  }
}

async function downloadFile(fileID: string | undefined, purpose: "CONTRACT" | "CREDIT", filename: string) {
  if (!canDownloadAttachment || !fileID || downloading.value) return;
  const snapshot = captureSubject();
  downloading.value = fileID; error.value = "";
  try {
    const file = await f12SubjectRecordsApi.attachmentFile(snapshot.subjectType, snapshot.subjectID, fileID, purpose);
    if (!isCurrentSubject(snapshot)) return;
    const url = URL.createObjectURL(file.blob), link = document.createElement("a");
    link.href = url; link.download = downloadFilename(file.contentDisposition, filename); link.rel = "noopener"; link.click();
    if (customerArchive.value && file.contentDisposition) rememberAttachment(fileID, link.download);
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (value) { if (isCurrentSubject(snapshot)) error.value = f12ErrorMessage(value, "附件下载失败。", "download"); }
  finally { if (isCurrentSubject(snapshot)) downloading.value = ""; }
}

watch(() => [props.subjectType, props.subjectId] as const, () => {
  ++subjectEpoch;
  clearSubjectDrafts();
  clearSubjectProjection();
  void load();
}, { immediate: true });
watch(canManage, allowed => {
  if (allowed) return;
  ++subjectEpoch;
  clearSubjectDrafts();
});
onBeforeUnmount(() => { ++sequence; ++subjectEpoch; request?.abort(); });
</script>

<template>
  <section class="f12-subject-panel" :class="{ 'customer-documents': customerArchive }" :data-subject-type="subjectType" :data-subject-id="subjectId">
    <div class="panel-heading">
      <div><h3>合同与授信</h3><p v-if="!isMerged">主体 {{ subjectId }} · {{ subjectType === "SUPPLIER" ? "供应商" : "客户" }}</p></div>
      <div class="heading-actions">
      <slot name="actions" />
      <!-- 办理上下文（工作台合同授信待办进来）按原型只给两个上传动作：先把合同、授信两份资料传齐。 -->
      <template v-if="flowContext">
        <el-button size="small" :disabled="loading || saving || !!error" @click="requireManage() && openCreateContract()">上传合同资料</el-button>
        <el-button size="small" type="primary" :disabled="loading || saving || !!error" @click="requireManage() && openCreditDialog()">上传授信资料</el-button>
      </template>
      <template v-else-if="customerArchive">
        <el-button v-if="canManage" size="small" :disabled="loading || saving || !!error" @click="createFromMenu('contract')">新增</el-button>
      </template>
      <template v-else-if="isMerged">
        <!-- 首次接入没办完时「新增」只提示（原型同样只弹提示，不给开单），所以不展开菜单。 -->
        <el-button v-if="addBlockedReason" size="small" @click="requireManage() && createFromMenu('contract')">新增</el-button>
        <el-dropdown v-else trigger="click" :disabled="loading || saving || !!error" @command="createFromMenu">
          <el-button size="small" :disabled="loading || saving || !!error">新增</el-button>
          <template #dropdown><el-dropdown-menu><el-dropdown-item command="contract">合同</el-dropdown-item><el-dropdown-item command="credit">授信</el-dropdown-item></el-dropdown-menu></template>
        </el-dropdown>
      </template>
      <template v-else>
        <el-button size="small" :disabled="loading || saving || !!error" @click="requireManage() && openCreateContract()">上传合同资料</el-button><el-button size="small" type="primary" :disabled="loading || saving || !!error" @click="requireManage() && openCreditDialog()">上传授信资料</el-button>
      </template>
      <el-button v-if="!isMerged && !flowContext" size="small" :loading="loading" :disabled="saving" @click="load">刷新</el-button>
    </div>
    </div>
    <el-alert v-if="error" type="error" :title="error" :closable="false" show-icon>
      <el-button v-if="customerArchive" text @click="load">重试</el-button>
    </el-alert>
    <el-alert v-if="!canManage && !customerArchive" type="info" title="当前为只读查看；合同/授信的新增与修改仅向主体责任人或当前办理人开放，附件查看与下载不受限制。" :closable="false" />
    <el-alert v-if="readinessContext && readinessError" type="warning" :title="readinessError" :closable="false" show-icon />
    <el-alert v-else-if="readinessContext && readiness" :type="readiness.ready ? 'success' : 'warning'" :title="readiness.ready ? `办理资料已齐备 · 流程 R${readiness.source_flow_revision}` : `办理资料待补齐 · 流程 R${readiness.source_flow_revision}`" :closable="false" show-icon>
      <ul v-if="readiness.missing_reasons.length"><li v-for="reason in readiness.missing_reasons" :key="reason">{{ readinessReasonLabel(reason) }}</li></ul>
      <span v-else>合同版本 {{ readiness.contracts.map(row => `V${row.version}`).join("、") || "—" }}；授信版本 {{ readiness.credits.map(row => `${row.currency} V${row.version}`).join("、") || "—" }}</span>
    </el-alert>
    <div v-loading="loading" class="panel-body">
      <div v-if="!customerArchive && (creditTotals.length || unrecordedCredit.length || hasCreditForReview)" class="credit-totals">
        <strong>当前授信合计</strong>
        <SubjectCreditSummary :totals="creditTotals" :unrecorded="unrecordedCredit" :needs-review="hasCreditForReview" />
      </div>
      <!-- 供应商档案页：合同与授信合成一张表（原型「类型/名称｜资料编号｜授信额度｜时间｜操作人｜备注｜附件｜操作」）。 -->
      <template v-if="customerArchive">
        <div class="document-scroll">
          <table class="documents">
            <thead>
              <tr>
                <th v-for="[key, label] in documentHeaders" :key="key" :aria-sort="key !== sortKey ? 'none' : sortAscending ? 'ascending' : 'descending'">
                  <button @click="sortDocuments(key)">{{ label }}<span>{{ key !== sortKey ? '↕' : sortAscending ? '↑' : '↓' }}</span></button>
                </th>
                <th>附件</th><th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="!activeDocuments.length"><td class="document-empty" colspan="8">当前筛选暂无数据</td></tr>
              <tr v-for="row in activeDocuments" :key="row.key">
                <td :title="row.platform">{{ row.name }}</td><td>{{ row.documentNo }}</td>
                <td>{{ row.quota }}</td><td>{{ formatDate(row.createdAt) }}</td><td>{{ row.operator }}</td><td>{{ row.note }}</td>
                <td>
                  <el-button v-if="row.fileID" size="small" :loading="downloading === row.fileID" @click="downloadFile(row.fileID, row.kind, row.documentName)">
                    {{ attachmentName(row.fileID) || '下载附件' }}
                  </el-button>
                  <span v-else>未上传附件</span>
                </td>
                <td><div v-if="canManage" class="document-actions">
                  <el-button size="small" :disabled="saving || loading" @click="editDocument(row)">编辑</el-button>
                  <el-button size="small" :disabled="saving || loading" @click="removeDocument(row)">删除</el-button>
                </div></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="document-count">共 {{ activeDocuments.length }} 条</div>
      </template>
      <template v-else-if="isMerged">
        <el-table :data="mergedRows" row-key="key" size="small" empty-text="暂无合同或授信记录">
          <el-table-column label="类型／名称" min-width="180"><template #default="{ row }">{{ row.name }}<span v-if="row.version > 1" class="merged-version">V{{ row.version }}</span></template></el-table-column>
          <el-table-column label="资料编号" min-width="170"><template #default="{ row }">{{ row.documentNo }}</template></el-table-column>
          <el-table-column label="适用平台" min-width="130"><template #default="{ row }">{{ row.platform }}</template></el-table-column>
          <el-table-column label="金额／币种" :align="subjectType === 'CUSTOMER' ? 'right' : 'left'" min-width="120"><template #default="{ row }">{{ row.quota }}</template></el-table-column>
          <el-table-column label="时间" min-width="150"><template #default="{ row }">{{ formatDate(row.createdAt) }}</template></el-table-column>
          <el-table-column label="操作人" min-width="100"><template #default="{ row }">{{ row.operator }}</template></el-table-column>
          <el-table-column label="备注" min-width="140" show-overflow-tooltip><template #default="{ row }">{{ row.note }}</template></el-table-column>
          <el-table-column label="附件" min-width="100">
            <template #default="{ row }">
              <el-button v-if="canDownloadAttachment && row.fileID" link type="primary" :loading="downloading === row.fileID" @click="downloadFile(row.fileID, row.kind, row.documentName)">下载</el-button>
              <span v-else>未关联</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="170">
            <template #default="{ row }">
              <el-button v-if="(subjectType !== 'CUSTOMER' || canManage) && row.kind === 'CONTRACT' && row.latest && row.contract && row.contract.status !== 'ARCHIVED'" link type="primary" :disabled="loading || saving" @click="openReviseContract(row.contract)">编辑</el-button>
              <el-button v-if="(subjectType !== 'CUSTOMER' || canManage) && row.kind === 'CREDIT' && row.latest" link type="primary" :disabled="loading || saving" @click="openCreditDialog">调整</el-button>
              <el-button link type="primary" @click="openHistory(row)">版本历史</el-button>
            </template>
          </el-table-column>
        </el-table>
        <p class="merged-count">共 {{ mergedRows.length }} 条<span v-if="contractTotal + creditTotal > mergedRows.length">（合同与授信各取最近 {{ historyPageSize }} 条，可在维护中查看更早版本）</span></p>
      </template>
      <template v-else>
      <h4>合同资料</h4>
      <el-table :data="contracts" row-key="id" size="small" empty-text="暂无合同记录">
        <el-table-column prop="document_name" label="合同名称" min-width="150"><template #default="{ row }">{{ row.document_name || "旧结构未记录名称" }}</template></el-table-column>
        <el-table-column prop="document_no" label="合同编号" min-width="140"><template #default="{ row }">{{ row.document_no || "—" }}</template></el-table-column>
        <el-table-column label="版本" width="110"><template #default="{ row }">V{{ row.version }}<span v-if="row.is_latest === true" class="latest-version">当前版本</span><span v-else-if="row.is_latest === false" class="historical-version">历史版本</span></template></el-table-column>
        <!-- 历史版本不该显示「办理中」：它已被新版本取代，再显示办理中会让人以为还有一份在办。 -->
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <span v-if="row.is_latest === false">已取代</span>
            <span v-else>{{ row.status === "ARCHIVED" ? "已归档" : "办理中" }}</span>
          </template>
        </el-table-column>
        <el-table-column label="适用平台" min-width="130"><template #default="{ row }">{{ platformsLabel(row.applies_to_platforms) }}</template></el-table-column>
        <el-table-column label="合同金额／币种" min-width="135"><template #default="{ row }">{{ contractAmount(row) }}</template></el-table-column>
        <el-table-column label="附件" min-width="140"><template #default="{ row }"><el-button v-if="canDownloadAttachment && row.file_id" link type="primary" :loading="downloading === row.file_id" @click="downloadFile(row.file_id, 'CONTRACT', row.document_name || 'contract.pdf')">下载 {{ row.has_attachment ? "附件" : "" }}</el-button><span v-else>{{ row.has_attachment ? "旧附件暂不可下载" : "未关联" }}</span></template></el-table-column>
        <el-table-column prop="created_by" :label="subjectType === 'SUPPLIER' ? '操作人' : '登记人ID'" width="100"><template #default="{ row }">{{ row.created_by || "—" }}</template></el-table-column>
        <el-table-column v-if="subjectType !== 'SUPPLIER'" label="实际办理人ID" width="120"><template #default="{ row }">{{ row.actual_operator_id || "—" }}</template></el-table-column>
        <el-table-column v-if="subjectType !== 'SUPPLIER'" label="办理来源" min-width="180"><template #default="{ row }">{{ row.source_flow_id ? `${row.source_module_key} · 流程 ${row.source_flow_id} / R${row.source_flow_revision}` : "普通维护" }}</template></el-table-column>
        <el-table-column label="说明" min-width="180" show-overflow-tooltip><template #default="{ row }">{{ row.reason || "未记录" }}</template></el-table-column>
        <el-table-column label="保存时间" min-width="170"><template #default="{ row }">{{ formatDate(row.created_at) }}</template></el-table-column>
         <el-table-column v-if="canManage" label="操作" width="145"><template #default="{ row }"><el-button v-if="row.is_latest === true && row.status !== 'ARCHIVED'" link type="primary" :disabled="loading || saving || !!error" @click="openReviseContract(row)">修订</el-button><el-button v-if="row.is_latest === true && row.status !== 'ARCHIVED'" link type="danger" :disabled="loading || saving || !!error" @click="openArchive(row)">归档</el-button></template></el-table-column>
      </el-table>
      <el-pagination v-if="contractTotal > historyPageSize" class="history-pagination contract-history-pagination" :current-page="contractPage" :page-size="historyPageSize" :total="contractTotal" layout="total, prev, pager, next" :disabled="loading" @current-change="changeContractPage" />

      <h4>当前授信</h4>
      <el-table :data="currentCredits" :row-key="(row: F12CurrentCredit) => `${row.currency}-${row.platform ?? ''}`" size="small" empty-text="未登记授信">
        <el-table-column prop="currency" label="币种" width="100" />
        <el-table-column label="适用平台" width="120"><template #default="{ row }">{{ platformLabel(row.platform) }}</template></el-table-column>
        <el-table-column label="方向" min-width="140"><template #default="{ row }">{{ row.direction === "SUPPLIER_TO_US" ? "供应商 → 我方" : "我方 → 客户" }}</template></el-table-column>
        <el-table-column label="额度" min-width="160"><template #default="{ row }">{{ creditAmount(row.record) }}</template></el-table-column>
        <el-table-column label="状态" min-width="180"><template #default="{ row }">{{ creditStatusLabel(row.status) }}</template></el-table-column>
        <el-table-column label="版本" width="90"><template #default="{ row }">{{ row.latest_version || row.record?.version || "—" }}</template></el-table-column>
        <el-table-column v-if="canManage" label="操作" width="110"><template #default="{ row }"><el-button v-if="row.status === 'AVAILABLE' && row.record" link type="danger" :disabled="loading || saving || !!error" @click="openCreditArchive(row)">作废</el-button></template></el-table-column>
      </el-table>
      <!-- 需求 10：按币种分别累计，不同币种不相加；没有授信时不显示这一行。 -->
      <h4>授信历史</h4>
      <el-table :data="credits" row-key="id" size="small" empty-text="暂无授信记录">
        <el-table-column label="额度" min-width="150"><template #default="{ row }">{{ creditAmount(row) }}</template></el-table-column>
        <el-table-column label="方向" min-width="140"><template #default="{ row }">{{ row.direction === "SUPPLIER_TO_US" ? "供应商 → 我方" : "我方 → 客户" }}</template></el-table-column>
        <el-table-column label="适用平台" width="120"><template #default="{ row }">{{ platformLabel(row.platform) }}</template></el-table-column>
        <el-table-column prop="document_name" label="依据名称" min-width="150"><template #default="{ row }">{{ row.document_name || "旧结构未记录名称" }}</template></el-table-column>
        <el-table-column prop="document_no" label="依据编号" min-width="130"><template #default="{ row }">{{ row.document_no || "—" }}</template></el-table-column>
        <el-table-column prop="version" label="版本" width="80" />
        <el-table-column label="状态" width="100"><template #default="{ row }"><el-tag v-if="row.status === 'ARCHIVED'" size="small" type="info">已作废</el-tag><el-tag v-else size="small" type="success">有效</el-tag></template></el-table-column>
        <el-table-column label="附件" min-width="120"><template #default="{ row }"><el-button v-if="canDownloadAttachment && row.file_id" link type="primary" :loading="downloading === row.file_id" @click="downloadFile(row.file_id, 'CREDIT', row.document_name || 'credit.pdf')">下载</el-button><span v-else>未登记 / 旧附件</span></template></el-table-column>
        <el-table-column prop="created_by" :label="subjectType === 'SUPPLIER' ? '操作人' : '登记人ID'" width="100"><template #default="{ row }">{{ row.created_by || "—" }}</template></el-table-column>
        <el-table-column v-if="subjectType !== 'SUPPLIER'" label="实际办理人ID" width="120"><template #default="{ row }">{{ row.actual_operator_id || "—" }}</template></el-table-column>
        <el-table-column v-if="subjectType !== 'SUPPLIER'" label="办理来源" min-width="180"><template #default="{ row }">{{ row.source_flow_id ? `${row.source_module_key} · 流程 ${row.source_flow_id} / R${row.source_flow_revision}` : "普通维护" }}</template></el-table-column>
        <el-table-column label="说明" min-width="180" show-overflow-tooltip><template #default="{ row }">{{ row.reason || "未记录" }}</template></el-table-column>
        <el-table-column label="保存时间" min-width="170"><template #default="{ row }">{{ formatDate(row.created_at) }}</template></el-table-column>
      </el-table>
      <el-pagination v-if="creditTotal > historyPageSize" class="history-pagination credit-history-pagination" :current-page="creditPage" :page-size="historyPageSize" :total="creditTotal" layout="total, prev, pager, next" :disabled="loading" @current-change="changeCreditPage" />
      <p class="read-only-note">合同与授信分别登记；当前额度取对应币种的最新有效版本，不累加历史。旧记录未关联可下载附件时显示不可下载。保存冲突时保留表单，请刷新核对后再提交。</p>
      </template>
    </div>

    <el-dialog :model-value="!!historyTarget" append-to-body title="版本历史" width="min(680px, 94vw)" @close="historyTarget = null">
      <p class="muted">{{ historyTarget?.name }} · 已加载 {{ historyRows.length }} 个版本</p>
      <el-table :data="historyRows" size="small" empty-text="暂无历史版本">
        <el-table-column label="版本" width="80"><template #default="{ row }">V{{ row.version }}</template></el-table-column>
        <el-table-column label="资料编号" min-width="170"><template #default="{ row }">{{ row.documentNo }}</template></el-table-column>
        <el-table-column  :label="subjectType === 'CUSTOMER' ? '金额／币种' : '授信额度'" min-width="110"><template #default="{ row }">{{ row.quota }}</template></el-table-column>
        <el-table-column label="备注" min-width="150" show-overflow-tooltip><template #default="{ row }">{{ row.note }}</template></el-table-column>
        <el-table-column label="保存时间" min-width="150"><template #default="{ row }">{{ formatDate(row.createdAt) }}</template></el-table-column>
        <el-table-column label="操作" width="90"><template #default="{ row }"><el-tag v-if="row.latest" size="small" type="success">当前</el-tag><span v-else class="muted">历史</span></template></el-table-column>
      </el-table>
      <template #footer><el-button @click="historyTarget = null">关闭</el-button></template>
    </el-dialog>

    <el-dialog v-if="customerArchive" v-model="documentVisible" class="archive-document-dialog"
      width="min(880px, 94vw)" align-center destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving">
      <template #header>
        <strong>{{ documentEditing ? "编辑资料" : "新增合同与授信资料" }}</strong>
        <small>· 建议岗位：商务</small>
      </template>
      <form id="customer-document-form" class="document-form" @submit.prevent="submitDocument">
        <label>资料类型
          <select :value="creditDialog ? 'CREDIT' : 'CONTRACT'" :disabled="saving || !!documentEditing" @change="switchDocument">
            <option value="CONTRACT">合同</option><option value="CREDIT">授信</option>
          </select>
        </label>
        <label>资料名称<input v-model="documentForm.documentName" maxlength="128" :disabled="saving" /></label>
        <label>资料编号<input v-model="documentForm.documentNo" maxlength="128" :disabled="saving" /></label>
        <label>{{ creditDialog ? "授信额度" : "合同金额" }}
          <input type="number" step="any" :value="documentForm.amount" :disabled="saving" @input="documentForm.amount = ($event.target as HTMLInputElement).value" />
        </label>
        <label>{{ creditDialog ? "授信币种" : "合同结算币种" }}
          <select v-model="documentCurrency" :disabled="saving || !!editingCredit">
            <option value="">{{ documentEditing ? "币种未记录" : "请选择" }}</option>
            <option v-if="documentCurrency && !['CNY','USD'].includes(documentCurrency)" :value="documentCurrency">{{ documentCurrency }}</option>
            <option value="CNY">人民币 CNY</option><option value="USD">美元 USD</option>
          </select>
        </label>
        <label>业务平台
          <input v-if="documentEditing || batchPlatform" :value="creditDialog ? platformLabel(creditForm.platform) : platformsLabel(contractForm.platforms)" readonly />
          <select v-else v-model="documentPlatform" :disabled="saving">
            <option value="">请选择</option><option value="CN">国内平台</option><option value="OVERSEAS">海外平台</option>
          </select>
        </label>
        <label class="wide">备注<textarea v-model="documentForm.reason" rows="3" maxlength="500" :disabled="saving"></textarea></label>
        <label class="wide">附件上传
          <input type="file" accept=".doc,.docx,.pdf,.png,.jpg,.jpeg" :disabled="saving" @change="creditDialog ? onCreditFileChange($event) : onContractFileChange($event)" />
          <span>{{ documentEditing?.file_id ? (attachmentName(documentEditing.file_id) || "未选择新文件时沿用原附件") : "2 MB 以内" }}</span>
        </label>
      </form>
      <el-alert v-if="creditDialog ? creditError : contractError" :title="creditDialog ? creditError : contractError" type="error" :closable="false">
        <el-button v-if="creditDialog ? creditConflict : contractConflict" text @click="creditDialog ? refreshCreditConflict() : refreshContractConflict()">刷新最新版本</el-button>
      </el-alert>
      <template #footer>
        <el-button size="small" :disabled="saving" @click="documentVisible = false">取消</el-button>
        <el-button size="small" type="primary" native-type="submit" form="customer-document-form" :loading="saving"
          :disabled="loading || !!error || (creditDialog ? creditConflict && !creditConflictReady : contractConflict && !contractConflictReady)">保存资料</el-button>
      </template>
    </el-dialog>
    <el-dialog v-if="!customerArchive" v-model="contractDialog" append-to-body :title="editingContract ? '修订合同资料' : '上传合同资料'" width="min(860px, 94vw)" destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving && !loading" :show-close="!saving && !loading">
      <el-alert v-if="contractError" :type="contractConflict ? 'warning' : 'error'" :title="contractError" :closable="false">
        <template v-if="contractConflict"><el-button text :disabled="loading || saving" @click="refreshContractConflict">刷新合同版本{{ flowContext ? '并请求刷新办理上下文' : '' }}</el-button></template>
      </el-alert>
      <el-form label-position="top" :disabled="saving || loading" @submit.prevent="saveContract">
        <el-descriptions v-if="refreshedContract" title="服务器最新资料（草稿保留，请核对）" :column="1" border size="small">
          <el-descriptions-item label="版本">V{{ refreshedContract.version }}</el-descriptions-item>
          <el-descriptions-item label="合同名称">{{ refreshedContract.document_name || '未记录' }}</el-descriptions-item>
          <el-descriptions-item label="合同编号">{{ refreshedContract.document_no || '未记录' }}</el-descriptions-item>
          <el-descriptions-item label="合同金额／币种">{{ contractAmount(refreshedContract) }}</el-descriptions-item>
          <el-descriptions-item label="附件">{{ refreshedContract.has_attachment ? '已关联；未选新文件时沿用最新版本附件' : '未关联' }}</el-descriptions-item>
        </el-descriptions>
        <!-- 原型「上传合同资料」：两列四格 + 备注占整行。 -->
        <div class="f12-form-grid">
          <el-form-item label="资料名称"><el-input v-model="contractForm.documentName" maxlength="128" :disabled="saving" aria-label="资料名称" /></el-form-item>
          <el-form-item label="资料编号"><el-input v-model="contractForm.documentNo" maxlength="128" :disabled="saving" aria-label="资料编号" /></el-form-item>
          <el-form-item label="合同金额（选填）"><el-input v-model="contractForm.amount" inputmode="decimal" :disabled="saving" aria-label="合同金额" /></el-form-item>
          <el-form-item label="适用业务平台">
            <el-select v-model="contractForm.platforms" multiple collapse-tags :placeholder="batchPlatform ? '本批次平台（已锁定）' : '可多选，不选表示未登记'" :disabled="saving || (Boolean(batchPlatform) && !editingContract)" aria-label="适用业务平台">
              <el-option label="国内平台" value="CN" /><el-option label="海外平台" value="OVERSEAS" />
            </el-select>
            <small>与主体属性、资源部署节点是三个概念：一个主体可同时适用两个平台。</small>
          </el-form-item>
          <el-form-item label="合同结算币种">
            <el-input v-if="subjectType === 'SUPPLIER'" :model-value="contractForm.settlementCurrency || (editingContract ? '币种未记录' : '部署节点待核对')" readonly aria-label="合同结算币种" />
            <el-select v-else v-model="contractForm.settlementCurrency" placeholder="请选择实际约定币种" :disabled="saving" aria-label="合同结算币种">
              <el-option v-if="editingContract?.settlement_currency && !['CNY', 'USD'].includes(editingContract.settlement_currency)" :label="editingContract.settlement_currency" :value="editingContract.settlement_currency" />
              <el-option label="人民币 CNY" value="CNY" /><el-option label="美元 USD" value="USD" />
            </el-select>
            <small v-if="subjectType === 'SUPPLIER'">{{ editingContract ? "沿用原合同币种。" : "由开户时锁定的部署节点确定。" }}</small>
          </el-form-item>
          <el-form-item label="附件上传">
            <input class="f12-file" type="file" accept=".doc,.docx,.pdf,.png,.jpg,.jpeg" :disabled="saving || loading" @change="onContractFileChange">
            <small>2 MB 以内；{{ uploadedContractFile?.name || contractFile?.name || (editingContract?.file_id ? '不选新文件则沿用本版本附件' : '首次登记必须上传附件') }}</small>
          </el-form-item>
          <el-form-item label="备注" class="full"><el-input v-model="contractForm.reason" type="textarea" :rows="2" maxlength="500" :disabled="saving" aria-label="备注" /></el-form-item>
        </div>
      </el-form>
      <template #footer><el-button :disabled="saving || loading" @click="contractDialog = false">取消</el-button><el-button type="primary" :loading="saving" :disabled="saving || loading || !!error || contractConflict && !contractConflictReady" @click="saveContract">{{ contractConflictReady ? '按最新版本重试' : '保存资料' }}</el-button></template>
    </el-dialog>

    <el-dialog v-if="!customerArchive" v-model="creditDialog" append-to-body title="上传授信资料" width="min(860px, 94vw)" destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!saving && !loading" :show-close="!saving && !loading">
      <el-alert v-if="creditError" :type="creditConflict ? 'warning' : 'error'" :title="creditError" :closable="false">
        <template v-if="creditConflict"><el-button text :disabled="loading || saving" @click="refreshCreditConflict">刷新当前额度{{ flowContext ? '并请求刷新办理上下文' : '' }}</el-button></template>
      </el-alert>
      <el-form label-position="top" :disabled="saving || loading" @submit.prevent="saveCreditVersion">
        <div class="f12-form-grid">
          <el-form-item label="资料名称"><el-input v-model="creditForm.documentName" maxlength="128" :disabled="saving" aria-label="资料名称" /></el-form-item>
          <el-form-item label="资料编号"><el-input v-model="creditForm.documentNo" maxlength="128" :disabled="saving" aria-label="资料编号" /></el-form-item>
          <el-form-item label="授信额度"><el-input v-model="creditForm.amount" inputmode="decimal" placeholder="正数，最多两位小数" :disabled="saving" aria-label="授信额度" /></el-form-item>
          <el-form-item label="授信币种">
            <el-select v-model="creditForm.currency" :disabled="saving" aria-label="授信币种">
              <el-option label="人民币 CNY" value="CNY" /><el-option label="美元 USD" value="USD" />
            </el-select>
            <small>授信币种独立于主体币种；不同币种分别累计，不相加。</small>
          </el-form-item>
          <el-form-item label="适用业务平台">
            <el-select v-model="creditForm.platform" :placeholder="batchPlatform ? '本批次平台（已锁定）' : '必选：国内平台 / 海外平台'" :disabled="saving || Boolean(batchPlatform)" aria-label="适用业务平台">
              <el-option label="国内平台" value="CN" /><el-option label="海外平台" value="OVERSEAS" />
            </el-select>
            <small>同一平台只有一份授信；已有额度请走续版，换平台请新建。</small>
          </el-form-item>
          <el-form-item label="附件上传">
            <input class="f12-file" type="file" accept=".doc,.docx,.pdf,.png,.jpg,.jpeg" :disabled="saving || loading" @change="onCreditFileChange">
            <small>2 MB 以内；{{ uploadedCreditFile?.name || creditFile?.name || '每个授信版本都需提供对应依据附件' }}</small>
          </el-form-item>
          <el-form-item label="备注" class="full"><el-input v-model="creditForm.reason" type="textarea" :rows="2" maxlength="500" :disabled="saving" aria-label="备注" /></el-form-item>
        </div>
      </el-form>
      <template #footer><el-button :disabled="saving || loading" @click="creditDialog = false">取消</el-button><el-button type="primary" :loading="saving" :disabled="saving || loading || !!error || creditConflict && !creditConflictReady" @click="saveCreditVersion">{{ creditConflictReady ? '按最新版本重试' : '保存资料' }}</el-button></template>
    </el-dialog>

    <el-dialog v-model="archiveDialog" append-to-body :title="customerArchive ? '删除资料' : '归档合同'" :align-center="customerArchive" width="min(440px, 94vw)" :close-on-click-modal="false" :close-on-press-escape="!saving && !loading" :show-close="!saving && !loading">
      <el-alert v-if="archiveError" :type="archiveConflict ? 'warning' : 'error'" :title="archiveError" :closable="false">
        <template v-if="archiveConflict"><el-button text :disabled="loading || saving" @click="refreshArchiveConflict">刷新合同版本</el-button></template>
      </el-alert>
      <p v-if="customerArchive">确定删除「{{ archiveTarget?.document_name || archiveTarget?.document_no }}」？</p>
      <p v-else>归档会新增一个历史版本，不删除原合同记录和附件。</p>
      <el-input v-if="!customerArchive" v-model="archiveReason" type="textarea" :rows="3" maxlength="500" placeholder="请填写归档原因" :disabled="saving || loading" />
      <template #footer><el-button :disabled="saving || loading" @click="archiveDialog = false">取消</el-button><el-button type="danger" :loading="saving" :disabled="saving || loading || !!error || archiveConflict && !archiveConflictReady" @click="archiveContract">{{ archiveConflictReady ? '按最新版本重试归档' : customerArchive ? '删除' : '确认归档' }}</el-button></template>
    </el-dialog>

    <!-- 需求 10：授信作废。与合同归档的差别要在界面上说清：不新增版本、版本号不变。 -->
    <el-dialog v-model="creditArchiveDialog" append-to-body :title="customerArchive ? '删除资料' : '作废授信'" :align-center="customerArchive" width="min(460px, 94vw)" :close-on-click-modal="false" :close-on-press-escape="!saving && !loading" :show-close="!saving && !loading">
      <el-alert v-if="creditArchiveError" :type="creditArchiveConflict ? 'warning' : 'error'" :title="creditArchiveError" :closable="false">
        <template v-if="creditArchiveConflict"><el-button text :disabled="loading || saving" @click="refreshCreditArchiveConflict">刷新当前额度{{ flowContext ? '并请求刷新办理上下文' : '' }}</el-button></template>
      </el-alert>
      <p v-if="customerArchive">确定删除「{{ creditArchiveTarget?.document_name || creditArchiveTarget?.document_no }}」？</p>
      <p v-else-if="creditArchiveTarget">
        将作废 <strong>{{ creditArchiveTarget.currency }}</strong> · {{ platformLabel(creditArchiveTarget.platform || undefined) }} · V{{ creditArchiveTarget.version }}（{{ creditArchiveTarget.amount }} {{ creditArchiveTarget.currency }}）。
      </p>
      <p v-if="!customerArchive" class="muted">作废只把这一版标记为已作废，不新增版本、不删除历史；作废后该链没有当前授信，要恢复授信需重新登记（沿原链续版）。</p>
      <el-input v-if="!customerArchive" v-model="creditArchiveReason" type="textarea" :rows="3" maxlength="500" placeholder="请填写作废原因（如：换新凭证 / 到期终止）" :disabled="saving || loading" />
      <template #footer><el-button :disabled="saving || loading" @click="creditArchiveDialog = false">取消</el-button><el-button type="danger" :loading="saving" :disabled="saving || loading || !!error || creditArchiveConflict && !creditArchiveConflictReady" @click="archiveCredit">{{ creditArchiveConflictReady ? '按最新版本重试作废' : customerArchive ? '删除' : '确认作废' }}</el-button></template>
    </el-dialog>
  </section>
</template>

<style scoped>
.f12-subject-panel{padding:4px 0}.panel-heading{display:flex;justify-content:space-between;align-items:center;gap:12px;margin-bottom:14px}.panel-heading h3{margin:0 0 4px}.panel-heading p,.read-only-note{font-size:12px;color:var(--app-text-muted);margin:4px 0 12px}.heading-actions{display:flex;gap:8px}.panel-body h4{margin:18px 0 8px;font-size:14px}.panel-body h4:first-child{margin-top:0}.history-pagination{justify-content:flex-end;margin-top:10px}small{display:block;color:var(--app-text-muted);margin-top:4px}
/* 原型「上传合同/授信资料」：两列网格，备注占整行，页脚只有取消与保存。 */
.f12-form-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:4px 16px}
.f12-form-grid .full{grid-column:1/-1}
.f12-form-grid :deep(.el-form-item){margin-bottom:14px}
.f12-file{width:100%;padding:5px 0}
@media(max-width:640px){.f12-form-grid{grid-template-columns:1fr}}
.latest-version,.historical-version{display:block;font-size:12px;color:var(--app-text-muted)}.latest-version{color:var(--el-color-primary)}
/* 需求 10：按币种分别合计，币种之间用分隔符断开，避免被读成"一个总数"。 */
.credit-totals{font-size:12px;color:var(--app-text-muted);margin:8px 0 0}
.credit-total{display:inline-block;margin-left:10px;font-family:var(--app-font-mono,monospace);color:var(--app-text)}
.credit-total+.credit-total::before{content:"·";margin-right:10px;color:var(--app-text-muted)}
@media(max-width:640px){.panel-heading{align-items:flex-start;flex-direction:column}.heading-actions{flex-wrap:wrap}}
.customer-documents { padding: 0; }
.customer-documents .panel-heading { height: 58px; margin: 0; padding: 0 22px; border-block: 1px solid var(--app-border); flex-direction: row; align-items: center; }
.customer-documents .panel-heading h3 { margin: 0; font-size: 15px; }
.customer-documents .panel-heading :deep(.el-button) { margin-left: 0; padding-inline: 11px; }
.document-scroll { overflow-x: auto; }
.documents { font-size: 13px; width: 100%; min-width: 826px; table-layout: fixed; border-collapse: collapse; }
.documents th, .documents td { border-bottom: 1px solid var(--app-border); padding: 12px; text-align: left; overflow-wrap: anywhere; }
.documents th { height: 40px; background: var(--app-surface-muted); font-size: 12px; font-weight: 400; color: light-dark(#727781, var(--app-text-secondary)); white-space: nowrap; padding-block: 0; }
.documents th:first-child { width: 22.4%; }
.documents th:nth-child(3), .documents td:nth-child(3) { text-align: right; width: 12%; }
.documents th:last-child { width: 90px; }
.documents th button { font: inherit; color: inherit; padding: 0; border: none; background: none; cursor: pointer; }
.documents th span { color: var(--app-text-muted); font-size: 10px; margin-left: 4px; }
.documents .document-empty { text-align: center; color: var(--app-text-muted); height: 113px; }
.documents td :deep(.el-button) { margin: 0; max-width: 100%; }
.documents td :deep(.el-button span) { display: block; overflow: hidden; text-overflow: ellipsis; }
.document-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.document-actions :deep(.el-button) { padding-inline: 7px; }
.document-count { font-size: 12px; line-height: 18px; color: var(--app-text-muted); padding: 10px 16px; }
.customer-documents :deep(.archive-document-dialog) { border: 1px solid var(--app-border); border-radius: 11px; box-shadow: 0 12px 48px rgb(25 35 51 / 15%); }
.customer-documents :deep(.archive-document-dialog .el-dialog__header) { padding: 16px 20px; }
.customer-documents :deep(.archive-document-dialog .el-dialog__headerbtn) { top: 20px; }
.customer-documents :deep(.archive-document-dialog .el-dialog__footer) { background: color-mix(in srgb,var(--app-bg) 35%,var(--app-surface)); }
.customer-documents :deep(.archive-document-dialog .el-dialog__footer .el-button) { margin: 0; }
.customer-documents :deep(.archive-document-dialog strong) { font-size: 16px; line-height: 22px; }
.customer-documents :deep(.archive-document-dialog small) { font-size: 12px; line-height: 18px; margin: 1px 0 0; }
.document-form { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 16px; }
.document-form label { display: flex; flex-direction: column; gap: 6px; font-size: 12px; line-height: 18px; color: light-dark(#737983,var(--app-text-muted)); }
.document-form :is(input,select,textarea) { border: 1px solid var(--el-border-color); border-radius: 6px; width: 100%; padding: 6px 10px; height: 34px; font: inherit; font-size: 13px; color: light-dark(#32363e,var(--app-text-primary)); background: var(--app-surface); }
.document-form :is(input,select,textarea):focus { outline: 2px solid #728aff; outline-offset: 2px; }
.document-form textarea { height: 76px; resize: vertical; }
.document-form .wide { grid-column: 1 / -1; }
@media (max-width: 640px) { .document-form { grid-template-columns: 1fr; } }
</style>
