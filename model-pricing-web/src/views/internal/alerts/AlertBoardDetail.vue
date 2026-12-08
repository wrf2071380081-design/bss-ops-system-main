<script setup lang="ts">
import { computed } from 'vue';
import { alertDuration, alertModelLabel, isChannelClosed, recoveryName, stateNames, type AlertPage, type AlertWindow, type BoardAlert } from '../../../domain/alertBoard';

const props = defineProps<{ row?: BoardAlert; demo?: boolean; history?: { page?: AlertPage<AlertWindow>; loading: boolean; error: string }; loading: boolean; error: string; refreshError?: string; timelineLoading?: boolean; timelineError?: string }>();
const emit = defineEmits<{ close: []; timelineMore: []; historyMore: []; historyRetry: []; recover: [] }>();
const title = computed(() => {
  if (!props.row) return '告警详情';
  return `${props.row.severity === 'HIGH' ? '[高]' : props.row.severity === 'MEDIUM' ? '[中]' : '[低]'} ${props.row.kind === 'CHANNEL_ERROR' ? '渠道错误率告警 · ' + props.row.id : '客户业务上量预警'}`;
});
const time = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' }).replaceAll('/', '-');
const number = (value: number | null) => value === null ? '—' : value.toLocaleString('zh-CN', { maximumFractionDigits: 1 });
const count = computed(() => props.row?.observation_count ?? (props.history?.page ? props.history.page.total + 1 : null));
const groupKey = computed(() => {
  const row = props.row;
  return row ? [row.severity === 'HIGH' ? '高' : row.severity === 'MEDIUM' ? '中' : '低', row.platform, row.channel, alertModelLabel(row), row.error_type, `最近 ${row.window_seconds / 60} 分钟`, [...row.users].sort().join('|')].join(' / ') : '';
});
function notification(value?: string) {
  if (!value) return '未接入';
  const name = value === 'SENT' ? '已发送' : value === 'FAILED' ? '发送失败' : '待投递';
  return props.demo ? `示例：${name}（未真实投递）` : name;
}
const subtitle = computed(() => {
  const row = props.row;
  if (!row) return '';
  return row.kind === 'CHANNEL_ERROR'
    ? `${row.platform} / ${row.channel} / ${alertModelLabel(row)} · 错误类型：${row.error_type}`
    : `用户 ${row.users.join('、')} (id ${row.uid || '—'}) / ${row.platform} / ${row.channel}`;
});
const overview = computed(() => {
  const row = props.row;
  if (!row) return [];
  const window = `最近 ${row.window_seconds / 60} 分钟`;
  const metric = (value: number | null, threshold: number | null) => `${number(value)}（${threshold === null ? '阈值待配置' : '阈值 ' + number(threshold)}）`;
  if (row.kind === 'CHANNEL_ERROR') {
    return [
      ['归组报错数', count.value === null ? '—' : count.value + ' 条'], ['组持续时间', alertDuration(row)],
      ['平台', row.platform], ['渠道', row.channel], ['模型', alertModelLabel(row)], ['错误类型', row.error_type],
      ['统计窗口', window], ['受影响用户', row.users.join('、')], ['责任人', row.owner_name || '待分派'], ['供应商', row.supplier_name || '待接入'],
      ['处理状态', stateNames[row.status]], ['恢复状态', recoveryName(row) + (row.recovery_status === 'RECOVERED' ? '（系统自动）' : '')],
      ['企微通知', notification(row.wecom_status)], ['短信通知', notification(row.sms_status)], ['闭环状态', isChannelClosed(row) ? '已闭环' : '未闭环'],
    ];
  }
  return [
    ['告警等级', title.value], ['用户', `${row.users.join('、')} (id ${row.uid || '—'})`], ['平台', row.platform], ['渠道', row.channel],
    ['窗口 RPM', metric(row.latest.rpm, row.rpm_threshold)], ['窗口 TPM', metric(row.latest.tpm, row.tpm_threshold)],
    ['主要模型', `${alertModelLabel(row)}：${number(row.latest.rpm)} RPM`], ['统计窗口', window],
    ['上量起始', time(row.first_triggered_at)], ['时间', time(row.latest.observed_at)], ['责任人', row.owner_name], ['处理状态', stateNames[row.status]],
  ];
});
const timeline = computed<{at:string;text:string;pending?:boolean}[]>(() => {
  const row = props.row;
  if (!row) return [];
  if (row.kind === 'CHANNEL_ERROR') return [
    ...row.timeline.map(item => ({ at:time(item.at),text:`${item.actor} · ${item.action}` })),
    ...(row.status === 'OPEN' ? [{at:'待完成',text:'责任人受理，状态更新为「处理中」，联系供应商',pending:true}] : []),
    ...(row.status !== 'RESOLVED' ? [{at:'待完成',text:'内部员工确认处理结束，状态更新为「处理完」',pending:true}] : []),
    ...(row.recovery_status !== 'RECOVERED' ? [{at:'等待系统通知',text:'收到恢复通知后，系统自动更新为「已恢复」',pending:true}] : []),
    ...(!isChannelClosed(row) ? [{at:'待完成',text:'处理完且已恢复，告警处置闭环流程完成',pending:true}] : []),
  ];
  return [
    { at: time(row.first_triggered_at), text: '业务上量起始' },
    { at: time(row.latest.observed_at), text: `窗口统计 · RPM ${number(row.latest.rpm)} / TPM ${number(row.latest.tpm)}` },
    ...row.timeline.filter(item => !item.action.includes('首次触发') && !item.action.includes('窗口统计更新')).map(item => ({ at: time(item.at), text: `${item.actor} · ${item.action}` })),
    { at: '当前', text: `责任人 ${row.owner_name}，当前状态：${stateNames[row.status]}` },
  ];
});
</script>

<template>
  <div :class="['detail-panel', {'channel-detail':row?.kind === 'CHANNEL_ERROR'}]">
    <header class="drawer-head">
      <div><h3>{{ title }}</h3><p v-if="row">{{ subtitle }}</p></div>
      <button class="close" aria-label="关闭告警详情" @click="emit('close')">×</button>
    </header>
    <div class="drawer-content" aria-live="polite">
      <p v-if="loading">正在读取详情…</p>
      <el-alert v-else-if="error" :title="error" type="error" :closable="false" />
      <template v-else-if="row">
        <p class="detail-refresh-note">{{ demo ? '示例预览' : '详情每5秒自动更新' }}；灰色节点为后续步骤提示，不代表已经发生。</p>
        <p v-if="refreshError" role="alert">{{ refreshError }}</p>
        <section class="detail-section">
          <h4>{{ row.kind === 'CHANNEL_ERROR' ? '告警概览' : '预警概览' }}</h4>
          <div class="detail-grid"><div v-for="[label,value] in overview" :key="label" class="detail-item"><div class="detail-label">{{ label }}</div><div class="detail-value">{{ value }}</div></div></div>
        </section>
        <section v-if="row.kind === 'CHANNEL_ERROR'" class="detail-section"><h4>归组依据（七字段完全一致）</h4><div class="keybox"><code>{{ groupKey }}</code><p>组内{{ count === null ? '' : ' ' + count + ' 条' }}报错记录均满足以上字段一致，故并入同一报错组，不单独新建主报错记录。</p></div></section>
        <section class="detail-section"><h4>{{ row.kind === 'CHANNEL_ERROR' ? '处置闭环时间线' : '事件时间线' }}</h4><div class="detail-timeline"><div v-for="(item,index) in timeline" :key="index" :class="['timeline-item',{pending:item.pending}]"><div class="timeline-time">{{ item.at }}</div><div class="timeline-text">{{ item.text }}</div></div></div><p v-if="!timeline.length">暂无时间线记录</p></section>
        <p v-if="timelineError" role="alert">{{ timelineError }}</p>
        <el-button v-if="row.timeline_next_cursor" :loading="timelineLoading" @click="emit('timelineMore')">{{ timelineError ? '重试加载时间线' : '加载更多时间线' }}</el-button>
        <section v-if="row.kind === 'CHANNEL_ERROR'" class="detail-section">
          <h4>报错组明细（不展示处理状态 / 恢复状态）</h4>
          <div class="detail-meta">平台 <b>{{ row.platform }}</b> · 渠道 <b>{{ row.channel }}</b> · 模型 <b>{{ alertModelLabel(row) }}</b> · 错误类型 <b>{{ row.error_type }}</b> · 统计窗口 <b>最近 {{ row.window_seconds / 60 }} 分钟</b></div>
          <div v-for="item in [row.latest,...history?.page?.items || []]" :key="item.id" class="detail-observation"><div><span>错误预览</span><code>{{ item.preview || '—' }}</code></div><div><span>上游请求 ID</span><code>{{ item.request_id || '—' }}</code></div><div><span>首次触发</span><time>{{ time(item.observed_at) }}</time></div></div>
          <p v-if="history?.loading">正在读取明细…</p><p v-if="history?.error" role="alert">{{ history.error }} <button @click="emit('historyRetry')">重试明细</button></p>
          <el-button v-if="history?.page?.next_cursor" :loading="history.loading" @click="emit('historyMore')">加载更多历史</el-button>
        </section>
        <section v-if="demo && row.kind === 'CHANNEL_ERROR' && row.status === 'RESOLVED' && row.recovery_status !== 'RECOVERED'" class="detail-section"><h4>恢复通知</h4><button class="simulate-recovery" @click="emit('recover')">模拟系统收到恢复通知</button><p class="simulation-note">演示用：仅改变本页示例数据，不会发送通知或写入数据库。真实恢复状态由系统接收恢复通知后自动更新。</p></section>
      </template>
    </div>
  </div>
</template>

<style scoped>
.detail-panel{height:100%;display:flex;flex-direction:column;color:var(--app-text-primary,#1e293b);font-size:13px}
.detail-refresh-note{color:#667085;font-size:11px;margin:12px 0 0;line-height:1.6}
.drawer-head{padding:22px 24px;border-bottom:1px solid var(--app-border,#e7ecf2);display:flex;justify-content:space-between;align-items:flex-start;gap:14px;background:var(--app-surface,#fff);flex-shrink:0}
.drawer-head h3{margin:0;font-size:16px;font-weight:700;line-height:1.5}
.drawer-head p{margin:5px 0 0;color:var(--app-text-muted,#64748b);font-size:12px;overflow-wrap:anywhere}
.close{border:0;background:var(--app-surface-muted,#f3f4f6);width:28px;height:28px;border-radius:7px;color:var(--app-text-muted,#64748b);font-size:20px;cursor:pointer;flex-shrink:0}
.close:focus-visible{outline:2px solid #1e40af;outline-offset:2px}
.drawer-content{padding:8px 22px 24px;overflow-y:auto;flex:1;min-height:0}
.detail-section{margin-top:20px}.detail-section h4{font-size:12px;color:var(--app-text-muted,#94a3b8);letter-spacing:.6px;margin:0 0 10px}
.detail-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}
.detail-item{background:var(--app-surface-muted,#f8fafc);border:1px solid var(--app-border,#e7ecf2);border-radius:8px;padding:10px 12px;min-width:0}
.detail-label{color:var(--app-text-muted,#94a3b8);font-size:10.5px}.detail-value{font-weight:600;margin-top:3px;font-size:12.5px;overflow-wrap:anywhere}
pre{background:#1e293b;color:#e2e8f0;border-radius:8px;padding:13px;font:11px/1.6 Consolas,monospace;white-space:pre-wrap;overflow-wrap:anywhere;margin:0}
.detail-timeline{border-left:2px solid var(--app-border,#e7ecf2);margin-left:6px;padding-left:16px}.timeline-item{position:relative;padding-bottom:14px}.timeline-item::before{content:'';position:absolute;left:-23px;top:3px;width:9px;height:9px;border-radius:50%;background:#1e40af;border:2px solid var(--app-surface,#fff);box-shadow:0 0 0 2px #eff6ff}
.timeline-time{font-size:11px;color:var(--app-text-muted,#94a3b8)}.timeline-text{font-size:12px;margin-top:2px;overflow-wrap:anywhere}.detail-actions{margin-top:16px}
.timeline-item.pending .timeline-text{color:#98a2b3}.channel-detail .timeline-item.pending::before{border-color:#98a2b3}
.channel-detail{color:#344054}.channel-detail .drawer-head{padding:20px 22px}.channel-detail .drawer-head p{font-size:11px;color:#667085}.channel-detail .close{background:none;color:#98a2b3;font-size:24px}.channel-detail .drawer-content{padding:0 22px 18px}.channel-detail .detail-section{margin-top:18px;margin-bottom:20px}.channel-detail h4{color:#0f172a;font-size:12px;letter-spacing:0;display:flex;align-items:center;gap:7px}.channel-detail h4:before{content:'';width:3px;height:13px;background:#1e40af;border-radius:2px;flex-shrink:0}.channel-detail .detail-grid{gap:9px}.channel-detail .detail-item{padding:9px 11px;background:#f8fafc;border:1px solid #e8ebf0}.channel-detail .detail-label{font-size:10px;color:#98a2b3}.channel-detail .detail-value{font-size:11.5px;color:#344054}.keybox{background:#f2f4f7;border:1px solid #e8ebf0;border-radius:9px;padding:11px 13px;font-size:11px;line-height:1.8}.keybox code{font-size:10.5px;color:#1e40af;overflow-wrap:anywhere}.keybox p{margin:6px 0 0;color:#667085}.detail-meta{padding:9px 11px;background:#f7f8fa;border:1px solid #e8ebf0;border-radius:7px;font-size:11px;color:#667085;margin-bottom:10px;line-height:1.8}.detail-observation{display:grid;grid-template-columns:1.4fr 1.1fr 82px;gap:12px;padding:8px 10px;border:1px solid #e8ebf0;border-radius:7px;margin-bottom:7px;font-size:11px}.detail-observation>div{min-width:0;display:flex;flex-direction:column;gap:3px}.detail-observation span{color:#98a2b3;font-size:9.5px}.detail-observation code{font-size:10px;overflow-wrap:anywhere;color:#667085}.detail-observation>div:nth-child(2) code{color:#1e40af}.detail-observation time{font-size:10.5px;color:#667085}.simulate-recovery{background:#ecfdf3;border:1px solid #c6ebd6;color:#039855;border-radius:6px;padding:5px 11px;font-size:11px;cursor:pointer}.simulation-note{font-size:10px;color:#98a2b3}.channel-detail .timeline-item::before{background:#fff;border:2px solid #1e40af;box-shadow:none;width:9px;height:9px;left:-22px}.channel-detail .timeline-time{font-size:10.5px}.channel-detail .timeline-text{font-size:11.5px}
@media(max-width:380px){.drawer-head{padding:18px}.drawer-content{padding:8px 14px 20px}.detail-grid{gap:8px}.detail-item{padding:9px}}
</style>
