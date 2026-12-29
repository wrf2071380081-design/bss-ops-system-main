<script setup lang="ts">
import SubjectPlatformAccountsCard from "../subjects/SubjectPlatformAccountsCard.vue";

/**
 * 供应商「档案与办理 → 生产平台关联」卡片（0.4.5 需求 3.2）。
 * 复用通用四平台多账号组件，按供应商口径展示「服务商标识 / 渠道 ID」。
 */
defineProps<{ supplierId: string; canManage: boolean }>();
</script>

<template>
  <div style="margin-top: 18px">
    <SubjectPlatformAccountsCard subject-type="SUPPLIER" :subject-id="supplierId" :can-manage="canManage" />
  </div>
</template>
