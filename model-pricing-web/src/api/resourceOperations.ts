import { apiRequest } from "./http";
import { standardModelVersion } from "./standardModels.contract";
import {
  buildResourceAdmission,
  buildResourceConfigBinding,
  validateFormalConfigOptions,
  validateResourceAdmissionReceipt,
  validateResourceConfigBindingReceipt,
  type FormalConfigOption,
  type ResourceAdmissionInput,
} from "./resourceOperations.contract";
import type { ResourceRow } from "./resources.types";
import type { AccessLine } from "./resourceAccessLines";
import { buildApprovedPrice, parseResourceWorkflow, type ApprovedPriceOption } from "./resourceWorkflow.contract";

function accessLineConfigData(resource: ResourceRow, line: AccessLine, groupID?: string) {
  return {
    scope: `${resource.model_name} 生产配置`,
    reason: `登记 ${resource.model_name} 生产配置`,
    external_confirmed: true,
    bind_resource_id: standardModelVersion(resource.id),
    expected_resource_revision: standardModelVersion(resource.revision),
    access_line_id: standardModelVersion(line.id),
    expected_access_line_revision: standardModelVersion(line.revision),
    ...(groupID ? { config_group_id: Number(groupID) } : {}),
  };
}

export const resourceOperationsApi = {
  async refreshEvidence(resource: ResourceRow, reason: string, lifecycle: string) {
    if(!reason.trim())throw new Error('请填写同步原因。');
    const data={expected_revision:standardModelVersion(resource.revision),reason:reason.trim()};
    return apiRequest<{resource_id:string;revision:string;report_id:string;state:string}>({method:'POST',url:`/internal/resources/${encodeURIComponent(standardModelVersion(resource.id))}/refresh-test-evidence`,data,idempotency:{scope:`resource-evidence:${resource.id}`,payload:data,lifecycle}});
  },
  async workflow(resourceID: string, signal?: AbortSignal) {
    return parseResourceWorkflow(await apiRequest<unknown>({url:`/internal/resources/${encodeURIComponent(standardModelVersion(resourceID))}/workflow-actions`,signal}));
  },
  async applyApprovedPrice(resource: ResourceRow, source: ApprovedPriceOption, confirmed: boolean, note: string, reason: string, lifecycle: string) {
    const data=buildApprovedPrice(resource.revision,source,confirmed,note,reason);
    const result=await apiRequest<{resource_id:string;revision:string;coefficient:string;changed:boolean}>({method:'POST',url:`/internal/resources/${encodeURIComponent(standardModelVersion(resource.id))}/apply-approved-price`,data,idempotency:{scope:`approved-price:${resource.id}`,payload:data,lifecycle}});
    if(!result||result.resource_id!==resource.id||typeof result.changed!=='boolean'||result.revision!==(BigInt(data.expected_revision)+(result.changed?1n:0n)).toString()||Number(result.coefficient)!==Number(source.coefficient))throw new Error('改价回执不一致，请刷新资源后查看办理结果。');
    return result;
  },
  /** 该资源所属的准入配置组（同组共用一条正式配置）。 */
  async configGroup(resourceID: string, signal?: AbortSignal): Promise<{ config_group_id?: string; config_group_name?: string; base_url?: string; has_api_key?: boolean }> {
    const id = standardModelVersion(resourceID);
    const result = await apiRequest<unknown>({ url: `/internal/resources/${encodeURIComponent(id)}/config-group`, signal });
    if (!result || typeof result !== "object" || Array.isArray(result)) throw new Error("配置组响应不符合约定。");
    return result as { config_group_id?: string; config_group_name?: string; base_url?: string; has_api_key?: boolean };
  },
  /**
   * 供方准入来源（只读）：接口配置弹窗上段的数据。
   *
   * 依据 22 §64 / 12 §121：内部只展示、不可修改。数据由后端从
   * 「资源 → 最新申报行 → 准入配置组」取，前端不做任何推导。
   */
  async accessConfig(resourceID: string, signal?: AbortSignal): Promise<{ interface_model_id: string; base_url: string; key_set: boolean; protocols: { id: string; path: string }[] }> {
    const result = await apiRequest<{ interface_model_id: string; base_url: string; key_set: boolean; protocols: { id: string; path: string }[] }>({
      url: `/internal/resources/${encodeURIComponent(standardModelVersion(resourceID))}/access-config`,
      signal,
    });
    if (!result || typeof result.interface_model_id !== "string" || typeof result.base_url !== "string" || typeof result.key_set !== "boolean" || !Array.isArray(result.protocols))
      throw new Error("准入配置响应不符合约定。");
    return result;
  },
  /**
   * 复制供方准入 Key 明文。仅该资源的技术办理人可调用（服务端校验）。
   * Key 不进入列表/详情响应，只能通过这个专用接口取一次。
   */
  async accessKey(resourceID: string): Promise<string> {
    const result = await apiRequest<{ api_key: string }>({
      url: `/internal/resources/${encodeURIComponent(standardModelVersion(resourceID))}/access-key`,
      keepServerMessage: true,
    });
    if (!result || typeof result.api_key !== "string" || !result.api_key) throw new Error("准入 Key 暂时无法复制。");
    return result.api_key;
  },
  async formalConfigs(supplierID: string, region: string, signal?: AbortSignal): Promise<FormalConfigOption[]> {
    const result = await apiRequest<unknown>({ url: `/internal/suppliers/${encodeURIComponent(standardModelVersion(supplierID))}/formal-configs`, signal });
    return validateFormalConfigOptions(result, supplierID, region);
  },
  async prepareAccessLine(resource: ResourceRow, line: AccessLine, groupID: string | undefined, lifecycle: string) {
    const supplierID = standardModelVersion(resource.supplier_id);
    const url = `/internal/suppliers/${supplierID}/formal-configs`;
    const data = accessLineConfigData(resource, line, groupID);
    const result = await apiRequest<{ resource_revision: unknown }>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data, lifecycle },
    });
    const config = validateFormalConfigOptions([result], supplierID, resource.region)[0]!;
    const revision = standardModelVersion(result.resource_revision);
    if (revision !== (BigInt(data.expected_resource_revision) + 1n).toString()) {
      throw new Error("配置已提交，请刷新资源核对最新绑定。");
    }
    return { config, revision };
  },
  async registerAccessLine(resource: ResourceRow, line: AccessLine, groupID: string | undefined, completionNote: string, lifecycle: string) {
    const url = `/internal/suppliers/${standardModelVersion(resource.supplier_id)}/formal-configs`;
    const data = { ...accessLineConfigData(resource, line, groupID), admission_completion_note: completionNote };
    const receipt = await apiRequest<unknown>({
      method: "POST", url, data, keepServerMessage: true,
      idempotency: { scope: url, payload: data, lifecycle },
    });
    const boundRevision = (BigInt(data.expected_resource_revision) + 1n).toString();
    return validateResourceAdmissionReceipt(receipt, resource, boundRevision);
  },
  async createFormalConfig(supplierID: string, input: { scope: string; base_url: string; api_key: string; reason: string; region?: string; config_group_id?: string; bind_resource_id?: string; expected_resource_revision?: string }, lifecycle: string): Promise<FormalConfigOption & { resource_revision?: string }> {
    supplierID = standardModelVersion(supplierID);
    const url = `/internal/suppliers/${encodeURIComponent(supplierID)}/formal-configs`;
    const data = { ...input, scope: input.scope.trim(), base_url: input.base_url.trim(), api_key: input.api_key.trim(), reason: input.reason.trim(), external_confirmed: true as const, ...(input.config_group_id ? { config_group_id: Number(input.config_group_id) } : {}) };
    if (!data.region) delete data.region;
    const result = await apiRequest<unknown>({ method: "POST", url, data, idempotency: { scope: `formal-config:create:${supplierID}`, payload: data, lifecycle } });
    const config = validateFormalConfigOptions([result], supplierID, "")[0]!;
    if (!input.bind_resource_id) return config;
    const revision = standardModelVersion((result as { resource_revision?: unknown }).resource_revision);
    if (revision !== (BigInt(standardModelVersion(input.expected_resource_revision)) + 1n).toString()) {
      throw new Error("配置已提交，请刷新资源核对最新绑定。");
    }
    return { ...config, resource_revision: revision };
  },
  async updateFormalConfig(supplierID: string, config: FormalConfigOption, input: { scope: string; base_url: string; api_key: string; reason: string }, lifecycle: string) {
    supplierID = standardModelVersion(supplierID);
    const url = `/internal/suppliers/${encodeURIComponent(supplierID)}/formal-configs/${encodeURIComponent(standardModelVersion(config.id))}`;
    const data = { expected_revision: config.revision, scope: input.scope.trim(), base_url: input.base_url.trim(), ...(input.api_key.trim() ? { api_key: input.api_key.trim() } : {}), reason: input.reason.trim(), external_confirmed: true as const };
    const result = await apiRequest<unknown>({ method: "PUT", url, data, idempotency: { scope: `formal-config:update:${config.id}`, payload: data, lifecycle } });
    return validateFormalConfigOptions([result], supplierID, "")[0]!;
  },
  async disableFormalConfig(supplierID: string, config: FormalConfigOption, reason: string, lifecycle: string) {
    supplierID = standardModelVersion(supplierID);
    const url = `/internal/suppliers/${encodeURIComponent(supplierID)}/formal-configs/${encodeURIComponent(standardModelVersion(config.id))}`;
    const data = { expected_revision: config.revision, reason: reason.trim() };
    const result = await apiRequest<unknown>({ method: "DELETE", url, data, idempotency: { scope: `formal-config:disable:${config.id}`, payload: data, lifecycle } });
    return validateFormalConfigOptions([result], supplierID, "")[0]!;
  },
  async admit(resource: ResourceRow, input: ResourceAdmissionInput, lifecycle: string) {
    const body = buildResourceAdmission(resource, input);
    return validateResourceAdmissionReceipt(await apiRequest<unknown>({
      method: "POST", url: `/internal/resources/${resource.id}/admit`, data: body, keepServerMessage: true,
      idempotency: { scope: `resource-admit:${resource.id}`, payload: body, lifecycle },
    }), resource, body.expected_revision);
  },
  async bindFormalConfig(resource: ResourceRow, config: FormalConfigOption, reason: string, lifecycle: string) {
    const body = buildResourceConfigBinding(resource, config, reason);
    return validateResourceConfigBindingReceipt(await apiRequest<unknown>({
      method: "PUT", url: `/internal/resources/${resource.id}/formal-config`, data: body,
      idempotency: { scope: `resource-formal-config:${resource.id}`, payload: body, lifecycle },
    }), resource, body);
  },
};
