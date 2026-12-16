<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { ApiError } from "../../domain/common";
import { supplierSubmissionsApi } from "../../api/supplierSubmissions";
import { supplierTestCredentialApi } from "../../api/supplierTestCredential";
import type { SupplierSubmissionDTO, SupplierSubmissionRowDTO, SupplierSubmissionTestDTO } from "../../api/supplierSubmissions.types";

/**
 * 「查看申报」只读弹窗（原型 2026-10-27 版）。
 *
 * 原型里这一屏还有「历史版本」「申报操作记录」两块，但库里 submission_version
 * 表从来没有写入、审批侧也没有事件表——这两块留到后续单独做，本次只给
 * 模型明细 + 说明 + 审核状态，避免用当前值冒充历史快照。
 */
const props = defineProps<{ modelValue: boolean; submissionId: string }>();
const emit = defineEmits<{ "update:modelValue": [value: boolean] }>();

const loading = ref(false);
const error = ref("");
const detail = ref<SupplierSubmissionDTO | null>(null);
const credentialUrl = ref("");
const hasCredentialKey = ref(false);

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit("update:modelValue", value),
});

const kindLabel = computed(() => (detail.value?.kind === "PRICE_CHANGE" ? "价格变更" : "模型新增"));
const submitterLabel = computed(() => detail.value?.submitter_name || "—");
/** 原型的时间写法：2026/10/27 16:32:31。 */
function formatTime(value?: string | null) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}/${pad(date.getMonth() + 1)}/${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}
/** 已有审批决定的行（PENDING 视为"还没决定"）。 */
const decidedRows = computed(() => (detail.value?.rows || []).filter(row => row.decision && row.decision !== "PENDING"));

/** 本次申报「配置组 → 模型」的关系（原型下方的表格）。 */
const inlineConfig = computed(() => detail.value?.rows.some(row => row.client_row_id));
const configGroups = computed(() => {
  const map = new Map<string, { name: string; url: string; hasKey: boolean; enabled: boolean; models: string[] }>();
  for (const row of detail.value?.rows || []) {
    const id = row.client_row_id || row.test_config_group_id || "";
    if (!map.has(id)) {
      map.set(id, {
        name: row.client_row_id ? row.interface_model_id : row.test_config_group_name || "未分组",
        url: row.test_base_url || "",
        hasKey: Boolean(row.test_api_key_configured),
        enabled: !!row.client_row_id || row.test_config_group_enabled !== false,
        models: [],
      });
    }
    const label = row.standard_model_name || row.interface_model_id;
    if (label) map.get(id)!.models.push(label);
  }
  return [...map.values()];
});

/** 供应商查看自己的测试报告：直接列出该行连通/压测的平台结论与报告编号。 */
const reportOpen = ref(false), reportRow = ref<SupplierSubmissionRowDTO | null>(null);
/**
 * 供应商下载压测报告原件（平台 xlsx）。
 *
 * 2026-12-03：原来这里只显示「报告编号 + 请联系办理人」，供应商拿不到任何可读文件。
 * 现在由后端代理实时向平台取，供应商点一下就能拿到同一份压测报告。
 */
const reportDownloading = ref("");
const reportError = ref("");
function fileNameOf(reportID: string) {
  return `压测报告_${reportID}.xlsx`;
}
async function downloadReport(reportID: string) {
  const id = detail.value?.id;
  if (!id || !reportID || reportDownloading.value) return;
  reportDownloading.value = reportID; reportError.value = "";
  try {
    const blob = await supplierSubmissionsApi.performanceReport(id, reportID);
    const url = URL.createObjectURL(blob), link = document.createElement("a");
    link.href = url; link.download = fileNameOf(reportID); link.rel = "noopener";
    document.body.append(link); link.click(); link.remove(); window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (value) {
    reportError.value = value instanceof ApiError && value.httpStatus === 503
      ? "连不上测试平台，请联系对接的技术办理人。"
      : value instanceof Error ? value.message : "压测报告暂时无法下载，请联系对接的技术办理人。";
  } finally { reportDownloading.value = ""; }
}
function openReportHint(row: SupplierSubmissionRowDTO) {
  reportRow.value = row;
  reportOpen.value = true;
}
function reportLines(row: SupplierSubmissionRowDTO | null) {
  if (!row) return [];
  // kind 决定「压测报告」列是否给下载：平台只对压力测试产出 performance-report，
  // 连通性只出 JSON/Markdown，给了按钮点了也只能失败（2026-12-04 反馈）。
  const out: { name: string; status: string; verdict: string; extra: string; report: string; kind: "connectivity" | "stress" }[] = [];
  const conn = row.connectivity_job;
  if (conn) out.push({
    name: "连通性测试", status: conn.status || "", verdict: conn.verdict || (conn.passed ? "pass" : ""),
    extra: conn.connection_ms ? `${conn.connection_ms} ms` : "", report: conn.report_id || "", kind: "connectivity",
  });
  const stress = row.stress_job;
  if (stress) out.push({
    name: "压力测试", status: stress.status || "", verdict: stress.verdict || "",
    extra: [stress.rps ? `RPS ${stress.rps}` : "", stress.tps ? `TPS ${stress.tps}` : ""].filter(Boolean).join(" · "),
    report: stress.report_id || "", kind: "stress",
  });
  return out;
}
const submittedAt = computed(() => formatTime(detail.value?.submitted_at || detail.value?.updated_at));
const reasonText = computed(() => detail.value?.reason?.trim() || "无补充说明");

const STATUS_LABELS: Record<string, string> = {
  DRAFT: "草稿",
  PENDING_TEST: "等待测试补齐",
  PENDING_APPROVAL: "待审批",
  PROCESSING: "办理中",
  APPROVED: "通过",
  REJECTED: "不通过",
  WITHDRAWN: "已撤回",
};
function statusLabel(value?: string) { return value ? STATUS_LABELS[value] || value : "—"; }

function testText(job?: SupplierSubmissionTestDTO) {
  if (!job) return "未完成";
  // 有报告就算完成：压测终态平台不给 verdict，之前被误判成"未完成"（2026-11-23）。
  if (job.report_id) return job.passed ? "完成 · 通过" : "完成";
  if (job.stale) return "已失效";
  if (!job.tested) return job.status === "RUNNING" || job.status === "QUEUED" ? "测试中" : "未完成";
  return job.passed ? "完成 · 通过" : job.verdict ? "完成 · 未通过" : "完成";
}
/** 连通性单元格：平台任务优先（在跑=测试中，终态=结论），否则退回提交时的探测结果。 */
function connectivityTag(row: SupplierSubmissionRowDTO) {
  // 直接按数据库字段显示（用户要求 2026-11-25）：PASS=通过，FAIL=未通过，空=未测试。
  const dbStatus = String(row.connectivity_status || "").toUpperCase();
  const job0 = row.connectivity_job;
  if (dbStatus === "PASS") return { text: "通过", type: "success" as const, note: job0 ? connectivityMetrics(job0) : "" };
  if (dbStatus === "FAIL") {
    const note = [job0 ? connectivityMetrics(job0) : "", job0?.failure ? `平台中止：${job0.failure}` : "", row.probe_note || ""].filter(Boolean).join(" · ");
    return { text: "未通过", type: "danger" as const, note };
  }
  // 唯一权威结论来自后端；缺失时才回退到任务字段（兼容旧数据）。
  const state = row.connectivity_state;
  const job = row.connectivity_job;
  if (dbStatus === "STALE" || state === "STALE") return { text: "已失效，需重新检测", type: "warning" as const, note: "" };
  if (state === "PASS") return { text: "通过", type: "success" as const, note: job ? connectivityMetrics(job) : "" };
  if (state === "FAIL") {
    const note = job ? [connectivityMetrics(job), job.failure ? `平台中止：${job.failure}` : "", job.verdict ? `平台判定：${job.verdict}` : ""].filter(Boolean).join(" · ") : "";
    return { text: "未通过", type: "danger" as const, note };
  }
  if (state === "TESTING") return { text: "测试中", type: "info" as const, note: "平台执行中" };
  if (state === "NOT_TESTED") return { text: "未测试", type: "info" as const, note: "" };
  const status = (job?.status || "").toUpperCase();
  const verdict = String(job?.verdict || "").toLowerCase();
  const note = job ? [connectivityMetrics(job), job.failure ? `平台中止：${job.failure}` : ""].filter(Boolean).join(" · ") : "";

  // 只有四态：未测试 / 测试中 / 通过 / 未通过。
  // 判定**只看平台 verdict**（2026-11-25：之前把"有报告"当成通过，
  // 地址填成官网也显示通过，与平台结论直接冲突）。
  if (!job) return { text: "未测试", type: "info" as const, note: "" };
  if (status === "QUEUED" || status === "RUNNING") {
    return { text: "测试中", type: "info" as const, note: status === "QUEUED" ? "排队中" : "平台执行中" };
  }
  if (verdict === "pass") return { text: "通过", type: "success" as const, note };
  if (verdict) return { text: "未通过", type: "danger" as const, note };
  // 终态却没有 verdict：platform 异常/中止，按未通过处理，并给出原因。
  if (["SUCCEEDED", "FAILED", "ABORTED", "CANCELED"].includes(status)) {
    return { text: "未通过", type: "danger" as const, note: note || "平台未给出结论" };
  }
  return { text: "测试中", type: "info" as const, note };
}


function testType(job?: SupplierSubmissionTestDTO): "success" | "danger" | "info" | "warning" {
  // 有报告就是"做完了"，用绿色；不要因为压测没有 verdict 就染成灰色。
  if (job?.report_id) return "success";
  if (!job || job.stale) return "info";
  if (!job.tested) return "info";
  if (job.passed) return "success";
  // 压测没有判定（verdict 为空）：只算「完成」，用中性色，不要染红。
  if (!job.verdict) return "info";
  return "danger";
}
function connectivityMetrics(job?: SupplierSubmissionTestDTO) {
  return job?.connection_ms ? `${job.connection_ms} ms` : "";
}
function stressMetrics(job?: SupplierSubmissionTestDTO) {
  const parts: string[] = [];
  if (job?.rps) parts.push(`RPS ${job.rps}`);
  if (job?.tps) parts.push(`TPS ${job.tps}`);
  return parts.join(" · ");
}
function reportText(job?: SupplierSubmissionTestDTO) {
  return job?.report_id ? `报告 ${job.report_id}` : "暂无报告附件";
}

async function load() {
  if (!props.submissionId) return;
  loading.value = true;
  error.value = "";
  try {
    const [record, credential] = await Promise.all([
      supplierSubmissionsApi.get(props.submissionId),
      supplierTestCredentialApi.get().catch(() => null),
    ]);
    detail.value = record;
    credentialUrl.value = credential?.base_url || "";
    hasCredentialKey.value = !!credential?.has_api_key;
  } catch (value) {
    error.value = value instanceof Error ? value.message : "申报详情暂时无法加载。";
  } finally {
    loading.value = false;
  }
}

watch(() => [props.modelValue, props.submissionId], ([open]) => {
  if (open) { detail.value = null; void load(); }
}, { immediate: true });
</script>

<template>
  <el-dialog v-model="visible" title="查看申报" width="880px" :close-on-click-modal="false">
    <div v-loading="loading">
      <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />
      <template v-if="detail">
        <p class="detail-head">
          <strong>{{ detail.submission_no || detail.id }}</strong> · {{ kindLabel }} · {{ statusLabel(detail.status) }}
        </p>
        <p class="detail-meta">提交时间：{{ submittedAt }} · 提交人：{{ submitterLabel }}</p>

        <el-table :data="detail.rows" size="small" class="detail-table">
          <el-table-column label="对应标准模型" min-width="150">
            <template #default="{ row }">
              {{ row.standard_model_name || row.standard_model_id }}
              <small v-if="row.official_id" class="muted">{{ row.official_id }}</small>
            </template>
          </el-table-column>
          <el-table-column label="接口模型 ID" prop="interface_model_id" min-width="150" />
          <el-table-column label="申报供货报价系数" prop="coefficient" width="130" />
          <el-table-column label="连通性" min-width="150">
            <template #default="{ row }">
              <!-- 优先显示"提交时探测"的结果：这是供应商提交那一刻真实打通的证据；
                   没有探测记录（历史数据）时退回平台测试任务的状态。 -->
              <!-- 优先级：平台任务状态 > 提交时探测。
                   平台任务在跑时不能说"通过"——那只是本地探测的结果。 -->
              <el-tag size="small" :type="connectivityTag(row).type">{{ connectivityTag(row).text }}</el-tag>
              <small v-if="connectivityTag(row).note" class="muted" style="display:block">{{ connectivityTag(row).note }}</small>
            </template>
          </el-table-column>
          <el-table-column label="压力测试" min-width="150">
            <template #default="{ row }">
              <el-tag size="small" :type="testType(row.stress_job)">{{ row.participate_test || row.stress_job ? testText(row.stress_job) : "未选择" }}</el-tag>
              <small v-if="stressMetrics(row.stress_job)" class="muted">{{ stressMetrics(row.stress_job) }}</small>
            </template>
          </el-table-column>
          <el-table-column label="已有报告" min-width="130">
            <template #default="{ row }">
              <el-button v-if="row.stress_job?.report_id || row.connectivity_job?.report_id" link type="primary" @click="openReportHint(row)">
                测试与报告
              </el-button>
              <small v-else class="muted">{{ reportText(row.stress_job || row.connectivity_job) }}</small>
            </template>
          </el-table-column>
        </el-table>

        <div class="detail-body">
          <p class="muted">供货报价系数沿用既有计价口径。<template v-if="credentialUrl">测试接口：{{ credentialUrl }}；测试 Key：{{ hasCredentialKey ? '••••••••' : '未登记' }}。</template></p>
          <p>申报说明：{{ reasonText }}</p>
          <p>审核状态：{{ statusLabel(detail.status) }}</p>

          <!-- 审批结果（原型：中间一张表，模型 / 结果 / 原因） -->
          <h4 class="section-title">审批结果</h4>
          <el-table v-if="decidedRows.length" :data="decidedRows" size="small" class="decision-table">
            <el-table-column label="模型" min-width="180">
              <template #default="{ row }">{{ row.standard_model_name || row.interface_model_id }}</template>
            </el-table-column>
            <el-table-column label="结果" width="100">
              <template #default="{ row }">
                <el-tag size="small" :type="row.decision === 'APPROVED' ? 'success' : 'danger'">
                  {{ row.decision === 'APPROVED' ? '通过' : '不通过' }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="原因" min-width="180">
              <template #default="{ row }">{{ row.decision === 'APPROVED' ? '—' : (detail.reason || '—') }}</template>
            </el-table-column>
          </el-table>
          <p v-else class="muted">本次尚无审核结果。</p>
          <p v-if="decidedRows.length" class="muted decision-foot">
            审批意见：{{ detail.reason || '—' }} · 审批人：{{ decidedRows[0]?.decided_by_name || '—' }} · 审批时间：{{ formatTime(decidedRows[0]?.decided_at) }}
          </p>

          <!-- 本次申报配置与模型关系（原型同款） -->
          <h4 class="section-title">本次申报配置与模型关系</h4>
          <el-table :data="configGroups" size="small" class="decision-table">
            <el-table-column :label="inlineConfig ? '接口模型 ID' : '配置组'" min-width="160">
              <template #default="{ row }">{{ row.name }}<span v-if="!row.enabled" class="muted">（已停用）</span></template>
            </el-table-column>
            <el-table-column label="准入 URL" min-width="220">
              <template #default="{ row }"><span class="mono">{{ row.url || '未登记' }}</span></template>
            </el-table-column>
            <el-table-column label="API Key" width="110">
              <template #default="{ row }">{{ row.hasKey ? '已配置（脱敏）' : '未配置' }}</template>
            </el-table-column>
            <el-table-column label="关联模型" min-width="220">
              <template #default="{ row }">{{ row.models.join('、') }}</template>
            </el-table-column>
          </el-table>
        </div>
      </template>
    </div>
    <!-- 供应商自己的测试报告（连通/压测）：结论与报告编号，不涉及其他客户数据 -->
    <el-dialog v-model="reportOpen" title="测试与报告" width="min(680px, 94vw)" append-to-body>
      <p class="muted">{{ reportRow?.standard_model_name || reportRow?.interface_model_id }}</p>
      <el-table :data="reportLines(reportRow)" size="small" empty-text="暂无测试记录">
        <el-table-column label="测试类型" prop="name" width="120" />
        <el-table-column label="状态" prop="status" width="110" />
        <el-table-column label="结论" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="row.verdict === 'pass' ? 'success' : row.verdict ? 'danger' : 'info'">
              {{ row.verdict === "pass" ? "通过" : row.verdict ? "未通过" : "已完成" }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="指标" prop="extra" min-width="150" />
        <el-table-column label="报告编号" min-width="110">
          <template #default="{ row }"><span class="mono">{{ row.report || "—" }}</span></template>
        </el-table-column>
        <el-table-column label="压测报告" min-width="110">
          <template #default="{ row }">
            <!-- 只有压力测试有可读报告；连通性那一行整列留空，不放灰色破折号。 -->
            <el-button
              v-if="row.report && row.kind === 'stress'"
              link
              type="primary"
              :loading="reportDownloading === row.report"
              :disabled="Boolean(reportDownloading) && reportDownloading !== row.report"
              @click="downloadReport(row.report)"
            >下载</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-alert v-if="reportError" :title="reportError" type="error" :closable="false" show-icon />
      <p class="muted">报告由测试平台出具，下载即为平台原件（xlsx）。</p>
      <template #footer><el-button @click="reportOpen = false">关闭</el-button></template>
    </el-dialog>
    <template #footer>
      <el-button @click="visible = false">关闭</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.detail-head { margin: 0 0 4px; font-size: 14px; }
.detail-meta { margin: 0 0 14px; color: var(--app-text-muted); font-size: 12px; }
.detail-table { width: 100%; }
.detail-table .muted { display: block; margin-top: 2px; }
.detail-body { margin-top: 14px; display: grid; gap: 6px; font-size: 13px; }
.detail-body p { margin: 0; line-height: 1.7; }
.muted { color: var(--app-text-muted); font-size: 12px; }
</style>
