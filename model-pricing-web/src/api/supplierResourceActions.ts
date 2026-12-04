import { apiRequest } from "./http";
import { standardModelVersion } from "./standardModels.contract";

/**
 * 供应商资源动作：登记接入（CONFIRM）/ 取消接入（CANCEL）。
 *
 * 对应原型「资源操作」列的两个动作：
 * - 登记接入：已配置但未接入的资源，确认外部已完成配置并登记为已接入
 * - 取消接入：待接入资源作废，不再进入接入
 *
 * 权限与状态由服务端校验（仅原指定技术办理人、流程进行中、未接入过）。
 */
export type SupplierResourceAction = "CONFIRM" | "CANCEL";

export interface SupplierResourceActionItem {
  resource_id: string;
  /** 资源当前 revision，乐观锁；缺省由服务端按最新读。 */
  expected_revision?: string;
  formal_config_id?: string;
  expected_config_revision?: string;
}

export interface SupplierResourceActionResult {
  resource_id: string;
  status: number;
  message?: string;
  receipt?: { resource_id: string; stage: string; revision: string };
}

export const supplierResourceActionsApi = {
  async apply(
    supplierID: string,
    payload: {
      action: SupplierResourceAction;
      items: SupplierResourceActionItem[];
      reason: string;
      external_confirmed?: boolean;
      completion_note?: string;
    },
    lifecycle: string,
  ): Promise<SupplierResourceActionResult[]> {
    // 路由是 /internal/supplier-entities/:id/resource-actions（router_supply.go 注册在 supplierEntities 组）。
    // 之前写成 /internal/suppliers/... → 未匹配 → 404，被前端翻译成
    // 「数据不存在或当前账号不可见」（2026-12-04 登记接入报错）。
    const url = `/internal/supplier-entities/${encodeURIComponent(standardModelVersion(supplierID))}/resource-actions`;
    const data = {
      action: payload.action,
      items: payload.items,
      reason: payload.reason.trim(),
      ...(payload.external_confirmed ? { external_confirmed: true } : {}),
      ...(payload.completion_note ? { completion_note: payload.completion_note.trim() } : {}),
    };
    const body = await apiRequest<{ results?: SupplierResourceActionResult[] }>({
      method: "POST",
      url,
      data,
      keepServerMessage: true,
      idempotency: { scope: url, payload: data, lifecycle },
    });
    // 服务端返回的是 { results: [...] }（resourceBatchHandler），不是裸数组。
    // 之前按数组断言，导致「登记接入」明明成功却报「响应不符合约定」。
    const results = Array.isArray(body) ? body : body?.results;
    if (!Array.isArray(results)) throw new Error("资源动作响应不符合约定，请刷新后重试。");
    return results;
  },
};
