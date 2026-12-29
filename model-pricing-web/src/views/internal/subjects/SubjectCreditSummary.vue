<script setup lang="ts">
import type { SubjectCreditTotal, SubjectCreditUnrecorded } from "../../../api/subjectCreditLine";
import { formatAmount } from "../../../utils/format";

defineProps<{
  totals?: SubjectCreditTotal[];
  unrecorded?: SubjectCreditUnrecorded[];
  needsReview?: boolean;
}>();
</script>

<template>
  <div class="credit-summary">
    <div v-for="item in totals" :key="item.currency">{{ formatAmount(item.amount) }} {{ item.currency }}</div>
    <div v-for="item in unrecorded" :key="item.id">{{ formatAmount(item.amount) }} <span>币种待核对</span></div>
    <div v-if="needsReview">部分额度待核对</div>
    <span v-else-if="!totals?.length && !unrecorded?.length">待记录</span>
  </div>
</template>

<style scoped>
.credit-summary { font-variant-numeric: tabular-nums; }
.credit-summary span { color: var(--el-text-color-secondary); }
</style>
