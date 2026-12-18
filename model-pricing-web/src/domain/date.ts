/**
 * 全站唯一的日期时间展示实现（需求 11 · 019 / 设计 §6.4）。
 *
 * 格式固定 `YYYY-MM-DD HH:mm`（需要秒时 `YYYY-MM-DD HH:mm:ss`），时区固定 Asia/Shanghai。
 *
 * 为什么不用 `Intl.format()` 直接返回：zh-CN 的 Intl 输出是 `2026/12/18 10:19`（斜杠），
 * 与设计要求的横杠不一致。这里用 `formatToParts` 自己拼——
 * 不靠 `.replace(/\//g, "-")`：字面量分隔符取决于语言环境与 ICU 版本，
 * 换环境（或某天 zh-CN 的字面量变成"年/月/日"）替换法会静默失效，拼装不会。
 *
 * 全站 35 个页面都调这一个函数，改格式只改这里，不要在各页面里另写一套。
 */
export function formatDateTime(value?: string | null, empty = "—", seconds = false): string {
  if (!value || !Number.isFinite(Date.parse(value))) return empty;
  const parts = new Intl.DateTimeFormat("zh-CN", {
    timeZone: "Asia/Shanghai",
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit",
    // 固定 24 小时制且是 h23（00-23）。只写 hour12:false 时某些 ICU 版本零点会出 "24:00"。
    hourCycle: "h23",
    ...(seconds ? { second: "2-digit" as const } : {}),
  }).formatToParts(new Date(value));
  const pick = (type: string) => parts.find(part => part.type === type)?.value ?? "";
  return `${pick("year")}-${pick("month")}-${pick("day")} ${pick("hour")}:${pick("minute")}${seconds ? `:${pick("second")}` : ""}`;
}

/**
 * 只要日期的场景（列表里"某天"）：同一套时区与补零规则，**不显示 00:00**。
 *
 * 需求 11 · 019：「只有日期的场景不要显示 00:00」。让调用方去 `formatDateTime(...).slice(0, 10)`
 * 容易在别处又写一套格式，所以单列一个函数。
 */
export function formatDate(value?: string | null, empty = "—"): string {
  const text = formatDateTime(value, "");
  return text ? text.slice(0, 10) : empty;
}
