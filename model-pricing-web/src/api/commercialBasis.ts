import { apiRequest } from "./http";

/**
 * 商业基准（01 §54–56，迁移 000102）的读写。
 *
 * 商业基准是**内部确认过的计价依据**，与官方计费（standard_model.price_items）分开存：
 * 官方资料更新不会自动改写基准，只在读取时给出「官方有变动，待核对」的提示。
 * 一期只用于确认与展示，**不参与报价取价**（报价仍是官方价 × 报价系数）。
 */
export interface CommercialBasisItem {
  usage_key: string;
  /** 官方原厂名称（来自官方计费行，只读）。 */
  label: string;
  /** 展示名：人工可改。 */
  display_name: string;
  /** 分类：INPUT / OUTPUT / CACHE / OTHER，人工可改。 */
  category: string;
  currency: string;
  unit_price: string;
  unit_quantity: string;
  unit_code: string;
  condition: string;
  source_url: string;
  /** 改价理由：单价与官方不同时必填，否则后端 400。 */
  reason?: string;
}

export interface CommercialBasisVersion {
  version_no: number;
  currency: string;
  items: CommercialBasisItem[];
  basis_source: string;
  confirmed_by: string;
  confirmed_at: string;
  /** 被新版替换的时间；空串 = 当前有效。 */
  superseded_at: string;
  official_diff?: { added?: string[]; removed?: string[]; repriced?: Array<{ usage_key: string; from: string; to: string; reason?: string }> };
}

export interface CommercialBasisDTO {
  standard_model_id: string;
  model_name: string;
  current: CommercialBasisVersion | null;
  history: CommercialBasisVersion[];
  /** 确认之后官方计费变过：只提示，不改基准。 */
  official_changed: boolean;
  official_change_summary: string[];
  official_currency: string;
  official_checked_at: string;
}

const base = "/internal/standard-models";

export const commercialBasisApi = {
  get(modelId: string, signal?: AbortSignal) {
    return apiRequest<CommercialBasisDTO>({
      url: `${base}/${encodeURIComponent(modelId)}/commercial-basis`, method: "GET", signal,
    });
  },
  /** expected_revision 是「当前基准版本号」，首次确认传 "0"。 */
  confirm(modelId: string, body: { items: CommercialBasisItem[]; basis_source: string; expected_revision: string; reason: string }, lifecycle: string) {
    const url = `${base}/${encodeURIComponent(modelId)}/commercial-basis`;
    return apiRequest<CommercialBasisDTO>({
      url, method: "POST", data: body,
      idempotency: { scope: `commercial-basis:${modelId}`, payload: body, lifecycle },
    });
  },
};
