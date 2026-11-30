import assert from "node:assert/strict";
import test from "node:test";
import { subjectConflictsFrom, subjectStatusLabel } from "../src/domain/subjectConflict.ts";

// 后端查重命中：400 + data.candidates（internal/api/subject_dedupe.go:21）。
// 前端只消费，不预判；结构不符必须安静退回，不能抛异常/白屏。

/** 与 ApiError 同形状的最小对象：解析器只做结构化判断（不 instanceof），这样也不会被两份 ApiError 定义绊住。 */
function dedupeError(candidates: unknown, status = 400) {
  return { httpStatus: status, message: "该供应商名称已存在，请选择已有档案或改名后重试", details: { candidates } };
}

test("400 + 合法候选 → 解析出 id/name/编号/状态", () => {
  const rows = subjectConflictsFrom(dedupeError([
    { id: "1001", name: "云桥算力", registration_no: "91310000MA1K000001", status: "ACTIVE" },
  ]));
  assert.deepEqual(rows, [{ id: "1001", name: "云桥算力", registration_no: "91310000MA1K000001", status: "ACTIVE" }]);
});

test("非 400（例如 409 版本冲突）不当作查重命中", () => {
  assert.deepEqual(subjectConflictsFrom(dedupeError([{ id: "1001", name: "云桥算力" }], 409)), []);
});

test("没有 data / 没有 candidates / candidates 不是数组 → 空", () => {
  assert.deepEqual(subjectConflictsFrom({ httpStatus: 400, message: "x" }), []);
  assert.deepEqual(subjectConflictsFrom({ httpStatus: 400, details: {} }), []);
  assert.deepEqual(subjectConflictsFrom(dedupeError(undefined)), []);
  assert.deepEqual(subjectConflictsFrom(dedupeError({ id: "1" })), []);
});

test("结构坏的条目被丢弃，好条目保留（并发删除/脏数据不炸页面）", () => {
  const rows = subjectConflictsFrom(dedupeError([
    { id: "abc", name: "非法 id" },
    { id: "1002", name: "" },
    { id: "0", name: "零 id" },
    null,
    "not-an-object",
    { id: "1003", name: "远帆智能", registration_no: null, status: 42 },
  ]));
  assert.deepEqual(rows, [{ id: "1003", name: "远帆智能", registration_no: "", status: "" }]);
});

test("后端上限 5 条，前端再截一次并去重", () => {
  const raw = Array.from({ length: 8 }, (_, i) => ({ id: String(2000 + i), name: `主体${i}`, registration_no: "", status: "ACTIVE" }));
  raw.push({ id: "2000", name: "重复 id", registration_no: "", status: "ACTIVE" });
  const rows = subjectConflictsFrom(dedupeError(raw));
  assert.equal(rows.length, 5);
  assert.deepEqual(rows.map(r => r.id), ["2000", "2001", "2002", "2003", "2004"]);
});

test("状态字典只有 ACTIVE / FROZEN，未知值原样展示", () => {
  assert.equal(subjectStatusLabel("ACTIVE"), "正常");
  assert.equal(subjectStatusLabel("FROZEN"), "已冻结");
  assert.equal(subjectStatusLabel(""), "未记录");
  assert.equal(subjectStatusLabel("SUSPENDED"), "SUSPENDED");
});
