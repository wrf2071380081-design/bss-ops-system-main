<script setup lang="ts">
import { computed } from "vue";
import type { SupplierTestProtocolOptionDTO } from "../api/supplierTestConfigGroups";

const drafts = defineModel<Record<string, string>>({ required: true });
const props = defineProps<{
  catalog: SupplierTestProtocolOptionDTO[];
  loading?: boolean;
  loadError?: string;
  stale?: boolean;
  disabled?: boolean;
  defaultHint: string;
}>();

const groups = [
  { label: "文本", kinds: ["chat", "responses", "responses_compact", "anthropic", "gemini"] },
  { label: "向量", kinds: ["embeddings"] },
  { label: "排序", kinds: ["rerank"] },
  { label: "语音", kinds: ["tts"] },
  { label: "图片", kinds: ["images"] },
  { label: "视频", kinds: ["video"] },
];
const knownKinds = new Set(groups.flatMap(group => group.kinds));
const options = computed(() => [
  ...groups.map(group => ({ label: group.label, items: props.catalog.filter(item => group.kinds.includes(item.kind)) })),
  { label: "其他", items: props.catalog.filter(item => !knownKinds.has(item.kind)) },
].filter(group => group.items.length));
const count = computed(() => Object.keys(drafts.value).length);

function isSelected(id: string) {
  return Object.prototype.hasOwnProperty.call(drafts.value, id);
}

function isCustom(item: SupplierTestProtocolOptionDTO) {
  return Boolean(drafts.value[item.id] && drafts.value[item.id] !== item.path);
}

function toggle(id: string, checked: boolean) {
  if (props.disabled) return;
  const next = { ...drafts.value };
  if (checked) next[id] = "";
  else delete next[id];
  drafts.value = next;
}

function setPath(item: SupplierTestProtocolOptionDTO, value: string) {
  if (props.disabled) return;
  const path = value.trim();
  drafts.value = { ...drafts.value, [item.id]: path === item.path ? "" : path };
}

function selectAll() {
  if (props.disabled) return;
  drafts.value = { ...Object.fromEntries(props.catalog.map(item => [item.id, ""])), ...drafts.value };
}
</script>

<template>
  <div v-loading="loading" class="protocol-block">
    <el-alert v-if="loadError" :title="loadError" type="error" :closable="false" show-icon>
      <slot name="retry" />
    </el-alert>
    <el-alert v-else-if="stale" title="当前使用内置协议清单" type="warning" :closable="false" show-icon />
    <div class="protocol-head">
      <span class="protocol-hint">{{ count ? `已选 ${count} 项，连通性测试按所选协议执行。` : defaultHint }}</span>
      <div class="protocol-actions">
        <el-button text size="small" :disabled="disabled || !catalog.length" @click="selectAll">全选</el-button>
        <el-button text size="small" :disabled="disabled || !count" @click="drafts = {}">清空</el-button>
      </div>
    </div>
    <div v-for="group in options" :key="group.label" class="protocol-group">
      <div class="protocol-group-title">{{ group.label }}</div>
      <div v-for="item in group.items" :key="item.id" class="protocol-row">
        <el-checkbox :model-value="isSelected(item.id)" :disabled="disabled"
          @update:model-value="toggle(item.id, $event === true)">
          {{ item.name }}<span class="protocol-id">{{ item.id }}</span>
        </el-checkbox>
        <template v-if="isSelected(item.id)">
          <el-input size="small" class="protocol-path" :aria-label="`${item.name} 路径`"
            :model-value="drafts[item.id] || item.path" placeholder="默认路径" :disabled="disabled"
            @update:model-value="setPath(item, String($event))" />
          <el-tag v-if="isCustom(item)" size="small" type="warning">已改</el-tag>
          <el-button v-if="isCustom(item)" text size="small" :disabled="disabled" @click="setPath(item, '')">恢复默认</el-button>
        </template>
      </div>
    </div>
  </div>
</template>

<style scoped>
.protocol-block { display: grid; gap: 8px; width: 100%; }
.protocol-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.protocol-actions { display: flex; gap: 2px; flex-shrink: 0; }
.protocol-hint, .protocol-group-title, .protocol-id { color: var(--app-text-muted, var(--el-text-color-secondary)); }
.protocol-group { border-top: 1px dashed var(--app-border, var(--el-border-color)); padding-top: 6px; }
.protocol-group-title { font-size: 12px; font-weight: 600; margin-bottom: 4px; }
.protocol-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 2px 0; }
.protocol-row :deep(.el-checkbox) { margin-right: 0; }
.protocol-id { margin-left: 6px; font-size: 11px; font-family: var(--app-mono, monospace); }
.protocol-path { width: min(240px, 100%); }
</style>
