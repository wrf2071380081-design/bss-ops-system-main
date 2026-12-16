import test from "node:test";
import assert from "node:assert/strict";
import { copyText, supportsAsyncClipboard } from "../src/utils/clipboard.ts";

type Call = { kind: "async" | "exec"; value?: string };

// Node 22+ 的 navigator 是只读 getter，只能用 defineProperty 覆盖
function stub(key: string, value: unknown) {
  Object.defineProperty(globalThis, key, { value, configurable: true, writable: true });
}

function installEnv(opts: { secure: boolean; clipboard?: boolean; execOk?: boolean }) {
  const calls: Call[] = [];

  stub("window", { isSecureContext: opts.secure });
  stub("navigator", opts.clipboard
    ? { clipboard: { writeText: async (v: string) => { calls.push({ kind: "async", value: v }); } } }
    : {});

  stub("document", {
    activeElement: null,
    createElement: () => ({ value: "", style: {}, setAttribute() {}, select() {}, setSelectionRange() {} }),
    body: { appendChild() {}, removeChild() {} },
    execCommand: (cmd: string) => {
      calls.push({ kind: "exec" });
      assert.equal(cmd, "copy");
      return opts.execOk !== false;
    },
  });
  return calls;
}

test("https 环境走标准 Clipboard API", async () => {
  const calls = installEnv({ secure: true, clipboard: true });
  assert.equal(supportsAsyncClipboard(), true);
  await copyText("sk-abc");
  assert.deepEqual(calls, [{ kind: "async", value: "sk-abc" }]);
});

test("http 环境降级到 execCommand（这正是生产 175.178.180.116 的场景）", async () => {
  // 非安全上下文里浏览器根本不提供 navigator.clipboard
  const calls = installEnv({ secure: false, clipboard: false });
  assert.equal(supportsAsyncClipboard(), false);
  await copyText("sk-prod-key");
  assert.deepEqual(calls, [{ kind: "exec" }]);
});

test("安全上下文但剪贴板被拒时仍能复制", async () => {
  const calls = installEnv({ secure: true, clipboard: true });
  (globalThis as any).navigator.clipboard.writeText = async () => { throw new Error("NotAllowedError"); };
  await copyText("fallback-value");
  assert.deepEqual(calls, [{ kind: "exec" }]);
});

test("execCommand 返回 false 时报错，调用方可以提示手动复制", async () => {
  installEnv({ secure: false, clipboard: false, execOk: false });
  await assert.rejects(() => copyText("x"), /copy command rejected/);
});

test("空值直接拒绝，不去碰剪贴板", async () => {
  const calls = installEnv({ secure: true, clipboard: true });
  await assert.rejects(() => copyText(""), /empty/);
  assert.deepEqual(calls, []);
});
