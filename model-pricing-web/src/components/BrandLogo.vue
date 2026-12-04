<script setup lang="ts">
/**
 * 平台标识：红色太阳花。
 *
 * 图形来自同事告警看板分支带来的权威资源 `public/bss-alert-logo.svg`（PR #27），
 * 不再用内联 SVG 近似画——两侧品牌区必须用同一张图。
 */
withDefaults(defineProps<{ size?: number }>(), { size: 30 });

const logoSrc = `${import.meta.env.BASE_URL}bss-alert-logo.svg`;
</script>

<template>
  <img
    :src="logoSrc"
    :width="size"
    :height="size"
    alt="Token Operation Platform"
    class="brand-logo"
    draggable="false"
  />
</template>

<style scoped>
.brand-logo {
  display: block;
  flex: none;
  object-fit: contain;
}
</style>
