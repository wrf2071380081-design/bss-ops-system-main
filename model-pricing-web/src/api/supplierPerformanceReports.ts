import { apiFileRequest, apiRequest } from "./http";

export interface SupplierPerformanceReport {
  id: string;
  name: string;
  size: number;
  uploader: string;
  uploaded_at: string;
  submission_id: string;
  row_id: string;
  revision: string;
}

export const supplierPerformanceReportsApi = {
  submit(submissionID: string, revision: string, rows: { id: string; files: File[] }[]) {
    const data = new FormData();
    data.append("expected_revision", revision);
    for (const row of rows) {
      for (const file of row.files) data.append("file_" + row.id, file);
    }
    return apiRequest<{ id: string; revision: string; status: string }>({
      method: "POST", url: "/supplier/submissions/" + encodeURIComponent(submissionID) + "/submit-with-reports",
      data, timeout: 180_000, keepServerMessage: true,
    });
  },
  list(path: string, signal?: AbortSignal) {
    return apiRequest<SupplierPerformanceReport[]>({ url: path, signal });
  },
  file(path: string, id: string, signal?: AbortSignal) {
    return apiFileRequest({ url: path + "/" + encodeURIComponent(id), signal, keepServerMessage: true });
  },
};

export function submissionReportPath(portal: "supplier" | "internal", submission: string, row?: string) {
  const path = "/" + portal + "/submissions/" + encodeURIComponent(submission);
  return (row ? path + "/rows/" + encodeURIComponent(row) : path) + "/performance-attachments";
}
