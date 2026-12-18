import assert from "node:assert/strict";
import test from "node:test";
import { formatDate, formatDateTime } from "../src/domain/date.ts";

test("formatDateTime 输出 YYYY-MM-DD HH:mm（横杠，不是中文斜杠）", () => {
  // 需求 11 §6.4 的格式要求；zh-CN 的 Intl 默认给 "2026/12/18 10:19"。
  assert.equal(formatDateTime("2026-12-18T02:19:43Z"), "2026-12-18 10:19");
  assert.equal(formatDateTime("2026-12-18T02:19:43Z", "—", true), "2026-12-18 10:19:43");
  assert.match(formatDateTime("2026-12-18T02:19:43Z"), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
});

test("formatDateTime 固定 Asia/Shanghai，且零点不出现 24:00", () => {
  // 16:00Z = 次日 00:00 +08:00：h23 口径必须是 00:00。
  assert.equal(formatDateTime("2026-12-17T16:00:00Z"), "2026-12-18 00:00");
  // 同一时刻的两种写法必须格式化一致。
  assert.equal(formatDateTime("2026-09-14T00:00:00Z"), formatDateTime("2026-09-14T08:00:00+08:00"));
});

test("formatDateTime / formatDate 的空值与非法值走 empty 参数", () => {
  assert.equal(formatDateTime(""), "—");
  assert.equal(formatDateTime(null), "—");
  assert.equal(formatDateTime("invalid", "未提供"), "未提供");
  assert.equal(formatDate(null), "—");
  assert.equal(formatDate("invalid", "未提供"), "未提供");
});

test("formatDate 只到日，不显示 00:00", () => {
  assert.equal(formatDate("2026-12-17T16:00:00Z"), "2026-12-18");
  assert.equal(formatDate("2026-12-18T02:19:43Z"), "2026-12-18");
});
