<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue';
import type { AlertPage, AlertWindow, BoardAlert, BoardResult } from '../../../domain/alertBoard';
import { alertDuration, alertModelLabel, isChannelClosed } from '../../../domain/alertBoard';
import ChannelAlertGroup from './ChannelAlertGroup.vue';

const props = defineProps<{
  board: BoardResult; demo: boolean; busy: string; expanded: Set<string>; statusFilter?: string;
  histories: Record<string, { page?: AlertPage<AlertWindow>; loading: boolean; error: string }>;
}>();
const emit = defineEmits<{
  expand: [row: BoardAlert]; history: [row: BoardAlert, next: boolean]; detail: [row: BoardAlert];
  action: [row: BoardAlert, status: string]; recover: [row: BoardAlert];
  filter: [status: string];
}>();
const tab = ref('high');
const state = computed(() => props.statusFilter || '');
const now = ref(Date.now());
const timer = setInterval(() => { now.value = Date.now(); }, 1000);
onBeforeUnmount(() => clearInterval(timer));
const rows = computed(() => [...props.board.pinned.items,...props.board.others.items,...props.board.resolved.items]);
const high = computed(() => rows.value.filter(row => row.severity === 'HIGH' && !isChannelClosed(row)).sort((first,second) => Date.parse(second.first_triggered_at) - Date.parse(first.first_triggered_at)));
const closed = computed(() => rows.value.filter(row => row.severity === 'HIGH' && isChannelClosed(row)));
const low = computed(() => rows.value.filter(row => row.severity !== 'HIGH').sort((first,second) => Number(second.severity === 'MEDIUM') - Number(first.severity === 'MEDIUM')));
const navigation = computed<{key:string;label:string;count?:number}[]>(() => [
  {key:'high',label:'高渠道错误率告警',count:props.board.channel_stats?.active_high ?? high.value.length},
  {key:'low',label:'中 / 低等级告警',count:props.board.channel_stats?.medium_low ?? low.value.length},
  {key:'closed',label:'已闭环',count:props.board.channel_stats?.closed ?? closed.value.length},
  {key:'flow',label:'告警处置闭环流程'},
]);
const partial = computed(() => !props.board.channel_stats && ['pinned','others','resolved'].some(key => { const page = props.board[key as 'pinned']; return page.total > page.items.length; }));
const cards = computed(() => [
  {key:'OPEN',label:'待受理',hint:'待责任人受理',color:'orange',value:props.board.channel_stats?.open ?? high.value.filter(row => row.status === 'OPEN').length},
  {key:'HANDLING',label:'处理中',hint:'已联系供应商',color:'blue',value:props.board.channel_stats?.handling ?? high.value.filter(row => row.status === 'HANDLING').length},
  {key:'RESOLVED',label:'处理完 · 待恢复',hint:'等待恢复通知',color:'green',value:props.board.channel_stats?.waiting_recovery ?? high.value.filter(row => row.status === 'RESOLVED').length},
]);
const visible = computed(() => (tab.value === 'closed' ? closed.value : high.value).filter(row => tab.value === 'closed' || !state.value || row.status === state.value));
const steps = [
  ['通知','红灯报错 → 企微通知；组内≥3 且待受理 → 短信'],
  ['责任人受理','待受理 → 处理中，联系供应商'],
  ['处理完毕','确认供应商已处理 → 处理完'],
  ['恢复','收到恢复通知 → 恢复状态自动置为已恢复'],
  ['双条件闭环','处理完 且 已恢复 → 流程结束'],
];
const date = (value: string) => new Date(value).toLocaleString('zh-CN', { hour12:false, timeZone:'Asia/Shanghai' });
</script>

<template>
  <div class="channel-board">
    <div class="channel-toolbar">
    <nav class="channel-nav" aria-label="渠道告警分类">
      <button v-for="item in navigation" :key="item.key" :class="{active:tab === item.key}" :aria-current="tab === item.key ? 'page' : undefined" @click="tab = item.key"><span>{{ item.label }}</span><small v-if="item.count !== undefined">{{ partial ? '本页 ' : '' }}{{ item.count }}</small></button>
    </nav>
      <div class="channel-filters"><slot name="filters" /></div>
    </div>
    <p v-if="partial" class="integration-note">数量按当前加载页统计；请使用下方分页查看其他记录，不代表全部历史数量。</p>
    <section class="channel-section" :class="{'high-section':tab === 'high' || tab === 'closed'}" :aria-label="tab === 'high' ? '高渠道错误率告警' : tab === 'low' ? '中低等级告警' : tab === 'closed' ? '已闭环告警' : '告警处置闭环流程'">
      <header class="channel-section-head">
        <h2><i :class="{green:tab === 'closed'}"></i>{{ tab === 'high' ? '高渠道错误率告警' : tab === 'low' ? '中 / 低等级告警' : tab === 'closed' ? '已闭环告警' : '告警处置闭环流程' }}<span>{{ tab === 'high' ? '红色 · 页面顶端悬挂 · 触发告警处置闭环流程' : tab === 'low' ? '橙色 · 蓝色 · 页面中间/下方悬挂 · 不触发处置闭环流程' : tab === 'closed' ? '处理状态 = 处理完 且 恢复状态 = 已恢复' : '' }}</span></h2>
        <b v-if="tab === 'low' || tab === 'closed'" class="section-count">{{ tab === 'low' ? (board.channel_stats?.medium_low ?? low.length) + ' 条' : (board.channel_stats?.closed ?? closed.length) + ' 组' }}</b>
      </header>
      <div v-if="tab === 'high'" class="channel-kpis"><button v-for="card in cards" :key="card.key" :class="['channel-kpi',card.color,{active:state === card.key}]" :aria-pressed="state === card.key" @click="emit('filter',state === card.key ? '' : card.key)"><span>{{ card.label }}</span><strong>{{ card.value }}</strong><small>{{ card.hint }}</small></button></div>
      <div v-if="tab === 'high' || tab === 'closed'" class="channel-groups">
        <ChannelAlertGroup v-for="row in visible" :key="row.id" :row="row" :demo="demo" :busy="busy" :now="now" :expanded="expanded.has(row.id)" :history="histories[row.id]" @expand="emit('expand',$event)" @history="(row,next) => emit('history',row,next)" @detail="emit('detail',$event)" @action="(row,status) => emit('action',row,status)" @recover="emit('recover',$event)" />
        <p v-if="!visible.length" class="empty">{{ tab === 'closed' ? '暂无已闭环告警' : !demo && board.data_status === 'empty' ? '当前没有告警记录，等待监控数据接入。' : '当前没有符合条件的高等级告警' }}</p>
      </div>
      <div v-else-if="tab === 'low'" class="channel-low-scroll"><table class="channel-low-table"><thead><tr><th>等级</th><th>平台</th><th>渠道</th><th>模型</th><th>错误类型</th><th>统计窗口</th><th>受影响用户</th><th>错误预览</th><th>上游请求 ID</th><th>首次触发</th><th>持续时间</th></tr></thead><tbody><tr v-for="row in low" :key="row.id" :data-alert-id="row.id"><td><span :class="['channel-lamp',row.severity.toLowerCase()]" :title="row.severity === 'MEDIUM' ? '中等级' : '低等级'"></span></td><td>{{ row.platform }}</td><td>{{ row.channel }}</td><td><code class="model">{{ alertModelLabel(row) }}</code></td><td><span class="tag">{{ row.error_type }}</span></td><td>最近 {{ row.window_seconds / 60 }} 分钟</td><td><span v-for="user in row.users" :key="user" class="user-tag">{{ user }}</span></td><td><span class="error-preview" :title="row.latest.preview">{{ row.latest.preview || '—' }}</span></td><td><code class="request-id">{{ row.latest.request_id || '—' }}</code></td><td>{{ date(row.first_triggered_at) }}</td><td>{{ alertDuration(row,now) }}</td></tr><tr v-if="!low.length"><td colspan="11" class="empty">当前没有中 / 低等级告警</td></tr></tbody></table></div>
      <div v-else class="channel-flow"><div class="flow-steps"><template v-for="(step,index) in steps" :key="step[0]"><span v-if="index" class="flow-arrow">→</span><div class="flow-step"><b>{{ index + 1 }}</b><div><strong>{{ step[0] }}</strong><small>{{ step[1] }}</small></div></div></template></div><p class="flow-note">闭环条件：<b>处理状态 = 处理完</b> 且 <b>恢复状态 = 已恢复</b>。恢复状态由系统在收到“高渠道错误率告警恢复通知”后自动更新，无需人工修改。<br />通知规则：<b>红灯报错 → 企业微信通知责任人</b>；<b>组内积压 ≥ 3 且处理状态仍为待受理 → 短信通知责任人</b>。<span v-if="!demo"> 当前展示处置规则，不代表通知已经发送；恢复与通知服务尚未接入。</span></p></div>
    </section>
  </div>
</template>

<style scoped>
.channel-toolbar{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px 16px;border-bottom:1px solid #e8ebf0;margin-bottom:18px}.channel-toolbar .channel-nav{margin:0;border-bottom:0;max-width:100%}.channel-filters{margin-left:auto;max-width:100%;padding:5px 0}
.channel-board{color:#344054;font-size:13px}.channel-nav{display:flex;gap:6px;border-bottom:1px solid #e8ebf0;margin:0 0 18px;overflow-x:auto}.channel-nav button{padding:11px 20px;border:0;border-bottom:2px solid transparent;background:none;color:#667085;font-family:inherit;font-size:13px;font-weight:650;line-height:1.5;cursor:pointer;white-space:nowrap}.channel-nav button.active{color:#1e40af;border-bottom-color:#1e40af}.channel-nav small{font-size:10px;margin-left:6px;background:#f2f4f7;color:#667085;padding:1px 7px;border-radius:10px}.channel-nav .active small{background:#eef2fb;color:#1e40af}.integration-note{font-size:11px;color:#667085;margin:0 20px 12px}.channel-section{border-radius:14px;border:1px solid #e8ebf0;background:#fff;box-shadow:0 1px 2px #1018280a,0 4px 14px #1018280d;margin-bottom:20px;overflow:hidden}.high-section{border-top:3px solid #d0d5dd}.channel-section-head{display:flex;align-items:center;justify-content:space-between;gap:14px;padding:15px 20px;border-bottom:1px solid #e8ebf0;flex-wrap:wrap}.channel-section-head h2{margin:0;font-size:15px;font-weight:750;color:#0f172a;display:flex;align-items:center;gap:10px;flex-wrap:wrap}.channel-section-head i{width:4px;height:18px;border-radius:3px;background:#1e40af}.channel-section-head i.green{background:#039855}.channel-section-head h2 span{font-size:11.5px;color:#667085;font-weight:500}.section-count{font-size:11px;padding:3px 10px;background:#eef2fb;color:#1e40af;border-radius:20px}.channel-kpis{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px;padding:16px 20px 0}.channel-kpi{position:relative;text-align:left;background:#fff;border:1px solid #e8ebf0;border-radius:11px;padding:13px 16px;overflow:hidden;cursor:pointer}.channel-kpi::before{content:'';position:absolute;left:0;top:0;bottom:0;width:3px;background:#dc6803}.channel-kpi.blue::before{background:#1e40af}.channel-kpi.green::before{background:#039855}.channel-kpi span{color:#667085;font-size:11.5px}.channel-kpi strong{display:block;font-size:26px;font-weight:750;margin-top:6px;line-height:1;color:#0f172a}.channel-kpi small{display:block;color:#98a2b3;font-size:10px;margin-top:7px}.channel-kpi.active{outline:2px solid #1e40af;outline-offset:1px}.channel-groups{padding:16px 20px 20px;display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px;align-items:start}.empty{text-align:center;color:#98a2b3;padding:34px 0;grid-column:1/-1}.channel-low-scroll{overflow-x:auto}.channel-low-table{border-collapse:collapse;width:100%;min-width:1500px;text-align:left}.channel-low-table th{background:#f8fafc;color:#667085;font-size:11px;font-weight:700;padding:10px 12px;border-bottom:1px solid #e8ebf0;white-space:nowrap}.channel-low-table td{padding:10px 12px;border-bottom:1px solid #f0f3f7;white-space:nowrap;font-size:11.5px}.channel-low-table tr:hover{background:#f7f9fc}.channel-lamp{display:inline-block;width:14px;height:14px;border-radius:50%;background:#1e40af;box-shadow:0 0 0 3px #1e40af1f}.channel-lamp.medium{background:#dc6803;box-shadow:0 0 0 3px #dc68031f}.model,.tag,.user-tag{padding:3px 7px;background:#f1f5f9;border-radius:5px;font-size:11px}.tag,.user-tag{border:1px solid #e8ebf0;background:#fff}.user-tag{margin-right:3px}.error-preview{display:block;max-width:270px;overflow:hidden;text-overflow:ellipsis;font:10.5px Consolas,monospace;color:#667085}.request-id{font-size:10.5px;color:#1e40af}.channel-flow{padding:16px 20px 20px}.flow-steps{display:flex;gap:8px;flex-wrap:wrap;align-items:center}.flow-step{display:flex;align-items:center;gap:8px;border:1px solid #e8ebf0;border-radius:9px;padding:9px 12px;flex:1;min-width:170px}.flow-step>b{width:22px;height:22px;border-radius:50%;background:#eef2fb;color:#1e40af;display:flex;align-items:center;justify-content:center;flex:none;font-size:11px}.flow-step strong{font-size:11px}.flow-step small{display:block;font-size:10px;color:#98a2b3;margin-top:2px}.flow-arrow{color:#98a2b3}.flow-note{margin:12px 0 0;background:#f2f4f7;border:1px solid #e8ebf0;border-radius:8px;padding:10px 13px;font-size:11px;line-height:1.8}.flow-note b{color:#1e40af}button:focus-visible{outline:2px solid #1e40af;outline-offset:2px}@media(max-width:1180px){.channel-groups{grid-template-columns:1fr}}@media(max-width:520px){.channel-kpis{gap:7px;padding:12px 12px 0}.channel-kpi{padding:12px 10px}.channel-groups{padding:12px}.channel-nav button{padding:10px}.flow-arrow{display:none}}
@media(max-width:1400px){.channel-toolbar .channel-nav button{padding:11px 14px}}
@media(max-width:520px){.channel-toolbar .channel-nav button{padding:10px}}
</style>
