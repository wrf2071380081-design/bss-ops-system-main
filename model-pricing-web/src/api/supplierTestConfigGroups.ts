import { apiRequest } from "./http";

const base = "/supplier/test-config-groups";

/**
 * 供应商准入测试**配置组**（000052，原型对齐）。
 *
 * 原型申报页是卡片式多组：每组一套 URL/Key，模型表格里每行挂一组，
 * 提交门槛是「每组至少一个连通成功 + 整批至少一次有效压测」。
 *
 * Key 只进不出：服务端只回 has_api_key，前端永远拿不到明文；
 * 编辑卡片时不回显 Key，提交时**不传 api_key 表示保持不变**（传空串才是清空）。
 */
/**
 * 配置组上的一条接口协议选择（000087 / 任务 23）。
 *
 * `path` 省略表示「用平台目录里的默认路径」——不要在前端硬填默认值，
 * 平台改了默认路径我们填过的那份就会和它对不上。
 */
export interface SupplierTestProtocolDTO {
  id: string;
  path?: string;
}

export interface SupplierTestConfigGroupDTO {
  id: string;
  name: string;
  base_url: string;
  has_api_key: boolean;
  enabled: boolean;
  sort_order: number;
  updated_at?: string;
  /** 空数组 = 未选择协议（发单时走平台默认探测），**不等于全选**。 */
  protocols: SupplierTestProtocolDTO[];
}

export interface SupplierTestConfigGroupInput {
  name: string;
  base_url: string;
  /** 不传 = 不设/不改；传空串 = 清空；传值 = 覆盖。 */
  api_key?: string;
  /** 不传 = 不改；传 [] = 清空（回到平台默认）；传值 = 覆盖。 */
  protocols?: SupplierTestProtocolDTO[];
}

/** 协议目录里的一条（来自平台 protocolprobe 目录，平台不可达时是内置兜底）。 */
export interface SupplierTestProtocolOptionDTO {
  id: string;
  name: string;
  kind: string;
  path: string;
  /** PLATFORM = 平台实时返回；BUILTIN = 内置兜底 */
  source: string;
}

export interface SupplierTestProtocolCatalogDTO {
  items: SupplierTestProtocolOptionDTO[];
  /** true = 平台不可达，当前清单是内置兜底，可能不是最新 */
  stale: boolean;
}

const assertGroup = (value: unknown): SupplierTestConfigGroupDTO => {
  const group = value as SupplierTestConfigGroupDTO | null;
  if (!group || typeof group.id !== "string" || typeof group.name !== "string" ||
      typeof group.base_url !== "string" || typeof group.has_api_key !== "boolean" ||
      typeof group.enabled !== "boolean") {
    throw new Error("配置组响应不符合约定，请重新加载。");
  }
  // protocols 兼容缺省（老响应/老服务）：缺了当空数组，不要把整页判成坏数据。
  const protocols = Array.isArray(group.protocols) ? group.protocols : [];
  return {
    ...group,
    protocols: protocols.filter(item => item && typeof item.id === "string"),
  };
};

export const supplierTestConfigGroupsApi = {
  async list(signal?: AbortSignal) {
    const result = await apiRequest<{ list: SupplierTestConfigGroupDTO[] }>({ url: base, signal });
    const list = Array.isArray(result?.list) ? result.list : [];
    return list.map(assertGroup).sort((a, b) => a.sort_order - b.sort_order || Number(a.id) - Number(b.id));
  },

  async create(input: SupplierTestConfigGroupInput, lifecycle: string) {
    return assertGroup(await apiRequest<SupplierTestConfigGroupDTO>({
      method: "POST", url: base, data: input,
      idempotency: { scope: `${base}:create`, payload: input, lifecycle },
    }));
  },

  /** 局部更新：只传要改的字段；`api_key` 不传＝保留已保存的 Key。 */
  async update(id: string, input: Partial<SupplierTestConfigGroupInput> & { enabled?: boolean }, lifecycle: string) {
    return assertGroup(await apiRequest<SupplierTestConfigGroupDTO>({
      method: "PATCH", url: `${base}/${id}`, data: input,
      idempotency: { scope: `${base}:update:${id}`, payload: input, lifecycle },
    }));
  },

  /**
   * 接口协议目录（任务 23 §3.2）。
   *
   * 平台不可达时后端会降级返回内置 12 项 + stale=true（HTTP 仍是 200），
   * 所以这里正常 resolve；只有真正的 4xx/5xx 才会抛错。
   */
  async protocols(signal?: AbortSignal): Promise<SupplierTestProtocolCatalogDTO> {
    const result = await apiRequest<SupplierTestProtocolCatalogDTO>({
      url: `${base}/protocols`, signal,
    });
    const items = Array.isArray(result?.items) ? result.items : [];
    return {
      stale: result?.stale === true,
      items: items.filter(item => item && typeof item.id === "string")
        .map(item => ({
          id: item.id,
          name: typeof item.name === "string" ? item.name : item.id,
          kind: typeof item.kind === "string" ? item.kind : "",
          path: typeof item.path === "string" ? item.path : "",
          source: typeof item.source === "string" ? item.source : "",
        })),
    };
  },

  async disable(id: string, lifecycle: string) {
    return assertGroup(await apiRequest<SupplierTestConfigGroupDTO>({
      method: "POST", url: `${base}/${id}/disable`, data: {},
      idempotency: { scope: `${base}:disable:${id}`, payload: {}, lifecycle },
    }));
  },
};
