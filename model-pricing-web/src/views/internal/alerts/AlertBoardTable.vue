<script setup lang="ts">
import type { AlertPage, AlertWindow, BoardAlert, AlertKind } from '../../../domain/alertBoard';
import { alertModelLabel, errorRate, stateNames } from '../../../domain/alertBoard';

defineProps<{
  rows: BoardAlert[]; kind: AlertKind; sort: string; ascending: boolean; busy: string;
  expanded: Set<string>; histories: Record<string, { page?: AlertPage<AlertWindow>; loading: boolean; error: string }>;
}>();
const emit = defineEmits<{
  expand: [row: BoardAlert]; history: [row: BoardAlert, next: boolean]; detail: [row: BoardAlert];
  action: [row: BoardAlert, status: string]; sort: [field: string];
}>();
const time = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' });
const number = (value: number | null) => value === null ? '—' : value.toLocaleString('zh-CN', { maximumFractionDigits: 1 });
const rate = (window: AlertWindow) => { const value = errorRate(window); return value === null ? '—' : value.toFixed(1) + '%'; };
function duration(row: BoardAlert) {
  const seconds = Math.max(0, Math.floor((Date.parse(row.latest.observed_at) - Date.parse(row.first_triggered_at)) / 1000));
  return `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
}
function statusChange(event: Event, row: BoardAlert) {
  const element = event.target as HTMLSelectElement;
  emit('action', row, element.value);
  element.value = row.status;
}
</script>

<template>
  <div class="table-scroll">
    <table :class="{ 'surge-table': kind === 'CUSTOMER_SURGE' }">
      <thead>
        <tr>
          <th aria-label="展开历史"></th><th>等级</th>
          <th v-if="kind === 'CUSTOMER_SURGE'">用户 / UID</th>
          <th>平台</th><th>渠道</th><th>模型</th>
          <th v-if="kind === 'CHANNEL_ERROR'">错误类型</th><th>统计窗口</th>
          <template v-if="kind === 'CHANNEL_ERROR'">
            <th v-for="column in [{key:'total',label:'总请求'},{key:'errors',label:'错误数'},{key:'rate',label:'错误率'}]" :key="column.key" :aria-sort="sort === column.key ? ascending ? 'ascending' : 'descending' : 'none'">
              <button class="sort-button" @click="emit('sort', column.key)">{{ column.label }} {{ sort === column.key ? ascending ? '↑' : '↓' : '↕' }}</button>
            </th>
            <th>受影响用户</th>
          </template>
          <template v-else>
            <th v-for="field in ['rpm','tpm']" :key="field"><button class="sort-button" @click="emit('sort', field)">窗口 {{ field.toUpperCase() }} {{ sort === field ? ascending ? '↑' : '↓' : '↕' }}</button></th>
          </template>
          <th>责任人</th>
          <template v-if="kind === 'CHANNEL_ERROR'"><th>错误预览</th><th>上游请求 ID</th></template>
          <th>{{ kind === 'CHANNEL_ERROR' ? '首次触发' : '上量起始' }}</th><th>最近统计时间</th><th v-if="kind === 'CHANNEL_ERROR'">持续时间</th><th>积压</th><th class="status-column">处理状态</th>
        </tr>
      </thead>
      <tbody>
        <template v-for="row in rows" :key="row.id">
          <tr class="alert-row" :data-alert-id="row.id" @click="emit('detail', row)">
            <td class="expand-cell"><button :aria-label="`${expanded.has(row.id) ? '收起' : '展开'} ${row.id} 历史`" :aria-expanded="expanded.has(row.id)" @click.stop="emit('expand', row)">{{ expanded.has(row.id) ? '▾' : '▸' }}</button></td>
            <td><span class="lamp" :class="row.status === 'RESOLVED' ? 'lamp-resolved' : row.severity === 'HIGH' ? 'lamp-high' : 'lamp-low'"></span><span class="severity-text">{{ row.severity === 'HIGH' ? '高' : '低' }}</span><span v-if="row.status === 'RESOLVED'" class="resolved-label">已办结</span></td>
            <td v-if="kind === 'CUSTOMER_SURGE'"><b>{{ row.users.join('、') }}</b><small class="uid">ID {{ row.uid || '—' }}</small></td>
            <td>{{ row.platform }}</td><td>{{ row.channel }}</td><td><span class="model">{{ alertModelLabel(row) }}</span></td>
            <td v-if="kind === 'CHANNEL_ERROR'"><span class="tag">{{ row.error_type }}</span></td><td>最近 {{ row.window_seconds / 60 }} 分钟</td>
            <template v-if="kind === 'CHANNEL_ERROR'">
              <td class="num">{{ number(row.latest.total) }}</td><td class="num errors">{{ number(row.latest.errors) }}</td>
              <td><div class="rate" :class="row.severity.toLowerCase()"><b>{{ rate(row.latest) }}</b><span class="rate-track"><i :style="{width: `${Math.min(100, errorRate(row.latest) || 0)}%`}"></i></span></div><small>阈值 {{ row.error_threshold === null ? '待配置' : row.error_threshold + '%' }}</small></td>
              <td><span v-for="user in row.users" :key="user" class="uname">{{ user }}</span></td>
            </template>
            <template v-else>
              <td><b class="num">{{ number(row.latest.rpm) }}</b><small>阈值 {{ number(row.rpm_threshold) }}</small></td>
              <td><b class="num">{{ number(row.latest.tpm) }}</b><small>{{ row.tpm_threshold === null ? '阈值待配置' : '阈值 ' + number(row.tpm_threshold) }}</small></td>
            </template>
            <td><span class="owner"><span class="avatar" :style="{background:row.owner_color}">{{ row.owner_name.slice(0,1) }}</span>{{ row.owner_name }}</span></td>
            <template v-if="kind === 'CHANNEL_ERROR'"><td><span class="preview" :title="row.latest.preview">{{ row.latest.preview || '—' }}</span></td><td class="request-id">{{ row.latest.request_id || '—' }}</td></template>
            <td class="date">{{ time(row.first_triggered_at) }}</td><td class="date">{{ time(row.latest.observed_at) }}</td><td v-if="kind === 'CHANNEL_ERROR'">{{ duration(row) }}</td><td>{{ row.pending_count }} 条</td>
            <td class="status-column" @click.stop>
              <select :aria-label="`${row.id} 处理状态`" :value="row.status" :class="'state-' + row.status.toLowerCase()" :disabled="busy === row.id" @change="statusChange($event, row)">
                <option v-for="(label,state) in stateNames" :key="state" :value="state">{{ label }}</option>
              </select>
            </td>
          </tr>
          <tr v-if="expanded.has(row.id)" class="history-row">
            <td :colspan="kind === 'CHANNEL_ERROR' ? 19 : 14">
              <div class="history-content" aria-live="polite">
                <b>窗口历史</b><span class="history-caption">最新窗口已在主行展示</span>
                <p v-if="histories[row.id]?.loading">正在读取历史…</p>
                <p v-else-if="histories[row.id]?.error" role="alert">{{ histories[row.id].error }} <button @click="emit('history', row, false)">重试</button></p>
                <template v-else>
                  <table class="history-table"><thead><tr><th>统计时间</th><template v-if="kind === 'CHANNEL_ERROR'"><th>总请求</th><th>错误数</th><th>错误率</th><th>上游请求 ID</th></template><template v-else><th>窗口 RPM</th><th>窗口 TPM</th></template></tr></thead><tbody><tr v-for="window in histories[row.id]?.page?.items || []" :key="window.id"><td>{{ time(window.observed_at) }}</td><template v-if="kind === 'CHANNEL_ERROR'"><td>{{ number(window.total) }}</td><td>{{ number(window.errors) }}</td><td>{{ rate(window) }}</td><td>{{ window.request_id || '—' }}</td></template><template v-else><td>{{ number(window.rpm) }}</td><td>{{ number(window.tpm) }}</td></template></tr></tbody></table>
                  <p v-if="!histories[row.id]?.page?.items.length">暂无更早的窗口记录</p>
                  <button v-if="histories[row.id]?.page?.next_cursor" class="history-more" @click="emit('history', row, true)">加载更多历史</button>
                </template>
              </div>
            </td>
          </tr>
        </template>
        <tr v-if="!rows.length"><td :colspan="kind === 'CHANNEL_ERROR' ? 19 : 14" class="empty">没有符合筛选条件的告警</td></tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.lamp-resolved {
  background: #039855;
  box-shadow: 0 0 0 4px #0398551c;
}
.resolved-label {
  display: block;
  width: fit-content;
  margin-top: 6px;
  padding: 2px 6px;
  border-radius: 4px;
  color: #027a48;
  background: #ecfdf3;
  font-size: 10px;
}
.status-column {
  position: sticky;
  right: 0;
  min-width: 112px;
  background: var(--app-surface, #fff);
  box-shadow: -4px 0 8px #10182808;
  z-index: 1;
}
th.status-column {
  background: var(--app-surface-muted, #f8fafc);
  z-index: 3;
}
.table-scroll{overflow-x:auto}table{border-collapse:collapse;width:100%;min-width:2050px;font-size:12px;color:var(--app-text-primary,#1e293b)}table.surge-table{min-width:1680px}th{background:var(--app-surface-muted,#f8fafc);padding:12px;text-align:left;font-size:11px;color:var(--app-text-muted,#64748b);white-space:nowrap}td{padding:12px;border-bottom:1px solid var(--app-border,#e7ecf2);white-space:nowrap;vertical-align:middle}.alert-row{cursor:pointer}.alert-row:hover{background:var(--app-surface-muted,#f7f9fc)}button{cursor:pointer;font-family:inherit}.sort-button,.expand-cell button{border:0;background:transparent;color:inherit;padding:0;font:inherit}.expand-cell button{font-size:18px;padding:4px 8px}.lamp{display:inline-block;width:11px;height:11px;border-radius:50%;margin-right:9px}.lamp-high{background:#d92d20;box-shadow:0 0 0 4px #d92d201c}.lamp-low{background:#1570ef;box-shadow:0 0 0 4px #1570ef1c}.severity-text{font-size:11px}.model{font:11px Consolas,monospace;background:var(--app-surface-muted,#f1f5f9);border:1px solid var(--app-border,#e8edf3);padding:4px 7px;border-radius:5px}.tag,.uname{display:inline-block;padding:2px 7px;border:1px solid var(--app-border,#e7ecf2);border-radius:5px;font-size:11px;margin:2px}.num{font-variant-numeric:tabular-nums;font-weight:600}.errors,.high{color:#d92d20}.low{color:#1570ef}.rate{display:flex;align-items:center;gap:8px}.rate-track{width:38px;height:5px;background:#eef0f5;border-radius:4px;overflow:hidden}.rate-track i{display:block;height:100%;background:currentColor}small{display:block;color:var(--app-text-muted,#94a3b8);font-size:10px;margin-top:3px}.owner{display:flex;align-items:center;gap:7px}.avatar{display:grid;place-items:center;width:24px;height:24px;border-radius:50%;color:#fff;font-size:10px}.preview{display:block;max-width:230px;overflow:hidden;text-overflow:ellipsis;font:11px Consolas,monospace;color:var(--app-text-muted,#64748b)}.request-id{font:10px Consolas,monospace}.date{max-width:130px;white-space:normal;font-variant-numeric:tabular-nums;font-size:11px}select{border:1px solid var(--app-border,#e7ecf2);border-radius:6px;padding:5px 7px;font:11px inherit;cursor:pointer}.state-open{background:#f2f4f7;color:#475467}.state-handling{background:#eff8ff;color:#1570ef}.state-resolved{background:#ecfdf3;color:#039855}select:disabled{opacity:1;cursor:default}.history-row>td{padding:0;background:var(--app-surface-muted,#f8fafc)}.history-content{padding:18px 28px;max-width:1100px;white-space:normal}.history-caption{margin-left:14px;color:var(--app-text-muted,#64748b);font-size:11px}.history-table{min-width:0;margin-top:12px;font-size:11px}.history-table th,.history-table td{padding:8px 12px}.history-more{padding:7px 12px;margin-top:12px;background:var(--app-surface,#fff);border:1px solid var(--app-border,#ddd);border-radius:6px}.empty{text-align:center;padding:35px;color:var(--app-text-muted,#94a3b8)}
</style>
