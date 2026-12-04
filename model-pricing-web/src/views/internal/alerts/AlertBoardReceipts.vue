<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import { alertBoardApi, type AlertReceipt } from '../../../api/alertBoard';
import type { AlertPage } from '../../../domain/alertBoard';

const emit = defineEmits<{ detail: [id: string] }>();
const filters = reactive({ source_id: '', source_event_id: '', incident_id: '', outcome: '' });
const rows = ref<AlertPage<AlertReceipt>>();
const cursors = ref(['']);
const loading = ref(false);
const error = ref('');
const names: Record<string, string> = { created: '新建告警', updated: '更新窗口', duplicate: '重复数据', stale: '旧窗 / 旧修订', recovered: '收到恢复' };
let sequence = 0;
let disposed = false;
const time = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' });
async function load() {
  const current = ++sequence;
  loading.value = true; error.value = ''; rows.value = undefined;
  try {
    const result = await alertBoardApi.receipts({ ...filters, source_id: filters.source_id.trim(), source_event_id: filters.source_event_id.trim(), incident_id: filters.incident_id.trim(), cursor: cursors.value.at(-1) || '', size: 20 });
    if (!disposed && current === sequence) rows.value = result;
  } catch (cause) { if (!disposed && current === sequence) error.value = cause instanceof Error ? cause.message : '查询失败，请重试'; }
  finally { if (!disposed && current === sequence) loading.value = false; }
}
function search() { cursors.value = ['']; void load(); }
function reset() { Object.assign(filters, { source_id: '', source_event_id: '', incident_id: '', outcome: '' }); search(); }
function page(next: boolean) {
  if (next && rows.value?.next_cursor) cursors.value.push(rows.value.next_cursor);
  else if (!next && cursors.value.length > 1) cursors.value.pop();
  void load();
}
onMounted(load);
onBeforeUnmount(() => { disposed = true; sequence++; });
</script>

<template>
  <section class="receipt-panel" aria-label="告警接收记录" :aria-busy="loading">
    <h3>告警接收记录</h3>
    <p>仅展示已接收消息的处理摘要；同一消息重送不新增记录，不包含每次重送、鉴权失败或参数校验失败日志。接收时间不等于窗口统计时间。</p>
    <form @submit.prevent="search">
      <label>来源标识<input v-model="filters.source_id" :disabled="loading" /></label>
      <label>消息 ID<input v-model="filters.source_event_id" :disabled="loading" /></label>
      <label>关联告警 ID<input v-model="filters.incident_id" inputmode="numeric" :disabled="loading" /></label>
      <label>处理结果<select v-model="filters.outcome" :disabled="loading"><option value="">全部结果</option><option v-for="(name,value) in names" :key="value" :value="value">{{ name }}</option></select></label>
      <button :disabled="loading" type="submit">查询</button><button :disabled="loading" type="button" @click="reset">重置</button><button :disabled="loading" type="button" @click="load">刷新</button>
    </form>
    <p v-if="loading" role="status">正在读取接收记录…</p>
    <p v-if="error" role="alert">{{ error }} <button @click="load">重试</button></p>
    <template v-if="rows">
      <div class="receipt-table"><table><thead><tr><th>接收时间</th><th>来源</th><th>消息 ID</th><th>处理结果</th><th>关联告警</th><th>窗口记录 ID</th></tr></thead><tbody><tr v-for="item in rows.items" :key="JSON.stringify([item.source_id,item.source_event_id])"><td>{{ time(item.received_at) }}</td><td>{{ item.source_id }}</td><td>{{ item.source_event_id }}</td><td>{{ names[item.outcome] || item.outcome }}</td><td><button v-if="item.incident_id" @click="emit('detail',item.incident_id)">查看告警 {{ item.incident_id }}</button><span v-else>未关联</span></td><td>{{ item.observation_id || '—' }}</td></tr></tbody></table></div>
      <p v-if="!rows.items.length">暂无符合条件的接收记录</p>
      <div class="receipt-pages">共 {{ rows.total }} 条 <button :disabled="loading || cursors.length === 1" @click="page(false)">上一页</button><button :disabled="loading || !rows.next_cursor" @click="page(true)">下一页</button></div>
    </template>
  </section>
</template>

<style scoped>
.receipt-panel{padding:16px;background:#fff;border:1px solid #e7ecf2;border-radius:8px;margin:12px 0;font-size:12px}h3{margin:0 0 8px;font-size:14px}p{color:#667085}form{display:flex;flex-wrap:wrap;gap:10px;align-items:end}label{display:flex;flex-direction:column;gap:4px}input,select,button{font:inherit;color:inherit;background:#fff;border:1px solid #e7ecf2;border-radius:5px;padding:7px}button{cursor:pointer}button:disabled{opacity:.5;cursor:default}.receipt-table{overflow:auto}table{width:100%;border-collapse:collapse;text-align:left;margin-top:12px}td,th{padding:8px;border-bottom:1px solid #e7ecf2;overflow-wrap:anywhere}.receipt-pages{display:flex;justify-content:end;align-items:center;gap:8px;margin-top:10px}[role=alert]{color:#b42318}
</style>
