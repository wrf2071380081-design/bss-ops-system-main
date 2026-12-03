import type { AlertPage, AlertWindow, BoardAlert, BoardQuery, BoardResult } from '../domain/alertBoard';
import { isChannelClosed, isPinned, matchesAlert, metricValue } from '../domain/alertBoard';

const seed: BoardAlert[] = [
  {
    "id": "AL-2501",
    "kind": "CHANNEL_ERROR",
    "severity": "HIGH",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "限流",
    "window_seconds": 180,
    "users": [
      "ZHONGQI"
    ],
    "uid": null,
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:32:07.952Z",
    "resolved_at": null,
    "pending_count": 1,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2501-window-3",
      "observed_at": "2026-11-25T07:32:07.952Z",
      "total": 15,
      "errors": 15,
      "rpm": null,
      "tpm": null,
      "request_id": "req_7189124e5e34253d",
      "preview": "status_code=429, upstream rate limited"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:32:07.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2502",
    "kind": "CHANNEL_ERROR",
    "severity": "HIGH",
    "platform": "Token Mall",
    "channel": "proj3-6042187 (#331)",
    "model": "gpt-6.1-sol",
    "error_type": "上游超时",
    "window_seconds": 180,
    "users": [
      "wangfang",
      "libai"
    ],
    "uid": null,
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:28:06.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2502-window-3",
      "observed_at": "2026-11-25T07:31:06.952Z",
      "total": 11,
      "errors": 9,
      "rpm": null,
      "tpm": null,
      "request_id": "req_3d91b7e0c52a4f18",
      "preview": "status_code=504, upstream request timeout"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:31:06.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2503",
    "kind": "CHANNEL_ERROR",
    "severity": "HIGH",
    "platform": "Supertoken",
    "channel": "腾讯云-DeepSeek (#205)",
    "model": "deepseek-v3.2",
    "error_type": "鉴权失败",
    "window_seconds": 180,
    "users": [
      "chenyu"
    ],
    "uid": null,
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:24:05.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2503-window-3",
      "observed_at": "2026-11-25T07:30:05.952Z",
      "total": 9,
      "errors": 8,
      "rpm": null,
      "tpm": null,
      "request_id": "req_6f2c8a19d03b7e45",
      "preview": "status_code=401, invalid api key"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:30:05.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2504",
    "kind": "CHANNEL_ERROR",
    "severity": "HIGH",
    "platform": "tokenhub",
    "channel": "proj3-6051902 (#512)",
    "model": "gpt-6.1-sol",
    "error_type": "内容审核",
    "window_seconds": 180,
    "users": [
      "zhaolei",
      "cme"
    ],
    "uid": null,
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:29:04.952Z",
    "resolved_at": null,
    "pending_count": 1,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2504-window-3",
      "observed_at": "2026-11-25T07:29:04.952Z",
      "total": 13,
      "errors": 12,
      "rpm": null,
      "tpm": null,
      "request_id": "req_a7e4d21b90c6538f",
      "preview": "status_code=400, content policy violation"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:29:04.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2505",
    "kind": "CHANNEL_ERROR",
    "severity": "HIGH",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "限流",
    "window_seconds": 180,
    "users": [
      "liuyang"
    ],
    "uid": null,
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:25:03.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2505-window-3",
      "observed_at": "2026-11-25T07:28:03.952Z",
      "total": 8,
      "errors": 8,
      "rpm": null,
      "tpm": null,
      "request_id": "req_1b8f30c6e47d92a5",
      "preview": "status_code=429, upstream rate limited"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:28:03.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2506",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Token Mall",
    "channel": "proj3-6034834 (#420)",
    "model": "gpt-6.1-sol",
    "error_type": "参数错误",
    "window_seconds": 180,
    "users": [
      "cme"
    ],
    "uid": null,
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:21:02.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2506-window-3",
      "observed_at": "2026-11-25T07:27:02.952Z",
      "total": 7,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_5c0e9b7a2d184f36",
      "preview": "status_code=400, The image you provided requires 35344 patches after processing, exceeding the limit of 30000. Please resize the image and try again."
    },
    "timeline": [
      {
        "at": "2026-11-25T07:27:02.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2507",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "参数错误",
    "window_seconds": 180,
    "users": [
      "sunqi"
    ],
    "uid": null,
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:26:01.952Z",
    "resolved_at": "2026-11-25T07:26:01.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2507-window-3",
      "observed_at": "2026-11-25T07:26:01.952Z",
      "total": 12,
      "errors": 2,
      "rpm": null,
      "tpm": null,
      "request_id": "req_8d3a1f60b27c945e",
      "preview": "status_code=400, invalid parameter: temperature out of range"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:26:01.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2508",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "tokenhub",
    "channel": "proj3-6049001 (#388)",
    "model": "gpt-6.1-sol",
    "error_type": "上下文超限",
    "window_seconds": 180,
    "users": [
      "zhoubao"
    ],
    "uid": null,
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:22:00.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2508-window-3",
      "observed_at": "2026-11-25T07:25:00.952Z",
      "total": 10,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_2e7b50d9a4c1368f",
      "preview": "status_code=400, context length exceeds model limit"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:25:00.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2509",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "阿里云-Qwen (#77)",
    "model": "qwen3-max",
    "error_type": "限流",
    "window_seconds": 180,
    "users": [
      "wukong"
    ],
    "uid": null,
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:17:59.952Z",
    "resolved_at": "2026-11-25T07:23:59.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2509-window-3",
      "observed_at": "2026-11-25T07:23:59.952Z",
      "total": 14,
      "errors": 2,
      "rpm": null,
      "tpm": null,
      "request_id": "req_4a9c62f1e8d0573b",
      "preview": "status_code=429, concurrency limit reached"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:23:59.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2510",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Token Mall",
    "channel": "proj3-6034834 (#420)",
    "model": "gpt-6.1-sol",
    "error_type": "响应格式异常",
    "window_seconds": 180,
    "users": [
      "cme"
    ],
    "uid": null,
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:22:58.952Z",
    "resolved_at": null,
    "pending_count": 1,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2510-window-3",
      "observed_at": "2026-11-25T07:22:58.952Z",
      "total": 6,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_7d1e83b0c95a2f64",
      "preview": "status_code=500, malformed response body from upstream"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:22:58.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2511",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "腾讯云-DeepSeek (#205)",
    "model": "deepseek-v3.2",
    "error_type": "网络抖动",
    "window_seconds": 180,
    "users": [
      "hongmei"
    ],
    "uid": null,
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:18:57.952Z",
    "resolved_at": "2026-11-25T07:21:57.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2511-window-3",
      "observed_at": "2026-11-25T07:21:57.952Z",
      "total": 11,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_0f6b4a2d7c931e85",
      "preview": "status_code=502, bad gateway"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:21:57.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2512",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "tokenhub",
    "channel": "proj3-6042187 (#331)",
    "model": "gpt-6.1-sol",
    "error_type": "参数错误",
    "window_seconds": 180,
    "users": [
      "libai"
    ],
    "uid": null,
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:14:56.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2512-window-3",
      "observed_at": "2026-11-25T07:20:56.952Z",
      "total": 8,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_9c2f17e5b84d0a36",
      "preview": "status_code=400, image resolution too low"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:20:56.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2513",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "内容审核",
    "window_seconds": 180,
    "users": [
      "ZHONGQI"
    ],
    "uid": null,
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:19:55.952Z",
    "resolved_at": "2026-11-25T07:19:55.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2513-window-3",
      "observed_at": "2026-11-25T07:19:55.952Z",
      "total": 13,
      "errors": 2,
      "rpm": null,
      "tpm": null,
      "request_id": "req_3e8d0b7a19c6524f",
      "preview": "status_code=400, blocked by safety filter"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:19:55.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "AL-2514",
    "kind": "CHANNEL_ERROR",
    "severity": "LOW",
    "platform": "Token Mall",
    "channel": "proj3-6051902 (#512)",
    "model": "gpt-6.1-sol",
    "error_type": "上游超时",
    "window_seconds": 180,
    "users": [
      "baoyu"
    ],
    "uid": null,
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:15:54.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": 10,
    "rpm_threshold": null,
    "tpm_threshold": null,
    "latest": {
      "id": "AL-2514-window-3",
      "observed_at": "2026-11-25T07:18:54.952Z",
      "total": 9,
      "errors": 1,
      "rpm": null,
      "tpm": null,
      "request_id": "req_6a1c94f2e0b7538d",
      "preview": "status_code=504, gateway timeout"
    },
    "timeline": [
      {
        "at": "2026-11-25T07:18:54.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2601",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "Token Mall",
    "channel": "proj3-6034834 (#420)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "cme"
    ],
    "uid": "4",
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:11:53.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2601-window-3",
      "observed_at": "2026-11-25T07:17:53.952Z",
      "total": null,
      "errors": null,
      "rpm": 74,
      "tpm": 88600,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:17:53.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2602",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "ZHONGQI"
    ],
    "uid": "11",
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:16:52.952Z",
    "resolved_at": null,
    "pending_count": 1,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2602-window-3",
      "observed_at": "2026-11-25T07:16:52.952Z",
      "total": null,
      "errors": null,
      "rpm": 92.3,
      "tpm": 105400,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:16:52.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2603",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "tokenhub",
    "channel": "proj3-6051902 (#512)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "wangfang"
    ],
    "uid": "23",
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:12:51.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2603-window-3",
      "observed_at": "2026-11-25T07:15:51.952Z",
      "total": null,
      "errors": null,
      "rpm": 103.7,
      "tpm": 128900,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:15:51.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2604",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "Token Mall",
    "channel": "proj3-6042187 (#331)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "zhaolei"
    ],
    "uid": "15",
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:08:50.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2604-window-3",
      "observed_at": "2026-11-25T07:14:50.952Z",
      "total": null,
      "errors": null,
      "rpm": 88.1,
      "tpm": 99800,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:14:50.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2605",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "tokenhub",
    "channel": "proj3-6049001 (#388)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "liuyang"
    ],
    "uid": "9",
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:13:49.952Z",
    "resolved_at": "2026-11-25T07:13:49.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2605-window-3",
      "observed_at": "2026-11-25T07:13:49.952Z",
      "total": null,
      "errors": null,
      "rpm": 79.2,
      "tpm": 87400,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:13:49.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2606",
    "kind": "CUSTOMER_SURGE",
    "severity": "HIGH",
    "platform": "Supertoken",
    "channel": "阿里云-Qwen (#77)",
    "model": "qwen3-max",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "wukong"
    ],
    "uid": "26",
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:09:48.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2606-window-3",
      "observed_at": "2026-11-25T07:12:48.952Z",
      "total": null,
      "errors": null,
      "rpm": 96.8,
      "tpm": 112600,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:12:48.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2607",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "Token Mall",
    "channel": "proj3-6034834 (#420)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "libai"
    ],
    "uid": "7",
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:05:47.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2607-window-3",
      "observed_at": "2026-11-25T07:11:47.952Z",
      "total": null,
      "errors": null,
      "rpm": 58.5,
      "tpm": 61200,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:11:47.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2608",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "腾讯云-DeepSeek (#205)",
    "model": "deepseek-v3.2",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "chenyu"
    ],
    "uid": "31",
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:10:46.952Z",
    "resolved_at": "2026-11-25T07:10:46.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2608-window-3",
      "observed_at": "2026-11-25T07:10:46.952Z",
      "total": null,
      "errors": null,
      "rpm": 51.2,
      "tpm": 48700,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:10:46.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2609",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "tokenhub",
    "channel": "proj3-6042187 (#331)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "sunqi"
    ],
    "uid": "12",
    "owner_name": "张伟",
    "owner_color": "#1e40af",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:06:45.952Z",
    "resolved_at": null,
    "pending_count": 2,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2609-window-3",
      "observed_at": "2026-11-25T07:09:45.952Z",
      "total": null,
      "errors": null,
      "rpm": 66.4,
      "tpm": 72300,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:09:45.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2610",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "Supertoken",
    "channel": "网易-Gemini (#110)",
    "model": "gemini-4-argon",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "zhoubao"
    ],
    "uid": "18",
    "owner_name": "李娜",
    "owner_color": "#0e7490",
    "status": "OPEN",
    "first_triggered_at": "2026-11-25T07:02:44.952Z",
    "resolved_at": null,
    "pending_count": 3,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2610-window-3",
      "observed_at": "2026-11-25T07:08:44.952Z",
      "total": null,
      "errors": null,
      "rpm": 47.8,
      "tpm": 44500,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:08:44.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2611",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "Token Mall",
    "channel": "proj3-6051902 (#512)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "hongmei"
    ],
    "uid": "5",
    "owner_name": "王强",
    "owner_color": "#b54708",
    "status": "HANDLING",
    "first_triggered_at": "2026-11-25T07:07:43.952Z",
    "resolved_at": null,
    "pending_count": 1,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2611-window-3",
      "observed_at": "2026-11-25T07:07:43.952Z",
      "total": null,
      "errors": null,
      "rpm": 63.5,
      "tpm": 69800,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:07:43.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  },
  {
    "id": "UP-2612",
    "kind": "CUSTOMER_SURGE",
    "severity": "LOW",
    "platform": "tokenhub",
    "channel": "proj3-6049001 (#388)",
    "model": "gpt-6.1-sol",
    "error_type": "",
    "window_seconds": 180,
    "users": [
      "baoyu"
    ],
    "uid": "33",
    "owner_name": "赵敏",
    "owner_color": "#6941c6",
    "status": "RESOLVED",
    "first_triggered_at": "2026-11-25T07:03:42.952Z",
    "resolved_at": "2026-11-25T07:06:42.952Z",
    "pending_count": 0,
    "workflow_revision": 1,
    "error_threshold": null,
    "rpm_threshold": 45,
    "tpm_threshold": null,
    "latest": {
      "id": "UP-2612-window-3",
      "observed_at": "2026-11-25T07:06:42.952Z",
      "total": null,
      "errors": null,
      "rpm": 55.6,
      "tpm": 56100,
      "request_id": "",
      "preview": ""
    },
    "timeline": [
      {
        "at": "2026-11-25T07:06:42.952Z",
        "actor": "示例监控源",
        "action": "红灯分组建立 / 窗口指标更新（示例）"
      }
    ]
  }
];

export function createAlertBoardPreview() {
  const high = ['AL-2501','AL-2502','AL-2504','AL-2503'].map(id => structuredClone(seed.find(row => row.id === id)!));
  const ordinary = seed.filter(row => row.kind === 'CHANNEL_ERROR' && row.severity === 'LOW');
  const low = Array.from({length:9}, (_,index) => ({ ...structuredClone(ordinary[index % ordinary.length]), id:'AL-' + (2606 + index), severity:index < 4 ? 'MEDIUM' as const : 'LOW' as const }));
  const rows = [...high,...low,...structuredClone(seed.filter(row => row.kind === 'CUSTOMER_SURGE'))];
  const now = Date.now();
  high.forEach((row,index) => {
    row.status = index === 0 ? 'OPEN' : index === 1 ? 'HANDLING' : 'RESOLVED';
    row.recovery_status = index === 3 ? 'RECOVERED' : 'UNRECOVERED';
    row.supplier_name = ['网易云','Azure','OpenAI','腾讯云'][index];
    row.owner_name = ['张伟','李娜','王强','赵敏'][index];
    row.owner_color = ['#1e40af','#0e7490','#b54708','#6941c6'][index];
    row.wecom_status = 'SENT';
    row.sms_status = index === 0 ? 'SENT' : undefined;
    row.pending_count = index === 0 ? 3 : index === 1 ? 2 : index === 2 ? 1 : 0;
    row.resolved_at = row.status === 'RESOLVED' ? new Date(now - 60000).toISOString() : null;
  });
  const histories = new Map<string, AlertWindow[]>();
  for (const row of rows) {
    if (row.kind === 'CHANNEL_ERROR') row.latest.observed_at = new Date(now - (Math.max(0,high.indexOf(row)) * 4 + 1) * 60000).toISOString();
    const historyCount = row.kind === 'CHANNEL_ERROR' ? row.severity === 'HIGH' ? high.indexOf(row) === 0 ? 2 : high.indexOf(row) === 2 ? 0 : 1 : 0 : row.status === 'OPEN' ? Math.max(0, row.pending_count - 1) : 7;
    row.observation_count = historyCount + 1;
    row.first_triggered_at = new Date(Date.parse(row.latest.observed_at) - historyCount * row.window_seconds * 1000).toISOString();
    row.timeline = [
      { at: row.first_triggered_at, actor: '示例监控源', action: '告警首次触发（示例）' },
      { at: row.latest.observed_at, actor: '示例监控源', action: '最新窗口统计更新（示例）' },
    ];
    if (row.status !== 'OPEN') row.timeline.push({ at: row.latest.observed_at, actor: row.owner_name, action: '受理告警（示例）' });
    if (row.status === 'RESOLVED') row.timeline.push({ at: row.resolved_at!, actor: row.owner_name, action: row.kind === 'CHANNEL_ERROR' && !isChannelClosed(row) ? '处理完，等待恢复（示例）' : '处理完，积压清零（示例）' });
    row.sms_eligible = row.kind === 'CHANNEL_ERROR' && row.severity === 'HIGH' && row.status === 'OPEN' && row.pending_count >= 3;
    if (row.kind === 'CHANNEL_ERROR') {
      row.timeline[0].action = '报错首次触发（示例）';
      if (row.wecom_status) row.timeline.push({ at:row.first_triggered_at,actor:'示例通知服务',action:'企业微信通知责任人（仅演示，未真实投递）' });
      if (row.sms_status) row.timeline.push({ at:row.latest.observed_at,actor:'示例通知服务',action:'组内积压≥3且待受理，短信通知责任人（仅演示，未真实投递）' });
      if (row.recovery_status === 'RECOVERED') row.timeline.push({ at:row.resolved_at!,actor:'示例监控源',action:'收到恢复通知，已恢复（示例）' });
    }
    histories.set(row.id, Array.from({ length: historyCount }, (_, index) => ({
      ...row.latest, id: row.id + '-history-' + index,
      observed_at: new Date(Date.parse(row.latest.observed_at) - (index + 1) * row.window_seconds * 1000).toISOString(),
      total: row.latest.total === null ? null : Math.max(1, row.latest.total - (index + 1)),
      errors: row.latest.errors === null ? null : Math.max(0, row.latest.errors - (index + 1)),
    })));
  }
  function page<T>(items: T[], cursor: string, size: number): AlertPage<T> {
    const offset = Number(cursor) || 0;
    return { total: items.length, items: structuredClone(items.slice(offset, offset + size)), next_cursor: offset + size < items.length ? String(offset + size) : null };
  }
  return {
    async list(query: BoardQuery): Promise<BoardResult> {
      const scope = rows.filter(row => matchesAlert(row, query, false));
      const channel = query.kind === 'CHANNEL_ERROR';
      const visible = scope.filter(row => matchesAlert(row, channel ? {...query,status:''} : query));
      const pinned = visible.filter(row => isPinned(row) && (!channel || !query.status || row.status === query.status)).sort((a, b) => Date.parse(b.first_triggered_at) - Date.parse(a.first_triggered_at) || b.id.localeCompare(a.id));
      const ordinary = visible.filter(row => !isPinned(row)).sort((a, b) => {
        const first = metricValue(a, query.sort); const second = metricValue(b, query.sort);
        if (first === null) return second === null ? 0 : 1;
        if (second === null) return -1;
        return (query.ascending ? first - second : second - first) || b.id.localeCompare(a.id);
      });
      return { as_of: new Date().toISOString(), source_watermark: seed[0].latest.observed_at, data_status: 'preview',
        ...(channel ? {channel_stats:{active_high:scope.filter(isPinned).length,medium_low:scope.filter(row => row.severity !== 'HIGH').length,closed:scope.filter(row => row.severity === 'HIGH' && isChannelClosed(row)).length,open:scope.filter(row => row.severity === 'HIGH' && row.status === 'OPEN').length,handling:scope.filter(row => row.severity === 'HIGH' && row.status === 'HANDLING').length,waiting_recovery:scope.filter(row => row.severity === 'HIGH' && row.status === 'RESOLVED' && !isChannelClosed(row)).length}} : {}),
        stats: { high: scope.filter(row => row.severity === 'HIGH').length, low: scope.filter(row => row.severity !== 'HIGH').length,
          open: scope.filter(row => row.status === 'OPEN').length, handling: scope.filter(row => row.status === 'HANDLING').length, resolved: scope.filter(row => row.status === 'RESOLVED').length },
        pinned: page(pinned, query.pinned_cursor, query.size),
        others: page(ordinary.filter(row => channel ? row.severity !== 'HIGH' : row.status !== 'RESOLVED'), query.other_cursor, query.size),
        resolved: page(ordinary.filter(row => channel ? row.severity === 'HIGH' && isChannelClosed(row) : row.status === 'RESOLVED'), query.resolved_cursor, query.size) };
    },
    async detail(id: string) { const row = rows.find(item => item.id === id); if (!row) throw new Error('告警不存在'); return structuredClone(row); },
    async history(id: string, anchor: string, cursor = '') {
      const row = rows.find(item => item.id === id);
      if (!row || row.latest.id !== anchor) throw new Error('窗口已更新，请重新展开历史');
      return page(histories.get(id) || [], cursor, 5);
    },
    async action(row: BoardAlert, action: 'ACCEPT' | 'RESOLVE' | 'RETURN_TO_OPEN', actor: string) {
      const current = rows.find(item => item.id === row.id);
      if (!current || current.workflow_revision !== row.workflow_revision) throw new Error('记录已更新，请刷新后重试');
      const status = action === 'ACCEPT' ? 'HANDLING' : action === 'RETURN_TO_OPEN' ? 'OPEN' : 'RESOLVED';
      if (current.status === status) return structuredClone(current);
      current.status = status;
      current.workflow_revision++;
      if (current.status === 'RESOLVED') {
        if (current.kind !== 'CHANNEL_ERROR' || isChannelClosed(current)) current.pending_count = 0;
        current.resolved_at = new Date().toISOString();
      }
      else current.resolved_at = null;
      current.sms_eligible = current.kind === 'CHANNEL_ERROR' && current.severity === 'HIGH' && current.status === 'OPEN' && current.pending_count >= 3;
      current.is_closed = current.kind === 'CHANNEL_ERROR' && isChannelClosed(current);
      current.timeline.push({ at: new Date().toISOString(), actor, action: action === 'ACCEPT' ? '受理告警' : action === 'RETURN_TO_OPEN' ? '改回待受理' : current.kind === 'CHANNEL_ERROR' && !isChannelClosed(current) ? '处理完，等待恢复，报错组继续悬挂' : '处理完，积压清零' });
      return structuredClone(current);
    },
    async recover(id: string) {
      const current = rows.find(row => row.id === id && row.kind === 'CHANNEL_ERROR');
      if (!current) throw new Error('示例告警不存在');
      if (current.recovery_status !== 'RECOVERED') {
        current.recovery_status = 'RECOVERED';
        current.recovered_at = new Date().toISOString();
        current.is_closed = isChannelClosed(current);
        if (current.is_closed) current.pending_count = 0;
        current.timeline.push({at:new Date().toISOString(),actor:'示例监控源',action:'收到恢复通知，已恢复（示例）'});
      }
      return structuredClone(current);
    },
  };
}
