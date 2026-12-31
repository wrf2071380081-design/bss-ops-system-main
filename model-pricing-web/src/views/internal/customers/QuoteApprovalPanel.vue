<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { customerDetailApi, type OnboardingFlowDTO } from "../../../api/customerDetail";
import { customerQuotesApi, type QuoteForEditDTO } from "../../../api/customerQuotes";
import { APPROVAL_STATUS_LABELS, quoteApprovalApi, type QuoteApprovalDTO, type ApprovalDecisionInput } from "../../../api/customerQuoteApproval";
import { useSessionStore } from "../../../stores/session";
import { usePermissionStore } from "../../../stores/permission";
import { PERMISSIONS } from "../../../domain/permissions";
import { workbenchApi } from "../../../modules/workbench/api/workbench";
import { formatSupplierTaxRate } from "../../../domain/supplierTax";
import { formatDateTime } from "../../../domain/date";

const props = defineProps<{ approval: QuoteApprovalDTO; submitter?: string; reviewer?: string; quoteDate?: string | null }>();
const emit = defineEmits<{ changed: [result: QuoteApprovalDTO]; original: []; handling: [result: QuoteApprovalDTO, modelId?: number] }>();
const session = useSessionStore();
const permissions = usePermissionStore();
const pending = computed(() => props.approval.status === "PENDING");
const mine = computed(() => Number(session.user?.staffId) === Number(props.approval.submitted_by));
const editable = computed(() => pending.value && !mine.value && session.user?.canApproveCustomerQuote
  && permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_APPROVE));
const loading = ref(true);
const changeFlow = ref<OnboardingFlowDTO>();
const changeProgress = computed(() => {
  const technical = changeFlow.value?.nodes.find(node => node.key === "CONFIG");
  return props.approval.rows.map(row => {
    const work = row.result === "APPROVED" ? changeFlow.value?.models.find(m => Number(m.standard_model_id) === Number(row.standard_model_id)) : undefined;
    const status = row.result === "REJECTED" ? "已驳回" : work?.status === "OPENED" ? "已执行"
      : work?.status === "CANCELED" ? "已取消" : work?.status === "PENDING" ? "已批准 · 待执行" : "办理依据待核对";
    return {
      row, status, assignee: work ? technical?.assignee_name || "未记录" : "—",
      completed: work?.status === "OPENED" ? work : undefined,
      canHandle: work?.status === "PENDING" && technical?.status === "IN_PROGRESS" && Number(technical.assignee_id) === Number(session.user?.staffId),
    };
  });
});
const reviewQuote = ref<QuoteForEditDTO>();
const platform = computed(() => [...new Set(reviewQuote.value?.lines.map(line =>
  line.region === "CN" ? "国内平台" : line.region === "OVERSEAS" ? "海外平台" : "待核对"))].join("、") || "未记录");
const currencies = computed(() => [...new Set(reviewQuote.value?.lines.flatMap(line => line.price_items.map(item => item.currency)))].join("、") || "未记录");
const people = ref<Array<{ id: number; name: string }>>([]);
const busy = ref(false);
const error = ref("");
const draft = props.approval.draft;
const decisions = ref<Record<number, ApprovalDecisionInput>>({});
for (const row of props.approval.rows) {
  const saved = draft?.rows?.find(item => Number(item.row_id) === Number(row.id));
  decisions.value[row.id] = { row_id: Number(row.id), result: saved?.result || "APPROVED", reason: saved?.reason || "" };
}
const note = ref(draft?.note || "");
const ops = ref<number | undefined>(Number(draft?.ops_assignee_id) || undefined);
const business = ref<number | undefined>(Number(draft?.business_assignee_id) || undefined);
const withdrawing = ref(false);
const withdrawReason = ref("");
const message = (e: unknown) => e instanceof Error ? e.message : "操作失败，请稍后重试。";
onMounted(async () => {
  try {
    reviewQuote.value = await customerQuotesApi.getForEdit(props.approval.quote_id);
    if (props.approval.reprice && props.approval.flow_id) {
      changeFlow.value = await customerDetailApi.onboarding(String(props.approval.customer_id), undefined, String(props.approval.flow_id));
    }
    if (editable.value) {
      people.value = (await workbenchApi.people()).filter(person => person.customer_handler === true).map(person => ({ id: Number(person.id), name: person.name }));
      if (!people.value.some(person => person.id === ops.value)) ops.value = undefined;
      if (!people.value.some(person => person.id === business.value)) business.value = undefined;
    }
  } catch (e) { error.value = message(e); }
  finally { loading.value = false; }
});

async function submit(saveOnly: boolean) {
  if (!editable.value || busy.value) return;
  const rows = Object.values(decisions.value).map(row => ({ ...row, reason: row.result === "REJECTED" ? row.reason?.trim() : "" }));
  const approved = rows.some(row => row.result === "APPROVED");
  if (!saveOnly) {
    if (rows.some(row => row.result === "REJECTED" && !row.reason)) { error.value = "请逐行填写驳回原因。"; return; }
    if (!note.value.trim()) { error.value = "请填写处理意见。"; return; }
    if (approved && !ops.value) { error.value = "有批准的模型时必须指定技术办理人。"; return; }
    if (approved && props.approval.needs_business && !business.value) { error.value = "请指定商务办理人。"; return; }
  }
  busy.value = true;
  error.value = "";
  try {
    const post = saveOnly ? quoteApprovalApi.saveDraft : quoteApprovalApi.decide;
    const updated = await post(props.approval.id, {
      rows, note: note.value.trim(), ops_assignee_id: ops.value || 0,
      business_assignee_id: props.approval.needs_business ? business.value || 0 : 0,
    }, crypto.randomUUID());
    ElMessage.success(saveOnly ? "已保存审批进度" : "已提交逐模型审批");
    if (!saveOnly) emit("changed", updated);
  } catch (e) { error.value = message(e); }
  finally { busy.value = false; }
}

async function withdraw() {
  if (!mine.value || busy.value || !withdrawReason.value.trim()) return;
  busy.value = true;
  try {
    const updated = await quoteApprovalApi.withdraw(props.approval.id, withdrawReason.value.trim(), crypto.randomUUID());
    ElMessage.success("已撤回申请");
    withdrawing.value = false;
    emit("changed", updated);
  } catch (e) { error.value = message(e); }
  finally { busy.value = false; }
}
const expanded = ref<number[]>([]);
function togglePrices(id: number) {
  expanded.value = expanded.value.includes(id) ? expanded.value.filter(item => item !== id) : [...expanded.value, id];
}
const time = (date?: string | null) => formatDateTime(date, "未记录", true);
const quoteNumber = computed(() => props.approval.quote_no || reviewQuote.value?.quote_no || "#" + props.approval.quote_id);
const conclusion = computed(() => ({ APPROVED: "全部批准", REJECTED: "全部驳回", PARTIAL: "部分批准" } as Record<string,string>)[props.approval.status]);
const reviewerName = computed(() => props.approval.decided_name || props.reviewer || "未记录");
const priceLines = (modelID: number) => reviewQuote.value?.lines.filter(line => Number(line.standard_model_id) === Number(modelID)) || [];
function multiplier(modelID: number) {
  const value = priceLines(modelID)[0]?.quotation_coefficient;
  return value && Number.isFinite(Number(value)) ? Number(value).toFixed(3) : "待核对";
}
const tax = computed(() => {
  if (props.approval.tax_rate) return formatSupplierTaxRate(props.approval.tax_rate);
  return props.approval.subject_attribute === "DOMESTIC" ? "6%" : props.approval.subject_attribute === "OVERSEAS" ? "0%" : "未记录";
});
</script>

<template>
  <section v-loading="loading" class="approval-panel" aria-label="报价审批详情">
    <div class="block">
      <div class="heading"><h2>{{ approval.customer_name }}</h2><el-tag size="small" type="info">{{ APPROVAL_STATUS_LABELS[approval.status] }}</el-tag></div>
      <p class="meta">{{ approval.reprice ? "销售改价审批 · " : "" }}报价单 {{ quoteNumber }}</p>
      <dl class="summary">
        <div><dt>提交人</dt><dd>{{ approval.submitted_name || submitter || "未记录" }}</dd></div>
        <div><dt>提交时间</dt><dd>{{ time(approval.submitted_at) }}</dd></div>
        <div><dt>报价日期</dt><dd>{{ formatDateTime(approval.exported_at || quoteDate, "未记录").slice(0,10) }}</dd></div>
        <div><dt>我方公司</dt><dd>{{ reviewQuote?.our_company || "未记录" }}</dd></div>
        <div><dt>业务平台</dt><dd>{{ platform }}</dd></div>
        <div><dt>模型计价币种</dt><dd>{{ currencies }}</dd></div>
        <div><dt>税率</dt><dd>{{ tax }}</dd></div>
      </dl>
      <p v-if="reviewQuote?.commercial_terms">商业条件 {{ reviewQuote.commercial_terms }}</p>
      <p v-if="approval.exported_at || quoteDate" class="meta">正式导出记录 {{ quoteNumber }} · {{ time(approval.exported_at || quoteDate) }}</p>
      <p v-if="approval.previous_approval_id">关联原驳回申请 {{ approval.previous_approval_id }}</p>
      <p v-else-if="approval.exported_at || quoteDate">申请说明 以客户确认的本次正式报价单提交</p>
      <p v-if="approval.withdraw_reason">撤回原因 {{ approval.withdraw_reason }}</p>
    </div>
    <div class="tablewrap">
      <table class="review-table">
        <thead><tr>
          <th>模型</th><th>销售倍率</th><th>计费明细</th><th>审核决定</th><th>驳回原因</th><th v-if="conclusion">审核人／时间</th>
        </tr></thead>
        <tbody>
          <template v-for="row in approval.rows" :key="row.id">
            <tr>
              <td>{{ row.model_name }}<span class="meta">{{ row.official_id }}</span></td>
              <td>{{ multiplier(row.standard_model_id) }}</td>
              <td><button type="button" class="price-link" :aria-expanded="expanded.includes(row.id)" @click="togglePrices(row.id)">{{ expanded.includes(row.id) ? "收起计费明细" : "查看计费明细" }}</button></td>
              <td>
                <select v-if="editable" v-model="decisions[row.id].result" :aria-label="row.model_name + ' 审核决定'" :disabled="busy">
                  <option value="APPROVED">批准</option><option value="REJECTED">驳回</option>
                </select>
                <template v-else>{{ row.result === "APPROVED" ? "批准" : row.result === "REJECTED" ? "驳回" : "未记录" }}</template>
              </td>
              <td>
                <input v-if="editable" v-model="decisions[row.id].reason" :aria-label="row.model_name + ' 驳回原因'" maxlength="200" :disabled="busy" />
                <template v-else>{{ row.reason || "—" }}</template>
              </td>
              <td v-if="conclusion">{{ reviewerName }} · {{ time(row.decided_at || approval.decided_at) }}</td>
            </tr>
            <tr v-if="expanded.includes(row.id)">
              <td :colspan="conclusion ? 6 : 5">
                <div v-for="line in priceLines(row.standard_model_id)" :key="line.resource_id">
                  <p class="meta">估算供货来源 {{ line.supplier_name || "未记录" }} · {{ line.region === "CN" ? "国内平台" : line.region === "OVERSEAS" ? "海外平台" : "待核对" }}</p>
                  <details v-if="line.resource_id"><summary>原来源标识</summary><p>{{ line.resource_id }}</p></details>
                  <p v-if="line.amount_input">基准金额输入 {{ line.amount_input }}</p>
                  <div v-for="item in line.price_items" :key="item.item_key" class="price-item">
                    <strong>{{ item.label || item.item_key }} · {{ item.condition }}</strong>
                    <span>官方基准单价 {{ item.official_price || "未记录" }}</span>
                    <span>采购单价 {{ item.purchase_price || "待核对" }}</span>
                    <span>销售单价 {{ item.unit_price }} {{ item.currency }} / {{ item.unit_quantity }} {{ item.unit_code }}</span>
                  </div>
                </div>
                <template v-if="!priceLines(row.standard_model_id).length">
                  <div v-for="item in row.price_detail" :key="item.key">{{ item.label || item.key }} {{ item.condition }} · {{ item.price }} {{ item.currency }} / {{ item.unit_quantity }} {{ item.unit_code }}</div>
                  <span v-if="!row.price_detail?.length">暂无计费明细</span>
                </template>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
    <div v-if="conclusion" class="block conclusion">
      <p>审批结论 {{ conclusion }} · {{ reviewerName }} · {{ time(approval.decided_at) }}</p>
      <p v-if="approval.note">处理意见 {{ approval.note }}</p>
    </div>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <div v-if="editable" class="block">
      <div class="opening-form">
        <label>运营<select v-model="ops" aria-label="运营" :disabled="busy">
          <option :value="undefined">请选择办理人</option>
          <option v-for="person in people" :key="person.id" :value="person.id">{{ person.name }}</option></select></label>
        <label v-if="approval.needs_business">商务<select v-model="business" aria-label="商务" :disabled="busy">
          <option :value="undefined">请选择办理人</option>
          <option v-for="person in people" :key="person.id" :value="person.id">{{ person.name }}</option></select></label>
        <label class="full">处理意见<textarea v-model="note" maxlength="200" :disabled="busy" /></label>
      </div>
      <div class="actions">
        <el-button size="small" :disabled="busy" @click="submit(true)">保存进度</el-button>
        <el-button size="small" type="primary" :loading="busy" @click="submit(false)">提交逐模型审批</el-button>
      </div>
    </div>
    <div class="block actions">
      <el-button v-if="reviewQuote?.quote_no" size="small" @click="emit('original')">查看原正式报价</el-button>
      <el-button v-if="pending && mine && permissions.canAction(PERMISSIONS.CUSTOMER_QUOTE_EDIT)" size="small" @click="withdrawing = true">撤回申请</el-button>
      <el-button v-if="!approval.reprice && approval.flow_id && ['APPROVED','PARTIAL'].includes(approval.status)" size="small" @click="emit('handling', approval)">查看办理</el-button>
      <span v-if="approval.reprice && pending">销售改价待审批。</span>
      <span v-if="approval.reprice && approval.status === 'WITHDRAWN'">销售改价申请已撤回。</span>
      <div v-if="approval.reprice && conclusion" class="tablewrap progress">
        <table class="review-table" aria-label="销售改价进度">
          <thead><tr><th>模型</th><th>销售改价进度</th><th>指定办理人</th><th>实际与登记事实</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="item in changeProgress" :key="item.row.id">
              <td>{{ item.row.model_name }}</td><td>{{ item.status }}</td><td>{{ item.assignee }}</td><td>
                <template v-if="item.completed">
                  实际时间：{{ time(item.completed.actual_at) }} · 实际执行人员：{{ item.completed.actual_by || "未记录" }}<br>
                  系统登记时间：{{ time(item.completed.recorded_at) }} · 登记人员：{{ item.completed.recorded_by || "未记录" }}
                </template>
                <template v-else>—</template>
              </td>
              <td><el-button v-if="item.canHandle" size="small" @click="emit('handling', approval, item.row.standard_model_id)">前往销售改价办理</el-button><template v-else>—</template></td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
    <el-dialog v-model="withdrawing" append-to-body title="撤回申请" width="450px" align-center>
      <el-input v-model="withdrawReason" type="textarea" maxlength="200" placeholder="请填写撤回原因" />
      <template #footer>
        <el-button @click="withdrawing = false">取消</el-button>
        <el-button :loading="busy" :disabled="!withdrawReason.trim()" type="primary" @click="withdraw">确认撤回</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.approval-panel { background: var(--app-surface); border: 1px solid var(--app-border); border-radius: 8px; font-size: 13px; line-height: 1.5; color: var(--app-text-primary); }
.block { padding: 16px; }
.heading, .actions, .price-item { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
h2 { font-size: 19.5px; margin: 0.83em 0; }
.meta, dt { color: var(--app-text-muted); font-size: 12px; }
span.meta { display: block; }
.summary { display: grid; grid-template-columns: repeat(3, minmax(0,1fr)); gap: 12px 24px; }
dd { margin: 3px 0 0; overflow-wrap: anywhere; }
.tablewrap { overflow-x: auto; }
.progress { width: 100%; }
summary { cursor: pointer; }
.review-table { width: 100%; min-width: 700px; border-collapse: collapse; text-align: left; }
th, td { padding: 10px 12px; border-bottom: 1px solid var(--app-border); font-size: 12px; }
th { font-weight: 400; color: var(--app-text-secondary); background: var(--app-surface-muted); }
th:first-child { width: 25%; }
.price-link { padding: 0; border: 0; background: none; color: var(--el-color-primary); font: inherit; cursor: pointer; }
.price-item { gap: 10px 24px; padding: 6px 0; }
.opening-form { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 16px; margin-bottom: 16px; }
label { display: flex; flex-direction: column; gap: 6px; }
.full { grid-column: 1 / -1; }
select, input, textarea { box-sizing: border-box; height: 34px; width: 100%; padding: 6px 10px; border-radius: 6px; border: 1px solid var(--el-border-color); font: inherit; color: inherit; background: var(--app-surface); }
textarea { height: 75px; resize: vertical; }
.actions .el-button { margin: 0; }
@media (max-width: 700px) { .summary, .opening-form { grid-template-columns: 1fr; } }
</style>
