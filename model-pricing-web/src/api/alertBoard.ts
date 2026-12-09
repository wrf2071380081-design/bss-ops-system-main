import { apiFileRequest, apiRequest } from './http';
import type { AlertPage, AlertWindow, BoardAlert, BoardQuery, BoardResult } from '../domain/alertBoard';
import { mergeAlertTimeline } from '../domain/alertBoard';

export const alertBoardApi = {
  receipts: (params: { source_id: string; source_event_id: string; incident_id: string; outcome: string; cursor: string; size: number }) => apiRequest<AlertPage<AlertReceipt>>({ url: '/internal/ops-alert-receipts', params }),
  owners: () => apiRequest<{ list: { staff_id: string; name: string }[]; customers?: { customer_profile_id: string; name: string }[]; platforms?: { platform_id: string; platform_name: string }[] }>({ url: '/internal/ops-alert-owner-options' }),
  bindings: (params: OwnerBindingFilters & { cursor: string; size: number }) => apiRequest<AlertPage<OwnerBinding>>({ url: '/internal/ops-owner-bindings', params }),
  saveBinding: (data: OwnerBindingInput) => apiRequest<OwnerBinding>({ url: '/internal/ops-owner-bindings', method: 'POST', data, idempotency: { scope: 'ops-owner-binding', payload: data } }),
  deleteBinding: (id: string) => apiRequest<{ id: string; deleted: true }>({ url: `/internal/ops-owner-bindings/${encodeURIComponent(id)}`, method: 'DELETE', idempotency: { scope: `ops-owner-binding:${id}:delete`, payload: { id } } }),
  bindingWorkbook: (exporting: boolean, params: OwnerBindingFilters) => apiFileRequest({ url: `/internal/ops-owner-bindings/${exporting ? 'export' : 'template'}`, params: exporting ? params : undefined }),
  previewBindings: (file: File) => {
    const data = new FormData();
    data.append('file', file);
    return apiRequest<BindingPreview>({ url: '/internal/ops-owner-bindings/import/preview', method: 'POST', data });
  },
  confirmBindings: (rows: BindingImportRow[]) => {
    const data = { rows };
    return apiRequest<BindingPreview>({ url: '/internal/ops-owner-bindings/import/confirm', method: 'POST', data, idempotency: { scope: 'ops-owner-binding-import', payload: data } });
  },
  reassign: (row: BoardAlert, owner: string, reason: string) => {
    const data = { owner_staff_id: owner, reason, expected_revision: row.workflow_revision };
    return apiRequest<BoardAlert>({ url: `/internal/ops-alerts/${encodeURIComponent(row.id)}/reassign`, method: 'POST', data, idempotency: { scope: `ops-alert:${row.id}:reassign`, payload: data } });
  },
  list: (params: BoardQuery) => apiRequest<BoardResult>({ url: '/internal/alert-board', params }),
  detail: async (id: string) => {
    const path = `/internal/ops-alerts/${encodeURIComponent(id)}`;
    const [row, timeline] = await Promise.all([
      apiRequest<BoardAlert>({ url: path }),
      apiRequest<AlertPage<BoardAlert['timeline'][number]>>({ url: `${path}/timeline`, params: { size: 50 } }),
    ]);
    return { ...row, timeline: timeline.items, timeline_next_cursor: timeline.next_cursor, timeline_total: timeline.total, timeline_refresh_cursor: String(timeline.total) };
  },
  timeline: (id: string, cursor: string) => apiRequest<AlertPage<BoardAlert['timeline'][number]>>({ url: `/internal/ops-alerts/${encodeURIComponent(id)}/timeline`, params: { cursor, size: 50 } }),
  refreshDetail: async (previous: BoardAlert): Promise<BoardAlert> => {
    let offset = Number(previous.timeline_refresh_cursor ?? previous.timeline_total ?? previous.timeline.length);
    const [row, firstPage] = await Promise.all([
      apiRequest<BoardAlert>({ url: `/internal/ops-alerts/${encodeURIComponent(previous.id)}` }),
      alertBoardApi.timeline(previous.id, String(offset)),
    ]);
    let page = firstPage;
    let timeline = mergeAlertTimeline(previous.timeline, page.items);
    while (page.next_cursor) {
      offset = Number(page.next_cursor);
      page = await alertBoardApi.timeline(previous.id, page.next_cursor);
      timeline = mergeAlertTimeline(timeline, page.items);
    }
    return { ...row, timeline, timeline_total: page.total, timeline_next_cursor: previous.timeline_next_cursor, timeline_refresh_cursor: String(offset + page.items.length) };
  },
  history: (id: string, anchor: string, cursor = '') => apiRequest<AlertPage<AlertWindow>>({
    url: `/internal/ops-alerts/${encodeURIComponent(id)}/observations`,
    params: { latest_observation_id: anchor, cursor, size: 5 },
  }),
  action: (row: BoardAlert, action: 'ACCEPT' | 'RESOLVE' | 'RETURN_TO_OPEN') => {
    const data = { action, expected_revision: row.workflow_revision };
    return apiRequest<BoardAlert>({ url: `/internal/ops-alerts/${encodeURIComponent(row.id)}/actions`, method: 'POST', data,
      idempotency: { scope: `ops-alert:${row.id}:${action}`, payload: data } });
  },
};
export interface OwnerBindingFilters { platform_id?: string; external_user_id?: string; username?: string; customer_name?: string; ops_staff_id?: string; customer_tag?: string; q?: string }
export interface OwnerBindingInput { id?: string; platform_id?: string; external_user_id?: string | null; username?: string | null; ops_staff_id?: string | null; customer_name?: string; owner_name?: string; owner_phone?: string; wecom_account?: string; ownership_customer_id?: string; customer_tag?: string; remark?: string; customer_profile_id?: string | null; expected_revision?: number }
export interface AlertReceipt { source_id: string; source_event_id: string; received_at: string; outcome: string; incident_id: string | null; observation_id: string | null }
export interface CustomerResponsible { staff_id: string; name: string; phone?: string; wecom_account?: string }
export interface OwnerBinding extends OwnerBindingInput { id: string; revision: number; customer_responsibles?: CustomerResponsible[] }
export interface BindingImportRow extends OwnerBindingInput { row_no: number; owner_name: string; customer_name: string; action: 'CREATE' | 'UPDATE' | 'UNCHANGED' | ''; errors: string[] }
export interface BindingPreview { rows: BindingImportRow[]; total: number; valid_count: number; error_count: number; create_count: number; update_count: number; unchanged_count: number; applied: boolean }
