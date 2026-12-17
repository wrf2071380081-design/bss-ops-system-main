<script setup lang="ts">
import type { InventoryPreview } from "../../../api/agentCatalog";

defineProps<{ preview: InventoryPreview; snapshot?: boolean }>();
</script>

<template>
  <div class="inventory-preview">
    <span>{{ snapshot ? `在库 ${preview.total} 个` : `可抓取 ${preview.locatable} 个` }}</span>
    <span :class="{ skipped: preview.skipped }">
      跳过 {{ preview.skipped }} 个<template v-if="preview.reasons?.length">（{{ preview.reasons.map(item => item.reason + ' ' + item.count + ' 个').join('、') }}）</template>
    </span>
  </div>
</template>

<style scoped>
.inventory-preview{display:flex;flex-wrap:wrap;gap:2px 14px;line-height:1.6;font-variant-numeric:tabular-nums;color:var(--el-text-color-regular)}
.skipped{color:#805015}
</style>
