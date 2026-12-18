export const reportExtensions = ".pdf,.docx,.xlsx,.csv,.json,.png,.jpg,.jpeg,.txt,.log,.html";
const extensions = new Set(reportExtensions.split(","));
export const reportMaxSize = 5 * 1024 ** 2;

function extension(name: string) {
  return (/\.[^.]+$/.exec(name)?.[0] || "").toLowerCase();
}

export function reportSelectionError(files: File[], existing: number) {
  if (files.length + existing > 5) return "每个模型最多上传 5 份报告。";
  for (const file of files) {
    if (!extensions.has(extension(file.name)) || new TextEncoder().encode(file.name).length > 255 ||
      /[\\/]/.test(file.name) || [...file.name].some(char => char.charCodeAt(0) < 32 || char.charCodeAt(0) === 127)) {
      return "请选择支持的报告格式，并使用有效文件名。";
    }
    if (file.size > reportMaxSize) return "单份报告不能超过 5 MB。";
  }
  return "";
}

const previewTypes: Record<string, string> = {
  ".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
  ".txt": "text/plain", ".log": "text/plain", ".csv": "text/plain", ".json": "text/plain", ".html": "text/plain",
};

export function canPreviewReport(name: string) {
  return !!previewTypes[extension(name)];
}

export function reportPreviewURL(blob: Blob, name: string) {
  return URL.createObjectURL(blob.slice(0, blob.size, previewTypes[extension(name)]));
}

export function downloadReportFile(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob.slice(0, blob.size, "application/octet-stream"));
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export type StashedReportFiles = Record<string, File[]>;

function reportStashRequest<T>(
  mode: IDBTransactionMode, action: (table: IDBObjectStore) => IDBRequest<T>,
): Promise<T> {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("bss-submission-reports", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("form-snapshots");
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const db = open.result;
      const tx = db.transaction("form-snapshots", mode);
      const request = action(tx.objectStore("form-snapshots"));
      tx.oncomplete = () => { db.close(); resolve(request.result); };
      tx.onabort = () => { db.close(); reject(tx.error); };
      tx.onerror = () => { db.close(); reject(tx.error); };
    };
  });
}

export const reportStash = {
  put(id: string, files: StashedReportFiles) {
    return reportStashRequest("readwrite", store => store.put(files, id));
  },
  get(id: string) {
    return reportStashRequest<StashedReportFiles | undefined>("readonly", store => store.get(id));
  },
  remove(id: string) {
    return reportStashRequest("readwrite", store => store.delete(id));
  },
  async removeRow(id: string, row: string) {
    const files = await this.get(id);
    if (!files || !Object.hasOwn(files, row)) return;
    delete files[row];
    await this.put(id, files);
  },
};
