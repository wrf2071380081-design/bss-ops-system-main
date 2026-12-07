import { apiFileRequest, apiRequest } from './http';
import type { AlertPage, AlertWindow, BoardAlert, BoardQuery, BoardResult } from '../domain/alertBoard';

export const alertBoardApi = {
  receipts: (params: { source_id: string; source_event_id: string; incident_id: string; outcome: string; cursor: string; size: number }) => apiRequest<AlertPage<AlertReceipt>>({ url: '/internal/ops-alert-receipts', params }),
  owners: () => apiRequest<{ list: { staff_id: string; name: string }[]; customers?: { customer_profile_id: string; name: string }[] }>({ url: '/internal/ops-alert-owner-options' }),
  bindings: (params: { platform_id: string; external_user_id?: string; username?: string; cursor: string; size: number }) => apiRequest<AlertPage<OwnerBinding>>({ url: '/internal/ops-owner-bindings', params }),
  saveBinding: (data: OwnerBindingInput) => apiRequest<OwnerBinding>({ url: '/internal/ops-owner-bindings', method: 'POST', data, idempotency: { scope: 'ops-owner-binding', payload: data } }),
  bindingWorkbook: (exporting: boolean, params: { platform_id: string; external_user_id?: string; username?: string }) => apiFileRequest({ url: `/internal/ops-owner-bindings/${exporting ? 'export' : 'template'}`, params: exporting ? params : undefined }),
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
    return { ...row, timeline: timeline.items, timeline_next_cursor: timeline.next_cursor, timeline_total: timeline.total };
  },
  timeline: (id: string, cursor: string) => apiRequest<AlertPage<BoardAlert['timeline'][number]>>({ url: `/internal/ops-alerts/${encodeURIComponent(id)}/timeline`, params: { cursor, size: 50 } }),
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
export interface OwnerBindingInput { platform_id: string; external_user_id?: string; username?: string; ops_staff_id: string; customer_profile_id: string | null; expected_revision: number }
export interface AlertReceipt { source_id: string; source_event_id: string; received_at: string; outcome: string; incident_id: string | null; observation_id: string | null }
export interface OwnerBinding { id: string; platform_id: string; external_user_id: string; username?: string | null; ops_staff_id: string; customer_profile_id: string | null; revision: number; owner_name?: string; customer_name?: string }
export interface BindingImportRow extends OwnerBindingInput { row_no: number; owner_name: string; customer_name: string; action: 'CREATE' | 'UPDATE' | 'UNCHANGED' | ''; errors: string[] }
export interface BindingPreview { rows: BindingImportRow[]; total: number; valid_count: number; error_count: number; create_count: number; update_count: number; unchanged_count: number; applied: boolean }
