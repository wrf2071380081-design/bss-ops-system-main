<script setup lang="ts">
defineProps<{
  modelName: string;
  row: {
    interface_model_id: string;
    coefficient: string;
    resource_type?: string;
    test_base_url?: string;
    test_api_key_configured?: boolean;
    protocols?: { id: string; path?: string }[];
    test_config_group_id?: string;
    test_config_group_name?: string;
    test_config_group_enabled?: boolean;
  };
  connectivity: { text: string; type: "success" | "danger" | "warning" | "info"; note?: string };
  reportsDisabled?: boolean;
}>();
const emit = defineEmits<{ reports: [] }>();
</script>

<template>
  <article class="resource-card">
    <header class="resource-card-header">
      <div class="resource-card-model">
        <span class="muted">标准模型</span>
        <h5>{{ modelName || '未记录' }}</h5>
      </div>
      <el-button size="small" :disabled="reportsDisabled" @click="emit('reports')">测试与报告</el-button>
    </header>
    <dl class="resource-card-fields">
      <div>
        <dt>接口模型 ID</dt>
        <dd class="mono">{{ row.interface_model_id || '未记录' }}</dd>
      </div>
      <div>
        <dt>资源类型</dt>
        <dd>{{ row.resource_type || '未记录' }}</dd>
      </div>
      <div>
        <dt>采购系数</dt>
        <dd class="mono">{{ row.coefficient || '未记录' }}</dd>
      </div>
      <div>
        <dt>Base URL</dt>
        <dd class="mono">{{ row.test_base_url || '未登记' }}</dd>
      </div>
      <div>
        <dt>API Key</dt>
        <dd>{{ row.test_api_key_configured ? '••••••••（已配置）' : '未配置' }}</dd>
      </div>
      <div>
        <dt>接口协议</dt>
        <dd v-if="row.protocols?.length">
          <ul class="resource-card-protocols">
            <li v-for="protocol in row.protocols" :key="protocol.id + ':' + (protocol.path || '')">
              {{ protocol.id }} <code v-if="protocol.path">{{ protocol.path }}</code>
            </li>
          </ul>
        </dd>
        <dd v-else>未记录</dd>
      </div>
      <div>
        <dt>连通性</dt>
        <dd>
          <el-tag size="small" :type="connectivity.type">{{ connectivity.text }}</el-tag>
          <span v-if="connectivity.note" class="muted resource-card-note">{{ connectivity.note }}</span>
        </dd>
      </div>
      <div v-if="row.test_config_group_id || row.test_config_group_name">
        <dt>配置组</dt>
        <dd>{{ row.test_config_group_name || row.test_config_group_id }}<span v-if="row.test_config_group_enabled === false" class="muted">（已停用）</span></dd>
      </div>
    </dl>
  </article>
</template>

<style scoped>
.muted { color: var(--app-text-muted); font-size: 12px; }
.resource-card {
  container-type: inline-size;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
  background: var(--el-bg-color);
}
.resource-card-header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 16px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
.resource-card-model { min-width: 0; overflow-wrap: anywhere; }
.resource-card-model h5 { margin: 2px 0 0; font-size: 14px; }
.resource-card-fields {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px 16px;
  margin: 10px 0 0;
}
.resource-card-fields > div { min-width: 0; }
.resource-card-fields dt { margin-bottom: 3px; color: var(--app-text-muted); font-size: 12px; }
.resource-card-fields dd { margin: 0; line-height: 1.5; overflow-wrap: anywhere; }
.resource-card-protocols { display: grid; gap: 3px; margin: 0; padding: 0; list-style: none; }
.resource-card-note { display: block; margin-top: 3px; }
@container (max-width: 660px) {
  .resource-card-fields { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@container (max-width: 420px) {
  .resource-card-fields { grid-template-columns: minmax(0, 1fr); }
}
</style>
