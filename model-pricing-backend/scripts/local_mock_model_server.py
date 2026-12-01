#!/usr/bin/env python3
"""本机 mock 供应商模型服务（只用于本地取证，**不代表任何真实厂商**）。

用途：本地没有线上那台测试平台，也没有任何真实模型凭据。要让「连通性测试 → 有效证据 →
可报价 → 报价 → 导出」这条链在本地跑起来，被测目标必须是**真的能连上、真的返回 2xx** 的服务。
这里起一个最小 OpenAI 兼容服务：

    GET  /v1/models            → 200 {"data":[{"id":"deepseek-v3",...}]}
    POST /v1/chat/completions  → 200 {"choices":[...],"usage":{"prompt_tokens":..,"completion_tokens":..}}

它返回固定内容（echo），所以：
- 连通性测试通过 = 「这个地址真的可达且按 OpenAI 协议应答」，**不是**「某个厂商的模型真的可用」；
- 压测的 qps/tps 是打在这个 mock 上的真实数字，用来验证 BSS 侧的采集与落库，不代表生产容量。

报告里必须按这个口径标注，不能当成厂商实测通过。
"""

import argparse
import json
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODEL = "deepseek-v3"


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        pass

    def _json(self, payload, code=200):
        body = json.dumps(payload, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.split("?")[0].rstrip("/") in ("/v1/models", "/models"):
            self._json({"object": "list", "data": [{"id": MODEL, "object": "model", "owned_by": "local-mock"}]})
            return
        self._json({"error": {"message": "not found"}}, 404)

    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            req = json.loads(raw or b"{}")
        except Exception:
            req = {}
        if self.path.split("?")[0].rstrip("/") not in ("/v1/chat/completions", "/chat/completions"):
            self._json({"error": {"message": "not found"}}, 404)
            return
        prompt = ""
        for m in req.get("messages") or []:
            prompt += str(m.get("content") or "")
        completion = "pong: " + prompt[:16]
        self._json({
            "id": "chatcmpl-local-%d" % int(time.time() * 1000),
            "object": "chat.completion",
            "created": int(time.time()),
            "model": req.get("model") or MODEL,
            "choices": [{"index": 0, "finish_reason": "stop",
                         "message": {"role": "assistant", "content": completion}}],
            "usage": {"prompt_tokens": max(1, len(prompt) // 4), "completion_tokens": max(1, len(completion) // 4),
                      "total_tokens": max(2, (len(prompt) + len(completion)) // 4)},
        })


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=18090)
    args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    print("mock model server on 127.0.0.1:%d" % args.port, flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
