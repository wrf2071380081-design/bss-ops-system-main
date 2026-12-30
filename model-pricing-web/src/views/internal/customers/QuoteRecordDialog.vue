<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import type { CustomerQuoteRow } from "../../../api/customerWorkspace";
import { customerQuotesApi, type QuoteForEditDTO, type QuoteForEditLineDTO } from "../../../api/customerQuotes";
import { APPROVAL_STATUS_LABELS, quoteApprovalApi, type QuoteApprovalDTO, type QuoteApprovalSummaryDTO } from "../../../api/customerQuoteApproval";
import { useSessionStore } from "../../../stores/session";
import { usePermissionStore } from "../../../stores/permission";
import { PERMISSIONS } from "../../../domain/permissions";
import QuoteBillingSnapshot from "./QuoteBillingSnapshot.vue";
import QuoteChangeProgress from "./QuoteChangeProgress.vue";
import { formatDateTime } from "../../../domain/date";

const props = defineProps<{ row: CustomerQuoteRow; readonly?: boolean }>();
const emit = defineEmits<{ close: []; submitted: []; approval: [id: number]; handling: [approval: QuoteApprovalDTO, modelId: number] }>();
const permissions = usePermissionStore();
const quote = ref<QuoteForEditDTO>();
const requests = ref<QuoteApprovalSummaryDTO[]>([]);
const selection = ref<QuoteForEditLineDTO[]>([]);
const error = ref("");
const loading = ref(true);
const sending = ref(false);
const session = useSessionStore();
const canApply = computed(() => !props.readonly && permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT) && quote.value?.has_snapshot && !session.user?.canApproveCustomerQuote && !error.value);
const canHandle = (item: QuoteApprovalSummaryDTO) => !props.readonly && item.status === "PENDING" &&
  (Number(session.user?.staffId) === Number(item.submitted_by)
    ? permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT)
    : session.user?.canApproveCustomerQuote && permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_APPROVE));
const changes = computed(() => requests.value.filter(item => item.reprice && ["APPROVED", "PARTIAL", "REJECTED"].includes(item.status)));
function handleChange(result: QuoteApprovalDTO, modelId: number) {
  emit("close");
  emit("handling", result, modelId);
}
const eligible = (line: QuoteForEditLineDTO) => !line.approval_busy && !line.evidence_invalid && line.standard_model_id > 0 && !!line.quotation_coefficient && !!line.price_items.length;
const hasEligible = computed(() => quote.value?.lines.some(eligible));
const multiplier = (value: string) => value && Number.isFinite(Number(value)) ? Number(value).toFixed(3) : "待核对";
const margin = (line: QuoteForEditLineDTO) => {
  const values = new Set(line.price_items.map(item => item.gross_margin));
  const first = line.price_items[0]?.gross_margin;
  return values.size === 1 && first ? first + "%" : "待核对";
};
async function loadRecord() {
  loading.value = true;
  error.value = "";
  selection.value = [];
  try {
    quote.value = await customerQuotesApi.getForEdit(props.row.id);
    requests.value = (await quoteApprovalApi.list({ customerID: props.row.customer_id })).filter(item => item.quote_id === props.row.id);
  } catch (e) {
    error.value = e instanceof Error ? e.message : "报价单或审批记录加载失败";
  } finally {
    loading.value = false;
  }
}
onMounted(loadRecord);
const canDownload = computed(() => !!quote.value?.has_snapshot && !quote.value.snapshot_conflict);
const downloading = ref(false);
async function download(format: "xlsx" | "detail") {
  if (downloading.value || !canDownload.value) return;
  downloading.value = true;
  try {
    const row = props.row;
    const blob = await customerQuotesApi.exportXlsx(String(row.id), format);
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = (row.quote_no || "quote_" + row.id) + (format === "detail" ? "_detail.xlsx" : ".xlsx");
    link.click();
    URL.revokeObjectURL(link.href);
  } catch (e) {
    ElMessage.error(e instanceof Error ? e.message : "下载失败");
  } finally {
    downloading.value = false;
  }
}
async function submit() {
  if (!canApply.value || sending.value || loading.value || !selection.value.length || selection.value.some(row => !eligible(row))) return;
  sending.value = true;
  try {
    const models = [...new Set(selection.value.map(row => row.standard_model_id))];
    await quoteApprovalApi.submit(props.row.id, crypto.randomUUID(), undefined, models);
    ElMessage.success("已提交审批");
    emit("submitted");
    emit("close");
  } catch (e) {
    ElMessage.error(e instanceof Error ? e.message : "提交审批失败");
    // 其他会话可能已提交同一模型，重新核对原单，避免沿用失效的勾选。
    await loadRecord();
  } finally {
    sending.value = false;
  }
}
</script>

<template>
  <el-dialog :model-value="true" :title="'正式报价单 · ' + (row.quote_no || '#' + row.id)" width="min(1050px, 95vw)" align-center
    :close-on-click-modal="false" :show-close="!sending" :close-on-press-escape="!sending" @close="emit('close')">
    <section v-loading="loading" class="quote-sheet">
      <el-alert v-if="error" type="error" :title="error" :closable="false" />
      <p>导出人 {{ row.exported_by_name || row.owner_name || "未记录" }} · 导出时间 {{ formatDateTime(row.exported_at || "", "未记录", true) }}</p>
      <template v-if="quote">
        <h3>{{ quote.customer_name }}</h3>
        <p>{{ formatDateTime(row.exported_at || "", "未记录").slice(0, 10) }} · {{ quote.our_company }} · {{ [...new Set(quote.lines.map(line => line.region === 'CN' ? '国内' : line.region === 'OVERSEAS' ? '海外' : '待核对'))].join("、") }}</p>
        <p v-if="quote.commercial_terms" class="terms">{{ quote.commercial_terms }}</p>
        <el-alert v-if="!quote.has_snapshot" title="历史单据未留存完整导出快照，仅展示已保存的销售数据。" type="info" :closable="false" />
        <el-alert v-else-if="quote.snapshot_conflict" title="原正式单与销售明细不一致，暂不能下载，请核对原单。" type="warning" :closable="false" />
        <el-table :data="quote.lines" size="small">
          <el-table-column prop="model_name" label="模型" width="160" />
          <el-table-column label="销售倍率" align="right" width="88"><template #default="{ row: line }">{{ multiplier(line.quotation_coefficient) }}</template></el-table-column>
          <el-table-column label="毛利率" align="right" width="84"><template #default="{ row: line }">{{ quote.has_snapshot ? margin(line) : "待核对" }}</template></el-table-column>
          <el-table-column label="计费快照" min-width="390">
            <template #default="{ row: line }">
              <details>
                <summary>{{ line.model_name }} · {{ line.evidence_invalid ? "计费依据待核对" : quote.has_snapshot ? "完整计费快照" : "销售计费明细" }}</summary>
                <QuoteBillingSnapshot :line="line" :has-snapshot="quote.has_snapshot" />
              </details>
            </template>
          </el-table-column>
        </el-table>
        <el-table v-if="requests.length" :data="requests" size="small">
          <el-table-column prop="id" label="申请" />
          <el-table-column label="提交人／时间" min-width="235"><template #default="{ row: item }">{{ item.submitted_name }} · {{ formatDateTime(item.submitted_at, "未记录", true) }}</template></el-table-column>
          <el-table-column label="模型数" prop="model_count" align="right" />
          <el-table-column label="状态"><template #default="{ row: item }">{{ APPROVAL_STATUS_LABELS[item.status] || item.status }}</template></el-table-column>
          <el-table-column v-if="!readonly" label="操作" width="105">
            <template #default="{ row: item }"><el-button v-if="canHandle(item)" size="small" @click="emit('approval', item.id)">去处理审批</el-button></template>
          </el-table-column>
        </el-table>
        <p v-else-if="!error && !loading">该报价单尚无审批申请。</p>
        <section v-for="item in changes" :key="item.id" aria-label="销售改价办理进度">
          <h3>销售改价</h3>
          <QuoteChangeProgress :approval="item" @handling="handleChange" />
        </section>
        <template v-if="canApply">
          <el-table :data="quote.lines" size="small" @selection-change="(rows: QuoteForEditLineDTO[]) => selection = rows">
            <el-table-column v-if="hasEligible" type="selection" :selectable="eligible" width="48" />
            <el-table-column prop="model_name" label="正式报价模型" />
            <el-table-column label="销售系数" align="right" width="110"><template #default="{ row: line }">{{ multiplier(line.quotation_coefficient) }}</template></el-table-column>
            <el-table-column label="申请资格"><template #default="{ row: line }">{{ line.approval_busy ? "该模型已使用此报价单，或已有待审批、待办理的报价变更" : eligible(line) ? "可申请" : "计费依据待核对" }}</template></el-table-column>
          </el-table>
          <p role="status">{{ selection.length ? "已选 " + selection.length + " 个模型" : hasEligible ? "请选择客户确认的本次申请模型" : "该报价单当前没有可申请的模型" }}</p>
        </template>
      </template>
    </section>
    <template #footer>
      <el-button :disabled="sending" @click="emit('close')">关闭</el-button>
      <el-button :disabled="downloading || !canDownload" @click="download('detail')">保存报价详单</el-button>
      <el-button :disabled="downloading || !canDownload" @click="download('xlsx')">下载 Excel</el-button>
      <el-button v-if="canApply" type="primary" :loading="sending" :disabled="loading || !selection.length || selection.some(line => !eligible(line))" @click="submit">提交审批</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.quote-sheet { max-height: 68vh; min-height: 120px; overflow: auto; font-size: 13px; }
.quote-sheet .el-table { margin: 14px 0; }
summary { cursor: pointer; color: var(--el-color-primary); }
.terms { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
