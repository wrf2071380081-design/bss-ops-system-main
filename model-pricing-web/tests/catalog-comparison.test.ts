import assert from "node:assert/strict";
import test from "node:test";
import type { ReviewField, CatalogEvent } from "../src/api/agentCatalog.ts";
import { comparisonRows, comparisonValue, comparisonScope, comparisonPriceScope, fieldKind, fieldLabel } from "../src/api/catalogComparison.ts";

const price: ReviewField = {
  id: "cny", group: "计费", label: "高峰时段 · 缓存命中输入", candidate: { value: "0.30 CNY / 1000000 TOKEN", currency: "CNY" },
  status: "pending", canAdopt: true, kind: "added",
};
const oldPrice: ReviewField = {
  ...price, id: "usd", current: { value: "0.044 USD / 1000000 TOKEN" }, candidate: { value: "本次未取得证据" },
  kind: "missing", canAdopt: false, status: "reference",
};
const unchanged: ReviewField = {
  id: "limit", group: "API", label: "concurrency_limit", current: { value: "500" }, candidate: { value: "500" },
  status: "reference", canAdopt: false, kind: "evidence",
};
const row = { fields: [price], contextFields: [oldPrice, unchanged] } as CatalogEvent;

test("a rejected endpoint keeps the existing value and the rejection reason on one row", () => {
  const kept: ReviewField = {...unchanged, path:"api_access.endpoint", kind:"missing", candidate:{value:"本次未取得证据"},
    current:{value:"/v1/chat"}, reason:"保留原有资料"};
  const rejected: ReviewField = {...kept, id:"missing", current:undefined, candidate:{value:""}, reason:"未找到对应原文"};
  for (const contextFields of [[kept,rejected],[rejected,kept]]) {
    const api = comparisonRows({...row,contextFields},"unavailable",[]).find(g=>g.title.startsWith("API"))!;
    const endpoints=api.fields.filter(f=>f.path==="api_access.endpoint");
    assert.equal(endpoints.length,1);
    assert.equal(endpoints[0]?.current?.value,"/v1/chat");
    assert.equal(endpoints[0]?.reason,rejected.reason);
    assert.equal(endpoints[0]?.canAdopt,false);
  }
});

test("specific rate limits replace the empty generic row and keep separate metrics and evidence", () => {
  const limits = ["rpm", "tpm"].map(key => ({ ...unchanged, id:key, path:"api_access."+key, label:key }));
  const data = { ...row, contextFields: limits };
  const api = comparisonRows(data, "all", []).find(g=>g.title.startsWith("API"))!;
  assert.deepEqual(api.fields.map(fieldLabel), ["API 接口","访问条件","每分钟请求限制","每分钟 Token 限制"]);
  assert.equal(api.obtained,2);
  assert.equal(comparisonRows(data,"unavailable",[]).find(g=>g.title.startsWith("API"))?.fields.length,2);
});

test("separate additions and earlier currencies without offering reference data as a selection", () => {
  assert.deepEqual(comparisonRows(row, "all", []).map(group => group.title), ["基本信息", "输入／输出模态", "容量与规格", "核心能力", "API、限流与访问条件", "发布日期、版本与生命周期", "官方价格与计费条件 · CNY", "官方价格与计费条件 · USD", "原厂官方资料 URL"]);
  assert.deepEqual(comparisonRows(row, "selected", ["usd", "cny"]).flatMap(group => group.fields), [price]);
  assert.deepEqual(comparisonRows(row, "changed", []).flatMap(group => group.fields), [price]);
  assert.deepEqual(comparisonRows(row, "missing", []).flatMap(group => group.fields), [unchanged]);
  assert.deepEqual(comparisonRows({...row,priceOnly:true}, "unavailable", []).flatMap(group => group.fields), [oldPrice]);
  assert.deepEqual(comparisonRows({...row,priceOnly:true}, "all", []).flatMap(group => group.fields), [price, oldPrice]);
  assert.deepEqual(comparisonRows(row, "verify", []).flatMap(group => group.fields), [unchanged]);
  assert.equal(fieldLabel(unchanged), "并发上限");
});

test("a partial capture keeps the shared model fields, evidence and reference-only values distinct", () => {
  const blank = { ...price, id:"blank", path:"capacity.max_input", group:"规格", candidate:{value:"  "}, requiresConfirmation:true };
  const zero = { ...price, id:"zero", path:"api_access.rate_limit", group:"API", candidate:{value:"0"} };
  const warning = { ...price, id:"warn", path:"abilities.reasoning", group:"能力", candidate:{value:"UNSUPPORTED"}, requiresConfirmation:true };
  const extra = { ...unchanged, id:"extra", path:"unknown.test", group:"新分组", label:"附注" };
  const fields = [zero, blank, warning];
  const data = { fields, contextFields:[oldPrice, extra, {...warning, status:"reference"}] } as CatalogEvent;
  const rows = comparisonRows(data,"all",[]).flatMap(g=>g.fields);
  assert.deepEqual(rows.slice(0,18).map(fieldLabel),["厂商","模型类型","官方标准名称","官方 Model ID／版本","输入模态","输出模态","上下文长度","最大输入","最大输出","Thinking","Function Calling","Streaming","API 接口","访问条件","限流","发布日期","状态","退役日期"]);
  assert.equal(rows.filter(r=>r.id==="warn").length,1);
  assert.equal(comparisonRows(data,"all",[]).at(-1)?.title,"其他官方资料");
  assert.equal(fieldKind(blank),"missing");
  assert.equal(comparisonValue(oldPrice,oldPrice.candidate),"—");
  assert.equal(comparisonValue(oldPrice,oldPrice.current),"0.044 USD / 百万 Token");
  assert.equal(comparisonValue(warning, warning.candidate),"不支持");
  assert.equal(comparisonValue(zero,zero.candidate),"0");
  assert.deepEqual(comparisonRows(data,"selected",fields.map(f=>f.id)).flatMap(g=>g.fields.map(f=>f.id)),["warn","zero"]);
  assert.deepEqual(comparisonRows(data,"missing",[]).flatMap(g=>g.fields.map(f=>f.id)),["warn","extra"]);
  assert.ok(comparisonRows(data,"unavailable",[]).flatMap(g=>g.fields).every(f=>fieldKind(f)==="missing"));
  assert.equal(fields.length,3);
});

test("video uses dedicated capacity fields while keeping multiple modalities, URLs and real extra fields", () => {
  const contextFields = ["model_type","input_modalities.TEXT","input_modalities.IMAGE","sources.a","sources.b","capacity.duration","capacity.quality"].map(path=>({
    ...unchanged, id:path, path, label:path, group:"", candidate:{value:path==="model_type"?"VIDEO":path}
  }));
  const groups = comparisonRows({...row,fields:[],contextFields},"all",[]);
  assert.deepEqual(groups[1].fields.map(f=>f.path),["input_modalities.TEXT","input_modalities.IMAGE","output_modalities"]);
  assert.deepEqual(groups[2].fields.map(fieldLabel),["分辨率","时长（秒）","帧率","capacity.quality"]);
  assert.ok(!groups.flatMap(group=>group.fields.map(fieldLabel)).includes("Thinking"));
  assert.deepEqual(groups.at(-1)?.fields.map(f=>f.id),["sources.a","sources.b"]);
});

test("format billing and capabilities without rewriting raw data or qualifiers", () => {
  assert.equal(comparisonScope("标准 API 计费 · 时段 OFF_PEAK · cache_type=HIT · period=OFF_PEAK"), "标准 API 计费 · 空闲时段 · 缓存命中");
  assert.equal(comparisonValue(price, price.candidate), "0.30 CNY / 百万 Token");
  assert.equal(price.candidate.value, "0.30 CNY / 1000000 TOKEN");
  assert.equal(comparisonValue({ ...unchanged, group: "能力" }, { value: "CONDITIONAL · 仅非思考模式" }), "条件支持 · 仅非思考模式");
  assert.equal(fieldKind({ ...price, kind: undefined, canAdopt: false }), "conflict");
});

test("show provider channel and actual inference scope separately from the currency", () => {
  assert.equal(comparisonPriceScope(price, { value:"$1", sourceUrl:"https://developers.openai.com/api/docs/pricing" }),
    "OpenAI API · 部署地域未注明");
  assert.equal(comparisonPriceScope(price, { value:"$2", sourceUrl:"https://platform.claude.com/docs/en/about-claude/pricing.md" }),
    "Claude API · 全球路由");
  assert.equal(comparisonPriceScope(price, { value:"$2.2", sourceUrl:"https://platform.claude.com/docs/en/about-claude/pricing.md",
    scope:"channel=Claude API · region=US-only" }), "Claude API · 仅美国推理");
  assert.equal(comparisonPriceScope(price, { value:"$1.65", sourceUrl:"https://cloud.google.com/model-garden/pricing",
    scope:"channel=Google Cloud / Vertex AI · region=Non-global" }), "Google Cloud / Vertex AI · 区域部署（Non-global）");
});
