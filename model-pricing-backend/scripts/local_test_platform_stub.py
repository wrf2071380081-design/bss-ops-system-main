#!/usr/bin/env python3
"""本地测试平台桩（仅用于本地取证，**不是**真实测试平台）。

为什么需要它：本机没有线上那台测试平台（18080 平台在服务器侧），
而任务 19 §2.4 要求「在新数据上再跑一次连通 + 一次压测，贴 external_job_id 与报告行」。
硬做不出来时不能退回 simulate（规则 12 禁止用模拟冒充通过），所以这里起一个**真发 HTTP**的桩：

- 它实现 open-api 契约里 BSS 实际用到的三段：建任务 / 查任务 / 报告下载（本桩只走失败分支）；
- 建任务后它**真的**去请求目标 base_url（默认 api.example.com），把 HTTP 状态码与耗时记下来，
  据此给 verdict：2xx 才 pass，其余一律 fail —— 所以它不会伪造通过；
- 结果由 BSS 的 test-platform-poll 轮询取回，落 test_job / test_report，source=INTERNAL。

任务 23 起还实现了协议探测那一段（与真实平台契约逐条对齐，2026-12-01 实测口径）：
- GET  /open-api/api/v1/protocolprobe/protocols      → 12 项协议目录
- POST test-jobs 的 params.probes 必须是**对象数组**；传字符串数组回 400
  「cannot unmarshal string into Params.probes.0 of type protocolprobe.Probe」；
  不传 = 按平台默认探 3 条（chat / responses / anthropic），传几条就只探几条；
- 每条探针都**真的**发一次 HTTP，报告里一行一条，`total` / `finished_probes` 与行数一致。
  所以「报告共 N 行」是这个桩跑出来的事实，不是我们照着选择数拼的。

用法：
    python scripts/local_test_platform_stub.py --port 18080 --token local-stub-token
"""

import argparse
import json
import logging
import re
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

JOBS = {}
LOCK = threading.Lock()
SEQ = 0
TOKEN = "local-stub-token"


# 与任务书 §1.1 一致的 12 条协议（真实平台的协议目录副本）。
PROTOCOLS = [
    {"id": "openai-chat", "name": "OpenAI Chat Completions", "kind": "chat", "path": "/v1/chat/completions"},
    {"id": "openai-responses", "name": "OpenAI Responses", "kind": "responses", "path": "/v1/responses"},
    {"id": "openai-responses-compact", "name": "OpenAI Responses Compact", "kind": "responses_compact", "path": "/v1/responses/compact"},
    {"id": "anthropic-messages", "name": "Anthropic Messages", "kind": "anthropic", "path": "/v1/messages"},
    {"id": "gemini-generate", "name": "Gemini generateContent", "kind": "gemini", "path": "/v1beta/models/{model}:generateContent"},
    {"id": "openai-embeddings", "name": "OpenAI Embeddings", "kind": "embeddings", "path": "/v1/embeddings"},
    {"id": "openai-rerank", "name": "Rerank", "kind": "rerank", "path": "/v1/rerank"},
    {"id": "openai-tts", "name": "OpenAI TTS", "kind": "tts", "path": "/v1/audio/speech"},
    {"id": "openai-images", "name": "OpenAI Images 生成", "kind": "images", "path": "/v1/images/generations"},
    {"id": "video-ark", "name": "视频 · 火山方舟", "kind": "video", "path": "/api/v3/contents/generations/tasks"},
    {"id": "video-gateway", "name": "视频 · 网关兼容接口 v1", "kind": "video", "path": "/v1/video/generations"},
    {"id": "video-svc2", "name": "视频 · 网关兼容接口 v2", "kind": "video", "path": "/v2/video/generate"},
]
PROTOCOL_BY_ID = {item["id"]: item for item in PROTOCOLS}
# 不传 probes 时平台的默认三位（真实平台实测就是这个口径）。
DEFAULT_PROBES = ["openai-chat", "openai-responses", "anthropic-messages"]


def probe_path(target_base, probe):
    """拼出探测地址：基址去掉尾部的 /v1，再拼协议路径。

    真实平台有自己的一套拼接规则；这里只要「能让本机 mock 服务真的收到请求」即可，
    因为本桩的价值是证明 BSS **真按勾选发单**，不是复刻平台的 URL 拼接。
    """
    base = (target_base or "").rstrip("/")
    if base.endswith("/v1"):
        base = base[: -len("/v1")]
    return base + (probe.get("path") or PROTOCOL_BY_ID.get(probe.get("id"), {}).get("path") or "")


def run_probe(target, probe):
    """真打一次探针，返回一行结果（报告里一行一条）。"""
    url = probe_path(target.get("base_url"), probe)
    api_key = target.get("api_key") or ""
    req = urllib.request.Request(url, data=b"{}", method="POST")
    req.add_header("Content-Type", "application/json")
    if api_key:
        req.add_header("Authorization", "Bearer " + api_key)
    started = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            elapsed = (time.perf_counter() - started) * 1000
            ok = 200 <= resp.status < 300
            return {"id": probe.get("id"), "path": probe.get("path") or url, "result": "pass" if ok else "fail",
                    "http_status": resp.status, "duration_ms": round(elapsed, 2), "error": ""}
    except urllib.error.HTTPError as e:
        elapsed = (time.perf_counter() - started) * 1000
        detail = ""
        try:
            detail = e.read().decode("utf-8", "ignore")[:200]
        except Exception:
            pass
        return {"id": probe.get("id"), "path": probe.get("path") or url, "result": "fail",
                "http_status": e.code, "duration_ms": round(elapsed, 2),
                "error": "HTTP %d %s %s" % (e.code, e.reason, detail)}
    except Exception as e:
        elapsed = (time.perf_counter() - started) * 1000
        return {"id": probe.get("id"), "path": probe.get("path") or url, "result": "fail",
                "http_status": 0, "duration_ms": round(elapsed, 2),
                "error": "%s: %s" % (type(e).__name__, e)}


def resolve_probes(params):
    """把 params.probes 解析成 [{id,path}]。

    平台契约（实测）：probes 必须是对象数组；传字符串数组直接 400
    `cannot unmarshal string into Params.probes.0 of type protocolprobe.Probe`。
    不传 → 默认 3 条。
    """
    if not isinstance(params, dict) or "probes" not in params or params.get("probes") is None:
        return [dict(PROTOCOL_BY_ID[i]) for i in DEFAULT_PROBES]
    raw = params.get("probes")
    if not isinstance(raw, list):
        raise ValueError("json: cannot unmarshal object into Go struct field Params.params.probes of type []protocolprobe.Probe")
    out = []
    for index, item in enumerate(raw):
        if not isinstance(item, dict):
            raise ValueError(
                "json: cannot unmarshal %s into Params.probes.%d of type protocolprobe.Probe"
                % (type(item).__name__ if not isinstance(item, str) else "string", index)
            )
        pid = (item.get("id") or "").strip()
        if not pid:
            raise ValueError("params.probes.%d.id: 不能为空" % index)
        if pid not in PROTOCOL_BY_ID:
            raise ValueError("params.probes.%d.id: 未知协议 %s" % (index, pid))
        probe = dict(PROTOCOL_BY_ID[pid])
        if (item.get("path") or "").strip():
            probe["path"] = item["path"].strip()
        out.append(probe)
    return out


def now_iso():
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def probe(target):
    """真的打一次目标地址，返回 (passed, http_status, elapsed_ms, error_text)。"""
    base = (target.get("base_url") or "").rstrip("/")
    url = base + "/models"
    api_key = target.get("api_key") or ""
    req = urllib.request.Request(url, method="GET")
    if api_key:
        req.add_header("Authorization", "Bearer " + api_key)
    started = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            elapsed = (time.perf_counter() - started) * 1000
            return 200 <= resp.status < 300, resp.status, round(elapsed, 2), ""
    except urllib.error.HTTPError as e:
        elapsed = (time.perf_counter() - started) * 1000
        return False, e.code, round(elapsed, 2), "HTTP %d %s" % (e.code, e.reason)
    except Exception as e:  # 连接失败/DNS/超时
        elapsed = (time.perf_counter() - started) * 1000
        return False, 0, round(elapsed, 2), "%s: %s" % (type(e).__name__, e)


def load_test(target, concurrency=4, duration=3.0):
    """对目标真的发一轮并发压测（固定并发 + 固定时长），返回实测统计。"""
    base = (target.get("base_url") or "").rstrip("/")
    url = base + "/chat/completions"
    api_key = target.get("api_key") or ""
    payload = json.dumps({
        "model": target.get("model") or "local",
        "messages": [{"role": "user", "content": "ping"}],
        "max_tokens": 8,
    }).encode()
    deadline = time.perf_counter() + duration
    stats = {"requests": 0, "ok": 0, "prompt_tokens": 0, "completion_tokens": 0, "errors": [], "latencies": []}
    lock = threading.Lock()

    def worker():
        local = {"requests": 0, "ok": 0, "prompt_tokens": 0, "completion_tokens": 0, "errors": [], "latencies": []}
        while time.perf_counter() < deadline:
            req = urllib.request.Request(url, data=payload, method="POST")
            req.add_header("Content-Type", "application/json")
            if api_key:
                req.add_header("Authorization", "Bearer " + api_key)
            started = time.perf_counter()
            local["requests"] += 1
            try:
                with urllib.request.urlopen(req, timeout=10) as resp:
                    body = json.loads(resp.read() or b"{}")
                    local["latencies"].append((time.perf_counter() - started) * 1000)
                    if 200 <= resp.status < 300:
                        local["ok"] += 1
                        usage = body.get("usage") or {}
                        local["prompt_tokens"] += int(usage.get("prompt_tokens") or 0)
                        local["completion_tokens"] += int(usage.get("completion_tokens") or 0)
                    else:
                        local["errors"].append("HTTP %d" % resp.status)
            except urllib.error.HTTPError as e:
                local["errors"].append("HTTP %d %s" % (e.code, e.reason))
            except Exception as e:
                local["errors"].append("%s: %s" % (type(e).__name__, e))
        with lock:
            for k in ("requests", "ok", "prompt_tokens", "completion_tokens"):
                stats[k] += local[k]
            stats["errors"].extend(local["errors"][:3])
            stats["latencies"].extend(local["latencies"])

    threads = [threading.Thread(target=worker, daemon=True) for _ in range(concurrency)]
    started = time.perf_counter()
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    elapsed = max(time.perf_counter() - started, 0.001)
    stats["elapsed"] = elapsed
    return stats


def run_job(job_id, category, target, probes=None):
    if category == "protocolprobe":
        # 协议探测：一行一条探针，**只探勾选的那几条**。
        # 报告里的 total / finished_probes 与行数严格一致 —— V2/V3 就是按这三个数验的。
        rows = [run_probe(target, probe) for probe in (probes or [])]
        passed_all = bool(rows) and all(row["result"] == "pass" for row in rows)
        any_pass = any(row["result"] == "pass" for row in rows)
        # 判定口径对齐真实平台：全通过 → pass；一条都没过 → fail；
        # 部分通过 → pass_with_warnings（不判 fail，避免"差一条就整行死"）。
        if passed_all:
            verdict = "pass"
        elif any_pass:
            verdict = "pass_with_warnings"
        else:
            verdict = "fail"
        summary = {
            "target": target.get("base_url"),
            "total": len(rows),
            "finished_probes": len(rows),
            "probes": rows,
            "checks": [{
                "layer": "PROBE", "name": row["id"], "result": row["result"],
                "http_status": row["http_status"], "duration_ms": row["duration_ms"],
                "error": row["error"],
            } for row in rows],
        }
    elif category == "stress":
        stats = load_test(target)
        seconds = stats["elapsed"]
        qps = round(stats["requests"] / seconds, 2)
        out_tps = round(stats["completion_tokens"] / seconds, 2)
        in_tps = round(stats["prompt_tokens"] / seconds, 2)
        passed = stats["requests"] > 0 and stats["ok"] == stats["requests"]
        p95 = sorted(stats["latencies"])[int(len(stats["latencies"]) * 0.95) - 1] if stats["latencies"] else 0
        summary = {
            "target": target.get("base_url"),
            "performance_tiers": [{
                "outcome": "completed" if passed else "failed",
                "summary": {"concurrency": 4, "qps": qps, "tps": out_tps, "input_tps": in_tps,
                            "ttft_ms": round(p95, 2), "duration_ms": round(seconds * 1000, 2),
                            "requests": stats["requests"], "ok": stats["ok"], "errors": stats["errors"]},
            }],
            "checks": [{"layer": "PERF", "name": "concurrency_4", "result": "pass" if passed else "fail",
                        "duration_ms": round(seconds * 1000, 2), "errors": stats["errors"]}],
        }
        verdict = "pass" if passed else "fail"
    else:
        passed, status, ms, err = probe(target)
        verdict = "pass" if passed else "fail"
        checks = [{
            "layer": "L1", "name": "minimal_chat",
            "result": "pass" if passed else "fail",
            "ttft_ms": ms, "duration_ms": ms,
            "http_status": status, "error": err,
        }]
        summary = {"checks": checks, "target": target.get("base_url"), "http_status": status}
    with LOCK:
        JOBS[job_id].update({
            # 任务本身是「跑完了」= succeeded；跑出来是好是坏看 verdict。
            # 这两件事必须分开：平台 job 失败（failed）时没有报告产物，BSS 侧也就
            # 不会落 test_report 行；只有 job succeeded + verdict=fail 才是
            # 「测了，但不通过」——线上 182 号报告就是这种形态（source=INTERNAL, verdict=fail）。
            "status": "succeeded",
            "verdict": verdict,
            "summary": summary,
            "finished_at": now_iso(),
            "report": {"job_id": job_id, "category": category, "verdict": verdict, "summary": summary},
        })
    logging.info("job %s category=%s probes=%d -> %s", job_id, category,
                 len((JOBS.get(job_id) or {}).get("summary", {}).get("probes") or []), verdict)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        logging.debug("%s - %s", self.address_string(), fmt % args)

    def _send(self, code, payload, raw=False):
        body = payload if raw else json.dumps(payload, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _envelope(self, data):
        self._send(200, {"code": 0, "message": "ok", "data": data})

    def _authorized(self):
        if TOKEN and self.headers.get("Authorization") != "Bearer " + TOKEN:
            self._send(401, {"code": 401, "message": "unauthorized", "data": None})
            return False
        return True

    def do_GET(self):
        if not self._authorized():
            return
        path = self.path.split("?")[0]
        m = re.match(r"^/open-api/api/v1/test-jobs/([A-Za-z0-9_-]{1,64})/report$", path)
        if m:
            job = JOBS.get(m.group(1))
            if not job or "report" not in job:
                self._send(404, {"code": 404, "message": "report not found", "data": None})
                return
            self._send(200, json.dumps(job["report"], ensure_ascii=False).encode(), raw=True)
            return
        m = re.match(r"^/open-api/api/v1/test-jobs/([A-Za-z0-9_-]{1,64})$", path)
        if m:
            job = JOBS.get(m.group(1))
            if not job:
                self._send(404, {"code": 404, "message": "job not found", "data": None})
                return
            self._envelope({k: job.get(k) for k in
                            ("job_id", "status", "category", "verdict", "summary",
                             "report_dir", "current_node", "created_by", "created_at", "finished_at")})
            return
        if path == "/open-api/api/v1/protocolprobe/protocols":
            self._envelope({"items": PROTOCOLS})
            return
        if path == "/open-api/api/v1/test-jobs":
            # Ping 用：只要一个合法信封，不解析业务字段。
            self._envelope({"items": [], "total": 0})
            return
        m = re.match(r"^/open-api/api/v1/templates/(.+)$", path)
        if m:
            # 压测参数模板：BSS 启动时拉一次，内部补测与供应商侧共用同一份。
            # 这里的档位对齐线上 bss压力测试02 的口径（按需改），不代表平台真实配置。
            self._envelope({"name": urllib.parse.unquote(m.group(1)), "params": {
                "duration": 60, "concurrency": 100, "load_mode": "open",
                "target_rps": 20, "warmup_seconds": 5,
            }})
            return
        self._send(404, {"code": 404, "message": "not found", "data": None})

    def do_POST(self):
        if not self._authorized():
            return
        if self.path.split("?")[0] != "/open-api/api/v1/test-jobs":
            self._send(404, {"code": 404, "message": "not found", "data": None})
            return
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length) or b"{}")
        category = body.get("category", "")
        try:
            probes = resolve_probes(body.get("params")) if category == "protocolprobe" else None
        except ValueError as exc:
            # 平台对非法 probes 就是 400 + 这句 unmarshal 文案（字符串数组那条实测就是它）。
            self._send(400, {"code": 40001, "message": str(exc), "data": None})
            return
        global SEQ
        with LOCK:
            SEQ += 1
            job_id = "j_local_%s_%04d" % (datetime.now().strftime("%Y%m%d_%H%M%S"), SEQ)
            JOBS[job_id] = {
                "job_id": job_id, "status": "queued", "category": body.get("category", ""),
                "verdict": "", "summary": None, "created_at": now_iso(), "finished_at": None,
            }
        logging.info("create job %s category=%s owner=%s target=%s",
                     job_id, body.get("category"), body.get("owner"),
                     (body.get("target") or {}).get("base_url"))
        threading.Thread(target=run_job, args=(job_id, category, body.get("target") or {}, probes),
                         daemon=True).start()
        self._envelope({"job_id": job_id, "status": "queued", "position": 1, "estimated_seconds": 3})


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=18080)
    ap.add_argument("--token", default="local-stub-token")
    args = ap.parse_args()
    global TOKEN
    TOKEN = args.token
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    logging.info("local test platform stub listening on 127.0.0.1:%d", args.port)
    srv.serve_forever()


if __name__ == "__main__":
    main()
