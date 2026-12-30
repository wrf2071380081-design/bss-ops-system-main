<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { customerDetailApi, type OnboardingFlowDTO } from "../../../api/customerDetail";
import { quoteApprovalApi, type QuoteApprovalDTO, type QuoteApprovalSummaryDTO } from "../../../api/customerQuoteApproval";
import { formatDateTime } from "../../../domain/date";
import { useSessionStore } from "../../../stores/session";

const props = defineProps<{ approval: QuoteApprovalDTO | QuoteApprovalSummaryDTO }>();
const emit = defineEmits<{ handling: [result: QuoteApprovalDTO, modelId: number] }>();
const session = useSessionStore();
const detail = ref<QuoteApprovalDTO>();
const loading = ref(true);
const time = (date?: string | null) => formatDateTime(date, "未记录", true);
const changeFlow = ref<OnboardingFlowDTO>();
const changeProgress = computed(() => {
  const technical = changeFlow.value?.nodes.find(node => node.key === "CONFIG");
  return (detail.value?.rows ?? []).map(row => {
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

onMounted(async () => {
  try {
    const source = props.approval;
    const result = "rows" in source ? source : await quoteApprovalApi.get(source.id);
    if (result.id !== source.id || result.quote_id !== source.quote_id || result.customer_id !== source.customer_id || !result.reprice) return;
    if (result.flow_id) {
      const flow = await customerDetailApi.onboarding(String(result.customer_id), undefined, String(result.flow_id));
      if (flow.id !== result.flow_id || flow.customer_profile_id !== result.customer_id ||
          (flow.approval_id && flow.approval_id !== result.id)) return;
      changeFlow.value = flow;
    }
    detail.value = result;
  } catch {
    // 关联不完整时只显示核对提示，不能改用该客户最近的办理批次。
    detail.value = undefined;
  } finally {
    loading.value = false;
  }
});
</script>

<template>
  <p v-if="loading">正在读取销售改价进度…</p>
  <p v-else-if="!detail" role="status">原销售改价办理依据待核对。</p>
  <div v-else class="tablewrap progress">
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
          <td><el-button v-if="item.canHandle" size="small" @click="emit('handling', detail, item.row.standard_model_id)">前往销售改价办理</el-button><template v-else>—</template></td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.progress { width: 100%; overflow: auto; }
table { width: 100%; min-width: 700px; border-collapse: collapse; text-align: left; }
th, td { padding: 10px 12px; border-bottom: 1px solid var(--app-border); font-size: 12px; }
th { font-weight: 400; color: var(--app-text-secondary); background: var(--app-surface-muted); }
</style>
