export type AlertKind = 'CHANNEL_ERROR' | 'CUSTOMER_SURGE';
export type AlertSeverity = 'HIGH' | 'MEDIUM' | 'LOW';
export type AlertState = 'OPEN' | 'HANDLING' | 'RESOLVED';
export interface AlertWindow {
  id: string;
  observed_at: string;
  total: number | null;
  errors: number | null;
  rpm: number | null;
  tpm: number | null;
  request_id: string;
  preview: string;
}
export interface BoardAlert {
  id: string;
  kind: AlertKind;
  severity: AlertSeverity;
  platform: string;
  channel: string;
  model: string;
  models?: string[];
  error_type: string;
  window_seconds: number;
  users: string[];
  uid: string | null;
  owner_name: string;
  owner_staff_id?: string | null;
  owner_staff_ids?: string[];
  owners?: { staff_id: string; name: string }[];
  assignment_status?: 'AUTO_ASSIGNED' | 'UNASSIGNED' | 'MANUAL';
  assignment_reason?: string;
  customer_links?: { external_user_id: string; customer_profile_id: string | null; customer_name: string; owner_name: string }[];
  owner_color: string;
  supplier_name?: string | null;
  recovery_status?: 'UNKNOWN' | 'UNRECOVERED' | 'RECOVERED' | null;
  recovered_at?: string | null;
  is_closed?: boolean;
  sms_eligible?: boolean;
  observation_count?: number;
  wecom_status?: 'SENT' | 'PENDING' | 'FAILED';
  sms_status?: 'SENT' | 'PENDING' | 'FAILED';
  status: AlertState;
  first_triggered_at: string;
  resolved_at: string | null;
  pending_count: number;
  workflow_revision: number;
  error_threshold: number | null;
  rpm_threshold: number | null;
  tpm_threshold: number | null;
  latest: AlertWindow;
  timeline: { id?: string; at: string; actor: string; action: string }[];
  timeline_next_cursor?: string | null;
  timeline_total?: number;
  timeline_refresh_cursor?: string;
}
export interface AlertPage<T> { total: number; items: T[]; next_cursor: string | null }
export function mergeAlertTimeline(...pages: BoardAlert['timeline'][]): BoardAlert['timeline'] {
  const records = new Map<string, BoardAlert['timeline'][number]>();
  const withoutID: BoardAlert['timeline'] = [];
  for (const item of pages.flat()) {
    if (item.id) records.set(item.id, item);
    else withoutID.push(item);
  }
  return [...records.values(), ...withoutID].sort((left, right) => {
    if (left.id && right.id && /^\d+$/.test(left.id) && /^\d+$/.test(right.id)) {
      return BigInt(left.id) < BigInt(right.id) ? -1 : BigInt(left.id) > BigInt(right.id) ? 1 : 0;
    }
    return Date.parse(left.at) - Date.parse(right.at);
  });
}
export interface BoardQuery {
  kind: AlertKind; platform: string; severity: string; status: string; q: string;
  sort: string; ascending: boolean; pinned_cursor: string; other_cursor: string; resolved_cursor: string; size: number;
}
export interface BoardResult {
  platform_options?: string[];
  as_of: string;
  source_watermark: string | null;
  data_status: string;
  stats: { high: number; low: number; open: number; handling: number; resolved: number };
  channel_stats?: { active_high: number; medium_low: number; closed: number; open: number; handling: number; waiting_recovery: number };
  pinned: AlertPage<BoardAlert>;
  others: AlertPage<BoardAlert>;
  resolved: AlertPage<BoardAlert>;
}
export const stateNames: Record<AlertState, string> = { OPEN: '待受理', HANDLING: '处理中', RESOLVED: '处理完' };
export function isChannelClosed(row: BoardAlert) { return row.status === 'RESOLVED' && row.recovery_status === 'RECOVERED'; }
export function recoveryName(row: BoardAlert) { return row.recovery_status === 'RECOVERED' ? '已恢复' : row.recovery_status === 'UNRECOVERED' ? '未恢复' : row.recovery_status === 'UNKNOWN' ? '待确认' : '待接入'; }
export function alertDuration(row: BoardAlert, now = Date.now()) {
  const seconds = Math.max(0, Math.floor((now - Date.parse(row.first_triggered_at)) / 1000));
  if (!Number.isFinite(seconds)) return '—';
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor(seconds % 86400 / 3600);
  return `${days ? days + ' 天 ' : ''}${hours ? hours + ' 小时 ' : ''}${Math.floor(seconds % 3600 / 60)} 分 ${seconds % 60} 秒`;
}
export function errorRate(window: AlertWindow) {
  return window.total && window.errors !== null ? window.errors / window.total * 100 : null;
}
export function isPinned(row: BoardAlert) { return row.severity === 'HIGH' && (row.kind === 'CHANNEL_ERROR' ? !isChannelClosed(row) : row.status !== 'RESOLVED'); }
export function alertModels(row: BoardAlert): string[] {
  const models = [...new Set((row.models || []).map(model => model.trim()).filter(Boolean))].sort();
  return models.length ? models : row.model ? [row.model] : [];
}
export function alertModelLabel(row: BoardAlert) { return alertModels(row).join('、') || '—'; }
export function matchesAlert(row: BoardAlert, query: BoardQuery, includeState = true) {
  const haystack = [row.platform, row.channel, row.model, ...alertModels(row), row.error_type, row.owner_name, row.uid, row.latest.request_id, ...row.users].join(' ').toLowerCase();
  return row.kind === query.kind && (!query.platform || row.platform === query.platform)
    && (!query.q || haystack.includes(query.q.trim().toLowerCase()))
    && (!includeState || ((!query.severity || row.severity === query.severity) && (!query.status || row.status === query.status)));
}
export function metricValue(row: BoardAlert, key: string): number | null {
  if (key === 'rate') return errorRate(row.latest);
  if (key === 'total') return row.latest.total;
  if (key === 'errors') return row.latest.errors;
  if (key === 'rpm') return row.latest.rpm;
  if (key === 'tpm') return row.latest.tpm;
  return new Date(row.latest.observed_at).getTime();
}
