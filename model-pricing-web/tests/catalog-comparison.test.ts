import assert from "node:assert/strict";
import test from "node:test";
import type { ReviewField, CatalogEvent } from "../src/api/agentCatalog.ts";
import { comparisonRows, comparisonValue, comparisonScope, fieldKind, fieldLabel } from "../src/api/catalogComparison.ts";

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

test("separate additions and earlier currencies without offering reference data as a selection", () => {
  assert.deepEqual(comparisonRows(row, "all", []).map(group => group.title), ["官方计费 · CNY", "官方计费 · USD", "API 与访问条件"]);
  assert.deepEqual(comparisonRows(row, "selected", ["usd", "cny"]).flatMap(group => group.fields), [price]);
  assert.deepEqual(comparisonRows(row, "changed", []).flatMap(group => group.fields), [price]);
  assert.deepEqual(comparisonRows(row, "missing", []).flatMap(group => group.fields), [oldPrice, unchanged]);
  assert.deepEqual(comparisonRows(row, "verify", []).flatMap(group => group.fields), [unchanged]);
  assert.equal(fieldLabel(unchanged), "并发上限");
});

test("format billing and capabilities without rewriting raw data or qualifiers", () => {
  assert.equal(comparisonScope("标准 API 计费 · 时段 OFF_PEAK · cache_type=HIT · period=OFF_PEAK"), "标准 API 计费 · 空闲时段 · 缓存命中");
  assert.equal(comparisonValue(price, price.candidate), "0.30 CNY / 百万 Token");
  assert.equal(price.candidate.value, "0.30 CNY / 1000000 TOKEN");
  assert.equal(comparisonValue({ ...unchanged, group: "能力" }, { value: "CONDITIONAL · 仅非思考模式" }), "条件支持 · 仅非思考模式");
  assert.equal(fieldKind({ ...price, kind: undefined, canAdopt: false }), "conflict");
});
