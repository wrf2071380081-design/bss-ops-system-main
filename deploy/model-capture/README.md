# BSS 型号采集连接

每个 BSS 只连接一个 Agent Web。查询能力、执行、补全和辅助分析使用同一组服务地址和采集令牌。超时、拒绝或缺少配置时不切换环境。开发机无需对外开放 BSS 或数据库。

首次克隆请先看[本机 Docker 启动说明](../local/README.md)。只启动 BSS 用 `deploy/local/init.ps1`。同时启动两个仓库用 Agent 的 `enterprise/agent-platform/deploy/init-local.ps1`，无需再手动配对。

## 选择联调环境

本机启动脚本按表中顺序选取第一份存在的配置。地址和令牌来自同一份配置，连接失败或鉴权失败时不会换一份令牌重试。

| 顺序 | 本机文件 | 使用场景 |
| --- | --- | --- |
| 1 | `deploy/model-capture/.env.local` | 本机双向联调。宿主机连接回环地址，Docker 连接 `http://bss-agent-web-http:3080` |
| 2 | `deploy/model-capture/.env` | 本机 BSS 使用测试服务器上的 Agent，默认地址为 `https://10.19.218.33` |
| 3 | `model-pricing-backend/configs/config.yaml` 中启用的 `bss_agent` | 已有私有 YAML 配置的开发机，可继续使用 |
| 4 | 未配置 | 普通 BSS 业务仍可运行，采集停用 |

## 只开发 BSS

1. 连接公司 VPN。将团队通过私有渠道下发的 `development-shared.env` 存为 `deploy/model-capture/.env`。文件格式见 [.env.example](.env.example)。两个值已配套，无需填写员工密码、访问配对页或安装 Agent。Git 只提供模板，单独克隆仓库不会获得令牌。
2. 确认没有正在执行的采集任务。若本机已有 `.env.local` 且需要改连共享环境，先将它移到仓库外妥善保管。保留该文件会继续选择本机 Agent。
3. 在 BSS 仓库根目录运行 `.\deploy\local\init.ps1`。已有本地项目按原方式重建 API，使用本仓库脚本的项目执行 `.\deploy\local\start.ps1 -Build`。仅重启容器不会刷新环境变量。
4. 登录本机 BSS。后端携带 Bearer 令牌发起抓取、补全或辅助分析，主动轮询进度并取回结果。候选进入本机审核队列。测试服务器上的对话和定时任务仍访问同机 BSS。

**共享范围**　使用 `development-shared` 的开发机共用任务身份。知道任务 ID 的同组调用方可以查询结果或取消该任务。需要隔离时请单独登记客户端。服务令牌不能代替员工、供应商会话或反向业务令牌。轮换后更新私有文件并重建 API。

### 验证与排查

以下命令只读查询采集能力，容器名称按实际项目替换。

```powershell
.\deploy\model-capture\check-connection.ps1 -ContainerId bss-local-main-api-1
.\deploy\model-capture\check-connection.ps1
```

- 403 时核对 VPN 来源、配置优先级和客户端登记。共享入口允许 `10.9.252.0/24` 和测试服务器本机。请勿打印环境变量或请求头。
- 共享入口已合并到 HTTPS 443，使用仓库内的[公开 CA](../../model-pricing-backend/internal/api/shared-ca.crt)。新版 API 会将旧地址 `https://10.19.218.33:8443` 规范为 `https://10.19.218.33`，保留原令牌。旧镜像须先升级。其他服务器、端口和本机地址不变。
- 若宿主机正常、容器报 TLS EOF 或超时，请检查 Docker Desktop 代理日志。将 `10.19.218.33` 作为单独条目加入公司内网的代理例外，确认容器能够直连 443。部分 Docker Desktop 版本不会识别 Windows 的 `10.*` 通配符。不要关闭证书验证。

## 本机配对和检查

两仓库放在同一父目录且使用默认仓库名时，可在 BSS 仓库根目录运行以下 PowerShell 命令。仓库不在同一目录时，给第一条命令加上 `-AgentRoot <Agent 仓库路径>`。如果已用两仓启动脚本完成配对，可直接检查连接。

```powershell
.\deploy\model-capture\init-local.ps1
# Agent Web 就绪后，从宿主机检查
.\deploy\model-capture\check-connection.ps1
```

初始化只补齐缺失文件，不启动服务。执行令牌保存在 BSS 的 `.env.local` 和 Agent 的 `.capture-execution.env`，新客户端 ID 为 `local-bss`。反向业务令牌分别保存在两个仓库的 `.catalog-business.env`。首次生成时每个令牌使用独立的 32 个随机字节。已有一端的有效配置会被沿用。内容不完整、令牌冲突或已通过 `.env.local.disabled` 停用本机联调时，先核对私有配置，再重试。已有容器需重建才能加载新配置。

检查脚本只读取采集能力，不创建任务。指定 `-ContainerId <BSS API 容器 ID>` 时，在容器内检查配置并发起请求。宿主机临时检查其他本机映射端口可加 `-AgentPort <端口>`，不改变启动地址。检查通过表示执行令牌有效且协议匹配，反向业务仍需单独验证。需要回归配对逻辑时，运行 [test-local.ps1](test-local.ps1)，该脚本使用临时目录和模拟容器。

## 本地开发（宿主机运行 Go）

从 `model-pricing-backend` 执行 `make dev` 或 `make run`。脚本清除继承的地址和令牌，按上述顺序选择环境。直接运行 `go run ./cmd/server` 不加载两个环境文件，只使用进程环境或 YAML。只设置环境地址或令牌其中之一将停用采集，不从 YAML 拼接另一项。

## 本地开发（Docker 运行 BSS）

[本机 Docker 启动脚本](../local/start.ps1) 按 `.env.local`、`.env`、后端 YAML、停用采集的顺序选择，只有本机模式加载反向业务令牌。手工使用其他 Compose 项目时，以下示例仅配置执行方向。保留原 Compose 项目、基础文件、其他覆盖文件和原有环境文件，一次只选一行，显式追加该行的 `--env-file` 和最后一个 `-f`。下表路径相对 BSS 仓库根目录。

| 目的 | `--env-file` | 最后一个 `-f` | API 容器连接地址 |
| --- | --- | --- | --- |
| 连接测试服务器上的 Agent | `deploy/model-capture/.env` | [deploy/model-capture/compose.shared-test.yaml](compose.shared-test.yaml) | 文件中的共享测试 HTTPS 地址 |
| 本机开发 Agent | `deploy/model-capture/.env.local` | [deploy/model-capture/compose.internal.yaml](compose.internal.yaml) | 同一 Docker 网络的 `http://bss-agent-web-http:3080`，只取文件中的令牌 |

Compose 以宿主机环境变量为先。使用未导出 `MODEL_BSS_AGENT_WEB_ORIGIN` 和 `MODEL_BSS_AGENT_EXECUTION_TOKEN` 的终端，确保所选文件两项完整，检查测试地址属于获准环境。若基础项目依赖默认 `.env`，先用另一个 `--env-file` 显式保留它。不要把两个目标的文件叠加。以下示例假设基础配置为仓库根目录的 `compose.yaml`，实际使用时替换为已有项目参数。

```sh
docker compose -f compose.yaml --env-file deploy/model-capture/.env -f deploy/model-capture/compose.shared-test.yaml config --quiet
docker compose -f compose.yaml --env-file deploy/model-capture/.env.local -f deploy/model-capture/compose.internal.yaml config --quiet
```

切换前先等在途任务结束。确认选中的配置通过检查且镜像已支持执行协议，再将该行末尾的 `config --quiet` 换成 `up -d --no-deps --force-recreate api`。只重启容器不会刷新环境变量。此处只切换型号采集，BSS 数据库、登录和 DSH 平台计划仍使用原配置。

## 测试与生产

测试服务器上的 Agent 和 BSS 使用该环境的专属令牌，生产服务器使用生产 Agent 和生产 BSS 专属令牌。各环境独立主机、网络、卷、凭据。禁止向生产登记开发机或将生产地址填入开发配置。两种部署方式任选其一。

- **宿主机 systemd**。Agent Web 在同机发布 `127.0.0.1:3080`。将 [server.env.example](server.env.example) 填好后保存在 `/etc/bss/model-capture.env`（root、0600）。将 [model-capture.conf](model-capture.conf) 置于实际服务的 drop-in 目录。测试发布脚本使用 `/etc/systemd/system/model-bss.service.d/`，生产按实际 unit 选择目录。由运维重新加载 systemd 并重启对应服务。跨主机时改为同环境受限 HTTPS 地址。
- **Docker Compose**。BSS 的 `api` 服务与本环境的 Agent 共用外部网络 `bss-agent-link`，通过内网 DNS `bss-agent-web-http:3080` 访问。将 [compose.internal.yaml](compose.internal.yaml) 作为最后一个覆盖文件，通过本环境密钥管理注入执行令牌。该示例保留默认网络，如已有专用网络则按基础文件调整。配置检查用 `docker compose -f <基础文件> -f deploy/model-capture/compose.internal.yaml config --quiet`，避免输出明文。此覆盖文件不用于普通开发机连接测试服务器上的 Agent。

## 核验

### 两种调用方向

| 验证内容 | 本机 BSS 连接测试服务器上的 Agent | 自有 BSS 和 Agent 配对 |
| --- | --- | --- |
| 手动抓取、试抓、智能补全、辅助核对 | 本机发起，结果回到本机 | 配对环境内执行 |
| 平台计划到期、DSH 对话发起业务 | 真实触发进入测试 BSS。本机可单独验证接收接口 | 配对环境完整验证 |

执行令牌仅标识调用方和任务归属。平台计划保存在 Agent 的 `agent_catalog.shared_schedule`，模型批次触发访问 `BSS_AGENT_GO_ORIGIN`（缺省使用 `BSS_EMPLOYEE_AUTH_ORIGIN`）。对话登录、员工会话和业务数据须属于同一环境。避免为个人调试切换测试服务器上的 Agent 的地址或改动共享计划。

本机只运行 BSS 时，可在隔离 PostgreSQL 中运行 `TestModelCaptureBatchStore`，验证计划请求、员工会话、任务派发和本地保存。需要模拟接收端时，使用本机独立反向凭据请求本机 `POST /api/agent/model-capture/start`。计划请求带计划 ID 和时隙，对话请求带本机有效的员工会话。实际触发 discover 会采集全部已启用厂商，日常回归优先使用隔离测试。

两仓库联调可将 `CAPTURE_AGENT_TEST_DIR` 设为 Agent 仓库中 `enterprise/agent-platform` 的绝对路径，在后端运行 `go test ./internal/api -run '^TestCaptureAgentHTTPContract$' -count=1`。本机需已准备 Agent 依赖和 Node 24。测试使用回环端口、临时令牌和模拟官网数据，检查跨客户端隔离、重复提交和分页。

### 部署检查

切换之前按现有流程运行 `bash scripts/check-migrations.sh`，核对没有漏跑迁移后再发布。此次协议切换不新增表。先停止新批次和计划触发，待旧任务和待交付结果处理完成，配套更新 Agent Web 和 BSS API，再恢复触发。

Agent Web 的私有 `.capture-execution.env` 将客户端 ID 映射到令牌。只有开发机可以共用开发身份。DSH 发起对话采集和计划等反向业务请求时，BSS 用 `MODEL_BSS_AGENT_CATALOG_TOKEN` 校验 Agent 的 `BSS_AGENT_CATALOG_BUSINESS_TOKEN`。两种方向的令牌禁止复用。仅调用测试服务器上的 Agent 的开发机无需反向业务令牌。辅助分析还需在两端分别开启 `MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED` 和 `BSS_AGENT_MODEL_CAPTURE_ASSIST_ENABLED`。

在获准的测试环境检查厂商列表和单次小范围任务，确认候选只出现在发起任务的 BSS。更换为无效令牌时应明确失败。避免在日志、命令行或前端环境中暴露令牌，勿启用旧的领任务进程。
