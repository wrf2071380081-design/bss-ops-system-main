import assert from "node:assert/strict";
import test from "node:test";
import { currencySymbol, formatAmount, formatInteger, isZeroAmount } from "../src/utils/format.ts";

test("formatAmount adds thousand separators and keeps meaningful precision", () => {
  // numeric(20,2) 给两位；numeric(20,8) 给八个尾零——尾零没有信息，去掉但两位保底。
  assert.equal(formatAmount("100000.00", "CNY"), "¥100,000.00");
  assert.equal(formatAmount("1234567.89", "USD"), "$1,234,567.89");
  assert.equal(formatAmount("16.00000000", "USD"), "$16.00");
  assert.equal(formatAmount("10"), "10.00");
  assert.equal(formatAmount("1.5"), "1.50");
  // 真精度不能砍：小于两位有效数字的单价照原样保留。
  assert.equal(formatAmount("0.0000002", "USD"), "$0.0000002");
});

test("formatAmount never goes through float", () => {
  // 超过 2^53 的整数：走 Number() 会变成 9007199254740992。
  assert.equal(formatAmount("9007199254740993.00", "CNY"), "¥9,007,199,254,740,993.00");
  // 0.1+0.2 那类尾数不会在展示层冒出来：入参是字符串，原样保留。
  assert.equal(formatAmount("0.30000000000000004"), "0.30000000000000004");
});

test("formatAmount keeps zero apart from empty", () => {
  assert.equal(formatAmount("0.00", "USD"), "$0.00");
  assert.equal(formatAmount("0"), "0.00");
  assert.equal(formatAmount(""), "");
  assert.equal(formatAmount(null), "");
  assert.equal(formatAmount(undefined), "");
  assert.equal(formatAmount("   "), "");
});

test("formatAmount handles negatives, other currencies and dirty values", () => {
  assert.equal(formatAmount("-1234.5", "CNY"), "-¥1,234.50");
  assert.equal(formatAmount("1234.5", "JPY"), "JPY 1,234.50");
  assert.equal(formatAmount("1234.5"), "1,234.50");
  // 脏数据原样返回，不静默变 0（否则运营会以为"有金额"）。
  assert.equal(formatAmount("abc"), "abc");
  assert.equal(formatAmount("1e5"), "1e5");
});

test("currencySymbol maps only the two business currencies", () => {
  assert.equal(currencySymbol("CNY"), "¥");
  assert.equal(currencySymbol("usd"), "$");
  assert.equal(currencySymbol(""), "");
  assert.equal(currencySymbol(null), "");
  assert.equal(currencySymbol("EUR"), "EUR ");
});

test("isZeroAmount separates 0 from empty and from real amounts", () => {
  assert.equal(isZeroAmount("0"), true);
  assert.equal(isZeroAmount("0.00"), true);
  assert.equal(isZeroAmount("-0.0"), true);
  assert.equal(isZeroAmount(""), true);
  assert.equal(isZeroAmount(null), true);
  assert.equal(isZeroAmount("0.01"), false);
  assert.equal(isZeroAmount("100000.00"), false);
  assert.equal(isZeroAmount("abc"), false);
});

test("formatInteger groups counts without adding decimals", () => {
  assert.equal(formatInteger("128000"), "128,000");
  assert.equal(formatInteger(1000000), "1,000,000");
  assert.equal(formatInteger(""), "");
  assert.equal(formatInteger(null), "");
  // 非整数原样返回（调用方没判断类型时不要静默改值）。
  assert.equal(formatInteger("1.5"), "1.5");
});
