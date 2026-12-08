<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { ElMessage } from 'element-plus';
import { useSessionStore } from '../../../stores/session';
import { alertBoardApi } from '../../../api/alertBoard';
import { createAlertBoardPreview } from '../../../mocks/alertBoardPreview';
import type { AlertPage, AlertWindow, BoardAlert, BoardQuery, BoardResult } from '../../../domain/alertBoard';
import { mergeAlertTimeline } from '../../../domain/alertBoard';
import AlertBoardDetail from './AlertBoardDetail.vue';
import AlertBoardOwners from './AlertBoardOwners.vue';
import AlertBoardReceipts from './AlertBoardReceipts.vue';
import ChannelAlertBoard from './ChannelAlertBoard.vue';

const session = useSessionStore();
const preview = createAlertBoardPreview();
const demo = ref(false);
const ownersOpen = ref(false);
const receiptsOpen = ref(false);
const toolsOpen = ref(false);
const clock = ref(Date.now());
const query = reactive<BoardQuery>({ kind: 'CHANNEL_ERROR', platform: '', severity: '', status: '', q: '', sort: '', ascending: false, pinned_cursor: '', other_cursor: '', resolved_cursor: '', size: 20 });
const board = ref<BoardResult>();
const loading = ref(false);
const error = ref('');
const busy = ref('');
const expanded = reactive(new Set<string>());
const histories = reactive<Record<string, { page?: AlertPage<AlertWindow>; loading: boolean; error: string; anchor: string }>>({});
const drawer = ref(false);
const detail = ref<BoardAlert>();
const detailError = ref('');
const detailLoading = ref(false);
const detailRefreshing = ref(false);
const detailRefreshError = ref('');
const timelineLoading = ref(false);
const timelineError = ref('');
const sections = [
  { key: 'pinned', title: '高渠道错误率告警', hint: '高等级未闭环 · 新触发在上', color: '#d92d20' },
  { key: 'others', title: '中低等级告警', hint: '仅悬挂展示，不进入处置流程', color: '#1570ef' },
  { key: 'resolved', title: '已闭环告警', hint: '处理完且系统已恢复', color: '#039855' },
] as const;
type BoardSection = typeof sections[number]['key'];
const cursors = reactive<Record<BoardSection, string[]>>({ pinned: [''], others: [''], resolved: [''] });
let sequence = 0;
let detailSequence = 0;
let searchTimer: ReturnType<typeof setTimeout> | undefined;
let pollTimer: ReturnType<typeof setInterval> | undefined;
let detailPollTimer: ReturnType<typeof setInterval> | undefined;
let clockTimer: ReturnType<typeof setInterval> | undefined;
let disposed = false;
const message = (cause: unknown) => cause instanceof Error ? cause.message : '读取失败，请稍后重试';
const time = (value?: string | null) => value ? new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' }) : '—';
const monitorLabel = computed(() => error.value ? '数据读取失败' : loading.value ? '正在更新' : board.value?.source_watermark ? '自动刷新中' : '等待监控数据');
function resetCursors() {
  query.pinned_cursor = '';
  query.other_cursor = '';
  query.resolved_cursor = '';
  for (const section of sections) cursors[section.key] = [''];
}
async function load() {
  const token = ++sequence;
  loading.value = true;
  error.value = '';
  try {
    const result = await (demo.value ? preview : alertBoardApi).list({ ...query, kind:'CHANNEL_ERROR' });
    if (token !== sequence || disposed) return;
    board.value = result;
    for (const row of [...result.pinned.items, ...result.others.items, ...result.resolved.items]) {
      if (expanded.has(row.id) && histories[row.id]?.anchor !== row.latest.id) void loadHistory(row, false);
    }
  } catch (cause) { if (token === sequence) error.value = message(cause); }
  finally { if (token === sequence) loading.value = false; }
}
async function loadHistory(row: BoardAlert, next: boolean) {
  if (histories[row.id]?.loading && histories[row.id]?.anchor === row.latest.id) return;
  const mode = demo.value;
  if (!histories[row.id] || histories[row.id].anchor !== row.latest.id) histories[row.id] = { loading: false, error: '', anchor: row.latest.id };
  const entry = histories[row.id];
  entry.loading = true; entry.error = ''; entry.anchor = row.latest.id;
  try {
    const page = await (mode ? preview : alertBoardApi).history(row.id, row.latest.id, next ? entry.page?.next_cursor || '' : '');
    if (disposed || demo.value !== mode || histories[row.id] !== entry) return;
    entry.page = next && entry.page ? { ...page, items: [...entry.page.items, ...page.items] } : page;
  } catch (cause) { entry.error = message(cause); }
  finally { entry.loading = false; }
}
function toggleHistory(row: BoardAlert) {
  if (expanded.has(row.id)) expanded.delete(row.id);
  else { expanded.add(row.id); if (!histories[row.id]?.page) void loadHistory(row, false); }
}
async function openDetail(row: BoardAlert | { id: string }) {
  const token = ++detailSequence;
  const mode = demo.value;
  detailRefreshing.value = false; detailRefreshError.value = '';
  timelineLoading.value = false; timelineError.value = '';
  drawer.value = true; detail.value = undefined; detailError.value = ''; detailLoading.value = true;
  if ('kind' in row && row.kind === 'CHANNEL_ERROR') void loadHistory(row, false);
  try { const result = await (mode ? preview : alertBoardApi).detail(row.id); if (!disposed && drawer.value && token === detailSequence && demo.value === mode) { detail.value = result; if (!('kind' in row) && result.kind === 'CHANNEL_ERROR') void loadHistory(result, false); } }
  catch (cause) { if (token === detailSequence) detailError.value = message(cause); }
  finally { if (token === detailSequence) detailLoading.value = false; }
}
async function refreshDetail() {
  const row = detail.value;
  if (disposed || document.hidden || demo.value || !drawer.value || !row || detailLoading.value || detailRefreshing.value || timelineLoading.value || busy.value) return;
  const token = detailSequence;
  detailRefreshing.value = true;
  try {
    const result = await alertBoardApi.refreshDetail(row);
    if (disposed || token !== detailSequence || !drawer.value || detail.value?.id !== row.id || demo.value || busy.value) return;
    detail.value = result;
    detailRefreshError.value = '';
    if (histories[row.id]?.anchor !== result.latest.id) void loadHistory(result, false);
  } catch (cause) {
    if (!disposed && token === detailSequence && drawer.value) detailRefreshError.value = '自动刷新失败，保留上次数据，将自动重试。' + message(cause);
  } finally {
    if (token === detailSequence) detailRefreshing.value = false;
  }
}
async function loadMoreTimeline() {
  const row = detail.value;
  if (!row?.timeline_next_cursor || timelineLoading.value || detailRefreshing.value || demo.value) return;
  const token = detailSequence;
  timelineLoading.value = true; timelineError.value = '';
  try {
    const result = await alertBoardApi.timeline(row.id, row.timeline_next_cursor);
    if (disposed || token !== detailSequence || detail.value?.id !== row.id || !drawer.value) return;
    detail.value = { ...row, timeline: mergeAlertTimeline(row.timeline, result.items), timeline_next_cursor: result.next_cursor, timeline_total: result.total };
  } catch (cause) { if (token === detailSequence) timelineError.value = message(cause); }
  finally { if (token === detailSequence) timelineLoading.value = false; }
}
async function submitAction(row: BoardAlert, action: 'ACCEPT' | 'RESOLVE' | 'RETURN_TO_OPEN') {
  if (busy.value) return;
  busy.value = row.id;
  try {
    const result = demo.value ? await preview.action(row, action, session.user?.name || '当前员工') : await alertBoardApi.action(row, action);
    if (drawer.value && detail.value?.id === row.id) {
      detail.value = result;
      if (!demo.value) void openDetail(result);
    }
    ElMessage.success(demo.value ? '示例状态已更新' : '处理状态已保存');
    resetCursors(); await load();
  } catch (cause) { ElMessage.error(message(cause)); }
  finally { busy.value = ''; }
}
function changeState(row: BoardAlert, state: string) {
  if (state === row.status) return;
  const actions = { OPEN: 'RETURN_TO_OPEN', HANDLING: 'ACCEPT', RESOLVED: 'RESOLVE' } as const;
  if (state in actions) void submitAction(row, actions[state as keyof typeof actions]);
}
async function simulateRecovery(row: BoardAlert) {
  if (!demo.value || row.kind !== 'CHANNEL_ERROR') return;
  const updated = await preview.recover(row.id);
  if (detail.value?.id === row.id) detail.value = updated;
  await load();
}
function resetFilters() { query.q = ''; query.platform = ''; query.severity = ''; query.status = ''; query.sort = ''; query.ascending = false; }
function page(section: BoardSection, next: boolean) {
  const result = board.value?.[section];
  if (next && result?.next_cursor) cursors[section].push(result.next_cursor);
  else if (!next && cursors[section].length > 1) cursors[section].pop();
  query[section === 'pinned' ? 'pinned_cursor' : section === 'others' ? 'other_cursor' : 'resolved_cursor'] = cursors[section].at(-1) || '';
  void load();
}
function clearHistory() { expanded.clear(); for (const id of Object.keys(histories)) delete histories[id]; }
function poll() { if (!document.hidden && !loading.value && !busy.value && sections.every(section => cursors[section.key].length === 1)) void load(); }
function resumeUpdates() { poll(); void refreshDetail(); }
watch(drawer, open => { if (!open) { detailSequence++; detailRefreshing.value = false; timelineLoading.value = false; detailRefreshError.value = ''; } });
watch(() => [query.platform, query.severity, query.status], () => { resetCursors(); void load(); });
watch(() => query.q, () => { clearTimeout(searchTimer); searchTimer = setTimeout(() => { resetCursors(); void load(); }, 250); });
watch(demo, () => { toolsOpen.value = false; sequence++; detailSequence++; board.value = undefined; drawer.value = false; detail.value = undefined; resetCursors(); clearHistory(); void load(); });
onMounted(() => { void load(); pollTimer = setInterval(poll, 30000); detailPollTimer = setInterval(() => { void refreshDetail(); }, 5000); clockTimer = setInterval(() => { clock.value = Date.now(); }, 1000); document.addEventListener('visibilitychange', resumeUpdates); });
onBeforeUnmount(() => { disposed = true; sequence++; detailSequence++; clearTimeout(searchTimer); clearInterval(pollTimer); clearInterval(detailPollTimer); clearInterval(clockTimer); document.removeEventListener('visibilitychange', resumeUpdates); });
</script>

<template>
  <section class="alert-board">
    <header class="board-header">
      <div class="board-brand">
        <div class="board-logo"><img src="/bss-alert-logo.svg" alt="中国东信" /></div>
        <div><h1>渠道错误率告警监控中心</h1><p>渠道错误率告警 · 三级悬挂展示与处置闭环流程</p></div>
      </div>
      <div class="board-meta">
        <span v-if="demo" class="preview-badge" role="status">示例预览 · 不写入数据库</span>
        <span v-else :class="['monitor-status',{active:!error && !!board?.source_watermark,'data-error':!!error}]"><i></i>{{ monitorLabel }}</span>
        <span>刷新周期：30s</span>
        <time>{{ time(new Date(clock).toISOString()) }}</time>
        <el-popover v-model:visible="toolsOpen" trigger="click" placement="bottom-end" :width="320" :teleported="false">
          <template #reference><button class="board-tools-button" aria-label="看板工具" :aria-expanded="toolsOpen">⋯</button></template>
          <section class="board-tools-panel" aria-label="看板工具">
            <h2>看板工具</h2>
            <el-switch v-model="demo" active-text="示例数据" inactive-text="真实接口" :disabled="!!busy" />
            <div class="tool-actions">
              <button v-if="!demo" @click="ownersOpen = !ownersOpen; toolsOpen = false">用户运营归属</button>
              <button v-if="!demo" :aria-expanded="receiptsOpen" @click="receiptsOpen = !receiptsOpen; toolsOpen = false">告警接收记录</button>
            </div>
            <p>{{ demo ? '示例数据仅用于交互预览，不会写入数据库或投递通知。' : '仅处理完且系统已恢复才闭环；真实恢复信号、供应商与通知回执仍需监控侧对接。' }}</p>
            <p v-if="!demo">数据截至 {{ time(board?.source_watermark) }}<br />查询时间 {{ time(board?.as_of) }}</p>
          </section>
        </el-popover>
      </div>
    </header>
    <AlertBoardOwners v-if="ownersOpen && !demo" />
    <AlertBoardReceipts v-if="receiptsOpen && !demo" @detail="id => openDetail({ id })" />
    <div class="board-panel channel-panel" :aria-busy="loading">
      <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon>
<span>{{ board ? '保留上次成功数据，查询时间 ' + time(board.as_of) : '新看板接口尚未就绪时，可切换示例数据进行交互预览。' }}</span>
<el-button text @click="load">重试</el-button>
</el-alert>
      <template v-if="board">
        <ChannelAlertBoard :board="board" :demo="demo" :busy="busy" :expanded="expanded" :histories="histories" :status-filter="query.status" @filter="query.status = $event" @expand="toggleHistory" @history="loadHistory" @detail="openDetail" @action="changeState" @recover="simulateRecovery">
          <template #filters>
            <div class="board-filters">
              <input v-model="query.q" aria-label="搜索告警" placeholder="搜索平台、渠道、模型、用户、请求 ID" />
              <select v-model="query.platform" aria-label="告警平台">
                <option value="">全部平台</option>
                <option v-for="platform in demo ? ['Supertoken', 'Token Mall', 'tokenhub'] : board?.platform_options || []" :key="platform">{{ platform }}</option>
              </select>
              <button @click="resetFilters(); resetCursors(); load()">重置</button>
              <button :disabled="loading" @click="load()">{{ loading ? '更新中…' : '刷新' }}</button>
            </div>
          </template>
        </ChannelAlertBoard>
          <div v-for="section in sections.filter(section => board![section.key].total > query.size || cursors[section.key].length > 1)" :key="section.key" class="board-pagination" :aria-label="section.title + '来源分页'">
            <span>{{ section.title }} · 第 {{ cursors[section.key].length }} 页 · 共 {{ board[section.key].total }} {{ section.key === 'others' ? '条' : '组' }}</span>
            <button :disabled="cursors[section.key].length === 1 || loading" @click="page(section.key,false)">上一页</button>
            <button :disabled="!board[section.key].next_cursor || loading" @click="page(section.key,true)">下一页</button>
          </div>
      </template>
      <div v-else-if="loading" class="board-loading">正在加载告警…</div>
    </div>
    <el-drawer v-model="drawer" class="board-detail-drawer" :with-header="false" size="min(480px, 94vw)">
      <AlertBoardDetail :row="detail" :demo="demo" :history="detail ? histories[detail.id] : undefined" :loading="detailLoading" :error="detailError" :refresh-error="detailRefreshError" :timeline-loading="timelineLoading || detailRefreshing" :timeline-error="timelineError" @timeline-more="loadMoreTimeline" @history-more="detail && loadHistory(detail,true)" @history-retry="detail && loadHistory(detail,false)" @recover="detail && simulateRecovery(detail)" @close="drawer = false">
      </AlertBoardDetail>
    </el-drawer>

  </section>
</template>

<style scoped>
.alert-board{max-width:1720px;margin:0 auto;color:#344054;font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;min-width:0}
.board-header{display:flex;align-items:center;justify-content:space-between;gap:20px;margin-bottom:20px;flex-wrap:wrap}
.board-brand{display:flex;align-items:center;gap:14px;min-width:0}
.board-logo{width:48px;height:48px;box-sizing:border-box;border-radius:12px;background:#fff;border:1px solid #e8ebf0;box-shadow:0 1px 2px #1018280a,0 4px 14px #1018280d;display:flex;align-items:center;justify-content:center;flex:none;padding:5px}
.board-logo img{width:100%;height:100%;object-fit:contain;display:block}
.board-header h1{font-size:21px;margin:0;color:#0f172a;font-weight:750;letter-spacing:.3px;line-height:1.5}
.board-header p{color:#667085;font-size:12px;margin:3px 0 0}
.board-meta{display:flex;align-items:center;gap:18px;color:#667085;font-size:12px;flex-wrap:wrap}
.monitor-status{display:inline-flex;align-items:center;gap:7px;font-weight:650}
.monitor-status i{width:8px;height:8px;border-radius:50%;background:#98a2b3;box-shadow:0 0 0 4px #98a2b31f}
.monitor-status.active{color:#039855}.monitor-status.active i{background:#039855;box-shadow:0 0 0 4px #03985524}
.monitor-status.data-error{color:#d92d20}.monitor-status.data-error i{background:#d92d20}
.preview-badge{display:inline-flex;align-items:center;gap:7px;font-size:11px;color:#93370d;background:#fffaeb;border:1px solid #fedf89;border-radius:20px;padding:3px 9px}
.board-tools-button{display:flex;align-items:center;justify-content:center;width:26px;height:26px;padding:0;border:1px solid transparent;border-radius:6px;background:transparent;color:#667085;font-size:21px;cursor:pointer;line-height:1}
.board-tools-button:hover,.board-tools-button[aria-expanded=true]{background:#eef2fb;color:#1e40af;border-color:#e8ebf0}
.board-tools-panel{color:#344054;font-family:inherit}.board-tools-panel h2{font-size:13px;margin:0 0 10px;color:#0f172a}.board-tools-panel p{font-size:11px;line-height:1.7;color:#667085;margin:10px 0 0}
.tool-actions{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;margin-top:12px}
.tool-actions button{background:#fff;border:1px solid #e8ebf0;border-radius:6px;padding:7px 10px;color:#344054;font-family:inherit;font-size:12px;line-height:1.5;cursor:pointer}
.board-panel{min-width:0}
.board-filters{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.board-filters input,.board-filters select,.board-filters button,.board-pagination button{box-sizing:border-box;border:1px solid #e8ebf0;border-radius:8px;padding:8px 11px;font-family:inherit;font-size:12px;line-height:1.5;color:#344054;background:#fff}
.board-filters input{width:clamp(180px,15vw,265px)}.board-filters button,.board-pagination button{cursor:pointer}
.board-pagination{display:flex;align-items:center;justify-content:flex-end;gap:10px;padding:12px 0;font-size:11px}
.board-loading{padding:40px;text-align:center;color:#98a2b3}
button:disabled{opacity:.5;cursor:default}button:focus-visible,input:focus-visible,select:focus-visible{outline:2px solid #1e40af;outline-offset:2px}
:global(.board-detail-drawer .el-drawer__body){padding:0;overflow:hidden}
@media(max-width:900px){.board-meta{gap:12px}.board-header{gap:14px}.board-filters input{width:100%}}
@media(max-width:520px){.board-header h1{font-size:18px}.board-brand{gap:10px}.board-logo{width:42px;height:42px}.board-header p{font-size:11px}.board-meta{gap:10px;font-size:11px}}
</style>
