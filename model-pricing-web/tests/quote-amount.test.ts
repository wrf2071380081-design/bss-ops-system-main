import assert from "node:assert/strict";
import test from "node:test";
import { computeAmountReprice } from "../src/domain/quoteAmount.ts";

// 需求 06 的核心例子：官方基准价 1.2、填金额 1 → 系数 0.834、实际单价 1.0008。
// 前端用 BigInt 做整数域取整，和后端 quote_calc.go 同口径；两边任何一个算错，
// 保存都会被服务端 400 拦下，所以这条测试是"前后端一致"的锚点。

test("computeAmountReprice 复现需求原例：1 / 1.2 → 0.834 / 1.0008", () => {
  const got = computeAmountReprice("1", "1.2");
  assert.ok(got);
  assert.equal(got!.coefficient, "0.834");
  assert.equal(got!.salePrice, "1.0008");
  assert.equal(got!.rawRatio, "0.8333");
  assert.equal(got!.roundingDiff, "0.0008");
});

test("computeAmountReprice 是向上取整，不是四舍五入", () => {
  // 0.01 / 1.2 = 0.008333… → 0.009（四舍五入会得 0.008）
  assert.equal(computeAmountReprice("0.01", "1.2")!.coefficient, "0.009");
  // 1 / 3 = 0.3333… → 0.334
  assert.equal(computeAmountReprice("1", "3")!.coefficient, "0.334");
});

test("computeAmountReprice 整除时不多进一位", () => {
  const got = computeAmountReprice("1.2", "1.2");
  assert.equal(got!.coefficient, "1");
  assert.equal(got!.salePrice, "1.2");
  assert.equal(got!.roundingDiff, "0");
});

test("computeAmountReprice 对非法输入返回 null（不返回 0）", () => {
  // 返回 0 会被当成"免费报价"，比报错危险。
  assert.equal(computeAmountReprice("", "1.2"), null);
  assert.equal(computeAmountReprice("0", "1.2"), null);
  assert.equal(computeAmountReprice("-1", "1.2"), null);
  assert.equal(computeAmountReprice("1", "0"), null);
  assert.equal(computeAmountReprice("abc", "1.2"), null);
});

test("金额报价预览与保存一致，销售单价按第九位四舍五入", () => {
  const got = computeAmountReprice("1", "1.20000001");
  assert.equal(got?.coefficient, "0.834");
  assert.equal(got?.salePrice, "1.00080001");
  assert.equal(got?.roundingDiff, "0.00080001");
});
