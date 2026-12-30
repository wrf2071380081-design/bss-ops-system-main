<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import type { CustomerQuoteRow } from "../../../api/customerWorkspace";
import { customerQuotesApi, type QuoteForEditDTO, type QuoteForEditLineDTO } from "../../../api/customerQuotes";
import { APPROVAL_STATUS_LABELS, priceUnitText, quoteApprovalApi, type QuoteApprovalSummaryDTO } from "../../../api/customerQuoteApproval";
import { useSessionStore } from "../../../stores/session";
import { usePermissionStore } from "../../../stores/permission";
import { PERMISSIONS } from "../../../domain/permissions";
import { formatDateTime } from "../../../domain/date";

const props = defineProps<{ row: CustomerQuoteRow; readonly?: boolean }>();
const emit = defineEmits<{ close: []; submitted: []; approval: [id: number] }>();
const permissions = usePermissionStore();
const quote = ref<QuoteForEditDTO>();
const requests = ref<QuoteApprovalSummaryDTO[]>([]);
const selection = ref<QuoteForEditLineDTO[]>([]);
const error = ref("");
const loading = ref(true);
const sending = ref(false);
const session = useSessionStore();
const canApply = computed(() => !props.readonly && permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT) && quote.value?.has_snapshot && !session.user?.canApproveCustomerQuote && !error.value);
const eligible = (line: QuoteForEditLineDTO) => !line.approval_busy && !line.evidence_invalid && line.standard_model_id > 0 && !!line.quotation_coefficient && !!line.price_items.length;
const hasEligible = computed(() => quote.value?.lines.some(eligible));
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
  <el-dialog :model-value="true" :title="'正式报价单 · ' + (row.quote_no || '#' + row.id)" width="min(1160px, 96vw)" align-center
    :close-on-click-modal="false" :show-close="!sending" :close-on-press-escape="!sending" @close="emit('close')">
    <section v-loading="loading" class="quote-sheet">
      <el-alert v-if="error" type="error" :title="error" :closable="false" />
      <p>导出人 {{ row.exported_by_name || row.owner_name || "未记录" }} · 导出时间 {{ formatDateTime(row.exported_at || "") }}</p>
      <template v-if="quote">
        <h3>{{ quote.customer_name }}</h3>
        <p>{{ quote.our_company }} · {{ [...new Set(quote.lines.map(line => line.region === 'CN' ? '国内' : line.region === 'OVERSEAS' ? '海外' : '待核对'))].join("、") }}</p>
        <p v-if="quote.commercial_terms" class="terms">{{ quote.commercial_terms }}</p>
        <el-alert v-if="!quote.has_snapshot" title="历史单据未留存完整导出快照，仅展示已保存的销售数据。" type="info" :closable="false" />
        <el-alert v-else-if="quote.snapshot_conflict" title="原正式单与销售明细不一致，暂不能下载，请核对原单。" type="warning" :closable="false" />
        <el-table :data="quote.lines" size="small">
          <el-table-column prop="model_name" label="模型" min-width="160" />
          <el-table-column prop="quotation_coefficient" label="销售倍率" align="right" width="110" />
          <el-table-column label="毛利率" align="right" width="110"><template #default="{ row: line }">{{ quote.has_snapshot ? margin(line) : "待核对" }}</template></el-table-column>
          <el-table-column label="计费快照" min-width="390">
            <template #default="{ row: line }">
              <details>
                <summary>{{ line.model_name }} · {{ line.evidence_invalid ? "计费依据待核对" : quote.has_snapshot ? "完整计费快照" : "销售计费明细" }}</summary>
                <p v-if="quote.has_snapshot">参考来源 {{ line.supplier_name || "未记录" }}</p>
                <p v-if="line.pricing_mode === 'AMOUNT'">基准金额报价 {{ line.amount_input }} · {{ line.price_items.find((item: QuoteForEditLineDTO["price_items"][number]) => item.item_key === line.amount_base_key)?.label || line.amount_base_key }}</p>
                <div v-for="item in line.price_items" :key="item.item_key" class="snapshot">
                  <b>{{ item.label || item.item_key }}</b> {{ item.condition }} · {{ item.currency }}
                  {{ priceUnitText({ ...item, key: item.item_key, price: item.unit_price }) }}
                  <div v-if="quote.has_snapshot">官方基准单价 {{ item.official_price || "未记录" }} · 采购单价 {{ item.purchase_price || "待核对" }}</div>
                  销售单价 {{ item.unit_price || "未记录" }}
                </div>
              </details>
            </template>
          </el-table-column>
        </el-table>
        <el-table v-if="requests.length" :data="requests" size="small">
          <el-table-column prop="id" label="申请" />
          <el-table-column label="提交人／时间" min-width="235"><template #default="{ row: item }">{{ item.submitted_name }} · {{ formatDateTime(item.submitted_at) }}</template></el-table-column>
          <el-table-column label="模型数" prop="model_count" align="right" />
          <el-table-column label="状态"><template #default="{ row: item }">{{ APPROVAL_STATUS_LABELS[item.status] || item.status }}</template></el-table-column>
          <el-table-column v-if="!readonly" label="操作" width="105">
            <template #default="{ row: item }"><el-button size="small" @click="emit('approval', item.id)">查看审批</el-button></template>
          </el-table-column>
        </el-table>
        <template v-if="canApply">
          <el-table :data="quote.lines" size="small" @selection-change="(rows: QuoteForEditLineDTO[]) => selection = rows">
            <el-table-column v-if="hasEligible" type="selection" :selectable="eligible" width="48" />
            <el-table-column prop="model_name" label="正式报价模型" />
            <el-table-column prop="quotation_coefficient" label="报价系数" align="right" />
            <el-table-column label="申请资格"><template #default="{ row: line }">{{ line.approval_busy ? "该模型已使用此报价单，或已有待审批、待办理的报价变更" : eligible(line) ? "可选择" : "计费依据待核对" }}</template></el-table-column>
          </el-table>
          <p>{{ selection.length ? "已选 " + selection.length + " 个模型" : hasEligible ? "请选择客户确认的本次申请模型" : "该报价单当前没有可申请的模型" }}</p>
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
.snapshot { padding: 6px 0; border-top: 1px solid var(--el-border-color-light); }
.terms { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
