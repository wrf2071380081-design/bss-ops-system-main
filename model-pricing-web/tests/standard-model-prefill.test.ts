import assert from "node:assert/strict";
import test from "node:test";
import { emptyStandardModel, validateStandardModel } from "../src/api/standardModels.contract.ts";
import { matchesPrefill, mergePrefill, prefillInput, prefillStats } from "../src/api/standardModelPrefill.ts";
import { primaryPriceDimension, modelNotes, applyModelNotes } from "../src/api/standardModelEditor.ts";
import type { StandardPrice } from "../src/api/standardModels.types.ts";

const row: StandardPrice = {
  item_key: "input", label: "输入", task_type: "TEXT_INPUT", amount: "2", currency: "CNY",
  unit_code: "TOKEN", unit_quantity: "1000000", condition: "标准 API 计费", dimensions: {}, source_url: "https://example.org/prices",
};
const candidate = {
  ...emptyStandardModel(), name: "官网名称", model_type: "TEXT", price_items: [row],
  capacity: [{ key: "context_window", disclosure: "DISCLOSED", value: "256000", quote: "256000 tokens" }],
};

test("补全请求必须指定厂商和任一型号线索，空白字段不发送", () => {
  const draft = { ...emptyStandardModel(), company: " 智谱 ", name: "   ", official_id: " " };
  assert.equal(prefillInput(draft, ""), undefined);
  draft.name = " GLM ";
  assert.equal(prefillInput({ ...draft, company: "" }, ""), undefined);
  assert.deepEqual(prefillInput(draft, " "), { company: "智谱", name: "GLM" });
  assert.deepEqual(prefillInput({ ...draft, name: "", official_id: "glm", model_type: "TEXT" }, " https://example.org/ "),
    { company: "智谱", officialId: "glm", modelType: "TEXT", officialUrl: "https://example.org/" });
});

test("厂商及指定 ID 必须一致，单线索仅在终态确认；空 ID、冲突及中间态不回填", () => {
  const model = { ...candidate, company: "智谱", official_id: "glm" };
  const input = { company: model.company, name: model.name, officialId: model.official_id };
  for (const pending of [true, false]) {
    assert.ok(matchesPrefill(input, model, pending));
    assert.equal(matchesPrefill({ ...input, name: undefined }, model, pending), !pending);
    assert.equal(matchesPrefill({ ...input, officialId: undefined }, model, pending), !pending);
    assert.equal(matchesPrefill(input, { ...model, company: "其他" }, pending), false);
    assert.equal(matchesPrefill(input, { ...model, official_id: "glm-v2" }, pending), false);
    assert.equal(matchesPrefill({ ...input, officialId: undefined }, { ...model, official_id: "" }, pending), false);
  }
  assert.equal(matchesPrefill(input, { ...model, name: "其他" }, true), false);
});

test("缺失身份可补全，不以 ID 冒充名称；只统计本轮写入且仍保留的资料和价格", () => {
  const remote = { ...candidate, company: "智谱", official_id: "glm" };
  const draft = { ...emptyStandardModel(), company: remote.company, name: "员工名称", price_items: [{ ...row, item_key: "manual", currency: "USD" }] };
  const first = mergePrefill(draft, remote, new Map());
  assert.equal(first.model.name, "员工名称");
  assert.equal(first.model.official_id, "glm");
  const stats = prefillStats(first.model, first.automatic, first.written);
  assert.equal(stats.filledGroups, 2);
  assert.equal(stats.filledPrices, 1);
  const again = mergePrefill(first.model, remote, first.automatic);
  assert.equal(prefillStats(again.model, again.automatic, again.written).filledPrices, 0);
  assert.equal(prefillStats(again.model, again.automatic, again.written).filledGroups, 0);
  first.model.price_items[1].amount = "123";
  assert.equal(prefillStats(first.model, first.automatic, first.written).filledPrices, 0);
  assert.equal(mergePrefill(emptyStandardModel(), { ...remote, name: "" }, new Map()).model.name, "");
});

test("填入真实价格后去除初始空行，保留手填价格、名称及核验日期", () => {
  const draft = { ...emptyStandardModel(), name: "运营名称", checked_at: "2026-12-01", price_items: [
    { ...row, item_key: "price_1", amount: "", currency: "USD", source_url: "" },
    { ...row, item_key: "price_2", label: "输出", task_type: "TEXT_OUTPUT", amount: "", currency: "USD", source_url: "" },
    { ...row, item_key: "existing", currency: "USD" },
  ] };
  const { model } = mergePrefill(draft, candidate, new Map(), new Set(), undefined, true);
  assert.deepEqual(model.price_items, [draft.price_items[2], row]);
  assert.equal(model.name, "运营名称");
  assert.equal(model.checked_at, draft.checked_at);
  assert.equal(draft.price_items.length, 3);
});

test("同档同价不重复，差异待选择，选用官网价保留原 ID，地域与缓存档位分别添加", () => {
  const draft = { ...emptyStandardModel(), price_items: [{ ...row, amount: "1", item_key: "existing" }] };
  const remote = { ...candidate, price_items: [row, { ...row, item_key: "existing", dimensions: { region: "北京" } },
    { ...row, item_key: "cache", dimensions: { cache_type: "WRITE_1H" } }] };
  const first = mergePrefill(draft, remote, new Map());
  assert.equal(first.suggestions.length, 1);
  assert.equal(first.model.price_items[0].amount, "1");
  assert.equal(first.model.price_items.length, 3);
  assert.equal(new Set(first.model.price_items.map(p => p.item_key)).size, 3);
  const adopted = mergePrefill(first.model, remote, first.automatic, new Set(), first.suggestions[0].key);
  assert.equal(adopted.model.price_items[0].item_key, "existing");
  assert.equal(adopted.model.price_items[0].amount, "2");
  assert.equal(mergePrefill(adopted.model, { ...candidate, price_items: [{ ...row, amount: "2.00" }] }, adopted.automatic).count, 0);
});

test("未修改的自动值可刷新，抓取期间清空及人工修改不会被覆盖，缺失字段保留", () => {
  const first = mergePrefill(emptyStandardModel(), candidate, new Map());
  const next = { ...candidate, capacity: [{ ...candidate.capacity[0], value: "512000" }], price_items: [{ ...row, amount: "1" }] };
  first.model.price_items[0].amount = "5";
  first.model.model_type = "";
  const second = mergePrefill(first.model, next, first.automatic, new Set(["model_type"]));
  assert.equal(second.model.model_type, "");
  assert.equal(second.model.price_items[0].amount, "5");
  assert.equal(second.model.capacity[0].value, "512000");
  assert.equal(second.suggestions.length, 2);
  assert.deepEqual(mergePrefill(second.model, emptyStandardModel(), second.automatic).model, second.model);
});

test("跳过不兼容的价格及链接，不妨碍可用的规格回填", () => {
  const { model, invalid } = mergePrefill(emptyStandardModel(), { ...candidate,
    price_items: [{ ...row, amount: "unknown" }], sources: [{ label: "来源", source_kind: "OFFICIAL_DOCS", url: "javascript:void(0)" }] }, new Map());
  assert.equal(model.price_items.length + model.sources.length, 0);
  assert.ok(invalid > 0);
  assert.deepEqual(model.capacity, candidate.capacity);
});

test("输入支持文件，模型类型和输出模态仍拒绝文件", () => {
  const draft = emptyStandardModel();
  const result = applyModelNotes(draft, { ...modelNotes(draft), modalities: "输入：文本、文件\n输出：图片" });
  assert.deepEqual(result.input_modalities, ["TEXT", "FILE"]);
  assert.equal(modelNotes(result).modalities, "输入：文本、文件\n输出：图片");
  assert.deepEqual(validateStandardModel(result), []);
  assert.throws(() => applyModelNotes(draft, { ...modelNotes(draft), modalities: "输出：文件" }), /文件仅支持输入/);
  const bad = { ...result, output_modalities: ["FILE"], model_type: "FILE" };
  assert.deepEqual(validateStandardModel(bad).map(issue => issue.path), ["model_type", "output_modalities"]);
  const merged = mergePrefill(draft, bad, new Map());
  assert.deepEqual(merged.model.input_modalities, ["TEXT", "FILE"]);
  assert.deepEqual(merged.model.output_modalities, []);
  assert.equal(merged.model.model_type, "");
});

test("统计按合并后的实际值计算，包含手填项、零元价，排除模板、无效资料，区分未披露", () => {
  const draft = { ...emptyStandardModel(), api_access: [{ key: "endpoint", disclosure: "DISCLOSED", value: "/v1" }],
    price_items: [{ ...row, amount: "0" }, { ...row, item_key: "blank", amount: "", label: "输出" }] };
  const remote = { ...candidate, lifecycle: [{ key: "release_date", disclosure: "UNDISCLOSED", value: "" }] };
  const { model, automatic } = mergePrefill(draft, remote, new Map());
  const stats = prefillStats(model, automatic);
  assert.equal(stats.prices, 1);
  assert.equal(stats.manual, 2);
  assert.deepEqual(stats.groups, new Set(["model_type", "capacity", "lifecycle"]));
  assert.deepEqual(stats.missing, ["输入模态", "输出模态", "核心能力", "官方来源"]);
  assert.deepEqual(stats.undisclosed, ["发布日期"]);
  model.capacity[0].value = "1024";
  model.price_items = [];
  const edited = prefillStats(model, automatic);
  assert.equal(edited.groups.size, 2);
  assert.equal(edited.prices, 0);
  assert.ok(edited.missing.includes("官方价格"));
});

test("上下文、媒体与缓存维度按计费任务展示，其他维度有值时保留", () => {
  const keys = ["context_tier", "resolution", "duration_seconds", "quality", "cache_type", "region", "valid_from", "deployment"];
  const visible = (task_type: string) => keys.filter(key => primaryPriceDimension({ ...row, task_type }, key));
  assert.deepEqual(visible("TEXT_OUTPUT"), ["context_tier"]);
  assert.deepEqual(visible("IMAGE_GENERATION"), ["resolution", "quality"]);
  assert.deepEqual(visible("VIDEO_INPUT"), ["resolution", "duration_seconds", "quality"]);
  assert.deepEqual(visible("AUDIO_INPUT"), []);
  assert.deepEqual(visible("CACHE_INPUT"), ["context_tier", "cache_type"]);
  for (const key of keys) assert.ok(primaryPriceDimension({ ...row, dimensions: { [key]: "paid" } }, key));
});

test("多次合并同一批资料，规格别名与价格不重复", () => {
  const draft = { ...emptyStandardModel(), capacity: [{ ...candidate.capacity[0], key: "context_length", value: "32K" }] };
  const first = mergePrefill(draft, candidate, new Map());
  assert.equal(first.suggestions.length, 1);
  const next = mergePrefill(first.model, candidate, first.automatic, new Set(), first.suggestions[0].key);
  assert.deepEqual(next.model.capacity, [{ ...candidate.capacity[0], key: "context_length" }]);
  assert.equal(next.model.price_items.length, 1);
  assert.equal(mergePrefill(next.model, candidate, next.automatic).count, 0);
});
