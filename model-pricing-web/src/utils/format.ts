/**
 * 金额展示的唯一实现（需求 11 §6.4 / 017）。
 *
 * 为什么必须集中：之前各页面自己 `Number(x).toLocaleString('en-US')`，
 * 同一笔金额在三处能显示成 `100000` / `100,000` / `¥100,000.00`；
 * 而且 `Number()` 会把 decimal 字符串转成 float，超过 2^53 的金额直接丢精度、
 * 0.1+0.2 这类尾数也会在展示层冒出来。后端一律给 decimal 字符串，
 * 前端**只做字符串加工**，一次转换都不做。
 *
 * 三条硬口径：
 *   1. 空（null / undefined / 空串 / 全空白）→ 返回空串，由调用方决定显示「未记录」；
 *   2. 小数位**保留后端给的位数**，不补零、不截断（numeric(20,2) 给 "100000.00" 就显示两位）；
 *   3. 「0」是明确金额，照常显示；只有空才是未记录。
 *
 * 非法值（"abc"、"" 以外的东西）原样返回，让脏数据在界面上看得见，而不是被吞成 0。
 */

/** 允许的金额文本形态：可有负号、整数部分至少一位、小数部分至少一位。 */
const MONEY_TEXT = /^-?\d+(?:\.\d+)?$/;

/**
 * 币种符号：CNY → ¥，USD → $，其它币种 → 「CODE 」（带尾空格，避免与数字粘连）。
 * 空币种返回空串（只显示数字）。
 */
export function currencySymbol(currency?: string | null): string {
  const code = (currency ?? "").trim().toUpperCase();
  if (!code) return "";
  if (code === "CNY") return "¥";
  if (code === "USD") return "$";
  return `${code} `;
}

/**
 * 金额展示：千分位 + 原精度 + 可选币种符号。
 *
 *   formatAmount("100000.00", "CNY") → "¥100,000.00"
 *   formatAmount("-1234.5")          → "-1,234.5"
 *   formatAmount("0.00", "USD")      → "$0.00"
 *   formatAmount("")                 → ""
 *   formatAmount(null)               → ""
 */
export function formatAmount(value?: string | null, currency?: string | null): string {
  return formatNumber(value, currency, 2);
}

/**
 * 单价展示：千分位 + **完全去掉尾零**（价格表用）。
 *
 * 和 formatAmount 的区别只在"最少几位小数"：
 *   单价 `0.0000002` → `$0.0000002`（真精度），`16.00000000` → `$16`（尾零全去）
 *   金额 `100000.00`  → `¥100,000.00`（金额习惯两位，便于对齐）
 * 价格表里 `$16` 比 `$16.00` 干净，而且「未定价 / 0 价」显示成 `$0` 更符合原页面口径。
 */
export function formatPrice(value?: string | null, currency?: string | null): string {
  return formatNumber(value, currency, 0);
}

/**
 * 金额/单价的共同实现。minFraction 只控制"最少几位小数"，
 * **永远不截断有效小数**，也永远不经过 float（纯字符串处理）。
 */
function formatNumber(value: string | null | undefined, currency: string | null | undefined, minFraction: number): string {
  const text = (value ?? "").trim();
  if (!text) return "";
  // 脏数据原样返回：宁可界面上看到 "abc"，也不要静默变 0 让运营以为有金额。
  if (!MONEY_TEXT.test(text)) return text;
  const negative = text.startsWith("-");
  const body = negative ? text.slice(1) : text;
  const dot = body.indexOf(".");
  const integer = dot === -1 ? body : body.slice(0, dot);
  const rawFraction = dot === -1 ? "" : body.slice(dot + 1);
  // 去掉无意义的尾零，再按 minFraction 补足；有效位一个都不砍。
  const significant = rawFraction.replace(/0+$/, "");
  const fraction = significant.length < minFraction ? significant.padEnd(minFraction, "0") : significant;
  // 千分位只在整数部分插入：\B 保证不在首位前加逗号，(\d{3})+(?!\d) 保证每三位一组。
  const grouped = integer.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  // 负号放在币种符号之前：`-¥1,234.50` 比 `¥-1,234.50` 更符合阅读习惯。
  const tail = fraction ? `.${fraction}` : "";
  return `${negative ? "-" : ""}${currencySymbol(currency)}${grouped}${tail}`;
}

/**
 * 整数计数展示（上下文长度、并发数、资源数…）：加千分位，**不带小数**。
 *
 * 和 formatAmount 分开是因为语义不同：128000 是"128,000 个 token"，
 * 不是"128,000.00 元"；用金额格式会多出两个零。
 */
export function formatInteger(value?: string | number | null): string {
  const text = String(value ?? "").trim();
  if (!text) return "";
  if (!/^-?\d+$/.test(text)) return text;
  const negative = text.startsWith("-");
  const digits = (negative ? text.slice(1) : text).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return `${negative ? "-" : ""}${digits}`;
}

/**
 * 「这个金额算不算没填」。
 *
 * 用途：授信额度这类列，「0」在业务上表示「还没登记额度」而不是「额度为零」，
 * 调用方据此显示「未记录」。判定走字符串（去掉符号和小数点全是 0），不经过 float。
 */
export function isZeroAmount(value?: string | null): boolean {
  const text = (value ?? "").trim();
  if (!text) return true;
  if (!MONEY_TEXT.test(text)) return false;
  return /^-?0*(?:\.0*)?$/.test(text);
}
