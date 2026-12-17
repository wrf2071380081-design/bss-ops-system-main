import { resourceOperationsApi } from "./resourceOperations";
import { resourcesApi } from "./resources";
import type { FormalConfigOption } from "./resourceOperations.contract";
import type { ResourceRow } from "./resources.types";

export interface ResourceAccessInput {
  baseURL: string;
  apiKey?: string;
  replaceConfiguration?: boolean;
  lifecycle?: string;
}

export interface ResourceAccessResult {
  config: FormalConfigOption;
  revision: string;
}

export function accessReasonFor(resource: ResourceRow, baseURL: string) {
  const subject = resource.supplier_model_id || resource.model_name;
  return `接口配置登记：${subject} → ${baseURL}`;
}

/** 只允许「未接入过 + 待接入」的资源走这次登记（PENDING_TEST 也属于待接入）。 */
export function canCompleteAccess(resource: ResourceRow): boolean {
  return !resource.ever_admitted && ["PENDING_TEST", "PENDING_ACCESS"].includes(resource.state);
}

export async function completeResourceAccess(
  resource: ResourceRow,
  input: ResourceAccessInput
): Promise<ResourceAccessResult> {
  if (!canCompleteAccess(resource)) throw new Error("只有待接入的资源可以登记接入。");
  const baseURL = input.baseURL.trim();
  const apiKey = (input.apiKey || "").trim();
  if (!baseURL) throw new Error("请填写 Base URL。");
  try {
    const parsed = new URL(baseURL);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") throw new Error("bad scheme");
  } catch {
    throw new Error("请输入有效的 HTTP 或 HTTPS 地址。");
  }

  const reason = accessReasonFor(resource, baseURL);
  const configs = await resourceOperationsApi.formalConfigs(resource.supplier_id, resource.region);
  // 复用只能落在**同一准入配置组**里：不同组即使 Base URL 相同也必须各配一次
  // （2026-11-20 业务确认；之前这里只看 URL，GLM 会直接沿用 ds 组的配置）。
  let groupID = "";
  try { groupID = (await resourceOperationsApi.configGroup(resource.id)).config_group_id || ""; } catch { groupID = ""; }
  // 2026-11-23 业务裁决：**每个模型单独配置**，不再跨资源复用同组配置。
  // 之前按"同组复用"实现，但测试阶段两组用同一 URL+Key，导致永远分不清是该复用还是该新建，
  // 反复修不好。现在只认"这个资源自己已经绑定过的配置"，其余一律要求填写并新建。
  // 只有「同区域」的已绑配置才能复用：历史上有跨区域绑定的脏数据
  // （配置按供应商主体区域建、资源却部署在国内），直接复用会在绑定校验时报
  // 「正式配置与供应商或区域不匹配」。这种情况应当重新建一条属于本资源区域的配置。
  const bound = resource.formal_config_id
    ? configs.find(item => item.id === resource.formal_config_id && item.region === resource.region)
    : undefined;
  let config = bound;
  let revision = resource.revision;
  const replace = input.replaceConfiguration && bound && (baseURL !== bound.base_url || Boolean(apiKey));
  if (input.replaceConfiguration && (!bound || replace)) {
    if (!apiKey) throw new Error(bound ? "修改 Base URL 时请重新填写生产 API Key。" : "请填写生产 API Key。");
    // 一次提交创建并绑定新配置，其他可能共用旧配置的资源保留原绑定。
    const created = await resourceOperationsApi.createFormalConfig(resource.supplier_id, {
      scope: bound?.scope || `${resource.model_name} 生产配置`, base_url: baseURL, api_key: apiKey,
      reason, region: resource.region, config_group_id: bound ? bound.config_group_id || undefined : groupID || undefined,
      bind_resource_id: resource.id, expected_resource_revision: resource.revision,
    }, input.lifecycle ?? crypto.randomUUID());
    config = created;
    revision = created.resource_revision!;
  } else if (!config) {
    if (!apiKey) throw new Error("首次登记该地址需要填写生产 API Key。");
    config = await resourceOperationsApi.createFormalConfig(
      resource.supplier_id,
      { scope: `${resource.model_name} 生产配置`, base_url: baseURL, api_key: apiKey, reason, region: resource.region, config_group_id: groupID || undefined },
      crypto.randomUUID()
    );
  }

  if (revision === resource.revision && (resource.formal_config_id !== config.id || resource.formal_config_revision !== config.revision)) {
    const bound = await resourceOperationsApi.bindFormalConfig(resource, config, reason, crypto.randomUUID());
    revision = bound.resource_revision;
  }

  try {
    const evidence = await resourceOperationsApi.refreshEvidence(
      { ...resource, revision, state: "PENDING_ACCESS" },
      "接入登记时同步申报测试结果",
      crypto.randomUUID()
    );
    revision = evidence.revision;
  } catch {
    // 这个接口历史上有「返回 500 但数据已写成功」的缺陷，别拿旧修订号去撞 409。
    const fresh = await resourcesApi.get(resource.id, resource.region);
    revision = fresh.revision;
  }

  // 只做到「配置完成 + 绑定」为止（资源停在待接入）。
  //
  // 原型把这一步和「登记接入」分成两个动作：接口配置弹窗底部是「完成当前模型技术登记」
  // （把 URL/Key 落成正式配置并绑到资源），资源行「资源操作」里的「登记接入」才是
  // 确认外部已配置、把资源置为已接入。之前这里一步做完两件事，导致资源直接 ADMITTED，
  // 行内永远看不到「登记接入」，与原型不一致。
  return { config, revision };
}
