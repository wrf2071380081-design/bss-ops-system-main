import Decimal from "decimal.js";

/**
 * 税率展示：原型口径是「未填写」而不是占位符，且保留有效小数位（6.25% 不能显示成 6%）。
 *
 * 口径唯一：接口与库都是**比率**（0.0600 = 6%），所以恒乘 100。
 * 这里曾经写 `value.abs().lte(1) ? ×100 : value` 去"兼容"百分数存量——
 * 那是错的：供应商填 0.5%（库里存 0.50 百分数）会被判成比率并显示 50%。
 * 迁移 000086 之后不再存在百分数存量，猜测分支必须删掉，不要写"兼容旧值"。
 */
export function formatSupplierTaxRate(rate: string | null | undefined): string {
  if (rate == null || rate.trim() === "") return "未填写";
  const percent = new Decimal(rate).mul(100);
  const text = percent.toFixed(2).replace(/\.?0+$/, "");
  return `${text === "" ? "0" : text}%`;
}
