<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from "vue";
import { resourceReportsApi, type ReportTarget } from "../../../api/resourceReports";
import { ApiError } from "../../../domain/common";
import { useSessionStore } from "../../../stores/session";

const props = defineProps<{ target: ReportTarget; testJobId?: string }>();
const session = useSessionStore();
const src = ref("");
const loading = ref(false);
const notice = ref("");
let pending: AbortController | undefined;

function clear() {
  pending?.abort();
  pending = undefined;
  src.value = "";
  notice.value = "";
  loading.value = false;
}

async function load() {
  clear();
  if (!props.testJobId || !session.user || session.portal !== "internal") return;
  const request = new AbortController();
  pending = request;
  loading.value = true;
  try {
    const url = await resourceReportsApi.embedTicket(props.target, props.testJobId, request.signal);
    if (request.signal.aborted) return;
    if (location.protocol === "https:" && url.protocol === "http:") {
      notice.value = "当前安全页面不能嵌入 HTTP 任务，请联系管理员配置 HTTPS 站点。";
      return;
    }
    src.value = url.href;
  } catch (error) {
    if (request.signal.aborted) return;
    const status = error instanceof ApiError ? error.httpStatus : 0;
    notice.value = status === 404 ? "没有可访问的平台任务，仅显示 BSS 留存结果。"
      : status === 403 ? "当前账号无权查看平台任务。"
      : "暂时无法加载平台任务，可查看 BSS 留存结果或稍后重试。";
  } finally {
    if (!request.signal.aborted) loading.value = false;
  }
}

watch([() => props.target, () => props.testJobId], load, { immediate: true });
watch(() => [session.portal, session.user?.id], clear);
onBeforeUnmount(clear);
</script>

<template>
  <section v-if="testJobId" class="inspector" aria-label="Inspector 只读任务详情">
    <div class="inspector-head">
      <strong>Inspector · 任务详情</strong>
      <el-button text type="primary" size="small" :loading="loading" @click="load">重新加载</el-button>
    </div>
    <p v-if="loading" role="status">正在获取只读任务详情…</p>
    <el-alert v-else-if="notice" :title="notice" type="info" :closable="false" />
    <template v-else-if="src">
      <iframe :src="src" title="Inspector 测试任务详情" referrerpolicy="no-referrer"
        sandbox="allow-scripts allow-same-origin allow-downloads" />
      <p>页面空白或会话过期时，请点击「重新加载」。此操作不会重新测试。</p>
    </template>
  </section>
  <details v-if="src" class="original">
    <summary>查看原始结果（BSS 留存记录）</summary>
    <slot />
  </details>
  <slot v-else />
</template>

<style scoped>
.inspector { margin: 14px 0; }
.inspector-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 6px; }
.inspector iframe { display: block; box-sizing: border-box; width: 100%; height: clamp(420px, 68vh, 960px); border: 1px solid var(--el-border-color); border-radius: 6px; }
.inspector p { margin: 6px 0; font-size: 12px; color: var(--el-text-color-secondary); }
.original { margin: 12px 0; }
.original summary { cursor: pointer; color: var(--el-color-primary); }
</style>
