<script setup lang="ts">
/**
 * 平台标识：红色太阳花（放射状花瓣）。
 *
 * 对齐交互原型左侧品牌区——原来两套布局各用一个字母方块（M / T）占位，
 * 与原型差距明显。这里用内联 SVG 画，不引入图片资源，避免部署多一个静态文件。
 */
withDefaults(defineProps<{ size?: number }>(), { size: 30 });
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 48 48" role="img" aria-label="Token Operation Platform">
    <defs>
      <radialGradient id="top-petal" cx="50%" cy="30%" r="80%">
        <stop offset="0%" stop-color="#ff7a75" />
        <stop offset="55%" stop-color="#e2231a" />
        <stop offset="100%" stop-color="#a8100c" />
      </radialGradient>
      <radialGradient id="top-core" cx="50%" cy="50%" r="60%">
        <stop offset="0%" stop-color="#ffffff" />
        <stop offset="60%" stop-color="#ffd9d6" />
        <stop offset="100%" stop-color="#e2231a" />
      </radialGradient>
    </defs>
    <g fill="url(#top-petal)">
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(30 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(60 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(90 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(120 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(150 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(180 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(210 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(240 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(270 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(300 24 24)" />
      <ellipse cx="24" cy="10" rx="3.4" ry="9.4" transform="rotate(330 24 24)" />
    </g>
    <circle cx="24" cy="24" r="6.2" fill="url(#top-core)" />
    <!-- 原型的散点：几粒深蓝/深红点缀，让花心不呆板 -->
    <circle cx="12" cy="17" r="1.5" fill="#1b3a8a" />
    <circle cx="35" cy="15" r="1.3" fill="#1b3a8a" />
    <circle cx="36" cy="33" r="1.6" fill="#8c1410" />
    <circle cx="13" cy="33" r="1.2" fill="#8c1410" />
  </svg>
</template>
