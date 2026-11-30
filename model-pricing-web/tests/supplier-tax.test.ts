import assert from "node:assert/strict";
import test from "node:test";
import { formatSupplierTaxRate } from "../src/domain/supplierTax.ts";

test("supplier tax ratios display as percentages without floating point artifacts", () => {
  for (const [ratio, expected] of [["0.06", "6%"], ["0.0600", "6%"], ["0.0625", "6.25%"], ["0.29", "29%"], ["1", "100%"]]) {
    assert.equal(formatSupplierTaxRate(ratio), expected);
  }
});

test("missing supplier tax stays distinct from a real zero", () => {
  // 产品口径是「未填写」而不是占位符（与客户侧一致）。
  for (const missing of [null, undefined, "", " "]) assert.equal(formatSupplierTaxRate(missing), "未填写");
  for (const zero of ["0", "0.0000"]) assert.equal(formatSupplierTaxRate(zero), "0%");
});

test("sub-one ratios are still percentages (0.5 是 50%，0.005 才是 0.5%)", () => {
  // 回归：旧实现用「绝对值 ≤ 1 视为比率」猜测单位，0.5% 会被显示成 50%。
  // 迁移 000086 后只有比率一种口径，必须恒定 ×100。
  assert.equal(formatSupplierTaxRate("0.5"), "50%");
  assert.equal(formatSupplierTaxRate("0.005"), "0.5%");
  assert.equal(formatSupplierTaxRate("0.0001"), "0.01%");
});
