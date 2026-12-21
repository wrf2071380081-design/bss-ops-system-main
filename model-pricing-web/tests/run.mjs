import { readdir, mkdir } from "node:fs/promises";
import { spawnSync } from "node:child_process";
import { build } from "esbuild";

const files = await readdir("tests");
await mkdir(".qa/tests", { recursive: true });
const scenarios = files.filter(file => file.endsWith(".scenario.ts"));
for (const file of scenarios) {
  await build({ entryPoints: [`tests/${file}`], outfile: `.qa/tests/${file.replace(/\.ts$/, ".mjs")}`,
    bundle: true, platform: "node", format: "esm", packages: "external",
    // 让 axios 在 node 下走 fetch adapter。
    //
    // 根因（2026-12-20 实测）：axios 1.12 的 http adapter 交给 node 的请求 options
    // 不再带 protocol/host，@mswjs/interceptors 0.39.8 的 getUrlByRequestOptions 用
    // `new URL(options)` 还原 URL 时直接抛 ERR_INVALID_URL —— 桩一行都没命中，
    // 10 条场景全部以 ApiError「请求未完成」失败（错误被 normalizeError 吞掉，看不出根因）。
    // 同一环境里直接 node http.request 能命中桩、axios + fetch adapter 也能命中，
    // 所以问题只在 axios http adapter × 老版拦截器这一段，不是桩写错了。
    // 这里只改**测试运行器**：浏览器里应用本来就走 XHR/fetch，不受影响。
    banner: { js: 'import __axios from "axios"; __axios.defaults.adapter = "fetch";' },
    define: { "import.meta.env": JSON.stringify({ DEV: true, VITE_AUTH_ENABLED: file === "auth.scenario.ts" ? "true" : "false", VITE_MOCK_ENABLED: "false", VITE_API_BASE_URL: "http://localhost/api" }) },
  });
}
const result = spawnSync(process.execPath, ["--experimental-strip-types", "--test",
  ...files.filter(file => file.endsWith(".test.ts")).map(file => `tests/${file}`),
  ...scenarios.map(file => `.qa/tests/${file.replace(/\.ts$/, ".mjs")}`),
], { stdio: "inherit" });
process.exitCode = result.status ?? 1;
