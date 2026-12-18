# BSS 型号采集连接

每个 BSS 只连接一个 Agent Web。查询能力、执行、补全和辅助分析使用同一组服务地址和采集令牌。超时、拒绝或缺少配置时不切换环境。开发机无需对外开放 BSS 或数据库。

首次克隆请先看[本机 Docker 启动说明](../local/README.md)。只启动 BSS 用 `deploy/local/init.ps1`。同时启动两个仓库用 Agent 的 `enterprise/agent-platform/deploy/init-local.ps1`，无需再手动配对。

## 选择联调环境

所有组员共用以下模板，按当前任务选择连接目标。后端配置位于 `model-pricing-backend/configs/`，独立环境文件位于 `deploy/model-capture/`。

| 场景 | 复制模板 | 本机文件 | 令牌由谁登记 |
| --- | --- | --- | --- |
| 只启动 BSS，连接测试服务器上的 Agent | [后端配置示例](../../model-pricing-backend/configs/config.example.yaml) | 后端 configs/config.yaml | 负责人预先登记本机独立令牌 |
| 同时开发 BSS 和本机 Agent | [.env.local.example](.env.local.example) 和 [.catalog-business.env.example](.catalog-business.env.example) | `.env.local` 和 `.catalog-business.env` | 本机配对脚本生成并登记 |

可直接从本机联调开始，无需先配置测试环境。Git 只同步模板和启动配置。不同实例共用令牌会被 Agent 识别为同一调用方，无法隔离采集任务。

已有内网 HTTPS 地址能转发采集请求且 BSS 信任其证书时，直接把该地址的协议、主机和端口填到 `.env`。网关需将 `/internal/bss/model-capture/` 下的能力查询、任务提交、进度、结果、取消和补全路径转给 Agent Web，保留 Authorization 请求头。辅助分析按需开放。不要求独立域名、新端口或公网访问。仅能打开登录页面不代表采集路径已经可用。

手动抓取由本机 BSS 后端发起，Agent 通过响应返回任务状态和结果。排队或运行中通常每隔 2 秒查询一次，遇到可重试错误时最长间隔 20 秒。关闭浏览器不影响后端轮询。结果进入本机 BSS 的审核队列。测试服务器上的 Agent 发起对话操作和定时任务时，仍调用同一服务器上的 BSS。

## 只克隆 BSS 时如何接入

1. 从负责人领取本机专属的开发配置。将下面的 `bss_agent` 段合并到 `model-pricing-backend/configs/config.yaml`，保留原有数据库、Inspector 等配置。令牌由负责人预填，每台开发机独立，禁止使用管理员密码、员工会话或测试服务器自身的令牌。
2. 连接公司 VPN（允许来源为 `10.9.252.0/24`），运行 `.\deploy\local\init.ps1`。旧镜像先执行 `.\deploy\local\start.ps1 -Build`。首次部署和日常启动都不会申请配对码、登录远端或等待授权。没有配置也能启动 BSS。
3. 只登录本机 BSS，有模型编辑权限的员工即可发起抓取和智能补全。任务由本机 BSS 轮询，候选保存在本机。定时任务和对话发起的业务仍使用测试服务器上的 BSS。

```yaml
bss_agent:
  enable: true
  base_url: "https://10.19.218.33:8443"
  execution_token: ""  # 由负责人填入已登记的独立服务令牌
```

`config.yaml` 由 Git 忽略。固定服务令牌由负责人轮换或撤销，没有配对码的 30 天有效期限制。领取凭据时只通过团队批准的私密渠道传递，勿发到群聊或提交到仓库。

### 配置优先级与检查

启动脚本依次选择 `deploy/model-capture/.env.local`、`deploy/model-capture/.env`、后端 YAML 的 `bss_agent`。各来源的地址和凭据整组生效。已有旧配对令牌的 `.env` 仍会覆盖 YAML，迁移时先等任务结束，将旧文件移到仓库外安全保管，重启 BSS。配置无效、网络故障和令牌撤销均不会自动切换到另一环境。

Docker 本地脚本仅在选择 YAML 时向 API 容器只读挂载该私有文件。程序只提取 `bss_agent`，其他设置沿用本地 Compose，须确保容器用户可读。配置改动后重启 API，替换挂载文件时应重建容器。使用原有 `.env` 的项目仍可继续运行。

仅对 `https://10.19.218.33:8443` 使用随 BSS 编译的[公开 CA](../../model-pricing-backend/internal/api/shared-ca.crt)，核验地址、证书链和有效期，不修改操作系统信任库。更换 CA 时核对指纹、更新公开证书并重建 API。其他 HTTPS 地址沿用系统信任。

可在 BSS 根目录执行只读检查，不创建抓取任务。

```powershell
# Docker 默认项目
.\deploy\model-capture\check-connection.ps1 -ContainerId bss-local-main-api-1
# 宿主机 Go
.\deploy\model-capture\check-connection.ps1
```

若返回 403，核对独立客户端登记和 VPN 来源。未配置或配置不完整时采集停用。旧版员工自助登记脚本仅保留兼容，默认流程不执行。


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

Agent Web 的私有 `.capture-execution.env` 将稳定客户端 ID 映射到各自的令牌。每个 BSS 只持有自身令牌。DSH 发起对话采集和计划等反向业务请求时，BSS 用 `MODEL_BSS_AGENT_CATALOG_TOKEN` 校验 Agent 的 `BSS_AGENT_CATALOG_BUSINESS_TOKEN`。两种方向的令牌禁止复用。仅调用测试服务器上的 Agent 的开发机无需反向业务令牌。辅助分析还需在两端分别开启 `MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED` 和 `BSS_AGENT_MODEL_CAPTURE_ASSIST_ENABLED`。

在获准的测试环境检查厂商列表和单次小范围任务，确认候选只出现在发起任务的 BSS。更换为无效令牌时应明确失败。避免在日志、命令行或前端环境中暴露令牌，勿启用旧的领任务进程。
