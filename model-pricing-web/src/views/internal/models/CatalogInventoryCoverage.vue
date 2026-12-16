<script setup lang="ts">
import { computed } from "vue";
import type { InventoryCoverage } from "../../../api/agentCatalog";

const props = defineProps<{ coverage: InventoryCoverage }>();
const remaining = computed(() => {
  const { target, succeeded, unmatched, failed } = props.coverage;
  return target - succeeded - unmatched - failed;
});
</script>

<template>
  <div class="inventory-coverage">
    <span>在库目标 <b>{{ coverage.target }}</b></span>
    <span>成功 <b>{{ coverage.succeeded }}</b></span>
    <span :class="{ unmatched: coverage.unmatched }">未匹配 <b>{{ coverage.unmatched }}</b></span>
    <span :class="{ failed: coverage.failed }">失败 <b>{{ coverage.failed }}</b></span>
    <span v-if="remaining > 0">待处理 <b>{{ remaining }}</b></span>
  </div>
</template>

<style scoped>
.inventory-coverage{display:flex;flex-wrap:wrap;gap:2px 10px;line-height:1.5;font-size:12px;color:var(--el-text-color-regular);font-variant-numeric:tabular-nums}
.inventory-coverage span{white-space:nowrap}
.unmatched{color:#805015}
.failed{color:#9d303a}
</style>
