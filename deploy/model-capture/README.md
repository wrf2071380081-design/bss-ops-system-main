# BSS 型号采集连接

每个 BSS 只连接一个 Agent Web。查询能力、执行、补全和辅助分析都使用 `MODEL_BSS_AGENT_WEB_ORIGIN` 和独立的 `MODEL_BSS_AGENT_EXECUTION_TOKEN`。超时、拒绝或缺少配置时不切换环境。开发机无需对外开放 BSS 或数据库。

## 选择联调环境

所有组员共用以下模板，按当前任务选择连接目标。配置放在 BSS 仓库的 `deploy/model-capture/` 目录。

| 场景 | 复制模板 | 本机文件 | 令牌由谁登记 |
| --- | --- | --- | --- |
| 只启动 BSS，连接共享测试 Agent | [.env.example](.env.example) | `.env` | 测试 Agent 管理员为每个 BSS 实例单独分配 |
| 同时开发 BSS 和本机 Agent | [.env.local.example](.env.local.example) | `.env.local` | 开发者在本机 Agent Web 的 `.capture-execution.env` 中登记 |

可直接从本机联调开始，无需先配置测试环境。Git 只同步模板和启动配置。不同实例共用令牌会被 Agent 识别为同一调用方，无法隔离采集任务。

## 本地开发（宿主机运行 Go）

1. 向测试 Agent 管理员领取测试 HTTPS 地址及本实例专用令牌。在本目录将 [.env.example](.env.example) 复制为 `.env` 并填入两项。地址只写协议、主机和可选端口。使用 UTF-8 无 BOM、每行一个 `KEY=value`，不加引号。令牌建议使用 32 个随机字节的十六进制编码。
2. 在 `model-pricing-backend` 执行 `make dev`、`make run` 或 Git Bash 的 `bash scripts/dev-server.sh`。启动时只显示所选环境。没有文件时仍可开发其他功能，采集停用。脚本忽略外部同名的这两项变量，直接运行 Go 则由调用者提供进程环境。
3. `.env.local` 存在时优先使用该文件的地址和令牌，只接受 `http://127.0.0.1:3080`。缺项或格式错误会阻止启动。要切回测试 Agent，确认已配置 `.env`，将 `.env.local` 改名为 `.env.local.disabled` 并重启 BSS。恢复原名并重启即可切回本机。三个文件均由 Git 忽略。

## 本地开发（Docker 运行 BSS）

Docker 不运行上述启动脚本。先按上节准备私有文件，保留原 Compose 项目、基础文件、其他覆盖文件和原有环境文件。一次只选一行，显式追加该行的 `--env-file` 和最后一个 `-f`。下表路径相对 BSS 仓库根目录。

| 目的 | `--env-file` | 最后一个 `-f` | API 容器连接地址 |
| --- | --- | --- | --- |
| 连接共享测试 Agent | `deploy/model-capture/.env` | [deploy/model-capture/compose.shared-test.yaml](compose.shared-test.yaml) | 文件中的共享测试 HTTPS 地址 |
| 本机开发 Agent | `deploy/model-capture/.env.local` | [deploy/model-capture/compose.internal.yaml](compose.internal.yaml) | 同一 Docker 网络的 `http://bss-agent-web-http:3080`，只取文件中的令牌 |

Compose 以宿主机环境变量为先。使用未导出 `MODEL_BSS_AGENT_WEB_ORIGIN` 和 `MODEL_BSS_AGENT_EXECUTION_TOKEN` 的终端，确保所选文件两项完整，检查测试地址属于获准环境。若基础项目依赖默认 `.env`，先用另一个 `--env-file` 显式保留它。不要把两个目标的文件叠加。以下示例假设基础配置为仓库根目录的 `compose.yaml`，实际使用时替换为已有项目参数。

```sh
docker compose -f compose.yaml --env-file deploy/model-capture/.env -f deploy/model-capture/compose.shared-test.yaml config --quiet
docker compose -f compose.yaml --env-file deploy/model-capture/.env.local -f deploy/model-capture/compose.internal.yaml config --quiet
```

切换前先等在途任务结束。确认选中的配置通过检查且镜像已支持执行协议，再将该行末尾的 `config --quiet` 换成 `up -d --no-deps --force-recreate api`。只重启容器不会刷新环境变量。此处只切换型号采集，BSS 数据库、登录和 DSH 平台计划仍使用原配置。

## 测试与生产

测试服务器使用测试 Agent 和测试 BSS 专属令牌，生产服务器使用生产 Agent 和生产 BSS 专属令牌。各环境独立主机、网络、卷、凭据。禁止向生产登记开发机或将生产地址填入开发配置。两种部署方式任选其一。

- **宿主机 systemd**。Agent Web 在同机发布 `127.0.0.1:3080`。将 [server.env.example](server.env.example) 填好后保存在 `/etc/bss/model-capture.env`（root、0600）。将 [model-capture.conf](model-capture.conf) 置于实际服务的 drop-in 目录。测试发布脚本使用 `/etc/systemd/system/model-bss.service.d/`，生产按实际 unit 选择目录。由运维重新加载 systemd 并重启对应服务。跨主机时改为同环境受限 HTTPS 地址。
- **Docker Compose**。BSS 的 `api` 服务与本环境的 Agent 共用外部网络 `bss-agent-link`，通过内网 DNS `bss-agent-web-http:3080` 访问。将 [compose.internal.yaml](compose.internal.yaml) 作为最后一个覆盖文件，通过本环境密钥管理注入执行令牌。该示例保留默认网络，如已有专用网络则按基础文件调整。配置检查用 `docker compose -f <基础文件> -f deploy/model-capture/compose.internal.yaml config --quiet`，避免输出明文。此覆盖文件不用于普通开发机连接共享测试 Agent。

## 核验

### 两种调用方向

| 验证内容 | 本机 BSS 连接共享测试 Agent | 自有 BSS 和 Agent 配对 |
| --- | --- | --- |
| 手动抓取、试抓、智能补全、辅助核对 | 本机发起，结果回到本机 | 配对环境内执行 |
| 平台计划到期、DSH 对话发起业务 | 真实触发进入测试 BSS。本机可单独验证接收接口 | 配对环境完整验证 |

执行令牌仅标识调用方和任务归属。平台计划保存在 Agent 的 `agent_catalog.shared_schedule`，模型批次触发访问 `BSS_AGENT_GO_ORIGIN`（缺省使用 `BSS_EMPLOYEE_AUTH_ORIGIN`）。对话登录、员工会话和业务数据须属于同一环境。避免为个人调试切换共享 Agent 的地址或改动共享计划。

本机只运行 BSS 时，可在隔离 PostgreSQL 中运行 `TestModelCaptureBatchStore`，验证计划请求、员工会话、任务派发和本地保存。需要模拟接收端时，使用本机独立反向凭据请求本机 `POST /api/agent/model-capture/start`。计划请求带计划 ID 和时隙，对话请求带本机有效的员工会话。实际触发 discover 会采集全部已启用厂商，日常回归优先使用隔离测试。

两仓库联调可将 `CAPTURE_AGENT_TEST_DIR` 设为 Agent 仓库中 `enterprise/agent-platform` 的绝对路径，在后端运行 `go test ./internal/api -run '^TestCaptureAgentHTTPContract$' -count=1`。本机需已准备 Agent 依赖和 Node 24。测试使用回环端口、临时令牌和模拟官网数据，检查跨客户端隔离、重复提交和分页。

### 部署检查

切换之前按现有流程运行 `bash scripts/check-migrations.sh`，核对没有漏跑迁移后再发布。此次协议切换不新增表。先停止新批次和计划触发，待旧任务和待交付结果处理完成，配套更新 Agent Web 和 BSS API，再恢复触发。

Agent Web 的私有 `.capture-execution.env` 将稳定客户端 ID 映射到各自的令牌。每个 BSS 只持有自身令牌。DSH 发起对话采集和计划等反向业务请求时，BSS 用 `MODEL_BSS_AGENT_CATALOG_TOKEN` 校验 Agent 的 `BSS_AGENT_CATALOG_BUSINESS_TOKEN`。两种方向的令牌禁止复用。仅调用测试 Agent 的开发机无需反向业务令牌。辅助分析还需在两端分别开启 `MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED` 和 `BSS_AGENT_MODEL_CAPTURE_ASSIST_ENABLED`。

在获准的测试环境检查厂商列表和单次小范围任务，确认候选只出现在发起任务的 BSS。更换为无效令牌时应明确失败。避免在日志、命令行或前端环境中暴露令牌，勿启用旧的领任务进程。
