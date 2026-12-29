/**
 * 基准金额 → 报价系数的反算（需求 06，前端与后端 quote_calc.go 同口径）。
 *
 * 为什么用 BigInt 而不是 Number：
 *   系数要**向上取整到 3 位**。`1 / 1.2` 在 float 下是 0.8333333333333334，
 *   边界值（例如恰好 0.8330000000000001）会被 Math.ceil 多进一位，算成 0.834 而不是 0.833。
 *   所以这里把金额与官方价都放大成整数，用 `(num + den - 1) / den` 做整数除法，
 *   全程不出现浮点。
 *
 * 与后端的关系：后端保存时会**自己重算并比对**，前端这里只为了即时显示；
 * 两边算错任何一边，保存都会被 400 拦下来。
 */

/** 价与金额的标度：与库里 numeric(20,8) 对齐。 */
const PRICE_SCALE = 8;
/** 系数固定 3 位（价型统一，不分文本/图片/视频）。 */
const COEFFICIENT_SCALE = 1000;

export interface AmountReprice {
  /** 未取整倍率（4 位），例如 0.8333。 */
  rawRatio: string;
  /** 向上取整后的最终倍率（3 位），例如 0.834。 */
  coefficient: string;
  /** 用取整后系数重算的实际单价，例如 1.0008。 */
  salePrice: string;
  /** 取整带来的差异（销售价 − 输入金额），例如 0.0008。 */
  roundingDiff: string;
}

/** 把 "1.2000" 这类十进制字符串按 1e8 放大成 BigInt（超过 8 位的小数按四舍五入截断）。 */
function toScaledInt(text: string): bigint | null {
  const raw = text.trim();
  if (!/^-?\d+(\.\d+)?$/.test(raw)) return null;
  const negative = raw.startsWith("-");
  const [intPart, fracPart = ""] = (negative ? raw.slice(1) : raw).split(".");
  const frac = (fracPart + "0".repeat(PRICE_SCALE)).slice(0, PRICE_SCALE);
  // 第 9 位起四舍五入（与后端 decimal.Round 一致，保证两边同值）
  const rest = fracPart.slice(PRICE_SCALE);
  let scaled = BigInt(intPart + frac);
  if (rest && rest[0] >= "5") scaled += 1n;
  return negative ? -scaled : scaled;
}

/** 把 1e8 标度的整数还原成展示字符串（去尾零）。 */
function fromScaledInt(scaled: bigint): string {
  const negative = scaled < 0n;
  const digits = (negative ? -scaled : scaled).toString().padStart(PRICE_SCALE + 1, "0");
  const intPart = digits.slice(0, digits.length - PRICE_SCALE);
  const fracPart = digits.slice(digits.length - PRICE_SCALE).replace(/0+$/, "");
  const body = fracPart ? `${intPart}.${fracPart}` : intPart;
  return negative ? `-${body}` : body;
}

/**
 * 反算：coefficient = ceil(amount / officialPrice × 1000) / 1000，salePrice = officialPrice × coefficient。
 *
 * 入参非法（空、非数字、≤0）返回 null，由界面提示"待填写"，**不抛错也不返回 0**——
 * 返回 0 会被当成"免费报价"，比报错危险得多。
 */
export function computeAmountReprice(amountText: string, officialPriceText: string): AmountReprice | null {
  const amount = toScaledInt(amountText);
  const official = toScaledInt(officialPriceText);
  if (amount === null || official === null) return null;
  if (amount <= 0n || official <= 0n) return null;

  // k = ceil(amount × 1000 / official)
  const numerator = amount * BigInt(COEFFICIENT_SCALE) + (official - 1n);
  const k = numerator / official;
  if (k <= 0n) return null;
  const coefficient = k; // 单位：1e-3
  // 与服务端 StringFixed(8) 一致，正数乘积按第九位四舍五入。
  const scale = BigInt(COEFFICIENT_SCALE);
  const salePriceScaled = (official * coefficient + scale / 2n) / scale;
  const diffScaled = salePriceScaled - amount;

  // 未取整倍率（4 位）：amount / official 用整数域算 4 位
  const rawNumerator = amount * 10000n;
  const rawRounded = (rawNumerator + official / 2n) / official; // 四舍五入到 4 位
  const rawDigits = rawRounded.toString().padStart(5, "0");
  const rawRatio = `${rawDigits.slice(0, rawDigits.length - 4)}.${rawDigits.slice(rawDigits.length - 4)}`;

  return {
    rawRatio,
    // k 的单位是 1e-3（834 表示 0.834）；转成 1e8 标度要再乘 1e5。
    coefficient: fromScaledInt(coefficient * 100000n),
    salePrice: fromScaledInt(salePriceScaled),
    roundingDiff: fromScaledInt(diffScaled),
  };
}
