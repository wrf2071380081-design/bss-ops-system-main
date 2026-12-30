<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { ApiError } from "../../../domain/common";
import { resourceReportsApi, type ResourceReport, type ResourceReportDetail } from "../../../api/resourceReports";
import SupplierPerformanceReports from "../../../components/SupplierPerformanceReports.vue";
import { apiRequest } from "../../../api/http";
import { standardModelVersion } from "../../../api/standardModels.contract";
import { resourceCacheDisplay, resourceMetricDisplay } from "../../../api/resources.contract";
import { formatDateTime } from "../../../domain/date";
import { resourceRetestsApi,type RetestCategory,type RetestOptions } from "../../../api/resourceRetests";

// 原型 §g02「测试与报告」：一个抽屉 / 面板，三个视图互相切换——历史列表 → 单条详情 → 上传专项报告。
// 不在这里嵌二级弹窗：原型是从列表点「查看」进详情、再「返回历史列表」，路径可逆。
const props = defineProps<{ resourceID: string; currentReportID?: string; modelName?: string; showAccessLines?: boolean }>();
const rows = ref<ResourceReport[]>([]), total = ref(0), page = ref(1), loading = ref(false), error = ref("");
const view = ref<"history" | "detail" | "upload">("history");
const selectedID = ref(""), detail = ref<ResourceReportDetail>(), detailLoading = ref(false), detailError = ref("");
const downloading = ref(""), fileError = ref(""), retestOpen = ref(false);
const retestOptions=ref<RetestOptions>(),retestLoading=ref(false),retestBusy=ref(false),retestError=ref(""),retestMessage=ref("");
const retestCategory=ref<RetestCategory>("baseline");
// 原型「上传专项报告」：外部生成报告只做留档，不改变平台测试结论与准入资格。
const uploadFile=ref<File>(),uploadScene=ref(""),uploadBusy=ref(false),uploadError=ref("");
// 对齐原型的专项报告元数据（000073）
const uploadType=ref(""),uploadTypeName=ref(""),uploadTester=ref(""),uploadTestedAt=ref(""),uploadNote=ref("");
const uploadTypes=["功能测试","性能专项测试","安全测试","兼容性测试","稳定性测试","长稳测试","压力测试","容量测试","可用性测试","模型效果评测","其他专项"];
// 外部上传报告没有平台测试任务，单独列示；平台报告历史仍只认 test_job 证据链。
type UploadedReport={id:string;file_name:string;format:string;scene:string;uploaded_at:string;operator_name:string};
const uploaded=ref<UploadedReport[]>([]);
let uploadIntent=crypto.randomUUID();
async function loadUploaded(){
  try{
    const result=await apiRequest<{list?:unknown[]|null}>({url:`/internal/resources/${standardModelVersion(props.resourceID)}/uploaded-reports`});
    uploaded.value=(result?.list??[]).map(item=>{
      const row=(item??{}) as Record<string,unknown>;
      return {id:String(row.id??""),file_name:String(row.file_name??""),format:String(row.format??""),scene:String(row.scene??""),uploaded_at:String(row.uploaded_at??""),operator_name:String(row.operator_name??"")};
    }).filter(row=>row.id);
  }catch{uploaded.value=[];}
}
function openUpload(){view.value="upload";uploadFile.value=undefined;uploadScene.value="";uploadError.value="";uploadType.value="";uploadTypeName.value="";uploadTester.value="";uploadTestedAt.value="";uploadNote.value="";uploadIntent=crypto.randomUUID();}
function pickFile(event:Event){const input=event.target as HTMLInputElement;uploadFile.value=input.files?.[0];}
function fileBase64(file:File){return new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>{const result=String(reader.result||"");resolve(result.includes(",")?result.split(",")[1]||"":"");};reader.onerror=()=>reject(new Error("文件读取失败，请重试。"));reader.readAsDataURL(file);});}
async function submitUpload(){
  const file=uploadFile.value;
  if(!file||uploadBusy.value)return;
  if(file.size>8*1024*1024){uploadError.value="报告文件不能超过 8MB。";return;}
  uploadBusy.value=true;uploadError.value="";
  try{
    const content=await fileBase64(file);
    if(!uploadType.value){uploadError.value="请选择专项测试类型。";uploadBusy.value=false;return;}
    if(uploadType.value==="其他专项"&&!uploadTypeName.value.trim()){uploadError.value="请填写其他专项名称。";uploadBusy.value=false;return;}
    await resourceReportsApi.upload(props.resourceID,{
      file_name:file.name,content_base64:content,
      ...(uploadScene.value.trim()?{scene:uploadScene.value.trim()}:{}),
      test_type:uploadType.value,
      ...(uploadTypeName.value.trim()?{test_name:uploadTypeName.value.trim()}:{}),
      ...(uploadTester.value.trim()?{tester:uploadTester.value.trim()}:{}),
      ...(uploadTestedAt.value?{tested_at:uploadTestedAt.value}:{}),
      ...(uploadNote.value.trim()?{note:uploadNote.value.trim()}:{}),
    },uploadIntent);
    uploadIntent=crypto.randomUUID();view.value="history";page.value=1;await Promise.all([load(),loadUploaded()]);
  }catch(error){uploadError.value=error instanceof Error?error.message:"上传失败，请重试。";}
  finally{uploadBusy.value=false;}
}
let retestRequest:AbortController|undefined,pollTimer:ReturnType<typeof setTimeout>|undefined,retestIntent=crypto.randomUUID();
let listRequest: AbortController | undefined, detailRequest: AbortController | undefined, active = true;
const reportStatus: Record<ResourceReport["status"], { label: string; type: "primary" | "info" | "danger" }> = {
  RUNNING: { label: "测试中", type: "primary" },
  COMPLETED: { label: "完成", type: "info" },
  FAILED: { label: "执行失败", type: "danger" },
  NO_RESULT: { label: "无结果", type: "info" },
};
const probeResult = { pass: "通过", fail: "未通过", inconclusive: "未判定" };
const resultText = (value: boolean | null) => value === null ? "未提供结论" : value ? "通过" : "不通过";
const sourceText = (value: ResourceReport["source"]) => value === "SUPPLIER" ? "供应商" : value === "INTERNAL" ? "内部" : value === "UPLOADED" ? "上传" : "未记录";
const metricText = (value: string | null, status: ResourceReport["status"]) => value === null && status === "RUNNING" ? "测试中" : resourceMetricDisplay(value, "COMPLETED");

/** 目标 RPS 统一两位小数（平台可能给 10 / 10.0 / 10.00）。 */
const formatTarget = (value: string) => {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed.toFixed(2) : value;
};

/**
 * 实际 RPS 是否低于目标。只做展示用的"未达标"标记，**不参与压测判定**
 * （判定只看有效成功率，见后端 StressConclusion）。
 */
const rpsBelowTarget = computed(() => {
  const target = detail.value?.target_rps;
  const actual = detail.value?.metrics.rps;
  if (!target || !actual) return false;
  const t = Number(target);
  const a = Number(actual);
  return Number.isFinite(t) && Number.isFinite(a) && a < t;
});
const cacheText = (report: ResourceReport) => report.cache_stats.status === "NOT_TESTED" ? report.status === "RUNNING" ? "测试中" : "未提供" : resourceCacheDisplay(report.cache_stats, "COMPLETED");

/** 测试项目：平台门类翻成人话；专项上传用文件名当项目名。 */
const projectText = (item: string) => item === "baseline" || item === "comprehensive" || item === "protocolprobe" ? "连通性测试" : item === "stress" ? "压力测试" : item || "测试";
function resultSummary(row: ResourceReport) {
  if (row.status !== "COMPLETED") return "—";
  if (row.test_item === "stress") {
    const rps = metricText(row.metrics.rps, row.status), tps = metricText(row.metrics.tps, row.status);
    const result = row.stress ? (row.stress.pending ? "未判定" : resultText(row.stress.passed)) : "未提供结论";
    return `${result} · RPS ${rps} / TPS ${tps}`;
  }
  // 综合测试（comprehensive）：只跑了连通性（L1）时不要拼上"压力不通过"——
  // 平台根本没跑压力，pressure_passed=false 只代表"没测"，不是"没通过"。
  const hasPressure = row.metrics.rps != null || row.metrics.tps != null;
  if (!hasPressure) {
    const ms = row.metrics.connection_ms == null ? "" : `${metricText(row.metrics.connection_ms, row.status)} ms · `;
    return `${ms}${resultText(row.connectivity_passed)}`;
  }
  return `${resultText(row.connectivity_passed)} / ${resultText(row.pressure_passed)}`;
}
/** 测试场景：来源 + 场景（原型的「准入 · 模拟」是把来源与真实性合起来说）。 */
const sceneText = (row: ResourceReport) => [sourceText(row.source), row.scene].filter(Boolean).join(" · ");
const timeText = (value: string | null) => value ? formatDateTime(value) : "未记录";

type HistoryRow = {
  key: string; kind: "report" | "upload";
  project: string; scene: string; time: string; summary: string;
  report?: ResourceReport; upload?: UploadedReport;
};
/** 历史列表：平台报告与外部上传报告合成一张表（原型也是同一张表，靠「测试项目」区分）。 */
/** 是否为"当前引用报告"：必须两边都有 id 且相等（避免 undefined===undefined 误判）。 */
function isCurrentReport(report?: ResourceReport | null) {
  if (report?.access_line_setup) return false;
  const id = report?.test_report_id || report?.id;
  if (!id) return false;
  // 资源的 latest_test_report_id 由 A 线控制快照维护，正常就是 NULL；
  // 所以没有显式引用时，把**列表里最新的一份**（后端按时间倒序）当作当前。
  const current = props.currentReportID || fallbackCurrentID.value;
  return Boolean(current) && id === current;
}

/** 没有显式 currentReportID 时，取列表中最新的那一份报告 id。 */
const fallbackCurrentID = computed(() => {
  // 按**测试时间**取最新一份，不能依赖列表顺序：
  // 「未记录/未提供结论」的空报告会混在列表里，按顺序取会指错（2026-11-19 反馈）。
  // 「当前引用」= 作为准入依据的那份：只认连通性/综合测试，压测不算准入依据。
  // 同一类里取**时间最新**的一份（补测后新报告自动成为当前引用）。
  const pick = (onlyConnectivity: boolean) => {
    let best = "", bestAt = -1;
    for (const row of rows.value) {
      if (row.access_line_setup || row.status !== "COMPLETED") continue;
      const id = row.test_report_id || row.id;
      if (!id) continue;
      if (onlyConnectivity && String(row.test_item) === "stress") continue;
      const at = Date.parse(String(row.tested_at || row.created_at || "")) || 0;
      if (at > bestAt) { bestAt = at; best = id; }
    }
    return best;
  };
  return pick(true) || pick(false);
});
const historyRows = computed<HistoryRow[]>(() => {
  const merged: HistoryRow[] = [];
  for (const row of rows.value) {
    merged.push({ key: `report-${row.id}`, kind: "report", project: projectText(row.test_item),
      scene: props.showAccessLines ? row.scene || "—" : sceneText(row), time: timeText(row.tested_at || row.finished_at),
      summary: resultSummary(row), report: row });
  }
  // 上传报告没有分页，只在第一页与平台报告一起出现，避免翻页时重复。
  if (page.value === 1) {
    for (const row of uploaded.value) {
      merged.push({ key: `upload-${row.id}`, kind: "upload", project: row.file_name || "专项报告", scene: ["上传", row.scene].filter(Boolean).join(" · "), time: timeText(row.uploaded_at), summary: [row.format, row.operator_name ? `上传人 ${row.operator_name}` : ""].filter(Boolean).join(" · ") || "外部报告留档", upload: row });
    }
  }
  return merged.sort((a, b) => (Date.parse(b.time) || 0) - (Date.parse(a.time) || 0));
});

function message(value: unknown) {
  // 503 在这里基本都是「连不上测试平台」：报告正文要实时向平台取，
  // 内网/VPN 不通时平台侧超时。直接说清楚，别让人以为是系统坏了。
  if (value instanceof ApiError && value.httpStatus === 503) return "连不上测试平台，请确认已连接公司内网后重试。";
  if (value instanceof ApiError && [404, 501].includes(value.httpStatus)) return "报告服务暂不可用，请联系测试办理人员；当前报告摘要仍可查看。";
  return value instanceof Error ? value.message : "报告加载失败，请重试。";
}
/**
 * 静默轮询的原地合并：行集合一致（同 id、同数量）时只覆盖字段，不换数组/对象。
 * 集合变了（新增/删除报告）才整体替换——这是真正需要重建表格的时候。
 */
function mergeReportsInPlace(next: ResourceReport[]) {
  const byID = new Map(rows.value.map(row => [row.id, row]));
  if (next.length !== rows.value.length || next.some(row => !byID.has(row.id))) {
    rows.value = next;
    return;
  }
  for (const item of next) {
    const current = byID.get(item.id);
    if (current) Object.assign(current, item);
  }
}

async function load(silent = false) {
  if(pollTimer)clearTimeout(pollTimer);
  listRequest?.abort(); const request = listRequest = new AbortController();
  // 轮询刷新时**不能**清空 rows，否则表格每 5 秒被清一次又填回来，
  // 视觉上就是"弹窗一直在闪"（2026-11-19 反馈）。静默刷新只换数据。
  if (!silent) { loading.value = true; rows.value = []; total.value = 0; }
  error.value = "";
  try {
    const result = await resourceReportsApi.list(props.resourceID, page.value, request.signal);
    if (!request.signal.aborted) {
      // 2026-12-07（闪烁）：静默轮询不再整表替换。
      // 原来 `rows.value = result.list` 每 5 秒换一批新对象，Element Plus 的表格会把行全部重建，
      // 视觉上就是 TPS/RPS/命中率这些单元格"闪一下"。行集合没变时按 id 原地合并，保留对象引用。
      if (silent) mergeReportsInPlace(result.list);
      else rows.value = result.list;
      total.value = result.total;
    }
  }
  catch (value) { if (!request.signal.aborted) error.value = message(value); }
  finally { if (!request.signal.aborted) {if(!silent)loading.value = false;if(active&&!error.value&&rows.value.some(row=>row.status==="RUNNING"))pollTimer=setTimeout(()=>void load(true),5000);} }
}
async function openRetest(){
 retestOpen.value=true;retestOptions.value=undefined;retestError.value="";retestMessage.value="";retestLoading.value=true;
 retestRequest?.abort();const request=retestRequest=new AbortController();
 try{const options=await resourceRetestsApi.options(props.resourceID,request.signal);if(active&&!request.signal.aborted)retestOptions.value=options;}
 catch(error){if(active&&!request.signal.aborted)retestError.value=error instanceof ApiError&&error.httpStatus===403?"当前账号没有有效的测试办理权限，请由当前办理人员发起。":error instanceof ApiError&&error.httpStatus===503?"平台内部测试配置尚未就绪，请联系部署人员。":error instanceof Error?error.message:"补测能力读取失败，请重试。";}
 finally{if(!request.signal.aborted)retestLoading.value=false;}
}
async function startRetest(){
 if(retestBusy.value||!retestOptions.value?.can_start)return;
 const id=props.resourceID;retestBusy.value=true;retestError.value="";retestMessage.value="";
 try{const receipt=await resourceRetestsApi.start(id,retestCategory.value,retestIntent);if(!active||props.resourceID!==id)return;retestMessage.value=`测试已受理，任务号 ${receipt.job_id}。报告会自动刷新。`;retestIntent=crypto.randomUUID();page.value=1;await load();}
 catch(error){if(active&&props.resourceID===id)retestError.value=error instanceof Error?error.message:"测试提交失败，请刷新报告确认任务状态。";}
 finally{retestBusy.value=false;}
}
async function openDetail(id: string) {
  detailRequest?.abort(); const request = detailRequest = new AbortController();
  view.value = "detail";
  selectedID.value = id; detail.value = undefined; detailError.value = ""; fileError.value = ""; detailLoading.value = true;
  try { const result = await resourceReportsApi.detail(props.resourceID, id, request.signal); if (!request.signal.aborted) detail.value = result; }
  catch (value) { if (!request.signal.aborted) detailError.value = message(value); }
  finally { if (!request.signal.aborted) detailLoading.value = false; }
}
function backToHistory() { detailRequest?.abort(); view.value = "history"; selectedID.value = ""; detail.value = undefined; }
async function download(file: ResourceReportDetail["files"][number]) {
  const report = detail.value;
  if (!report || !file.can_download || downloading.value) return;
  downloading.value = file.id; fileError.value = "";
  try {
    const blob = await resourceReportsApi.file(props.resourceID, report.id, file.id);
    if (!active || detail.value?.id !== report.id) return;
    const url = URL.createObjectURL(blob), link = document.createElement("a");
    link.href = url; link.download = file.name.replace(/[\\/\u0000-\u001f\u007f]/g, "_"); link.rel = "noopener";
    document.body.append(link); link.click(); link.remove(); window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (value) { if (active && detail.value?.id === report.id) fileError.value = message(value); }
  finally { if (active) downloading.value = ""; }
}
/**
 * 下载平台「压测报告」原件（xlsx）。
 *
 * 2026-12-03 业务口径：对外只交付平台出具的这份报告，不再用我们自己的 JSON 摘要。
 * 服务端实时向平台取；平台任务被清理或不可达时明确报错，不静默给空文件。
 */
const reportDownloading = ref(false);
async function downloadPerformanceReport() {
  const report = detail.value;
  if (!report || reportDownloading.value) return;
  reportDownloading.value = true; fileError.value = "";
  try {
    const blob = await resourceReportsApi.performanceReport(props.resourceID, report.id);
    if (!active || detail.value?.id !== report.id) return;
    const name = `压测报告_${report.test_report_id || report.id}.xlsx`;
    const url = URL.createObjectURL(blob), link = document.createElement("a");
    link.href = url; link.download = name; link.rel = "noopener";
    document.body.append(link); link.click(); link.remove(); window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (value) {
    if (active && detail.value?.id === report.id) fileError.value = message(value) || "压测报告暂时无法下载，平台任务可能已清理。";
  } finally { reportDownloading.value = false; }
}

/** 打开平台任务详情：报告号与平台任务号没有对应关系，必须由后端翻译。 */
const platformOpening = ref(false);
async function openPlatformJob() {
  const report = detail.value;
  if (!report || platformOpening.value) return;
  platformOpening.value = true; fileError.value = "";
  try {
    const link = await resourceReportsApi.platformLink(props.resourceID, report.id);
    window.open(link.url, "_blank", "noopener");
  } catch (value) {
    fileError.value = message(value) || "平台任务链接获取失败。";
  } finally { platformOpening.value = false; }
}
watch(() => props.resourceID, () => { page.value = 1; backToHistory(); retestRequest?.abort();retestIntent=crypto.randomUUID();retestOpen.value = false; void load(); void loadUploaded(); }, { immediate: true });
onBeforeUnmount(() => { active = false; listRequest?.abort(); detailRequest?.abort();retestRequest?.abort();if(pollTimer)clearTimeout(pollTimer); });
</script>

<template>
  <section class="resource-reports">
    <!-- 抬头按原型：左标题，右侧是模型名 + 资源号 + 动作。 -->
    <header class="report-head">
      <h3>测试与报告</h3>
      <div class="report-head-right">
        <span v-if="modelName" class="muted">{{ modelName }}</span>
        <span class="muted">资源 #{{ resourceID }}</span>
        <el-button size="small" :loading="loading" @click="load">刷新报告</el-button>
        <SupplierPerformanceReports toolbar :endpoint="'/internal/resources/' + encodeURIComponent(resourceID) + '/supplier-performance-attachments'" />
        <el-button size="small" @click="openUpload">上传专项报告</el-button>
        <el-button v-if="!showAccessLines" size="small" @click="openRetest">发起补测</el-button>
      </div>
    </header>

    <template v-if="view === 'history'">
      <el-alert v-if="error" :title="error" type="warning" :closable="false"><el-button text @click="load">重试</el-button></el-alert>
      <el-table v-else v-loading="loading" :data="historyRows" empty-text="暂无测试报告" aria-label="资源测试报告历史">
        <el-table-column label="测试项目" min-width="150">
          <template #default="{ row }">
            <span :class="{ 'is-upload': row.kind === 'upload' }">{{ row.project }}</span>
            <!-- 两个 id 都为空时会 undefined === undefined 成立，导致多行同时标"当前引用"；
                   这里要求 id 非空才比较。 -->
            <el-tag v-if="isCurrentReport(row.report)" size="small" class="ref-tag">当前引用</el-tag>
          </template>
        </el-table-column>
        <el-table-column v-if="showAccessLines" label="接入线路" min-width="115" show-overflow-tooltip>
          <template #default="{ row }">
            {{ row.report?.access_line_name || "—" }}
          </template>
        </el-table-column>
        <el-table-column v-if="showAccessLines" label="测试方" width="82">
          <template #default="{ row }">{{ row.report ? sourceText(row.report.source) : "—" }}</template>
        </el-table-column>
        <el-table-column label="测试场景" min-width="110"><template #default="{ row }">{{ row.scene }}</template></el-table-column>
        <el-table-column label="测试时间" min-width="150"><template #default="{ row }"><span class="mono">{{ row.time }}</span></template></el-table-column>
        <el-table-column label="状态" width="92">
          <template #default="{ row }">
            <el-tag v-if="row.report" size="small" :type="reportStatus[row.report.status as ResourceReport['status']].type">
              {{ reportStatus[row.report.status as ResourceReport['status']].label }}
            </el-tag>
            <span v-else>—</span>
          </template>
        </el-table-column>
        <el-table-column label="结果 / 内容" min-width="170"><template #default="{ row }">{{ row.summary }}</template></el-table-column>
        <el-table-column label="查看" width="76">
          <template #default="{ row }">
            <span v-if="row.kind === 'upload'" class="muted">仅留档</span>
            <span v-else-if="row.report?.status === 'RUNNING'" class="muted">生成中</span>
            <el-button v-else link type="primary" @click="openDetail(row.report!.id)">查看</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-pagination v-if="!error && total > 10" v-model:current-page="page" :page-size="10" :total="total" layout="total, prev, pager, next" @current-change="load" />
      <p class="muted foot">外部上传报告只作留档，不改变平台测试结论与准入资格。</p>
    </template>

    <!-- 详情是同一面板内的视图（原型：← 返回历史列表），不是再叠一层弹窗。 -->
    <div v-else-if="view === 'detail'" v-loading="detailLoading" class="report-detail">
      <button class="back-link" type="button" @click="backToHistory">← 返回历史列表</button>
      <el-alert v-if="detailError" :title="detailError" type="error" :closable="false"><el-button text @click="openDetail(selectedID)">重新加载报告</el-button></el-alert>
      <template v-if="detail">
        <h3 class="detail-title">{{ projectText(detail.test_item) }}<span v-if="modelName" class="detail-sub"> · {{ modelName }}</span><span v-if="showAccessLines && detail.access_line_name" class="detail-sub"> · {{ detail.access_line_name }}</span></h3>
        <el-alert v-if="detail.status === 'COMPLETED' && !detail.target_matches" title="本报告尚未确认适用于当前资源目标，不作为当前接入依据。" type="warning" :closable="false" />
        <!-- 压测结论（2026-12-09）：光给 RPS/TPS 看不出"通过没通过"。
             结论来自平台 pressure_passed，message 由后端按统一口径拼好（含指标全名）。 -->
        <!-- 三态：通过 / 未通过 / 待确认。判不了的时候绝不能写「未通过」——
             平台可能实际 100%，只是没回成功率（资源 #190 实测）。 -->
        <p v-if="detail.stress" class="stress-verdict" :class="detail.stress.passed ? 'is-pass' : detail.stress.pending ? 'is-pending' : 'is-fail'">
          <strong>{{ detail.stress.passed ? "✅ 压测通过" : detail.stress.pending ? "⚠️ 压测结果待确认" : "❌ 压测未通过" }}</strong>
          <span>—— {{ detail.stress.message }}</span>
          <span v-if="detail.stress.pending && !showAccessLines" class="stress-next">（接入状态不会推进，需压测通过后才进入「待接入」）</span>
          <!-- 平台综合判定（含 RPS 目标）与我们的口径不一致时，如实说明差异，不当矛盾瞒着 -->
          <span v-if="detail.stress.platform_note" class="stress-platform">{{ detail.stress.platform_note }}</span>
        </p>
        <el-alert
          v-if="detail.data_complete === false"
          type="warning"
          :closable="false"
          title="本次测试数据不完整，部分指标可能缺失，结论仅供参考"
        />
        <dl class="g02-facts">
          <dt>测试场景</dt><dd>{{ detail.scene || "—" }}</dd>
          <dt>报告身份</dt><dd class="mono">{{ detail.test_report_id || detail.id }}</dd>
          <dt>原执行</dt><dd class="mono">{{ detail.test_job_id || "无（外部上传）" }}</dd>
          <dt>实际测试时间</dt><dd class="mono">{{ timeText(detail.tested_at) }}</dd>
          <dt>状态</dt><dd><el-tag size="small" :type="reportStatus[detail.status].type">{{ reportStatus[detail.status].label }}</el-tag></dd>
          <dt>结果</dt><dd>{{ resultSummary(detail) }}</dd>
          <template v-if="detail.diagnostics?.error || detail.status === 'FAILED'">
            <dt>执行错误</dt><dd>{{ detail.diagnostics?.error || "平台未提供可展示的错误详情" }}</dd>
          </template>
          <template v-if="detail.diagnostics?.errors?.length">
            <dt>压测请求错误</dt>
            <dd>{{ detail.diagnostics.errors.map(issue => `${issue.label} ${issue.count} 次`).join("、") }}</dd>
          </template>
          <template v-if="detail.diagnostics?.duration_ms !== undefined">
            <dt>执行耗时</dt><dd class="mono">{{ detail.diagnostics.duration_ms }} ms</dd>
          </template>
          <dt>执行身份</dt><dd>{{ detail.operator_name || "未记录" }}</dd>
          <dt>测试方</dt><dd>{{ sourceText(detail.source) }}</dd>
          <dt>连通耗时</dt><dd class="mono">{{ detail.metrics.connection_ms === null ? "—" : `${metricText(detail.metrics.connection_ms, detail.status)} ms` }}</dd>
          <dt>有效成功率</dt>
          <dd class="mono" :class="{ 'is-below': detail.stress && !detail.stress.passed && detail.stress.availability_percent }">
            <template v-if="detail.stress?.availability_percent">
              {{ detail.stress.availability_percent }}%
              <span v-if="detail.stress?.threshold_percent" class="muted">（要求 ≥{{ detail.stress.threshold_percent }}%）</span>
              <span v-if="detail.stress?.success_count !== undefined && detail.stress?.sample_count !== undefined" class="muted">
                · 成功 {{ detail.stress.success_count }} / 总计 {{ detail.stress.sample_count }}
              </span>
            </template>
            <template v-else>—</template>
          </dd>
          <!-- 目标 RPS 来自平台报告；平台没给就不显示目标，绝不编一个数 -->
          <dt>RPS / TPS</dt>
          <dd class="mono">
            <span :class="{ 'is-below': rpsBelowTarget }">{{ metricText(detail.metrics.rps, detail.status) }}</span>
            <template v-if="detail.target_rps"> / 目标 {{ formatTarget(detail.target_rps) }}<span v-if="rpsBelowTarget">（未达标）</span></template>
            / {{ metricText(detail.metrics.tps, detail.status) }}
          </dd>
          <template v-if="detail.steady_rps">
            <dt>稳态 RPS</dt><dd class="mono">{{ detail.steady_rps }}</dd>
          </template>
          <dt>输入缓存命中率</dt><dd class="mono">{{ cacheText(detail) }}</dd>
          <dt>缓存命中 / 总输入</dt><dd class="mono">{{ detail.cache_stats.status === "PROVIDED" && detail.cache_stats.hit_tokens != null && detail.cache_stats.input_tokens != null ? `${detail.cache_stats.hit_tokens} / ${detail.cache_stats.input_tokens}` : "未提供" }}</dd>
          <dt>原资源</dt><dd class="mono">{{ detail.resource_id }}</dd>
        </dl>
        <el-table v-if="detail.diagnostics?.probes?.length" :data="detail.diagnostics.probes" aria-label="协议检测结果">
          <el-table-column label="接口协议" prop="protocol" min-width="125" />
          <el-table-column label="结论" width="90">
            <template #default="{ row }">{{ probeResult[row.verdict as keyof typeof probeResult] }}</template>
          </el-table-column>
          <el-table-column label="耗时" width="100">
            <template #default="{ row }">{{ row.latency_ms === undefined ? "—" : `${row.latency_ms} ms` }}</template>
          </el-table-column>
          <el-table-column label="错误 / 响应" min-width="165">
            <template #default="{ row }">
              {{ [row.http_status ? `HTTP ${row.http_status}` : "", row.error].filter(Boolean).join(" · ") || "—" }}
            </template>
          </el-table-column>
        </el-table>
        <p class="muted">{{ detail.cache_stats.scene || "未提供缓存测试场景" }}</p>
        <!-- 压测报告只有压力测试才有；连通性测试平台不产出 performance-report.xlsx，
             之前不分类型一律给按钮，点了必然失败。 -->
        <div class="report-actions">
          <el-button v-if="detail.test_item === 'stress'" type="primary" size="small" :loading="reportDownloading" @click="downloadPerformanceReport">下载压测报告</el-button>
          <el-button v-if="detail.test_job_id" size="small" :loading="platformOpening" @click="openPlatformJob">查看平台任务</el-button>
          <!-- 连通性测试不给报告：平台只出 JSON/Markdown，可读性差，暂不提供下载。
               不写「不产出压测报告」这种半句解释，用户不需要知道平台的文件格式细节。 -->
          <span v-if="detail.test_item === 'stress'" class="muted">报告由测试平台出具（xlsx），下载即平台原件。</span>
        </div>
        <el-alert v-if="fileError" :title="fileError" type="error" :closable="false" />
      </template>
    </div>

    <!-- 上传专项报告也是面板内视图，与原型一致。 -->
    <div v-else class="report-upload">
      <button class="back-link" type="button" :disabled="uploadBusy" @click="view = 'history'">← 返回历史列表</button>
      <h3 class="detail-title">上传专项报告</h3>
      <p class="muted">外部生成的测试报告（如供应商自测、第三方测评）可直接登记留档。提交后只读，不改变资源的测试结论与准入资格；重新测试请用「发起补测」。</p>
      <el-form label-position="top">
        <el-form-item label="报告文件（PDF / XLSX / CSV / JSON / MD / ZIP，≤ 8MB）">
          <input type="file" accept=".pdf,.xlsx,.csv,.json,.md,.markdown,.zip" aria-label="报告文件" :disabled="uploadBusy" @change="pickFile" />
          <span v-if="uploadFile" class="upload-name">{{ uploadFile.name }}</span>
        </el-form-item>
        <el-form-item label="专项测试类型" required>
          <el-select v-model="uploadType" :disabled="uploadBusy" placeholder="请选择专项测试类型" style="width:100%">
            <el-option v-for="item in uploadTypes" :key="item" :label="item" :value="item" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="uploadType === '其他专项'" label="其他专项名称" required>
          <el-input v-model="uploadTypeName" :disabled="uploadBusy" maxlength="64" placeholder="请填写专项名称" />
        </el-form-item>
        <el-form-item label="实际测试时间（选填）">
          <el-date-picker v-model="uploadTestedAt" type="date" value-format="YYYY-MM-DD" :disabled="uploadBusy" placeholder="选择测试完成日期" style="width:100%" />
        </el-form-item>
        <el-form-item label="测试人员 / 机构（选填）">
          <el-input v-model="uploadTester" :disabled="uploadBusy" maxlength="64" placeholder="例如：供应商自测团队 / XX 测评机构" />
        </el-form-item>
        <el-form-item label="测试场景（选填）"><el-input v-model="uploadScene" :disabled="uploadBusy" placeholder="例如：供应商自测、第三方压测" aria-label="测试场景" /></el-form-item>
        <el-form-item label="备注（选填）">
          <el-input v-model="uploadNote" type="textarea" :rows="2" :disabled="uploadBusy" maxlength="500" placeholder="结论摘要、适用范围等" />
        </el-form-item>
      </el-form>
      <el-alert v-if="uploadError" :title="uploadError" type="error" :closable="false" />
      <div class="upload-actions">
        <el-button :disabled="uploadBusy" @click="view = 'history'">取消</el-button>
        <el-button type="primary" :loading="uploadBusy" :disabled="!uploadFile" @click="submitUpload">上传并登记</el-button>
      </div>
    </div>

    <el-dialog v-model="retestOpen" title="资源补测" width="min(560px, 94vw)" append-to-body :close-on-click-modal="!retestBusy" :close-on-press-escape="!retestBusy" :show-close="!retestBusy">
      <p>内部补测使用平台内部接口与额度，由当前测试办理人员发起，无需重新填写供应商Key。</p>
      <div v-loading="retestLoading"><el-radio-group v-model="retestCategory" :disabled="retestBusy"><el-radio value="baseline">连通性测试</el-radio><el-radio value="stress">压力测试</el-radio></el-radio-group>
      <el-alert v-if="retestError" :title="retestError" type="warning" :closable="false"/><el-alert v-else-if="retestOptions&&!retestOptions.can_start" :title="retestOptions.reason" type="warning" :closable="false"/><el-alert v-if="retestMessage" :title="retestMessage" type="success" :closable="false"/></div>
      <p>任务进行中报告会自动刷新；测试结果不直接改变上下架状态或报价资格。</p>
      <template #footer><el-button :disabled="retestBusy" @click="retestOpen=false">关闭</el-button><el-button :disabled="retestBusy" :loading="retestLoading" @click="openRetest">重新检查</el-button><el-button type="primary" :loading="retestBusy" :disabled="retestLoading||!retestOptions?.can_start" @click="startRetest">提交测试</el-button></template>
    </el-dialog>
  </section>
</template>

<style scoped>
.resource-reports{margin-top:8px}
.report-head{display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap;margin-bottom:12px}
.report-head h3{margin:0;font-size:15px}
.report-head-right{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.report-head-right .muted{font-size:12px}
.report-file{display:flex;justify-content:space-between;align-items:center;gap:12px;padding:8px 0;border-bottom:1px solid #e6e8ed}
.report-file small{display:block;color:#8a9099;margin-top:4px}
.back-link{border:0;background:none;padding:0 0 10px;color:#3a6ff7;cursor:pointer;font-size:13px}
.back-link:disabled{color:#a8adb5;cursor:not-allowed}
.detail-title{margin:0 0 10px;font-size:15px}
.detail-sub{font-weight:400;color:#8a9099;font-size:13px}
.section-title{margin:16px 0 0;font-size:13px}
/* 事实清单：原型是 dt/dd 两列，比卡片堆更紧凑，字段多也不占高度。 */
.g02-facts{display:grid;grid-template-columns:150px 1fr;gap:8px 14px;margin:12px 0 10px;font-size:13px}
.g02-facts dt{color:#8a9099}
.g02-facts dd{margin:0;color:#1c1d1f;word-break:break-all}
.report-detail{min-height:160px}
.muted{color:#8a9099}
.foot{margin:10px 0 0;font-size:12px}
.upload-name{margin-left:10px;font-size:12px;color:#526970}
.upload-actions{display:flex;justify-content:flex-start;gap:10px;margin-top:20px}
.is-upload{color:#526970}
.ref-tag{margin-left:6px}
.el-pagination{margin-top:12px;justify-content:flex-end}
.mono{font-variant-numeric:tabular-nums}
@media(max-width:600px){.g02-facts{grid-template-columns:110px 1fr}.report-head{align-items:flex-start;flex-direction:column}}
/* 压测结论：通过绿色、未通过红色，和指标区区分开 */
.stress-verdict { margin: 8px 0 10px; padding: 8px 12px; border-radius: 6px; font-size: 13px; line-height: 1.6; }
.stress-verdict.is-pass { background: #f0f9eb; color: #529b2e; }
.stress-verdict.is-fail { background: #fef0f0; color: #c45656; }
.stress-verdict.is-pending { background: #fdf6ec; color: #b88230; }
.stress-next { color: #909399; }
.stress-platform { display: block; margin-top: 4px; color: #909399; font-size: 12px; }
.is-below { color: #c45656; font-weight: 600; }
</style>
