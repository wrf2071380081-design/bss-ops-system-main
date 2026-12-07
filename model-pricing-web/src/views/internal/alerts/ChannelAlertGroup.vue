<script setup lang="ts">
import type { AlertPage, AlertWindow, BoardAlert } from '../../../domain/alertBoard';
import { alertDuration, alertModelLabel, isChannelClosed, recoveryName, stateNames } from '../../../domain/alertBoard';

defineProps<{
  row: BoardAlert; expanded: boolean; demo: boolean; busy: string; now: number;
  history?: { page?: AlertPage<AlertWindow>; loading: boolean; error: string };
}>();
const emit = defineEmits<{
  expand: [row: BoardAlert]; history: [row: BoardAlert, next: boolean]; detail: [row: BoardAlert];
  action: [row: BoardAlert, status: string]; recover: [row: BoardAlert];
}>();
const time = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' }).replaceAll('/', '-');
function change(event: Event, row: BoardAlert) {
  const select = event.target as HTMLSelectElement;
  emit('action', row, select.value);
  select.value = row.status;
}
</script>

<template>
  <article :class="['channel-group', 'state-' + row.status.toLowerCase(), {closed:isChannelClosed(row)}]" :data-alert-id="row.id">
    <div class="group-head">
      <div class="group-meta head-meta">
        <span>受影响用户 <b>{{ row.users.join('、') || '—' }}</b></span>
        <span class="model-collection">模型 <b>{{ alertModelLabel(row) }}</b></span>
        <span>供应商 <b>{{ row.supplier_name || '待接入' }}</b></span>
        <span>责任人 <b>{{ row.owner_name || '待分派' }}</b></span>
      </div>
      <div class="group-side"><span class="duration-pill">持续 {{ alertDuration(row, now) }}</span><span v-if="isChannelClosed(row)" class="closed-pill">已闭环</span></div>
    </div>
    <div class="business-line">
      <label class="business-field"><span>处理状态</span><select :class="['status-select', 'state-' + row.status.toLowerCase()]" :aria-label="row.id + ' 处理状态'" :value="row.status" :disabled="!!busy" @change="change($event,row)"><option v-for="(label,state) in stateNames" :key="state" :value="state">{{ label }}</option></select></label>
      <div class="business-field"><span>恢复状态</span><b :class="{recovered:row.recovery_status === 'RECOVERED'}">{{ recoveryName(row) }}</b></div>
    </div>
    <div class="group-foot">
      <button class="group-toggle" :aria-expanded="expanded" @click="emit('expand',row)">{{ expanded ? '▴ 收起' : '▾ 展开' }}报错组明细{{ row.observation_count !== undefined || history?.page ? '（' + (row.observation_count ?? (history!.page!.total + 1)) + '）' : '' }}</button>
      <button class="group-detail" @click="emit('detail',row)">查看详情</button>
      <button v-if="demo && row.status === 'RESOLVED' && row.recovery_status !== 'RECOVERED'" class="simulate-recovery" @click="emit('recover',row)">模拟系统收到恢复通知</button>
    </div>
    <div v-if="expanded" class="group-items">
      <h4>报错组明细 <span>按【等级-平台-渠道-模型-错误类型-统计窗口-受影响用户】归组 · 明细不展示处理状态与恢复状态</span></h4>
      <div class="group-meta detail-meta"><span>平台 <b>{{ row.platform }}</b></span><span>渠道 <b>{{ row.channel }}</b></span><span>模型 <b>{{ alertModelLabel(row) }}</b></span><span>错误类型 <b>{{ row.error_type }}</b></span><span>统计窗口 <b>最近 {{ row.window_seconds / 60 }} 分钟</b></span></div>
      <div v-for="item in [row.latest,...history?.page?.items || []]" :key="item.id" class="group-observation">
        <div><span>错误预览</span><code :title="item.preview">{{ item.preview || '—' }}</code></div>
        <div><span>上游请求 ID</span><code :title="item.request_id">{{ item.request_id || '—' }}</code></div>
        <div><span>首次触发</span><time>{{ time(item.observed_at) }}</time></div>
      </div>
      <p v-if="history?.loading" role="status">正在读取明细…</p>
      <p v-if="history?.error" role="alert">{{ history.error }} <button @click="emit('history',row,false)">重试明细</button></p>
      <button v-if="history?.page?.next_cursor" :disabled="history.loading" @click="emit('history',row,true)">加载更多历史</button>
    </div>
  </article>
</template>

<style scoped>
.channel-group{border:1px solid #e8ebf0;border-left:3px solid #dc6803;border-radius:11px;background:#fff;overflow:hidden;min-width:0}.channel-group.state-handling{border-left-color:#1e40af}.channel-group.state-resolved{border-left-color:#039855}.group-head{padding:14px 16px;display:flex;align-items:flex-start;justify-content:space-between;gap:16px;flex-wrap:wrap}.group-meta{display:flex;gap:6px 14px;flex-wrap:wrap;color:#667085;font-size:11.5px}.head-meta{font-size:13px;flex:1;min-width:0}.group-meta b{font-weight:650;color:#344054;overflow-wrap:anywhere}.group-side{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.duration-pill,.closed-pill{font-size:11px;font-weight:650;border-radius:20px;background:#f2f4f7;color:#667085;padding:4px 10px}.closed-pill{color:#039855;background:#ecfdf3}.business-line{display:flex;gap:10px;flex-wrap:wrap;padding:0 16px 13px}.business-field{display:flex;align-items:center;gap:7px;background:#f8fafc;border:1px solid #e8ebf0;border-radius:8px;padding:6px 10px;font-size:10.5px;color:#98a2b3}.business-field b{font-size:11.5px;color:#667085;font-weight:600}.business-field b.recovered{color:#039855}.status-select{padding:4px 24px 4px 9px;border:1px solid #e8ebf0;border-radius:6px;font-family:inherit;font-size:11.5px;font-weight:600;line-height:1.5;color:#667085;background:#fff;cursor:pointer}.status-select.state-handling{color:#1e40af}.status-select.state-resolved{color:#039855}.group-foot{display:flex;align-items:center;gap:14px;padding:9px 16px;background:#fbfcfe;border-top:1px solid #e8ebf0;flex-wrap:wrap}.group-foot button{font-family:inherit;cursor:pointer}.group-toggle{border:0;background:none;padding:0;color:#1e40af;font-size:11.5px;font-weight:650}.group-detail{margin-left:auto;background:#fff;border:1px solid #e8ebf0;border-radius:6px;padding:5px 11px;color:#667085;font-size:11px}.simulate-recovery{background:#ecfdf3;border:1px solid #c6ebd6;color:#039855;border-radius:6px;padding:5px 11px;font-size:11px}.group-items{border-top:1px dashed #e8ebf0;background:#fcfdff;padding:12px 16px 14px}.group-items h4{font-size:11px;color:#667085;margin:0 0 9px}.group-items h4 span{font-weight:400;color:#98a2b3}.detail-meta{margin-bottom:10px;padding:9px 11px;background:#f7f8fa;border:1px solid #e8ebf0;border-radius:7px}.group-observation{display:grid;grid-template-columns:1.4fr 1.1fr 110px;gap:12px;padding:8px 10px;border:1px solid #e8ebf0;border-radius:7px;background:#fff;margin-bottom:7px;min-width:0}.group-observation>div{display:flex;flex-direction:column;gap:3px;min-width:0}.group-observation span{font-size:9.5px;color:#98a2b3}.group-observation code{font:10px/1.5 Consolas,monospace;color:#667085;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.group-observation>div:nth-child(2) code{color:#1e40af}.group-observation time{font-size:11px;color:#667085}button:focus-visible,select:focus-visible{outline:2px solid #1e40af;outline-offset:2px}@media(max-width:520px){.group-observation{grid-template-columns:1fr}.group-head{gap:8px}.head-meta{flex-basis:100%}}
</style>
