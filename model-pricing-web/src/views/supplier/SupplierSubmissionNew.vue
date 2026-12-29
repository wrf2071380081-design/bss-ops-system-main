<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { onBeforeRouteLeave, useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { supplierSubmissionsApi } from "../../api/supplierSubmissions";
import { supplierPerformanceReportsApi } from "../../api/supplierPerformanceReports";
import { canPreviewReport, downloadReportFile, reportExtensions, reportPreviewURL, reportSelectionError, reportStash, type StashedReportFiles } from "../../utils/submissionReportFiles";
import { supplierModelsApi } from "../../api/supplierModels";
import { supplierTestConfigGroupsApi, type SupplierTestConfigGroupDTO, type SupplierTestProtocolOptionDTO } from "../../api/supplierTestConfigGroups";
import { ApiError } from "../../domain/common";
import { priceApplicationIssue } from "../../domain/supplierAppliedApplication";
import { supplierAccountApi } from "../../api/supplierAccount";
import { useSessionStore } from "../../stores/session";
import { copyText } from "../../utils/clipboard";
import type { SupplierImportPreviewDTO, SupplierModelOptionDTO, SupplierSubmissionDTO, SupplierSubmissionRowDTO, SupplierSubmissionTestDTO, SupplierSubmissionWriteRow, SupplierTestCategory, SupplierTestJobDTO, SupplierTestProgressRowDTO } from "../../api/supplierSubmissions.types";

type EditableRow = SupplierSubmissionRowDTO & {
  localID?: string;
  apiKey?: string;
  resourceType?: string;
  configSaveAttempted?: boolean;
  needsAPIKeyReentry?: boolean;
  protocolsEdited?: boolean;
  savedConnectivityTarget?: string;
};

type StashedRow = Pick<EditableRow, "id" | "localID" | "interface_model_id" | "standard_model_id" |
  "standard_model_name" | "official_id" | "coefficient" | "test_base_url" | "resourceType" | "configSaveAttempted" |
  "needsAPIKeyReentry" | "protocols" | "protocolsEdited">;
interface StashedForm {
  revision: string;
  reason: string;
  rows: StashedRow[];
  reportSnapshot?: string;
}

const route = useRoute();
const router = useRouter();
const session = useSessionStore();
const openedSubmissionID = typeof route.query.id === "string" ? route.query.id : "";
function formStashKey(id: string) {
  return session.user ? `supplier:model-submission:stash:v1:${session.user.id}:${id || "new"}` : "";
}
const stashKey = computed(() => formStashKey(typeof route.query.id === "string" ? route.query.id : ""));
const legacyGroups = ref(false);
const reportFiles = ref<StashedReportFiles>({});
const reportRowKey = ref("");
const reportDialog = ref(false);
const reportFileError = ref("");
const reportPreview = ref("");
const reportStashBusy = ref(false);
const hasStashedForm = ref(false);
const selectedReports = computed(() => reportFiles.value[reportRowKey.value] ?? []);
const kind = computed(() => route.query.kind === "PRICE_CHANGE" ? "价格变更" : "模型新增");
const isPriceChange = computed(() => route.query.kind === "PRICE_CHANGE");
const resourceID = computed(() => typeof route.query.resource_id === "string" ? route.query.resource_id : "");
const expectedRevision = computed(() => typeof route.query.expected_revision === "string" ? route.query.expected_revision : "");
const modelName = computed(() => typeof route.query.model_name === "string" ? route.query.model_name : "当前模型");
const savedCoefficient = computed(() => typeof route.query.coefficient === "string" ? route.query.coefficient : "");
// 价格变更申报要带标准模型与供方模型名，否则后端建行时缺字段。
const standardModelID = computed(() => typeof route.query.standard_model_id === "string" ? route.query.standard_model_id : "");
const supplierModelID = computed(() => typeof route.query.supplier_model_id === "string" ? route.query.supplier_model_id : "");
/**
 * 价格变更的行（可多资源，§92「同一申请可以选择多个资源」）。
 *
 * 每行都带 resource_id：后端按「这条资源是不是你的、是否已准入、状态是否允许改价、
 * 同一次申请是否同节点」逐条校验（buildAppliedRows），前端这里只做提前提示。
 */
interface PriceRow {
  resource_id: string;
  standard_model_id: string;
  supplier_model_id: string;
  model_name: string;
  /** 当前采购系数（只读展示）。 */
  current_coefficient: string;
  /** 本次申请的新系数（可编辑）。 */
  new_coefficient: string;
  region: string;
}
const priceRows = ref<PriceRow[]>([]);
const priceLoading = ref(false);
const priceSaving = ref(false);
/** 价格变更草稿的申报单 id / revision（保存草稿后回填，续编时来自 ?id=）。 */
const priceDraftID = ref("");
const priceRevision = ref("");

/** 本次要改价的资源 id：优先 resource_ids=1,2,3，兼容单资源老链接 resource_id=1。 */
const priceResourceIDs = computed(() => {
  const raw = typeof route.query.resource_ids === "string" ? route.query.resource_ids : "";
  const ids = raw.split(",").map(value => value.trim()).filter(Boolean);
  if (ids.length) return ids;
  return resourceID.value ? [resourceID.value] : [];
});
// 申报说明是选填（2026-10-27 确认）：测试和提交都不拦，详情里空值显示「无补充说明」。
const reason = ref("");
const error = ref("");
const submitting = ref(false);
const attemptedSubmission = ref(false);
const saving = ref(false);
const lifecycle = ref(crypto.randomUUID());
const submissionID = ref("");
const revision = ref("");
const canEdit = ref(true);
const submittedOnce = ref(false);
const rows = ref<EditableRow[]>([]);
const savingRowConfigs = ref(new Set<string>());
const modelOptions = ref<SupplierModelOptionDTO[]>([]);
const modelKeyword = ref("");
const modelLoading = ref(false);
const modelError = ref("");
const loadingDraft = ref(false);
const savedBaseline = ref("");
// 并发编辑（409）：提示用户先取最新版本再重试，输入一律保留。
const draftConflict = ref(false), draftRefreshed = ref(false), latestDraftReason = ref("");
let savedRowIDs: string[] = [];
const dirty = computed(() => !!savedBaseline.value && savedBaseline.value !== snapshot());
const locked = computed(() => !canEdit.value || !deployRegion.value || saving.value || submitting.value || loadingDraft.value || testing.value);
const testCategories: SupplierTestCategory[] = ["CONNECTIVITY"];
let active = true;
let optionRequest: AbortController | undefined;
let draftRequest: AbortController | undefined;
const testBusy = ref<Record<string, boolean>>({});
const batchBusy = ref<"" | "ALL">("");

// ---- 准入测试配置组（000052 / 原型顶部卡片区）----
//
// 一个主体可以有多组 URL/Key（如「原单组配置」「华东通道」），模型行按行挂组。
// Key 只写不读：编辑卡片时不回显，提交时不传 api_key 表示保持不变。
const groups = ref<SupplierTestConfigGroupDTO[]>([]);
const groupsLoading = ref(false);
const groupSaving = ref(false);
const groupDialog = ref(false);
const groupEditingID = ref("");
const groupForm = ref({ name: "", base_url: "", api_key: "" });

// ---- 接口协议（000087 / 任务 23）----
//
// 每个配置组可以勾「探哪几条协议」。空 = 走平台默认（chat/responses/anthropic 三条）。
// 这不是锦上添花：纯 OpenAI 协议的中转站收到默认里的 /v1/messages 会返回 403，
// 平台汇总结论变「无法判定」，而判定只认 pass —— 那一行就永远提交不了（2026-12-01 报障）。
//
// 路径可以逐项覆盖（原型也允许）。存的时候**只存改过的**：没改就省略 path，
// 让平台按它自己的目录补；我们这边硬填一份默认值，平台改路径就会两边打架。
const protocolCatalog = ref<SupplierTestProtocolOptionDTO[]>([]);
const protocolStale = ref(false);
const protocolLoading = ref(false);
const protocolLoaded = ref(false);
const protocolLoadError = ref("");
// id → 自定义路径。没有这个键 = 用默认路径（不是"未选"；选中与否看 key 是否存在）。
const protocolDrafts = ref<Record<string, string>>({});
const protocolRow = ref<EditableRow>();

// 按 kind 分组的顺序与标题（对齐原型「接口协议」折叠区）。
const PROTOCOL_GROUPS: { key: string; label: string; kinds: string[] }[] = [
  { key: "text", label: "文本", kinds: ["chat", "responses", "responses_compact", "anthropic", "gemini"] },
  { key: "embedding", label: "向量", kinds: ["embeddings"] },
  { key: "rerank", label: "排序", kinds: ["rerank"] },
  { key: "tts", label: "语音", kinds: ["tts"] },
  { key: "image", label: "图片", kinds: ["images"] },
  { key: "video", label: "视频", kinds: ["video"] },
];

/** 目录按 kind 分组；未知 kind 归到「其他」，不能静默丢掉（平台加了新 kind 会看不见）。 */
const protocolGroups = computed(() => {
  const known = new Set(PROTOCOL_GROUPS.flatMap(group => group.kinds));
  const out = PROTOCOL_GROUPS.map(group => ({
    key: group.key,
    label: group.label,
    items: protocolCatalog.value.filter(item => group.kinds.includes(item.kind)),
  }));
  const others = protocolCatalog.value.filter(item => !known.has(item.kind));
  if (others.length) out.push({ key: "other", label: "其他", items: others });
  return out.filter(group => group.items.length > 0);
});
const selectedProtocolCount = computed(() => Object.keys(protocolDrafts.value).length);
// 测试进行中或表单只读时不许改协议：改了会让正在跑的那一轮结果立刻作废。
const protocolEditLocked = computed(() =>
  locked.value || (!legacyGroups.value && hasRunningTest.value) ||
  batchBusy.value !== "" || Object.values(testBusy.value).some(Boolean));
function protocolOption(id: string) { return protocolCatalog.value.find(item => item.id === id); }
function isProtocolSelected(id: string) { return Object.prototype.hasOwnProperty.call(protocolDrafts.value, id); }
function defaultProtocolPath(id: string) { return protocolOption(id)?.path || ""; }
function protocolDraftPath(id: string) { return protocolDrafts.value[id] || defaultProtocolPath(id); }
function isProtocolCustom(id: string) {
  const draft = protocolDrafts.value[id];
  return !!draft && draft !== defaultProtocolPath(id);
}
function toggleProtocol(id: string, checked: boolean) {
  if (protocolEditLocked.value) return;
  if (checked) protocolDrafts.value = { ...protocolDrafts.value, [id]: "" };
  else clearOneProtocol(id);
}
function clearOneProtocol(id: string) {
  const next = { ...protocolDrafts.value };
  delete next[id];
  protocolDrafts.value = next;
}
/** 改路径：改回默认值就当作"没改过"（省掉一个无意义的 path 字段）。 */
function setProtocolPath(id: string, value: string) {
  if (protocolEditLocked.value) return;
  const trimmed = value.trim();
  const next = { ...protocolDrafts.value };
  if (!trimmed || trimmed === defaultProtocolPath(id)) next[id] = "";
  else next[id] = trimmed;
  protocolDrafts.value = next;
}
function resetProtocolPath(id: string) {
  if (protocolEditLocked.value) return;
  protocolDrafts.value = { ...protocolDrafts.value, [id]: "" };
}
function selectAllProtocols() {
  if (protocolEditLocked.value) return;
  const next = { ...protocolDrafts.value };
  for (const item of protocolCatalog.value) if (!(item.id in next)) next[item.id] = "";
  protocolDrafts.value = next;
}
function clearProtocols() {
  if (protocolEditLocked.value) return;
  protocolDrafts.value = {};
}
/** 保存用：按目录顺序输出；未改路径的省略 path（让平台按目录补）。 */
function protocolsForSubmit() {
  return protocolCatalog.value
    .filter(item => isProtocolSelected(item.id))
    .map(item => isProtocolCustom(item.id)
      ? { id: item.id, path: protocolDrafts.value[item.id] }
      : { id: item.id });
}
/** 打开弹窗时按已保存的选择回填。 */
function resetProtocolDrafts(protocols: { id: string; path?: string }[]) {
  const next: Record<string, string> = {};
  for (const item of protocols) next[item.id] = (item.path || "").trim();
  protocolDrafts.value = next;
}
/**
 * 拉协议目录（只拉一次，打开弹窗时触发）。
 *
 * 平台不可达时后端降级返回内置 12 项 + stale=true（仍 200），所以这里是
 * "拿到就用"，只有真 4xx/5xx 才提示——不要因为平台抖动让配置组保存不了。
 */
async function loadProtocolCatalog(force = false) {
  if (protocolLoading.value) return;
  if (protocolLoaded.value && !force) return;
  protocolLoading.value = true;
  protocolLoadError.value = "";
  try {
    const catalog = await supplierTestConfigGroupsApi.protocols();
    if (!active) return;
    protocolCatalog.value = catalog.items;
    protocolStale.value = catalog.stale;
    protocolLoaded.value = true;
  } catch (value) {
    if (active) protocolLoadError.value = value instanceof Error && value.message
      ? value.message
      : "协议清单读取失败，可稍后重试。";
  } finally {
    if (active) protocolLoading.value = false;
  }
}
// 弹窗内错误。**不能复用页面顶部的 error**：那片区域在弹窗打开时被完全遮挡，
// 结果是「点保存没反应、窗口关不掉」，用户看不到真正原因（最常见是组名重复 409）。
const groupError = ref("");
const enabledGroups = computed(() => groups.value.filter(group => group.enabled));
const hasGroups = computed(() => groups.value.length > 0);
const defaultGroupID = computed(() => enabledGroups.value[0]?.id || "");
function groupByID(id?: string) { return groups.value.find(group => group.id === id); }
function groupLabel(id?: string) {
  const group = groupByID(id);
  if (!group) return "未选择";
  return `${group.name}${group.enabled ? "" : "（已停用）"}`;
}

/**
 * 「准入配置组」下拉的选项：启用中的组；若当前行挂着一个**不在启用列表里**的组
 * （被停用，或历史单据里的旧 id），把当前组补到最前面，否则下拉会显示空白。
 *
 * 必须容忍 groupByID 返回 undefined（2026-11-24 修复）：
 * 行是 onMounted 里由 `?id=` 回填（或新建空行）**同步**就位的，而 groups 列表是异步拉的，
 * 首屏渲染时列表还是空的。旧写法把 `groupByID(id)!` 直接展开进 v-for，
 * 渲染时读 `group.id` 抛 TypeError，Vue 的这次 patch 整体中断 →
 * 该行**后面的列（采购系数、操作）整格不渲染**，且后续更新一起哑掉（点导航没反应）。
 */
function groupOptionsFor(row: EditableRow): SupplierTestConfigGroupDTO[] {
  const current = row.test_config_group_id ? groupByID(row.test_config_group_id) : undefined;
  if (!current || current.enabled) return enabledGroups.value;
  return [current, ...enabledGroups.value];
}

/** 清掉指向"已不存在配置组"的行值——避免下拉显示裸 id。 */
function pruneUnknownGroups() {
  const known = new Set(groups.value.map(group => group.id));
  for (const row of rows.value) {
    if (row.test_config_group_id && !known.has(row.test_config_group_id)) row.test_config_group_id = "";
  }
}

async function loadGroups() {
  groupsLoading.value = true;
  try {
    const list = await supplierTestConfigGroupsApi.list();
    if (!active) return;
    groups.value = list;
    // 新行/未挂组的行默认选第一个启用组，避免"加一行就红"；
    // 同时清理**指向已不存在组**的历史值——否则 el-select 会直接把裸 id（如 5）
    // 显示出来，用户还没建组就看到一个数字，且选了新组也不生效（2026-11-19 反馈）。
    pruneUnknownGroups();
    for (const row of rows.value) {
      if (!row.test_config_group_id) row.test_config_group_id = defaultGroupID.value;
    }
  } catch (value) {
    if (active) showError(value, "准入配置组暂时无法读取，可稍后重试。");
  } finally {
    if (active) groupsLoading.value = false;
  }
}

function openCreateGroup() {
  groupEditingID.value = "";
  groupForm.value = { name: "", base_url: "", api_key: "" };
  // 新组默认不勾协议 = 走平台默认，与存量配置组行为一致。
  resetProtocolDrafts([]);
  groupError.value = "";
  groupDialog.value = true;
  void loadProtocolCatalog();
}

function openEditGroup(group: SupplierTestConfigGroupDTO) {
  groupEditingID.value = group.id;
  // Key 不回显：留空＝保持已保存的 Key。
  groupForm.value = { name: group.name, base_url: group.base_url, api_key: "" };
  resetProtocolDrafts(Array.isArray(group.protocols) ? group.protocols : []);
  groupError.value = "";
  groupDialog.value = true;
  void loadProtocolCatalog();
}

async function saveGroup() {
  if (groupSaving.value) return;
  const name = groupForm.value.name.trim();
  const baseURL = groupForm.value.base_url.trim();
  if (!name) { groupError.value = "请填写配置组名称。"; return; }
  if (!baseURL) { groupError.value = "请填写接口地址。"; return; }
  // 新建时 Key 必填（没有 Key 这条通道根本打不通）；编辑时留空=保留原 Key。
  if (!groupEditingID.value && !groupForm.value.api_key.trim()) {
    groupError.value = "请填写 API Key。";
    return;
  }
  groupSaving.value = true;
  groupError.value = "";
  error.value = "";
  let saved = false;
  try {
    const apiKey = groupForm.value.api_key.trim();
    if (groupEditingID.value) {
      // 不传 api_key = 保留原 Key；传值 = 覆盖。
      // protocols 每次都传当前状态：传 [] 就是"清空协议"（回到平台默认），
      // 与「不传 = 不改」是两件事，这里要的是前者。
      const patch: { name: string; base_url: string; api_key?: string; protocols: { id: string; path?: string }[] } =
        { name, base_url: baseURL, protocols: protocolsForSubmit() };
      if (apiKey) patch.api_key = apiKey;
      await supplierTestConfigGroupsApi.update(groupEditingID.value, patch, crypto.randomUUID());
      ElMessage.success("配置组已保存");
    } else {
      const created = await supplierTestConfigGroupsApi.create(
        apiKey
          ? { name, base_url: baseURL, api_key: apiKey, protocols: protocolsForSubmit() }
          : { name, base_url: baseURL, protocols: protocolsForSubmit() },
        crypto.randomUUID(),
      );
      ElMessage.success("配置组已新增");
      // 先把新组并入本地列表，再挂到当前表单里还没选组的行上。
      // 否则行立刻挂上 created.id，而 groups 还没刷新 → groupByID 查不到 →
      // 表格里会闪过（甚至一直停着）「该组尚未配置 Key」的误报。
      const merged = [...groups.value, created].sort(
        (a, b) => a.sort_order - b.sort_order || Number(a.id) - Number(b.id),
      );
      groups.value = merged;
      for (const row of rows.value) {
        if (!row.test_config_group_id) row.test_config_group_id = created.id;
      }
    }
    saved = true;
    groupDialog.value = false;
  } catch (value) {
    // 落在弹窗内，用户才看得到「该配置组名称已存在，请换一个名字」这类原因。
    if (active) groupError.value = value instanceof Error && value.message
      ? value.message
      : "配置组保存失败，请重试。";
  } finally {
    if (active) groupSaving.value = false;
  }
  if (!saved) return;
  // 关闭之后的刷新失败不等于「保存失败」，不能再用保存失败的文案去误导用户。
  try {
    await loadGroups();
    // 改组会刷新挂在它上面的行快照（换 URL/Key → 旧结果失效），重拉一次才看得到。
    if (submissionID.value) await reloadKeepingKeys();
  } catch (value) {
    if (active) showError(value, "配置组已保存，但列表刷新失败，请手动刷新页面。");
  }
}

async function disableGroup(group: SupplierTestConfigGroupDTO) {
  if (groupSaving.value) return;
  const used = rows.value.filter(row => row.test_config_group_id === group.id).length;
  try {
    await ElMessageBox.confirm(
      used > 0
        ? `停用后不影响已挂在该组上的 ${used} 个模型（仍可测试与提交），但建议改挂到其它组。确认停用？`
        : "停用后该组不再出现在「准入配置组」下拉里，确认停用？",
      `停用配置组「${group.name}」`, { confirmButtonText: "停用", cancelButtonText: "取消", type: "warning" },
    );
  } catch { return; }
  groupSaving.value = true;
  try {
    await supplierTestConfigGroupsApi.disable(group.id, crypto.randomUUID());
    ElMessage.success("配置组已停用");
    await loadGroups();
  } catch (value) {
    if (active) showError(value, "停用失败，请重试。");
  } finally {
    if (active) groupSaving.value = false;
  }
}

async function enableGroup(group: SupplierTestConfigGroupDTO) {
  if (groupSaving.value) return;
  groupSaving.value = true;
  try {
    await supplierTestConfigGroupsApi.update(group.id, { enabled: true }, crypto.randomUUID());
    ElMessage.success("配置组已启用");
    await loadGroups();
  } catch (value) {
    if (active) showError(value, "启用失败，请重试。");
  } finally {
    if (active) groupSaving.value = false;
  }
}

// ---- 门禁（000052 原型口径：**每组**至少一个连通成功 + 整批至少一次有效压测）----
//
// 与后端 checkSubmissionCoverage 同口径，两端必须一起改：
//   ① 只校验「本表单里实际用到的组」——建了但没用的组不拦人；
//   ② 连通要看 verdict 通过（不是"有结果就行"）；
//   ③ 每行必须挂组。
// 2026-11：门户不再提供压力测试，压测相关的前置校验与计数一并移除。
// 未挂组的行：提交前要拦（对应后端 400）。
const rowsWithoutGroup = computed(() => rows.value.filter(row => !row.test_config_group_id));
// 本次表单用到的组，按卡片顺序编号（「第 N 组」与卡片顺序一致）。
const usedGroups = computed(() => {
  const used = new Set(rows.value.map(row => row.test_config_group_id).filter(Boolean) as string[]);
  return groups.value.filter(group => used.has(group.id));
});
// 某组是否已经有「连通且通过」的模型。
function groupHasPassedConnectivity(groupID: string) {
  return rows.value.some(row => row.test_config_group_id === groupID && row.connectivity_tested && row.connectivity_passed);
}
const gateError = computed(() => {
  // 2026-11 口径：提交只校验"模型信息完整 + 每行挂了配置组"，
  // 连通性由服务端在提交时做**本地模拟检查**（不要求先跑真实测试，也没有压测门槛）。
  if (!rows.value.length) return "请至少添加一条模型。";
  if (legacyGroups.value && rowsWithoutGroup.value.length > 0) return `还有 ${rowsWithoutGroup.value.length} 个模型没有选择准入配置组。`;
  const incomplete = rows.value.find(row => !row.standard_model_id || !String(row.interface_model_id || "").trim());
  if (incomplete) return "每个模型都要选择标准模型并填写接口模型 ID。";
  // 2026-11-25 业务裁决：必须先跑连通性测试，全部通过才允许申报。
  const notPassed = rows.value.filter(row => !connPassed(row));
  if (notPassed.length > 0) {
    const names = notPassed.map(r => r.interface_model_id || r.standard_model_name).join("、");
    // 2026-12-01：失败常常不是模型不通，而是**组没选协议**（默认探测打到了上游不支持的协议）。
    // 这时补一句可执行的提示，别让人只看到「未通过」就去反复重测。
    const noProtocol = groups.value.some(
      (group) => group.enabled && !(group.protocols && group.protocols.length),
    );
    const hint = noProtocol
      ? "；若失败原因里有「无法判定」，多半是配置组没选接口协议（默认会探测 Anthropic Messages），请先在配置组里选实际支持的协议"
      : "";
    return `还有 ${notPassed.length} 个模型未通过连通性测试（${names}），请先点「连通性测试」。${hint}`;
  }
  return "";
});
const canSubmitBatch = computed(() => !gateError.value);

// ---- 连通性测试（2026-11-25：先测后报）----
const testing = ref(false);
// 这一行是否正在跑连通性测试（决定显示转圈而不是红/绿）
function isRowTesting(row: EditableRow) {
  const status = String(row.connectivity_job?.status || "").toUpperCase();
  return status === "QUEUED" || status === "RUNNING";
}
function connectivityTarget(row: SupplierSubmissionRowDTO, region: string) {
  return JSON.stringify([row.standard_model_id, row.interface_model_id.trim(), row.test_base_url.trim(), region,
    protocolSignature(row.protocols)]);
}

function protocolSignature(protocols: SupplierSubmissionRowDTO["protocols"]) {
  return (protocols ?? []).map(({ id, path }) => [id, path ?? ""]).sort(([a], [b]) => a.localeCompare(b));
}

function connState(row: EditableRow): "TESTING" | "PASS" | "FAIL" | "STALE" | "NONE" {
  const db = String(row.connectivity_status || "").toUpperCase();
  if (db === "STALE" || row.row_status === "STALE") return "STALE";
  const targetChanged = row.savedConnectivityTarget !== undefined &&
    (row.savedConnectivityTarget !== connectivityTarget(row, deployRegion.value) || !!row.apiKey?.trim() || row.needsAPIKeyReentry);
  if (targetChanged && (row.connectivity_job || db === "PASS" || db === "FAIL")) return "STALE";
  if (isRowTesting(row)) return "TESTING";
  if (db === "PASS" || db === "FAIL") return db;
  const job = row.connectivity_job;
  if (!job) return "NONE";
  if (job.passed || String(job.verdict || "").toLowerCase() === "pass") return "PASS";
  if (job.tested) return "FAIL";
  return "NONE";
}
const connPassed = (row: EditableRow) => connState(row) === "PASS";
const rowGroups = computed(() => {
  const map = new Map<string, { id: string; name: string; count: number }>();
  for (const row of rows.value) {
    const id = String(row.test_config_group_id || "");
    if (!id) continue;
    const hit = map.get(id) ?? { id, name: row.test_config_group_name || groupByID(id)?.name || "", count: 0 };
    hit.count += 1;
    map.set(id, hit);
  }
  return [...map.values()];
});
/**
 * 发测试前必须先把表单落库。
 *
 * 后端 batchTest 是从库里读行（store.TestRow）再发单的，模型名取 row.SupplierModelName；
 * 只在「还没有 submission id」时保存，会让「改了模型名/配置组再点测试」继续打旧值
 * （2026-12-01 实测：模型从 z-ai/glm-5.3-flash 改成 openai/gpt-6.2-sol，测试任务里仍是旧模型）。
 * 而且提交申请受门禁约束，供应商会卡在「测不了也提交不了」。
 *
 * 2026-12-01 起：只要表单有未保存改动（dirty）就先保存，保证「改完立刻测试就按新值发单」。
 * 注意 runBatch()（已无模板引用）里那套同样的判断是历史遗留，别再往那边加逻辑。
 */
async function ensureDraftSavedBeforeTest(): Promise<boolean> {
  if (legacyGroups.value && submissionID.value && !dirty.value) return true;
  return await ensureSubmission() && !!submissionID.value;
}
async function runConnectivity(groupID?: string) {
  if (locked.value || reportStashBusy.value || savingRowConfigs.value.size || (!legacyGroups.value && hasRunningTest.value)) return;
  testing.value = true;
  try {
    const previousRevision = revision.value;
    const previousStashKey = stashKey.value;
    if (!(await ensureDraftSavedBeforeTest())) return;
    const id = submissionID.value;
    if (!legacyGroups.value && id) {
      advanceFormStash(previousRevision, previousStashKey, formStashKey(id));
      if (route.query.id !== id) await router.replace({ query: { ...route.query, id } });
    }
    const groupsWithoutProtocols = groups.value.filter(group => group.enabled && !group.protocols?.length);
    if (legacyGroups.value && groupsWithoutProtocols.length) {
      ElMessage.warning(`配置组 ${groupsWithoutProtocols.map(group => group.name).join("、")} 将按测试平台默认协议检测。`);
    }
    const result = await supplierSubmissionsApi.batchTest(id, ["CONNECTIVITY"], crypto.randomUUID(), groupID);
    const started = new Map(result.items.filter(item => item.action === "STARTED" || item.action === "RETRIED")
      .map(item => [item.row_id, item.job_id]));
    for (const row of rows.value) {
      if (!started.has(row.id)) continue;
      row.connectivity_status = undefined;
      if (row.row_status === "STALE") row.row_status = "RUNNING";
      row.connectivity_job = { category: "CONNECTIVITY", status: "QUEUED", job_id: started.get(row.id) } as SupplierSubmissionTestDTO;
    }
    if (result.failed) ElMessage.warning(result.items.find(item => item.reason)?.reason || `${result.failed} 行未能发起连通性检测`);
    else if (started.size) ElMessage.success("已发起连通性检测");
    else ElMessage.info("已有测试任务或有效结果");
    lastRunning = runningKeySet();
    pollDelayMs.value = 1000;
    schedulePoll(0);
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : "发起测试失败");
  } finally {
    testing.value = false;
  }
}
// 放行时的提示：门禁只保证每组有一个能通，其余模型可能一个都没测。
const untestedCount = computed(() => rows.value.filter(row => !row.connectivity_tested).length);

function blankRow(): EditableRow {
  return { id: "", localID: crypto.randomUUID(), interface_model_id: "", standard_model_id: "", standard_model_name: "", official_id: "", coefficient: legacyGroups.value ? "1" : "0", test_base_url: "", apiKey: "", resourceType: "", test_api_key_configured: false, test_config_group_id: defaultGroupID.value, row_status: "DRAFT", connectivity_tested: false, connectivity_passed: false, stress_tested: false, stress_passed: false };
}
function snapshot() {
  // 凭据不参与脏检查：它是主体资源，改了也不影响「这份申报还没保存」的判断。
  // standard_model_id / interface_model_id 必须参与：它们是发测试时算目标指纹的入参
  // （后端 TargetFingerprint(standardModelID, supplierModelName, baseUrl, key)），
  // 漏判就会出现「改了模型 → 判为未改动 → 不保存 → 测试仍打旧模型」。
  return JSON.stringify({ reason: reason.value, rows: rows.value.map(row => ({ id: row.id, interface_model_id: row.interface_model_id, standard_model_id: row.standard_model_id, coefficient: row.coefficient, participate_test: !!row.participate_test, test_config_group_id: row.test_config_group_id })) });
}
function rememberSaved() { savedBaseline.value = snapshot(); lifecycle.value = crypto.randomUUID(); }
function normalizeSaved(dto: SupplierSubmissionDTO) {
  draftConflict.value = false; draftRefreshed.value = false; latestDraftReason.value = "";
  savedRowIDs = dto.rows.map(row => row.id).sort();
  submissionID.value = dto.id;
  revision.value = dto.revision;
  canEdit.value = dto.permissions.can_edit;
  reason.value = dto.reason || reason.value;
  legacyGroups.value = dto.kind === "MODEL_NEW" && dto.rows.length > 0 && !dto.rows.some(row => row.client_row_id);
  rows.value = dto.rows.map(row => ({
    ...row, localID: row.client_row_id, resourceType: row.resource_type ?? "",
    savedConnectivityTarget: row.client_row_id ? connectivityTarget(row, dto.region === "OVERSEAS" ? "OVERSEAS" : "CN") : undefined,
  }));
  rememberSaved();
}
function showError(value: unknown, fallback: string) { error.value = value instanceof Error ? value.message : fallback; }
function coefficientIsValid(value: string) {
  const amount = Number(value.trim());
  return /^(?:0?\.\d+|1(?:\.0+)?)$/.test(value.trim()) && Number.isFinite(amount) && amount > 0 && amount <= 1;
}
function submissionMultiplierError(value: string, forSubmission: boolean): string {
  const input = value.trim();
  if (!/^(?:[01](?:\.[0-9]{1,4})?|\.[0-9]{1,4})$/.test(input) || Number(input) > 1) {
    return forSubmission ? "须大于 0 且不超过 1，最多三位小数。" : "须在 0 至 1 之间，最多四位小数。";
  }
  if (forSubmission && (Number(input) === 0 || (input.split(".")[1]?.length ?? 0) > 3)) {
    return "须大于 0 且不超过 1，最多三位小数。";
  }
  return "";
}
const resourceTypes = ["官 Key", "官转", "号池", "自部署"];
const duplicateRowNumbers = computed(() => {
  if (legacyGroups.value) return [];
  const byModelAndType = new Map<string, number[]>();
  for (const [index, row] of rows.value.entries()) {
    const resourceType = row.resourceType ?? "";
    if (!row.standard_model_id || !resourceTypes.includes(resourceType)) continue;
    const key = JSON.stringify([row.standard_model_id, resourceType]);
    const numbers = byModelAndType.get(key) ?? [];
    numbers.push(index + 1);
    byModelAndType.set(key, numbers);
  }
  return [...byModelAndType.values()].filter(numbers => numbers.length > 1).flat().sort((a, b) => a - b);
});

function validateRows(forSubmission = false): string {
  if (!rows.value.length) return "请至少添加一条模型。";
  for (const [index, row] of rows.value.entries()) {
    const line = `第 ${index + 1} 行`;
    if (!row.interface_model_id.trim()) return `${line}请填写供货模型 ID。`;
    if (!row.standard_model_id) return `${line}请选择对应标准模型。`;
    if (legacyGroups.value) {
      if (!coefficientIsValid(row.coefficient)) return `${line}采购系数须大于 0 且不超过 1。`;
      if (!row.test_config_group_id) return `${line}请选择准入配置组。`;
    } else {
      const multiplierError = submissionMultiplierError(row.coefficient, forSubmission);
      if (multiplierError) return `${line}供货报价倍率${multiplierError}`;
      if (!row.test_base_url.trim()) return `${line}请填写 Base URL。`;
      if (forSubmission && !resourceTypes.includes(row.resourceType ?? "")) return `${line}请选择资源类型。`;
      if (row.needsAPIKeyReentry && !row.apiKey?.trim()) return `${line}请重新填写暂存前修改的 API Key。`;
      if (!row.apiKey?.trim() && !(row.id && row.test_api_key_configured)) return `${line}请填写 API Key。`;
    }
  }
  return "";
}
// 打开下拉时才加载：避免页面初次加载遇到后端未就绪就永久空白。
function ensureModelOptions(visible: boolean) {
  if (visible && !modelOptions.value.length && !modelLoading.value) void loadModelOptions();
}
function searchModelOptions(keyword: string) { modelKeyword.value = keyword; void loadModelOptions(); }
async function loadModelOptions() {
  optionRequest?.abort();
  const request = optionRequest = new AbortController();
  modelLoading.value = true;
  modelError.value = "";
  try {
    const result = await supplierSubmissionsApi.modelOptions(modelKeyword.value, request.signal);
    if (active && !request.signal.aborted) modelOptions.value = result;
  } catch (value) {
    if (active && !request.signal.aborted) {
      modelOptions.value = [];
      modelError.value = `${value instanceof Error ? value.message : "标准模型目录加载失败"}（请确认后端已启动，展开下拉可重试）`;
    }
  } finally { if (active && !request.signal.aborted) modelLoading.value = false; }
}
async function loadDraft(id: string) {
  draftRequest?.abort();
  const request = draftRequest = new AbortController();
  loadingDraft.value = true;
  error.value = "";
  try {
    const result = await supplierSubmissionsApi.get(id, request.signal);
    if (!active || request.signal.aborted) return;
    if (result.kind !== "MODEL_NEW") throw new Error("当前申报不是模型新增类型。请从申报记录重新打开。");
    normalizeSaved(result);
    if (legacyGroups.value) void loadGroups();
    deployRegion.value = result.region === "OVERSEAS" ? "OVERSEAS" : "CN";
    restoreStashedForm();
    // 重新打开一张还有任务在跑的申报单时接着盯，别让用户回来只看到「测试中」干等。
    if (hasRunningTest.value) watchTestProgress();
  } catch (value) {
    if (active && !request.signal.aborted) {
      canEdit.value = false;
      showError(value, "申报详情暂时无法加载。");
    }
  } finally { if (active && !request.signal.aborted) loadingDraft.value = false; }
}
const deployRegion = ref<"" | "CN" | "OVERSEAS">("");
const deploymentError = ref("");
const targetPlatform = computed(() => deployRegion.value === "CN" ? "国内平台" : deployRegion.value === "OVERSEAS" ? "海外平台" : "");

async function loadDeployment() {
  deploymentError.value = "";
  try {
    const { deploymentNode } = await supplierAccountApi.getAccount();
    if (!active) return;
    if (deploymentNode === "CN" || deploymentNode === "OVERSEAS") {
      deployRegion.value = deploymentNode;
    } else {
      deploymentError.value = "开户部署节点待核对，确认后才能发起模型新增申报。";
    }
  } catch (value) {
    if (active) deploymentError.value = value instanceof Error ? value.message : "无法读取开户部署节点，请重试。";
  }
}

function addRow() { rows.value.push(blankRow()); }
function rowKey(row: Pick<EditableRow, "localID" | "id">) { return row.localID || row.id; }

function clearReportPreview() {
  if (reportPreview.value) URL.revokeObjectURL(reportPreview.value);
  reportPreview.value = "";
}
function openReportFiles(row: EditableRow) {
  clearReportPreview();
  reportFileError.value = "";
  reportRowKey.value = rowKey(row);
  reportDialog.value = true;
}
function addReportFiles(event: Event) {
  const input = event.target as HTMLInputElement;
  const selected = Array.from(input.files ?? []);
  input.value = "";
  if (locked.value || reportStashBusy.value || !selected.length) return;
  reportFileError.value = reportSelectionError(selected, selectedReports.value.length);
  if (reportFileError.value) return;
  reportFiles.value[reportRowKey.value] = [...selectedReports.value, ...selected];
}
function removeReportFile(index: number) {
  clearReportPreview();
  reportFileError.value = "";
  reportFiles.value[reportRowKey.value] = selectedReports.value.filter((_, i) => i !== index);
}
function previewReportFile(file: File) {
  clearReportPreview();
  reportPreview.value = reportPreviewURL(file, file.name);
}
function rowConfigBusy(row: EditableRow) { return savingRowConfigs.value.has(rowKey(row)); }
function openRowProtocols(row: EditableRow) {
  if (protocolEditLocked.value || rowConfigBusy(row)) return;
  protocolRow.value = row;
  resetProtocolDrafts(row.protocols ?? []);
  groupDialog.value = true;
  void loadProtocolCatalog();
}
function confirmRowProtocols() {
  const row = protocolRow.value;
  if (!row || protocolEditLocked.value || !rows.value.includes(row)) return;
  const protocols = protocolsForSubmit();
  if (JSON.stringify(protocolSignature(protocols)) !== JSON.stringify(protocolSignature(row.protocols))) {
    row.protocols = protocols;
    row.protocolsEdited = true;
  }
  groupDialog.value = false;
}
async function removeRow(row: EditableRow) {
  if (locked.value || reportStashBusy.value || savingRowConfigs.value.size || (!legacyGroups.value && hasRunningTest.value)) return;
  const key = rowKey(row);
  const previousRevision = revision.value;
  error.value = "";
  savingRowConfigs.value.add(key);
  try {
    if (!legacyGroups.value && row.id && submissionID.value) {
      const result = await supplierSubmissionsApi.deleteAttachedRowConfig(submissionID.value, row.id, previousRevision);
      revision.value = result.revision;
      savedRowIDs = savedRowIDs.filter(id => id !== row.id);
      lifecycle.value = crypto.randomUUID();
    } else if (!row.id && row.configSaveAttempted) {
      await supplierSubmissionsApi.deleteRowConfig(key);
    }
    rows.value = rows.value.filter(candidate => candidate !== row);
    delete reportFiles.value[key];
    removeStashedRow(key, previousRevision);
  } catch (value) {
    showError(value, "未能删除模型配置，请重试。");
  } finally {
    savingRowConfigs.value.delete(key);
  }
}
async function copyRowField(value: string | undefined, label: string) {
  if (!value?.trim()) return;
  try {
    await copyText(value);
    ElMessage.success(`${label}已复制`);
  } catch {
    ElMessage.error(`${label}复制失败`);
  }
}

const copyingRowKeys = ref(new Set<string>());
async function copyRowAPIKey(row: EditableRow) {
  if (row.apiKey?.trim()) {
    await copyRowField(row.apiKey, "Key");
    return;
  }
  const key = rowKey(row);
  if (!key || !row.test_api_key_configured || copyingRowKeys.value.has(key)) return;
  const userID = session.user?.id;
  copyingRowKeys.value.add(key);
  try {
    const savedKey = await supplierSubmissionsApi.getRowConfigAPIKey(key);
    if (active && session.user?.id === userID && rows.value.includes(row)) {
      await copyRowField(savedKey, "Key");
    }
  } catch {
    ElMessage.error("无法读取已保存的 Key，请重试。");
  } finally {
    copyingRowKeys.value.delete(key);
  }
}

function selectStandardModel(row: EditableRow, id: string | number) {
  const option = modelOptions.value.find(item => item.id === String(id));
  row.standard_model_id = String(id || "");
  row.standard_model_name = option?.name || "";
  row.official_id = option?.official_id || "";
}
function writePayload() {
  const payloadRows: SupplierSubmissionWriteRow[] = rows.value.map(row => ({
    ...(row.id ? { id: row.id } : {}),
    interface_model_id: row.interface_model_id.trim(),
    standard_model_id: row.standard_model_id,
    coefficient: row.coefficient.trim(),
    participate_test: !!row.participate_test,
    ...(legacyGroups.value ? { test_config_group_id: row.test_config_group_id || "" } : {
      client_row_id: row.localID,
      test_base_url: row.test_base_url.trim(),
      ...(row.apiKey?.trim() ? { test_api_key: row.apiKey.trim() } : {}),
      resource_type: row.resourceType?.trim() || "",
      ...(row.protocolsEdited ? { protocols: row.protocols ?? [] } : {}),
    }),
  }));
  return { kind: "MODEL_NEW" as const, ...(submissionID.value ? { expected_revision: revision.value } : {}), reason: reason.value.trim(), rows: payloadRows };
}
async function stashForm() {
  if (legacyGroups.value || locked.value || reportStashBusy.value || savingRowConfigs.value.size || !stashKey.value) return;
  const storageKey = stashKey.value;
  const form: StashedForm = {
    revision: revision.value,
    reason: reason.value,
    rows: rows.value.map(row => ({
      id: row.id,
      localID: row.localID,
      interface_model_id: row.interface_model_id,
      standard_model_id: row.standard_model_id,
      standard_model_name: row.standard_model_name,
      official_id: row.official_id,
      coefficient: row.coefficient,
      test_base_url: row.test_base_url,
      resourceType: row.resourceType,
      configSaveAttempted: row.configSaveAttempted,
      protocols: row.protocols,
      protocolsEdited: row.protocolsEdited,
      needsAPIKeyReentry: row.needsAPIKeyReentry || (!!row.test_api_key_configured && !!row.apiKey?.trim()),
    })),
  };
  const files: StashedReportFiles = {};
  for (const row of form.rows) {
    const key = rowKey(row);
    if (reportFiles.value[key]?.length) files[key] = [...reportFiles.value[key]];
  }
  try {
    reportStashBusy.value = true;
    const previous = sessionStorage.getItem(storageKey);
    const previousSnapshot = previous ? (JSON.parse(previous) as StashedForm).reportSnapshot : undefined;
    if (Object.keys(files).length) {
      form.reportSnapshot = crypto.randomUUID();
      await reportStash.put(form.reportSnapshot, files);
    }
    if (!active || storageKey !== stashKey.value) {
      if (form.reportSnapshot) await reportStash.remove(form.reportSnapshot);
      return;
    }
    sessionStorage.setItem(storageKey, JSON.stringify(form));
    hasStashedForm.value = true;
    if (previousSnapshot) void reportStash.remove(previousSnapshot).catch(() => {});
    ElMessage.success("已暂存到当前标签页");
  } catch {
    if (form.reportSnapshot) void reportStash.remove(form.reportSnapshot).catch(() => {});
    ElMessage.error("暂存失败，当前输入仍保留在页面上");
  } finally { reportStashBusy.value = false; }
}

function removeStashedRow(key: string, previousRevision: string) {
  if (legacyGroups.value || !stashKey.value) return;
  try {
    const stored = sessionStorage.getItem(stashKey.value);
    if (!stored) return;
    const form = JSON.parse(stored) as StashedForm;
    const remaining = form.rows.filter(row => rowKey(row) !== key);
    const nextRevision = form.revision === previousRevision ? revision.value : form.revision;
    if (remaining.length === form.rows.length && nextRevision === form.revision) return;
    sessionStorage.setItem(stashKey.value, JSON.stringify({ ...form, revision: nextRevision, rows: remaining }));
    if (form.reportSnapshot) void reportStash.removeRow(form.reportSnapshot, key).catch(() => {});
  } catch {
    ElMessage.warning("页面已删除该行，暂存内容更新失败");
  }
}

function restoreStashedForm() {
  if (legacyGroups.value || !canEdit.value || !stashKey.value) return;
  try {
    const stored = sessionStorage.getItem(stashKey.value);
    if (!stored) return;
    const form = JSON.parse(stored) as StashedForm;
    if (form.revision !== revision.value) {
      ElMessage.warning("服务端申报已更新，已显示最新版本");
      return;
    }
    const savedRows = new Map(rows.value.filter(row => row.id).map(row => [row.id, row]));
    const restoredRows = form.rows.map(row => ({
      ...(savedRows.get(row.id) ?? blankRow()),
      ...row,
      apiKey: "",
      protocols: row.protocolsEdited ? row.protocols : savedRows.get(row.id)?.protocols ?? row.protocols,
    }));
    rows.value = restoredRows;
    hasStashedForm.value = true;
    reason.value = form.reason;
    if (form.reportSnapshot) {
      const storageKey = stashKey.value;
      reportStashBusy.value = true;
      void reportStash.get(form.reportSnapshot).then(files => {
        if (!active || stashKey.value !== storageKey) return;
        if (!files) throw new Error("暂存报告不存在");
        reportFiles.value = Object.fromEntries(rows.value.map(row => rowKey(row))
          .filter(key => files[key]?.length).map(key => [key, files[key]]));
      }).catch(() => {
        if (active) ElMessage.warning("暂存的性能报告无法恢复，请重新选择附件。");
      }).finally(() => { reportStashBusy.value = false; });
    }
    for (const row of rows.value) {
      if (!row.id) void restoreRowConfig(row);
    }
  } catch {
    ElMessage.warning("暂存内容读取失败");
  }
}

function advanceFormStash(previousRevision: string, oldKey: string, newKey = oldKey) {
  if (!oldKey || !newKey) return;
  try {
    const stored = sessionStorage.getItem(oldKey);
    if (!stored) return;
    const form = JSON.parse(stored) as StashedForm;
    if (form.revision !== previousRevision) return;
    const ids = new Map(rows.value.map(row => [rowKey(row), row.id]));
    form.rows = form.rows.map(row => ({ ...row, id: ids.get(rowKey(row)) || row.id }));
    form.revision = revision.value;
    sessionStorage.setItem(newKey, JSON.stringify(form));
    if (newKey !== oldKey) sessionStorage.removeItem(oldKey);
  } catch { /* The active form and files remain available for retry. */ }
}

async function restoreRowConfig(row: EditableRow) {
  try {
    const saved = await supplierSubmissionsApi.getRowConfig(rowKey(row));
    if (active && rows.value.includes(row) && !rowConfigBusy(row)) {
      row.test_api_key_configured = saved.test_api_key_configured;
      row.configSaveAttempted = true;
      if (!row.protocolsEdited && row.interface_model_id.trim() === saved.interface_model_id) row.protocols ??= saved.protocols;
    }
  } catch {
    // 暂存仍可恢复；服务器没有这一行时保留本地协议选择。
  }
}

async function ensureSubmission(): Promise<boolean> {
  if (saving.value || submitting.value || loadingDraft.value || !canEdit.value || draftConflict.value) return false;
  const issue = validateRows();
  if (issue) { error.value = issue; return false; }
  saving.value = true;
  error.value = "";
  try {
    const payload = writePayload();
    const result = submissionID.value
      ? await supplierSubmissionsApi.update(submissionID.value, payload, lifecycle.value)
      : await supplierSubmissionsApi.create(payload, lifecycle.value);
    if (!active) return false;
    normalizeSaved(result);
    return true;
  } catch (value) {
    if (active) {
      // 只有版本冲突才进「取最新版本」流程；测试占用（409 测试进行中）是拒绝本次改动，
      // 提示成「草稿已变化」会把人引去刷新，刷新也解决不了。
      // 「申报单已变化」这句是后端 writeSubmissionError 的固定文案，改文案时两边一起改。
      if (value instanceof ApiError && value.httpStatus === 409 && value.message.includes("申报单已变化")) {
        draftConflict.value = true; draftRefreshed.value = false;
      }
      showError(value, "保存失败，输入内容已保留。");
    }
    return false;
  } finally { if (active) saving.value = false; }
}
/**
 * 申报单被别人改过（409）时，只允许「取最新版本」而不是直接覆盖：
 * 先比对行 ID 集合，行结构变了就要求用户重新打开申报核对，避免静默丢掉别人的改动。
 */
async function refreshDraftConflict() {
  if (!draftConflict.value || !submissionID.value || locked.value) return;
  loadingDraft.value = true;
  try {
    const latest = await supplierSubmissionsApi.get(submissionID.value);
    if (!active) return;
    if (latest.id !== submissionID.value || latest.kind !== "MODEL_NEW" || !latest.permissions.can_edit) throw new Error("当前申报已不能编辑，请从申报记录重新打开；本次输入仍保留。");
    if (JSON.stringify(latest.rows.map(row => row.id).sort()) !== JSON.stringify(savedRowIDs)) throw new Error("服务端模型行已变化，请复制本次输入后重新打开申报核对，不能直接覆盖。当前输入已保留。");
    revision.value = latest.revision;
    latestDraftReason.value = latest.reason || "未填写";
    lifecycle.value = crypto.randomUUID();
    draftConflict.value = false; draftRefreshed.value = true; error.value = "";
  } catch (value) { if (active) showError(value, "刷新失败，你的输入已保留。"); }
  finally { if (active) loadingDraft.value = false; }
}
function applyTest(row: EditableRow, result: SupplierTestJobDTO) {
  // verdict / stale 要一起带回来，否则「未通过」会被显示成「已完成」。
  const test: SupplierSubmissionTestDTO = { category: result.category, status: result.status, tested: result.tested, passed: result.passed, verdict: result.verdict, stale: result.stale, job_id: result.job_id, report_id: result.report_id, connection_ms: result.connection_ms, rps: result.rps, tps: result.tps, started_at: result.started_at, eta_seconds: result.eta_seconds };
  if (result.category === "CONNECTIVITY") { row.connectivity_job = test; row.connectivity_tested = result.tested; row.connectivity_passed = result.passed; }
  else { row.stress_job = test; row.stress_tested = result.tested; row.stress_passed = result.passed; }
}
// 正在刷新的行：用 null 而不是 ""——未保存的行 id 就是空串，
// 用空串当初值会让「刷新结果」按钮在这些行上一直显示 loading（2026-10-28 报障）。
// 正在刷新的行：用 null 而不是 ""——未保存的行 id 就是空串，
// 用空串当初值会让「刷新结果」按钮在这些行上一直显示 loading（2026-10-28 报障）。
const refreshingRow = ref<string | null>(null);
async function refreshRow(row: EditableRow) {
  if (!submissionID.value || !row.id || refreshingRow.value) return;
  const tasks: Promise<void>[] = [];
  if (row.connectivity_job) tasks.push(refreshTest(row, "CONNECTIVITY"));
  if (row.stress_job) tasks.push(refreshTest(row, "STRESS"));
  if (!tasks.length) { ElMessage.info("这一行还没有测试任务，请先发起测试。"); return; }
  refreshingRow.value = row.id;
  try {
    await Promise.all(tasks);
    if (!active) return;
    // 以前点完什么都没有：现在至少告诉用户刷新到了什么。
    const running = [row.connectivity_job, row.stress_job].some(job => job && ["QUEUED", "RUNNING"].includes(job.status));
    if (running) ElMessage.info("已刷新：测试仍在进行中，请稍后再看。");
    else ElMessage.success("已刷新测试结果。");
  } finally { if (active) refreshingRow.value = null; }
}
async function refreshTest(row: EditableRow, category: SupplierTestCategory) {
  if (!submissionID.value || !row.id || testBusy.value[row.id + category]) return;
  testBusy.value = { ...testBusy.value, [row.id + category]: true };
  try { applyTest(row, await supplierSubmissionsApi.testStatus(submissionID.value, row.id, category)); }
  catch (value) { showError(value, "测试进度暂时无法读取。可以稍后重试。"); }
  finally { const next = { ...testBusy.value }; delete next[row.id + category]; testBusy.value = next; }
}

// ---- 自动盯结果（A）：发起后每几秒拉一次进度，用户不用再手点「刷新结果」 ----
// 前提：查进度接口是**只读**的（后端 TestProgress 不会发单），否则轮询等于反复发起测试。
const nowMs = ref(Date.now());
const pollDelayMs = ref(3000);
const finishedRowIDs = ref<string[]>([]);
let pollTimer: number | undefined;
let clockTimer: number | undefined;
let lastRunning = new Set<string>();

const isJobRunning = (job?: SupplierSubmissionTestDTO) => Boolean(job && ["QUEUED", "RUNNING"].includes(job.status));
const hasRunningTest = computed(() => rows.value.some(row => isJobRunning(row.connectivity_job) || isJobRunning(row.stress_job)));
// 压测耗时来自后端（和发单参数同源），有就拿来当等待预期。
const testEtaSeconds = computed(() => rows.value.map(row => row.stress_job?.eta_seconds).find(value => typeof value === "number" && value > 0) || 0);

function runningKeySet() {
  const keys = new Set<string>();
  for (const row of rows.value) {
    if (isJobRunning(row.connectivity_job)) keys.add(`${row.id}:CONNECTIVITY`);
    if (isJobRunning(row.stress_job)) keys.add(`${row.id}:STRESS`);
  }
  return keys;
}
function clearPollTimer() { if (pollTimer !== undefined) { window.clearTimeout(pollTimer); pollTimer = undefined; } }
function clearClockTimer() { if (clockTimer !== undefined) { window.clearInterval(clockTimer); clockTimer = undefined; } }
function stopPolling() { clearPollTimer(); clearClockTimer(); pollDelayMs.value = 3000; }
function schedulePoll(delay = pollDelayMs.value) {
  clearPollTimer();
  if (!active) return;
  pollTimer = window.setTimeout(() => { void pollProgress(); }, delay);
}
function ensureClock() {
  if (clockTimer !== undefined) return;
  // 只为了让「已用 N 秒」自己往前走，避免只能等下一次轮询才跳数字。
  clockTimer = window.setInterval(() => { nowMs.value = Date.now(); }, 1000);
}

async function pollProgress() {
  const id = submissionID.value;
  if (!active || !id) { stopPolling(); return; }
  // 页面在后台就别 3 秒一次了，切回来会立刻补一次。
  if (document.visibilityState === "hidden") { schedulePoll(10000); return; }
  try {
    const result = await supplierSubmissionsApi.testProgress(id);
    if (!active || submissionID.value !== id) return;
    applyProgress(result.rows);
    if (hasRunningTest.value) {
      pollDelayMs.value = Math.min(6000, pollDelayMs.value + 500);
      schedulePoll();
    } else { finishPolling(); }
  } catch {
    // 拉进度失败不该打断用户，退避后重试；真正的错误留给主动操作去暴露。
    pollDelayMs.value = Math.min(15000, pollDelayMs.value * 2);
    schedulePoll();
  }
}

function applyProgress(items: SupplierTestProgressRowDTO[]) {
  for (const item of items) {
    const row = rows.value.find(entry => entry.id === item.row_id);
    if (!row) continue;
    // NOT_STARTED 表示这一行根本没有这类任务，别平白给它挂一个「未测试」标签。
    if (item.connectivity.status !== "NOT_STARTED") applyTest(row, item.connectivity);
    if (item.stress.status !== "NOT_STARTED") applyTest(row, item.stress);
  }
  const after = runningKeySet();
  const done = [...lastRunning].filter(key => !after.has(key));
  lastRunning = after;
  if (!done.length) return;
  // 有任务刚落地：闪一下这几行，并告诉用户可以去核对了。
  const ids = [...new Set(done.map(key => key.split(":")[0]))];
  finishedRowIDs.value = ids;
  window.setTimeout(() => { finishedRowIDs.value = []; }, 5000);
  ElMessage.success(ids.length === 1 ? "连通性检测已完成，可查看结果。" : `${ids.length} 个模型的连通性检测已完成。`);
}

function finishPolling() { stopPolling(); lastRunning = new Set(); }

// 发起成功 / 重新打开页面时启动；已无任务在跑就什么都不做。
function watchTestProgress() {
  if (!active || !submissionID.value) return;
  lastRunning = runningKeySet();
  if (!lastRunning.size) { stopPolling(); return; }
  ensureClock();
  schedulePoll(1200);
}

function rowClassName({ row }: { row: EditableRow }) { return finishedRowIDs.value.includes(row.id) ? "row-finished" : ""; }

// 运行中的标签不说「未测试」，并带上已用时间；超过预估两倍就明说「比预期慢」。
function testStateLabel(job: SupplierSubmissionTestDTO | undefined, tested: boolean, passed: boolean) {
  if (isJobRunning(job)) return job?.status === "QUEUED" ? "排队中" : "测试中";
  return testState(tested, passed, job?.verdict);
}
function testTagType(job: SupplierSubmissionTestDTO | undefined, tested: boolean, passed: boolean): "success" | "danger" | "info" | "warning" {
  if (isJobRunning(job)) return "warning";
  return testType(tested, passed, job?.verdict);
}
function elapsedLabel(job?: SupplierSubmissionTestDTO) {
  if (!isJobRunning(job) || !job?.started_at) return "";
  const startedAt = Date.parse(job.started_at);
  if (!Number.isFinite(startedAt)) return "";
  const seconds = Math.max(0, Math.floor((nowMs.value - startedAt) / 1000));
  if (job.status === "QUEUED") return `已排队 ${seconds}s`;
  const eta = job.eta_seconds || 0;
  if (eta && seconds > eta * 2) return `已用 ${seconds}s · 比预期慢`;
  return `已用 ${seconds}s${eta ? ` / 约 ${eta}s` : ""}`;
}
// 行状态中文文案（后端派生值 → 原型文案）
const ROW_STATUS_LABELS: Record<string, string> = {
  UNTESTED: "未测试", RUNNING: "测试中", STALE: "已失效",
  PASSED: "已通过", FAILED: "未通过", SUPPLEMENT: "待补", PENDING: "待测试", DRAFT: "草稿",
};
function rowStatusLabel(value: string) { return ROW_STATUS_LABELS[value] || value; }
function rowStatusType(value: string): "success" | "warning" | "info" | "danger" {
  switch (value) {
    case "PASSED": return "success";
    case "FAILED": return "danger";
    case "STALE": return "warning";
    case "RUNNING": return "warning";
    default: return "info";
  }
}
// 压测没有 verdict：测完只能算「已完成」，不能显示成「未通过」。
function testState(tested: boolean, passed: boolean, verdict?: string) {
  if (!tested) return "未测试";
  if (passed) return "通过";
  if (!verdict) return "已完成";
  return "未通过";
}
// 压测没有 verdict：测完只能算「已完成」，不能显示成「未通过」——颜色也得中性。
function testType(tested: boolean, passed: boolean, verdict?: string): "success" | "danger" | "info" {
  if (!tested) return "info";
  if (passed) return "success";
  if (!verdict) return "info";
  return "danger";
}
function rowMetrics(row: EditableRow) {
  const parts: string[] = [];
  if (row.connectivity_job?.connection_ms) parts.push(`${row.connectivity_job.connection_ms} ms`);
  if (row.stress_job?.rps) parts.push(`RPS ${row.stress_job.rps}`);
  if (row.stress_job?.tps) parts.push(`TPS ${row.stress_job.tps}`);
  return parts.join(" · ");
}
async function reloadKeepingKeys() {
  if (!submissionID.value) return;
  const result = await supplierSubmissionsApi.get(submissionID.value);
  if (active) normalizeSaved(result);
}
// 单一入口「发起测试／异常重试」：连通测全部行，压力只测勾选行。
async function runBatch() {
  if (batchBusy.value || !rows.value.length) return;

  // 每个用到的组都得先配好 Key：否则发出去也只会被平台拒，白占任务。
  // 这里在**前端就拦掉**，不发起任何请求。
  const missingKey = usedGroups.value.find(group => !group.has_api_key);
  if (missingKey) {
    error.value = `配置组「${missingKey.name}」还没有配置 Key，请先到上方「准入测试配置」里补上。`;
    ElMessage.warning(error.value);
    return;
  }
  if (!submissionID.value || dirty.value) {
    if (!(await ensureSubmission())) return;
  }
  if (!submissionID.value) { error.value = "申报单尚未创建，请稍后重试。"; return; }
  batchBusy.value = "ALL";
  error.value = "";
  try {
    const result = await supplierSubmissionsApi.batchTest(submissionID.value, ["CONNECTIVITY"], lifecycle.value);
    if (!active) return;
    // 每次发起后轮换 lifecycle：否则幂等中间件会把上次响应原样回放，按钮像没反应。
    lifecycle.value = crypto.randomUUID();
    await reloadKeepingKeys();
    const parts = [`已发起 ${result.started} 个`];
    if (result.retried) parts.push(`重测 ${result.retried} 个`);
    if (result.skipped) parts.push(`跳过 ${result.skipped} 个（已有结果或正在跑）`);
    if (result.not_selected) parts.push(`${result.not_selected} 个未勾选压力测试`);
    if (result.failed) parts.push(`${result.failed} 个失败`);
    ElMessage.success(parts.join("，"));
    // 发起成功就开始盯结果：压测要跑几十秒，别让用户守着点「刷新结果」。
    watchTestProgress();
  } catch (value) {
    // 失败也要换 lifecycle：幂等中间件会记住这次请求的键，不换的话
    // 用户再点一次就是「幂等冲突」，而不是重新发起（2026-12-04 反馈）。
    lifecycle.value = crypto.randomUUID();
    if (active) showError(value, "测试未能启动，请重试。");
  } finally { if (active) batchBusy.value = ""; }
}

// ---- Excel 导入 ----
const importBusy = ref(false);
const importInput = ref<HTMLInputElement | null>(null);
const importPreview = ref<SupplierImportPreviewDTO | null>(null);
const importDialog = ref(false);

function triggerImport() { importInput.value?.click(); }
async function downloadTemplate() {
  try {
    const blob = await supplierSubmissionsApi.importTemplate();
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = "申报导入模板.xlsx";
    link.click();
    URL.revokeObjectURL(url);
  } catch (value) { showError(value, "模板下载失败。"); }
}
async function onImportFile(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  importBusy.value = true;
  error.value = "";
  try {
    const preview = await supplierSubmissionsApi.parseImport(file);
    importPreview.value = preview;
    importDialog.value = true;
  } catch (value) {
    showError(value, "文件解析失败，请确认是模板格式的 xlsx。");
  } finally { importBusy.value = false; }
}
function applyImport() {
  const preview = importPreview.value;
  if (!preview) return;
  // 有错误行就整批不导入：以前是"只导 ok 的"，用户以为全导进去了，
  // 实际错的行被静默丢掉（000052 的「组名匹不上」尤其容易这样消失）。
  if (preview.error_count > 0) {
    error.value = `还有 ${preview.error_count} 行有问题，请修正后重新导入（错误见预览列表）。`;
    ElMessage.error(error.value);
    return;
  }
  const accepted = preview.rows.filter(row => row.ok && row.standard_model_id);
  for (const item of accepted) {
    rows.value.push({
      ...blankRow(),
      interface_model_id: item.interface_model_id,
      standard_model_id: String(item.standard_model_id),
      standard_model_name: item.standard_model_name || "",
      official_id: item.official_id || "",
      coefficient: item.coefficient,
      participate_test: item.participate_test,
    });
  }
  importDialog.value = false;
  importPreview.value = null;
  ElMessage.success(`已导入 ${accepted.length} 行，请补充每行的 Base URL 和 API Key。`);
}

async function submitDraft() {
  if (locked.value || reportStashBusy.value || savingRowConfigs.value.size || hasRunningTest.value || duplicateRowNumbers.value.length) return;
  attemptedSubmission.value = true;
  if (!canSubmitBatch.value) { error.value = `还不能提交：${gateError.value}`; return; }
  const issue = validateRows(true);
  if (issue) { error.value = issue; return; }
  submitting.value = true;
  error.value = "";
  try {
    const previousRevision = revision.value;
    const batch = rows.value.map(row => ({ key: rowKey(row), files: reportFiles.value[rowKey(row)] || [] }))
      .filter(row => row.files.length > 0);
    const payload = writePayload();
    const saved = submissionID.value
      ? await supplierSubmissionsApi.update(submissionID.value, payload, lifecycle.value)
      : await supplierSubmissionsApi.create(payload, lifecycle.value);
    if (!active) return;
    normalizeSaved(saved);
    advanceFormStash(previousRevision, stashKey.value);
    if (batch.length) {
      const serverRows = new Map(saved.rows.map(row => [row.client_row_id || row.id, row.id]));
      const attachments = batch.map(row => ({ id: serverRows.get(row.key) || "", files: row.files }));
      if (attachments.some(row => !row.id)) throw new Error("无法确认报告对应的模型行，请重新加载申报。");
      await supplierPerformanceReportsApi.submit(saved.id, saved.revision, attachments);
    } else {
      await supplierSubmissionsApi.submit(saved.id, saved.revision, reason.value, lifecycle.value);
    }
    if (!active) return;
    submittedOnce.value = true;
    if (stashKey.value) {
      try {
        const stored = sessionStorage.getItem(stashKey.value);
        sessionStorage.removeItem(stashKey.value);
        const snapshot = stored ? (JSON.parse(stored) as StashedForm).reportSnapshot : undefined;
        if (snapshot) void reportStash.remove(snapshot).catch(() => {});
      } catch { /* 提交已完成 */ }
    }
    stopPolling();
    ElMessage.success("申报已提交，后续状态以办理进度为准。");
    await router.replace({ path: "/supplier/home", query: { tab: "history" } });
  } catch (value) {
    if (!active) return;
    if (value instanceof ApiError && (value.details as { inactive_standard_models?: string[] } | undefined)?.inactive_standard_models?.length) {
      await ElMessageBox.alert(value.message, "无法提交申报", { type: "warning", confirmButtonText: "知道了" }).catch(() => {});
    } else {
      showError(value, "申报未能提交，输入内容已保留在页面上。");
    }
  }
  finally { if (active) submitting.value = false; }
}
/**
 * 把改价行拉到页面上：读自有模型列表拿「当前系数 / 节点 / 供方模型名」。
 *
 * - 从模型管理勾选多行过来：resource_ids=1,2,3；
 * - 单资源老链接：resource_id=1&expected_revision=…&coefficient=…（列表查不到时用 query 兜底）；
 * - 续编草稿：先按草稿行里的 resource_id 调本函数，再把草稿里的新系数覆写上去。
 */
async function loadPriceRows(ids?: string[]) {
  const wanted = ids?.length ? ids : priceResourceIDs.value;
  if (!wanted.length) { error.value = "缺少资源信息，请从模型管理页面重新发起。"; return; }
  priceLoading.value = true;
  error.value = "";
  try {
    const page = await supplierModelsApi.list({ page: 1, size: 100 });
    const byID = new Map(page.list.map(item => [item.id, item]));
    const single = wanted.length === 1;
    priceRows.value = wanted.map(id => {
      const fact = byID.get(id);
      return {
        resource_id: id,
        standard_model_id: fact?.standard_model_id || (single ? standardModelID.value : ""),
        supplier_model_id: fact?.supplier_model_id || (single ? supplierModelID.value : ""),
        model_name: fact?.model_name || (single ? modelName.value : `资源 ${id}`),
        current_coefficient: fact?.coefficient || (single ? savedCoefficient.value : ""),
        new_coefficient: "",
        region: fact?.region || "",
      };
    });
  } catch (value) {
    error.value = value instanceof Error ? value.message : "资源信息加载失败，请刷新重试。";
  } finally {
    priceLoading.value = false;
  }
}

/** 价格变更的本地校验（同节点 + 每行系数合法）：规则收在 domain，组件只调用。 */
function priceIssue(): string {
  return priceApplicationIssue(priceRows.value, coefficientIsValid);
}

function pricePayload() {
  return {
    kind: "PRICE_CHANGE" as const,
    reason: reason.value.trim(),
    rows: priceRows.value.map(row => ({
      resource_id: row.resource_id,
      interface_model_id: row.supplier_model_id,
      standard_model_id: row.standard_model_id,
      coefficient: row.new_coefficient.trim(),
    })),
  };
}

/**
 * 保存/刷新改价草稿（§92「可保存合法草稿并从模型管理操作记录续编」）。
 *
 * 与「模型新增申报」不同：申报页不存草稿，改价页**要存**（两者判断分开，别共用一套）。
 * 草稿落在 submission（kind=PRICE_CHANGE、status=DRAFT），只在供应商自己的
 * 「模型管理 → 申报记录 → 改价草稿」里可见；不进申报记录列表、不进内部待办。
 */
async function persistPriceDraft(requireReason: boolean): Promise<boolean> {
  const issue = priceIssue();
  if (issue) { error.value = issue; return false; }
  if (requireReason && !reason.value.trim()) { error.value = "请填写价格变更原因。"; return false; }
  const payload = pricePayload();
  try {
    const saved = priceDraftID.value
      ? await supplierSubmissionsApi.update(priceDraftID.value, { ...payload, expected_revision: priceRevision.value }, lifecycle.value)
      : await supplierSubmissionsApi.create(payload, lifecycle.value);
    priceDraftID.value = saved.id;
    priceRevision.value = saved.revision;
    lifecycle.value = crypto.randomUUID();
    return true;
  } catch (value) {
    showError(value, "保存失败，你的输入已保留。");
    return false;
  }
}

async function savePriceDraft() {
  if (priceSaving.value || submitting.value) return;
  priceSaving.value = true;
  error.value = "";
  try {
    if (await persistPriceDraft(false)) ElMessage.success("草稿已保存，可从「模型管理 → 申报记录」继续编辑。");
  } finally { if (active) priceSaving.value = false; }
}

async function submitPriceChange() {
  if (submitting.value || priceSaving.value) return;
  submitting.value = true;
  error.value = "";
  try {
    if (!(await persistPriceDraft(true))) return;
    // 价格变更走申报主链路（kind=PRICE_CHANGE）：先落单（上面）再提交，
    // 后端对这类单子不做测试门禁；行以 resource_id 为准，同节点在服务端再校验一次。
    await supplierSubmissionsApi.submit(priceDraftID.value, priceRevision.value, reason.value.trim(), lifecycle.value);
    if (!active) return;
    ElMessage.success("价格变更申报已提交。");
    await router.replace({ path: "/supplier/home", query: { tab: "history" } });
  } catch (value) { if (active) showError(value, "价格变更申报未完成，请重试。"); }
  finally { if (active) submitting.value = false; }
}

/** 续编改价草稿：?kind=PRICE_CHANGE&id=<submissionId>。 */
async function loadPriceDraft(id: string) {
  loadingDraft.value = true;
  try {
    const detail = await supplierSubmissionsApi.get(id);
    if (detail.kind !== "PRICE_CHANGE") throw new Error("当前申报不是价格变更类型。");
    priceDraftID.value = detail.id;
    priceRevision.value = detail.revision;
    reason.value = detail.reason || "";
    const ids = detail.rows.map(row => row.resource_id).filter((value): value is string => Boolean(value));
    await loadPriceRows(ids);
    // 草稿里的「新系数」覆写到对应行上（resource_id 对齐）。
    for (const row of priceRows.value) {
      const saved = detail.rows.find(item => item.resource_id === row.resource_id);
      if (saved) row.new_coefficient = saved.coefficient || "";
    }
  } catch (value) {
    error.value = value instanceof Error ? value.message : "草稿读取失败。";
  } finally {
    if (active) loadingDraft.value = false;
  }
}
onMounted(() => {
  void loadModelOptions();
  if (isPriceChange.value) {
    // 价格变更：?id= 续编草稿；否则按 resource_ids / resource_id 建行。
    if (openedSubmissionID) void loadPriceDraft(openedSubmissionID);
    else void loadPriceRows();
  } else if (openedSubmissionID) {
    void loadDraft(openedSubmissionID);
  } else {
    rows.value = [blankRow()];
    savedBaseline.value = snapshot();
    restoreStashedForm();
    void loadDeployment();
  }
});
onBeforeRouteLeave(async () => {
  if (isPriceChange.value || submittedOnce.value || !canEdit.value) return true;
  const edited = dirty.value || rows.value.some(row => row.test_base_url.trim() || row.apiKey?.trim() || row.resourceType || row.protocolsEdited);
  if (!edited && !Object.keys(reportFiles.value).length && (!submissionID.value || openedSubmissionID)) return true;
  try {
    const leaveMessage = hasStashedForm.value
      ? "已暂存的内容可在当前标签页恢复，未暂存的修改会丢失。"
      : "离开后，本次填写的申报内容不会保留。";
    await ElMessageBox.confirm(leaveMessage, "离开申报页面？", {
      confirmButtonText: "离开", cancelButtonText: "继续填写", type: "warning",
    });
    return true;
  } catch {
    return false;
  }
});
onBeforeUnmount(() => { active = false; clearReportPreview(); stopPolling(); optionRequest?.abort(); draftRequest?.abort(); });
</script>

<template>
  <section class="supplier-portal-head">
    <div class="eyebrow">SUPPLIER / SUBMISSION</div>
    <h1>发起申报 · {{ kind }}</h1>
    <p>供应商只提交申请；办理状态、测试结论和接入结果以服务端返回为准。</p>
  </section>

  <section v-if="isPriceChange" class="panel price-change-panel" v-loading="priceLoading">
    <el-alert title="价格变更会创建独立申报，并按当前主体和资源版本进入办理流程；同一次申请只能选择同一部署节点的资源，改价沿用原测试记录。"
      type="info" :closable="false" />
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <!-- 本次将影响的资源清单：多资源一次提交（§92），确认前逐行可核对 -->
    <el-table :data="priceRows" size="small" class="price-table" empty-text="没有可改价的资源">
      <el-table-column label="模型 / 资源" min-width="240">
        <template #default="{ row }">
          <div>{{ row.model_name || "—" }}</div>
          <div class="muted">资源 {{ row.resource_id }} · {{ row.region === "OVERSEAS" ? "海外" : "国内" }}</div>
        </template>
      </el-table-column>
      <el-table-column label="当前采购系数" width="130">
        <template #default="{ row }">{{ row.current_coefficient || "—" }}</template>
      </el-table-column>
      <el-table-column label="新采购系数 *" width="190">
        <template #default="{ row }">
          <el-input v-model="row.new_coefficient" inputmode="decimal" placeholder="例如 0.6800" :disabled="submitting || priceSaving" />
        </template>
      </el-table-column>
    </el-table>
    <el-form label-position="top" class="price-reason" @submit.prevent="submitPriceChange">
      <el-form-item label="变更原因 *（提交必填；存草稿可先不写）">
        <el-input v-model="reason" type="textarea" :rows="3" maxlength="500" show-word-limit :disabled="submitting || priceSaving" />
      </el-form-item>
    </el-form>
    <div class="form-actions">
      <el-button :disabled="submitting || priceSaving" @click="router.back()">返回</el-button>
      <el-button :loading="priceSaving" :disabled="submitting || !priceRows.length" @click="savePriceDraft">保存草稿</el-button>
      <el-button type="primary" :loading="submitting" :disabled="priceSaving || !priceRows.length" @click="submitPriceChange">提交价格变更</el-button>
    </div>
  </section>

  <section v-else class="panel submission-panel" v-loading="loadingDraft">
    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false" />
    <el-alert v-if="draftConflict" title="申报单已被其他人修改，当前输入已保留。请先刷新最新版本，再核对后重试。" type="warning" :closable="false"><el-button text :disabled="locked" @click="refreshDraftConflict">刷新最新版本</el-button></el-alert>
    <el-alert v-if="draftRefreshed" :title="`已取得最新版本 R${revision}；服务端说明：${latestDraftReason}。当前表单仍是你本次填写的内容，请核对后重试。`" type="warning" :closable="false" />
    <el-alert v-if="modelError" :title="modelError" type="error" :closable="false" show-icon />

    <!-- 准入测试配置组（原型表单顶部：卡片式多组） -->
    <div v-if="legacyGroups" class="group-block" v-loading="groupsLoading">
      <div class="group-head">
        <div>
          <h3 class="group-title">准入测试配置</h3>
          <p class="group-note">每个配置组是一套独立 URL／Key；下面的模型要选择用哪一组做准入测试。仅用于本主体准入测试，不用于平台运营测试。</p>
        </div>
        <el-button size="small" type="primary" plain :disabled="locked || groupSaving" @click="openCreateGroup">＋ 新增配置组</el-button>
      </div>
      <el-empty v-if="!groups.length && !groupsLoading" description="还没有配置组，先新增一组再添加模型" :image-size="60" />
      <div v-else class="group-cards">
        <div v-for="(group, index) in groups" :key="group.id" class="group-card" :class="{ 'is-disabled': !group.enabled }">
          <div class="group-card-head">
            <span class="group-name">第 {{ index + 1 }} 组 · {{ group.name }}</span>
            <el-tag v-if="!group.enabled" size="small" type="info">已停用</el-tag>
          </div>
          <div class="group-url" :title="group.base_url">{{ group.base_url }}</div>
          <!-- 协议回显：空数组 = 未选择（走平台默认），不要显示成"全选"。
               2026-12-01：这里原来只是一句灰字「未选择协议（按平台默认探测）」，
               供应商找不到在哪选 → 该组默认探到 Anthropic Messages 被上游 403，
               结论「无法判定」→ 永远提交不了（真实卡死）。改成**可点的入口**，
               并把后果写在旁边，让人知道为什么要选。 -->
          <div class="group-protocols">
            <template v-if="group.protocols && group.protocols.length">
              <el-tag v-for="p in group.protocols" :key="p.id" size="small" effect="plain">{{ p.id }}<template v-if="p.path"> · {{ p.path }}</template></el-tag>
            </template>
            <template v-else>
              <el-button text size="small" type="warning" :disabled="locked || groupSaving" @click="openEditGroup(group)">
                未选择协议 · 点此选择
              </el-button>
              <div class="muted">未选＝按平台默认探测（含 Anthropic Messages）；上游不支持该协议时会被判「无法判定」，提交会被拦</div>
            </template>
          </div>
          <div class="group-card-foot">
            <el-tag size="small" :type="group.has_api_key ? 'success' : 'warning'">
              {{ group.has_api_key ? "Key 已保存" : "待配置 Key" }}
            </el-tag>
            <span class="group-actions">
              <el-button text size="small" :disabled="locked || groupSaving" @click="openEditGroup(group)">编辑</el-button>
              <el-button v-if="group.enabled" text size="small" type="danger" :disabled="locked || groupSaving" @click="disableGroup(group)">停用</el-button>
              <el-button v-else text size="small" :disabled="locked || groupSaving" @click="enableGroup(group)">启用</el-button>
            </span>
          </div>
        </div>
      </div>
    </div>

    <el-alert v-if="deploymentError" :title="deploymentError" type="warning" :closable="false" show-icon>
      <el-button link type="primary" @click="loadDeployment">重新读取</el-button>
    </el-alert>
    <div class="batch-actions">
      <label class="deploy-region">
        部署节点
        <el-input :model-value="deployRegion === 'CN' ? '国内' : deployRegion === 'OVERSEAS' ? '海外' : ''" placeholder="待核对" readonly />
      </label>
      <label class="deploy-region">
        目标接入平台
        <el-input :model-value="targetPlatform" placeholder="待核对" readonly />
      </label>
    </div>

    <div v-if="!legacyGroups" class="model-table-heading">
      <h2>申报模型</h2>
      <el-button :disabled="locked" @click="addRow">添加模型</el-button>
    </div>
    <el-alert v-if="duplicateRowNumbers.length"
      :title="`第 ${duplicateRowNumbers.join('、')} 行有重复的标准模型和资源类型，请删除重复行或修改资源类型。`"
      type="error" show-icon :closable="false" />
    <el-table :data="rows" :row-key="rowKey" class="submission-table" :row-class-name="rowClassName" empty-text="还没有模型，点「添加模型」开始">
      <el-table-column v-if="!legacyGroups" type="index" label="序号" width="62" />
      <el-table-column :label="legacyGroups ? '对应标准模型' : '标准模型'" :min-width="legacyGroups ? 260 : 170">
        <template #default="{ row }">
          <el-select v-model="row.standard_model_id" filterable clearable remote :remote-method="searchModelOptions" :loading="modelLoading" placeholder="选择对应标准模型" :disabled="locked || rowConfigBusy(row)" @change="selectStandardModel(row, $event)" @visible-change="ensureModelOptions">
            <!-- 远程搜索只加载了一部分选项：已选中的模型可能不在列表里，
                 el-select 找不到 option 时会直接把 value（一个整数 id）显示出来，
                看起来就是「对应标准模型」里莫名出现 361。这里用行上的名称兜底。 -->
            <el-option v-if="row.standard_model_id && !modelOptions.some(item => item.id === row.standard_model_id)"
              :key="`picked-${row.standard_model_id}`"
              :label="row.standard_model_name ? `${row.standard_model_name}${row.official_id ? ' · ' + row.official_id : ''}` : `已选模型 #${row.standard_model_id}`"
              :value="row.standard_model_id" />
            <el-option v-for="item in modelOptions" :key="item.id" :label="`${item.name} · ${item.official_id}`" :value="item.id" />
          </el-select>
          <small v-if="row.standard_model_name" class="muted">{{ row.standard_model_name }} · {{ row.official_id }}</small>
        </template>
      </el-table-column>
      <el-table-column label="供货模型 ID" :min-width="legacyGroups ? 200 : 160">
        <template #default="{ row }"><el-input v-model="row.interface_model_id" placeholder="供应商侧接口模型 ID" maxlength="128" :disabled="locked || rowConfigBusy(row)" /></template>
      </el-table-column>
      <el-table-column v-if="legacyGroups" label="准入配置组" min-width="190">
        <template #default="{ row }">
          <!-- 只列启用中的组；行已挂在停用组上时，把当前组也补进选项，否则下拉会显示空。
               选项来源见 groupOptionsFor：必须容忍 groups 尚未加载（草稿恢复早于列表）。 -->
          <el-select v-model="row.test_config_group_id" placeholder="选择准入配置组" :disabled="locked">
            <el-option
              v-for="group in groupOptionsFor(row)"
              :key="group.id" :value="group.id" :label="group.name + (group.enabled ? '' : '（已停用）')"
            />
          </el-select>
          <small v-if="groupByID(row.test_config_group_id) && !groupByID(row.test_config_group_id)!.enabled" class="warn-text">该组已停用，建议改挂其它组</small>
          <small v-else-if="!groupByID(row.test_config_group_id)?.has_api_key" class="warn-text">该组尚未配置 Key</small>
        </template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="Base URL" min-width="205">
        <template #default="{ row, $index }">
          <div class="row-field">
            <el-input v-model="row.test_base_url" type="url" aria-label="Base URL" :name="`base-url-${$index + 1}`"
              placeholder="https://api.example.com" maxlength="512" :disabled="locked || rowConfigBusy(row)" />
            <el-button size="small" :disabled="!row.test_base_url.trim()" @click="copyRowField(row.test_base_url, 'URL')">复制 URL</el-button>
          </div>
        </template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="API Key" min-width="205">
        <template #default="{ row, $index }">
          <div class="row-field">
            <el-input v-model="row.apiKey" type="password" aria-label="API Key" :name="`api-key-${$index + 1}`"
              :placeholder="row.needsAPIKeyReentry ? '请重新填写 API Key' : row.test_api_key_configured ? (row.id ? '已配置，留空保留' : '已保存，可复制后填入') : '填写 API Key'"
              maxlength="512" autocomplete="new-password" :disabled="locked || rowConfigBusy(row)"
              @input="row.needsAPIKeyReentry = false" />
            <el-button size="small" :loading="copyingRowKeys.has(rowKey(row))"
              :disabled="!row.apiKey?.trim() && !row.test_api_key_configured" @click="copyRowAPIKey(row)">复制 Key</el-button>
          </div>
        </template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="供货报价倍率" width="140">
        <template #default="{ row }">
          <el-input v-model="row.coefficient" aria-label="供货报价倍率" inputmode="decimal" placeholder="例如 0.75" :disabled="locked || rowConfigBusy(row)" />
          <small v-if="attemptedSubmission && submissionMultiplierError(row.coefficient, true)" class="submission-field-error">
            {{ submissionMultiplierError(row.coefficient, true) }}
          </small>
        </template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="资源类型" width="125">
        <template #default="{ row, $index }">
          <el-select v-model="row.resourceType" aria-label="资源类型" :aria-invalid="duplicateRowNumbers.includes($index + 1)" placeholder="请选择" :disabled="locked || rowConfigBusy(row)">
            <el-option v-for="type in resourceTypes" :key="type" :label="type" :value="type" />
          </el-select>
          <small v-if="duplicateRowNumbers.includes($index + 1)" class="submission-field-error">标准模型和资源类型重复</small>
        </template>
      </el-table-column>
      <el-table-column label="连通性" width="145" align="center">
        <template #default="{ row }">
          <el-tag v-if="connState(row) === 'TESTING'" size="small" type="info">
            <el-icon class="is-loading" style="vertical-align:-2px;margin-right:4px">
              <svg viewBox="0 0 1024 1024" width="12" height="12" aria-hidden="true">
                <path fill="currentColor" d="M512 64a448 448 0 1 1 0 896 448 448 0 0 1 0-896zm0 128a320 320 0 1 0 0 640 320 320 0 0 0 0-640z" opacity=".25" />
                <path fill="currentColor" d="M512 64a448 448 0 0 1 448 448h-128a320 320 0 0 0-320-320z" />
              </svg>
            </el-icon>测试中
          </el-tag>
          <el-tag v-else-if="connState(row) === 'PASS'" size="small" type="success">通过</el-tag>
          <el-tag v-else-if="connState(row) === 'STALE'" size="small" type="warning">已失效，需重新检测</el-tag>
          <el-tag v-else-if="connState(row) === 'FAIL'" size="small" type="danger">未通过</el-tag>
          <el-tag v-else size="small" type="info">未测试</el-tag>
        </template>
      </el-table-column>
      <el-table-column v-if="legacyGroups" label="采购系数" width="130">
        <template #default="{ row }"><el-input v-model="row.coefficient" inputmode="decimal" placeholder="0.6800" :disabled="locked" /></template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="性能报告" width="112">
        <template #default="{ row }">
          <el-button size="small" :disabled="locked || reportStashBusy" @click="openReportFiles(row)">上传报告（{{ reportFiles[rowKey(row)]?.length ?? 0 }}）</el-button>
        </template>
      </el-table-column>
      <el-table-column v-if="!legacyGroups" label="接口协议" min-width="210">
        <template #default="{ row }">
          <div class="row-protocols">
            <div class="row-actions">
              <el-button size="small" :loading="rowConfigBusy(row)" :disabled="locked || hasRunningTest || rowConfigBusy(row)"
                @click="openRowProtocols(row)">选择协议</el-button>
              <el-tag v-if="row.protocols?.length" size="small" type="success">已选 {{ row.protocols.length }} 项</el-tag>
              <el-tag v-else size="small" type="info">未选择</el-tag>
            </div>
            <div v-if="row.protocols?.length" class="group-protocols">
              <el-tag v-for="protocol in row.protocols" :key="protocol.id" size="small" effect="plain">{{ protocol.id }}<template v-if="protocol.path"> · {{ protocol.path }}</template></el-tag>
            </div>
          </div>
        </template>
      </el-table-column>
      <el-table-column label="操作" :width="legacyGroups ? 80 : 124" :align="legacyGroups ? 'center' : 'left'">
        <template #default="{ row }">
          <div class="row-actions">
            <el-button v-if="!legacyGroups" size="small" disabled>检测日志</el-button>
            <el-button link type="danger" :disabled="locked || reportStashBusy || !!savingRowConfigs.size || (!legacyGroups && hasRunningTest)" @click="removeRow(row)">删除</el-button>
          </div>
        </template>
      </el-table-column>
    </el-table>

    <p v-if="legacyGroups" class="rule-note">先点「连通性测试」：可一键测全部配置组，也可只测某个组。**所有模型都通过后才允许提交申报**；专业压力测试由内部执行。</p>

    <div v-if="legacyGroups" class="form-actions form-actions--inline">
      <el-button :disabled="locked" @click="addRow">添加模型</el-button>
      <el-button :loading="testing" :disabled="locked || !rows.length" @click="runConnectivity()">一键连通性测试</el-button>
      <el-dropdown v-if="rowGroups.length > 1" trigger="click" :disabled="locked || testing" @command="runConnectivity">
        <el-button style="margin-left:8px">按配置组测试 ▾</el-button>
        <template #dropdown><el-dropdown-menu>
          <el-dropdown-item v-for="g in rowGroups" :key="g.id" :command="g.id">测试配置组{{ g.id }}：{{ g.name || "未命名" }}（{{ g.count }} 个模型）</el-dropdown-item>
        </el-dropdown-menu></template>
      </el-dropdown>
      <el-button type="success" :loading="submitting" :disabled="!canSubmitBatch" @click="submitDraft">提交申请</el-button>
    </div>

    <el-alert
      v-if="hasRunningTest"
      type="info"
      show-icon
      :closable="false"
      :title="`测试正在服务端运行${testEtaSeconds ? `（压测约 ${testEtaSeconds} 秒）` : ''}：页面会自动更新进度和结果，可以先补充其他模型，或者直接离开——回来在「申报记录」里也能看到结果。`"
    />

    <el-form-item label="申报说明">
      <el-input v-model="reason" type="textarea" :rows="3" maxlength="500" show-word-limit :disabled="locked" placeholder="选填：补充给办理方的信息" />
    </el-form-item>
    <template v-if="legacyGroups">
      <el-alert v-if="!canSubmitBatch" :title="`尚不能提交：${gateError}`" type="warning" :closable="false" show-icon />
      <el-alert v-else-if="!duplicateRowNumbers.length" title="全部模型连通性已通过，可以提交申报。" type="success" :closable="false" show-icon />
    </template>

    <el-dialog v-model="importDialog" title="导入预览" width="760px">
      <template v-if="importPreview">
        <p class="muted">共 {{ importPreview.total }} 行，可导入 {{ importPreview.ok_count }} 行，错误 {{ importPreview.error_count }} 行。</p>
        <el-table :data="importPreview.rows" size="small" max-height="380" style="width: 100%">
          <el-table-column prop="line" label="行" width="60" />
          <el-table-column prop="standard_model_name" label="标准模型" min-width="140" />
          <el-table-column prop="interface_model_id" label="接口模型 ID" min-width="140" />
          <el-table-column prop="coefficient" label="系数" width="80" />
          <el-table-column label="压力" width="70"><template #default="{ row }">{{ row.participate_test ? "是" : "否" }}</template></el-table-column>
          <el-table-column label="校验" min-width="220">
            <template #default="{ row }">
              <span v-if="row.ok" class="muted">通过</span>
              <span v-else class="inline-error">{{ row.errors.join("；") }}</span>
            </template>
          </el-table-column>
        </el-table>
      </template>
      <template #footer>
        <el-button @click="importDialog = false">取消</el-button>
        <el-button type="primary" :disabled="!importPreview?.ok_count || importPreview.error_count > 0" @click="applyImport">
          导入 {{ importPreview?.ok_count || 0 }} 行{{ importPreview?.error_count ? `（有 ${importPreview.error_count} 行待修正）` : "" }}
        </el-button>
      </template>
    </el-dialog>
    <!-- 历史配置组和逐行申报使用同一套协议选择控件。 -->
    <el-dialog v-model="groupDialog" :title="legacyGroups ? (groupEditingID ? '编辑配置组' : '新增配置组') : '选择协议'" width="680px" top="6vh" @closed="protocolRow = undefined">
      <!-- 错误必须落在弹窗里：页面顶部的 error 区域会被遮罩完全挡住。 -->
      <el-alert v-if="legacyGroups && groupError" :title="groupError" type="error" show-icon :closable="false" class="group-dialog-error" />
      <!-- 协议区最多 12 项，弹窗内容会超过一屏；给表单加滚动，否则底部「保存」够不着。 -->
      <el-form label-width="110px" class="group-form-scroll">
        <template v-if="legacyGroups">
          <el-form-item label="组名" required>
            <el-input v-model="groupForm.name" maxlength="64" placeholder="如：原单组配置 / 华东通道" :disabled="groupSaving" />
          </el-form-item>
          <el-form-item label="接口地址" required>
            <el-input v-model="groupForm.base_url" placeholder="https://api.example.com/v1（填 demo 使用平台演示模型）" :disabled="groupSaving" />
          </el-form-item>
          <el-form-item :label="groupEditingID ? 'API Key（留空保留）' : 'API Key'" required>
            <el-input v-model="groupForm.api_key" type="password" show-password autocomplete="new-password"
                      :placeholder="groupEditingID ? '留空表示不修改已保存的 Key' : '该通道的 API Key'" :disabled="groupSaving" />
            <!-- Key 加密存储、永不回显：打开编辑时必然是空的，这不是没保存成功。 -->
            <p v-if="groupEditingID" class="muted" style="margin:6px 0 0;font-size:12px">
              该组已保存过 Key（出于安全不回显）。留空 = 保持原 Key；要更换请直接填写新的。
            </p>
          </el-form-item>
        </template>
        <el-form-item label="接口协议">
          <div class="protocol-block" v-loading="protocolLoading">
            <el-alert v-if="protocolLoadError" :title="protocolLoadError" type="error" :closable="false" show-icon class="protocol-alert" />
            <!-- stale 只做轻提示：平台抖动不该拦住「改 URL/Key」这类正常操作。 -->
            <el-alert v-if="protocolStale && !protocolLoadError" title="协议清单为内置兜底，可能不是最新" type="warning" :closable="false" show-icon class="protocol-alert" />
            <p v-if="protocolEditLocked" class="warn-text">测试进行中，稍后再改。</p>
            <div class="protocol-head">
              <span v-if="!selectedProtocolCount" class="muted">未选择协议 → 连通性测试会按平台默认探测（含 Anthropic Messages）。上游不支持该协议时会判「无法判定」，这一行就提交不了。</span>
              <span v-else class="muted">已选 {{ selectedProtocolCount }} 条；连通性测试只探这几条。</span>
              <span class="protocol-actions">
                <el-button text size="small" :disabled="protocolEditLocked || !protocolCatalog.length" @click="selectAllProtocols">全选</el-button>
                <el-button text size="small" :disabled="protocolEditLocked || !selectedProtocolCount" @click="clearProtocols">清空</el-button>
              </span>
            </div>
            <div v-for="grp in protocolGroups" :key="grp.key" class="protocol-group">
              <div class="protocol-group-title">{{ grp.label }}</div>
              <div v-for="item in grp.items" :key="item.id" class="protocol-row">
                <el-checkbox
                  :model-value="isProtocolSelected(item.id)"
                  :disabled="protocolEditLocked"
                  @update:model-value="toggleProtocol(item.id, $event === true)"
                >
                  {{ item.name }}<span class="protocol-id">{{ item.id }}</span>
                </el-checkbox>
                <template v-if="isProtocolSelected(item.id)">
                  <el-input
                    size="small" class="protocol-path"
                    :model-value="protocolDraftPath(item.id)"
                    placeholder="默认路径"
                    :disabled="protocolEditLocked"
                    @update:model-value="setProtocolPath(item.id, String($event))"
                  />
                  <el-tag v-if="isProtocolCustom(item.id)" size="small" type="warning">已改</el-tag>
                  <el-button v-if="isProtocolCustom(item.id)" text size="small" :disabled="protocolEditLocked" @click="resetProtocolPath(item.id)">恢复默认</el-button>
                </template>
              </div>
            </div>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="groupDialog = false">取消</el-button>
        <el-button v-if="legacyGroups" type="primary" :loading="groupSaving" @click="saveGroup">保存</el-button>
        <el-button v-else type="primary" :disabled="protocolEditLocked || protocolLoading || !!protocolLoadError" @click="confirmRowProtocols">确定</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="reportDialog" title="性能报告" width="min(680px, 94vw)" append-to-body @close="clearReportPreview">
      <p>每个模型最多 5 份，每份不超过 5 MB。附件随申报暂存，提交时上传原件。</p>
      <input type="file" multiple :accept="reportExtensions" :disabled="locked || reportStashBusy" aria-label="选择性能报告" @change="addReportFiles">
      <el-alert v-if="reportFileError" :title="reportFileError" type="error" :closable="false" />
      <ul v-if="selectedReports.length">
        <li v-for="(file, index) in selectedReports" :key="index">
          {{ file.name }}
          <el-button v-if="canPreviewReport(file.name)" link type="primary" @click="previewReportFile(file)">预览</el-button>
          <el-button link type="primary" @click="downloadReportFile(file, file.name)">下载</el-button>
          <el-button link type="danger" :disabled="locked || reportStashBusy" @click="removeReportFile(index)">删除</el-button>
        </li>
      </ul>
      <iframe v-if="reportPreview" :src="reportPreview" title="性能报告预览" sandbox="" style="width: 100%; height: 350px; border: 1px solid var(--el-border-color)" />
    </el-dialog>
    <div class="form-actions">
      <span v-if="!legacyGroups" class="muted preview-status">暂存内容可在当前标签页刷新后恢复，未保存的 API Key 需重新输入。</span>
      <el-button @click="router.push('/supplier/home')">返回</el-button>
      <el-button v-if="!legacyGroups" type="primary" :loading="reportStashBusy" :disabled="locked || !!savingRowConfigs.size || !stashKey" @click="stashForm">暂存</el-button>
      <el-button v-if="!legacyGroups" :loading="testing" :disabled="locked || reportStashBusy || hasRunningTest || !!savingRowConfigs.size || !rows.length"
        @click="runConnectivity()">一键连通性检测</el-button>
      <el-button v-if="!legacyGroups" type="primary" :loading="submitting"
        :disabled="locked || reportStashBusy || hasRunningTest || !!savingRowConfigs.size || !canSubmitBatch || !!duplicateRowNumbers.length" @click="submitDraft">提交申报</el-button>
    </div>
    <p v-if="legacyGroups" class="muted security-note">每个模型按所选「准入配置组」的 URL／Key 发起测试并计算指纹；改某一组的 URL 或 Key 只会让**挂在该组上**的旧结果失效（其它组不受影响）。内部人员发起测试使用平台自己的凭据与额度，与供应商凭据分开。</p>
  </section>
</template>

<style scoped>
.submission-field-error { display: block; color: var(--el-color-danger); }
.supplier-portal-head { margin-bottom: 18px; }
.supplier-portal-head .eyebrow { color: var(--app-text-muted); font-size: 11px; letter-spacing: .16em; }
.supplier-portal-head h1 { margin: 8px 0 6px; font-size: 32px; letter-spacing: -.02em; }
.supplier-portal-head p { margin: 0; color: var(--app-text-muted); font-size: 13px; }
.submission-panel,.price-change-panel { display: grid; grid-template-columns: minmax(0, 1fr); gap: 18px; padding: 22px; }
.group-block { border: 1px solid var(--app-border); border-radius: 8px; padding: 16px 18px; display: grid; gap: 12px; }
.group-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.group-title { margin: 0; font-size: 14px; font-weight: 600; }
.group-note { margin: 4px 0 0; color: var(--app-text-muted); font-size: 12px; line-height: 1.6; max-width: 720px; }
.group-cards { display: grid; grid-template-columns: repeat(auto-fill,minmax(240px,1fr)); gap: 12px; }
.group-card { border: 1px solid var(--app-border); border-radius: 8px; padding: 12px 14px; display: grid; gap: 8px; background: var(--app-bg-subtle, #fafafa); }
.group-card.is-disabled { opacity: .72; border-style: dashed; }
.group-card-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.group-name { font-weight: 600; font-size: 13px; }
/* URL 脱敏：长地址横向截断，完整值放 title 里 */
.group-url { font-size: 12px; color: var(--app-text-muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.group-card-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.group-actions { display: flex; gap: 2px; }
.warn-text { color: #b42318; font-size: 12px; display: block; margin-top: 2px; }
.group-dialog-error { margin-bottom: 12px; }
.batch-actions { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.deploy-region { display: inline-flex; align-items: center; gap: 8px; }
.deploy-region :deep(.el-input) { width: 110px; }
.model-table-heading { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.model-table-heading h2 { margin: 0; font-size: 16px; }
.row-field, .row-actions { display: flex; align-items: center; gap: 6px; }
.row-field :deep(.el-input) { min-width: 0; }
.row-field :deep(.el-button), .row-actions :deep(.el-button) { flex-shrink: 0; margin-left: 0; }
.row-actions:has(> .el-button:only-child) { justify-content: center; }
.batch-hint { color: var(--app-text-muted); font-size: 12px; }
.submission-table :deep(.el-select) { width: 100%; }
.test-cell { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
/* 结果刚下来时闪一下，避免用户没注意到自动刷新。 */
:deep(.el-table__row.row-finished > td) { background: #f0f9eb !important; transition: background-color .6s ease; }
.test-pill { display: inline-flex; }
.rule-note { margin: 0; color: var(--app-text-muted); font-size: 12px; line-height: 1.7; }
.form-actions { display: flex; justify-content: flex-end; gap: 10px; }
.preview-status { align-self: center; margin-right: auto; }
.form-actions--inline { justify-content: flex-start; flex-wrap: wrap; }
.muted,.inline-error { color: var(--app-text-muted); font-size: 12px; }
.inline-error { color: #b42318; }
.security-note { margin: 0; }
@media(max-width: 900px) { .group-cards { grid-template-columns: 1fr; } }

/* ---- 接口协议（000087 / 任务 23）---- */
.group-protocols { display: flex; flex-wrap: wrap; gap: 4px; font-size: 12px; }
.row-protocols { display: grid; gap: 6px; }
.protocol-block { display: grid; gap: 8px; width: 100%; }
.protocol-alert { margin: 0; }
.protocol-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.protocol-actions { display: flex; gap: 2px; flex-shrink: 0; }
.protocol-group { border-top: 1px dashed var(--app-border); padding-top: 6px; }
.protocol-group-title { font-size: 12px; font-weight: 600; color: var(--app-text-muted); margin-bottom: 4px; }
.protocol-row { display: flex; align-items: center; gap: 8px; padding: 2px 0; }
.protocol-row :deep(.el-checkbox) { margin-right: 0; }
.protocol-id { margin-left: 6px; color: var(--app-text-muted); font-size: 11px; font-family: var(--app-mono, monospace); }
.protocol-path { width: 240px; flex-shrink: 0; }
.group-form-scroll { max-height: 58vh; overflow-y: auto; padding-right: 6px; }
/* 改价多资源：资源清单表 + 原因区块 */
.price-table { margin: 12px 0 6px; }
.price-reason { margin-top: 6px; }
</style>
