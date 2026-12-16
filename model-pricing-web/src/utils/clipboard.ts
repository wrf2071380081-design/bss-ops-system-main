/**
 * 复制文本到剪贴板。
 *
 * 为什么不能只用 navigator.clipboard：
 *   该 API 受安全上下文约束（W3C Clipboard API），只有 https 与
 *   http://localhost 可用。生产现在是 http://175.178.180.116，
 *   navigator.clipboard === undefined，直接调会抛错 →
 *   表现是「复制失败，请重试」，用户以为是权限问题。
 *
 * 因此分两条路：
 *   ① 安全上下文（https / localhost）：用标准 API，需要浏览器授权；
 *   ② 非安全上下文（http）：退回 document.execCommand('copy')。
 *      该接口已废弃但在 http 下仍可用，且不需要授权。
 *
 * 注意：这是**兼容手段**，不是推荐做法。上线 HTTPS 后自动走 ①，
 * ② 只是过渡期兜底，不要在新代码里直接依赖 execCommand。
 */
export async function copyText(text: string): Promise<void> {
  const value = String(text ?? "");
  if (value === "") throw new Error("empty");

  // ① 标准路径：安全上下文下的 Clipboard API
  const canUseAsyncClipboard =
    typeof navigator !== "undefined" &&
    !!navigator.clipboard &&
    typeof window !== "undefined" &&
    window.isSecureContext;

  if (canUseAsyncClipboard) {
    try {
      await navigator.clipboard.writeText(value);
      return;
    } catch {
      // 授权被拒或 API 异常时继续尝试降级路径，不直接把错误抛给调用方
    }
  }

  // ② 降级路径：http 环境
  fallbackCopy(value);
}

function fallbackCopy(value: string): void {
  if (typeof document === "undefined") throw new Error("unsupported");

  const area = document.createElement("textarea");
  area.value = value;
  area.setAttribute("readonly", "");
  // 不能 display:none / visibility:hidden，否则无法选中
  area.style.position = "fixed";
  area.style.top = "-9999px";
  area.style.left = "-9999px";
  area.style.opacity = "0";

  const active = document.activeElement as HTMLElement | null;
  document.body.appendChild(area);
  try {
    area.select();
    area.setSelectionRange(0, value.length);
    const ok = document.execCommand("copy");
    if (!ok) throw new Error("copy command rejected");
  } finally {
    document.body.removeChild(area);
    // 复制后把焦点还回去，否则输入框失焦会让用户以为页面卡住
    if (active && typeof active.focus === "function") active.focus();
  }
}

/** 当前环境能否使用标准 Clipboard API（用于给出更准确的提示）。 */
export function supportsAsyncClipboard(): boolean {
  return (
    typeof navigator !== "undefined" &&
    !!navigator.clipboard &&
    typeof window !== "undefined" &&
    window.isSecureContext
  );
}
