# BSS 型号采集连接

每个 BSS 只连接一个 Agent Web。查询能力、执行、补全和辅助分析都使用 `MODEL_BSS_AGENT_WEB_ORIGIN` 和独立的 `MODEL_BSS_AGENT_EXECUTION_TOKEN`。超时、拒绝或缺少配置时不切换环境。开发机无需对外开放 BSS 或数据库。

首次克隆请先看[本机 Docker 启动说明](../local/README.md)。只启动 BSS 用 `deploy/local/init.ps1`。同时启动两个仓库用 Agent 的 `enterprise/agent-platform/deploy/init-local.ps1`，无需再手动配对。

## 选择联调环境

所有组员共用以下模板，按当前任务选择连接目标。配置放在 BSS 仓库的 `deploy/model-capture/` 目录。

| 场景 | 复制模板 | 本机文件 | 令牌由谁登记 |
| --- | --- | --- | --- |
| 只启动 BSS，连接测试服务器上的 Agent | [.env.example](.env.example) | `.env` | 首次初始化由员工确认配对，脚本自动领取。也支持管理员分配的独立令牌 |
| 同时开发 BSS 和本机 Agent | [.env.local.example](.env.local.example) 和 [.catalog-business.env.example](.catalog-business.env.example) | `.env.local` 和 `.catalog-business.env` | 本机配对脚本生成并登记 |

可直接从本机联调开始，无需先配置测试环境。Git 只同步模板和启动配置。不同实例共用令牌会被 Agent 识别为同一调用方，无法隔离采集任务。

已有内网 HTTPS 地址能转发采集请求且 BSS 信任其证书时，直接把该地址的协议、主机和端口填到 `.env`。网关需将 `/internal/bss/model-capture/` 下的能力查询、任务提交、进度、结果、取消和补全路径转给 Agent Web，保留 Authorization 请求头。辅助分析按需开放。不要求独立域名、新端口或公网访问。仅能打开登录页面不代表采集路径已经可用。

手动抓取由本机 BSS 后端发起，Agent 通过响应返回任务状态和结果。排队或运行中通常每隔 2 秒查询一次，遇到可重试错误时最长间隔 20 秒。关闭浏览器不影响后端轮询。结果进入本机 BSS 的审核队列。测试服务器上的 Agent 发起对话操作和定时任务时，仍调用同一服务器上的 BSS。

## 只克隆 BSS 时如何接入

1. 连接团队 VPN（来源 10.9.252.0/24），确认开发机和 API 容器信任测试证书，详见下节。模板中的 `https://10.19.218.33:8443` 只提供配对申请、轮询和采集接口。浏览器仍在 443 登录并确认。不要把 3080 的 HTTP 页面填进共享配置。
2. 首次从 BSS 根目录运行 `.\deploy\local\init.ps1`。直接运行 Go 时先执行 `.\deploy\model-capture\enroll-shared.ps1`。不必复制空令牌模板。脚本只在缺少本地配置和有效共享凭据时申请授权。
3. 打开终端显示的[配对页面](https://10.19.218.33/employee/capture-pair)，选择员工登录，输入自己终端的 12 位配对码并确认。需要测试 BSS 的模型查看和编辑权限。配对码五分钟有效，不要转发。员工密码和会话均留在员工站点。
4. 脚本核对协议和厂商列表后将独立执行令牌保存到本机 `.env`。后续启动复用该文件。自动签发的令牌 30 天有效，到期后再次运行初始化命令授权。新授权使用新的客户端，不继承旧客户端的任务。请在到期前结束在途任务。

不使用测试服务器上的 Agent 时执行 `.\deploy\local\init.ps1 -SkipSharedAgent`，它只跳过登记，不改变已有连接目标。超时或证书校验失败时不写入新配置，未配置的 BSS 仍可启动。已有手工配置保持原样。脚本验证见 [test-enrollment.ps1](test-enrollment.ps1)。

已有共享配置不会被模板覆盖。若之前使用同一测试服务器的 443，待在途任务结束后只将 `.env` 中的 `MODEL_BSS_AGENT_WEB_ORIGIN` 改为 `https://10.19.218.33:8443`，保留有效令牌并重新运行启动脚本。本地双向联调无需修改 `.env.local`。

### 公司内部证书

当前测试 TLS 服务证书于 2027-06-15 21:18（北京时间）到期。向团队领取 `test-agent-ca.pem`，通过独立可信渠道核对证书 SHA-256 指纹 `1C2B353F71397303F91E541D3ADD769C63E37AB608CE2072D524E7EFD9B3DB42`，再按公司规范信任该测试 CA。此指纹针对证书的 DER 编码，不是 PEM 文件哈希。仅使用本机 Agent 或原有 HTTP 页面的人员无需安装。

若共享入口使用公司内部 CA，请先确认操作系统已信任该 CA。Docker 容器有自己的证书库。若容器尚未信任该 CA，将公司核验过的 CA 公共证书保存为 `deploy/model-capture/test-agent-ca.pem`（PEM 格式，勿放私钥）。本机 Docker 启动脚本仅在共享模式下将它只读挂载到 API，Go 进程会额外信任该 CA，连接检查也会用它验证网关。请勿关闭证书校验。

## 本机配对和检查

两仓库放在同一父目录且使用默认仓库名时，可在 BSS 仓库根目录运行以下 PowerShell 命令。仓库不在同一目录时，给第一条命令加上 `-AgentRoot <Agent 仓库路径>`。如果已用两仓启动脚本完成配对，可直接检查连接。

```powershell
.\deploy\model-capture\init-local.ps1
# Agent Web 就绪后，从宿主机检查
.\deploy\model-capture\check-connection.ps1
```

初始化只补齐缺失文件，不启动服务。执行令牌保存在 BSS 的 `.env.local` 和 Agent 的 `.capture-execution.env`，新客户端 ID 为 `local-bss`。反向业务令牌分别保存在两个仓库的 `.catalog-business.env`。首次生成时每个令牌使用独立的 32 个随机字节。已有一端的有效配置会被沿用。内容不完整、令牌冲突或已通过 `.env.local.disabled` 停用本机联调时，先核对私有配置，再重试。已有容器需重建才能加载新配置。

检查脚本只读取采集能力，不创建任务。指定 `-ContainerId <BSS API 容器 ID>` 时，先核对运行中容器的环境，再从容器发起请求。宿主机临时检查其他本机映射端口可加 `-AgentPort <端口>`，不改变启动地址。检查通过表示执行令牌有效且协议匹配，反向业务仍需单独验证。需要回归配对逻辑时，运行 [test-local.ps1](test-local.ps1)，该脚本使用临时目录和模拟容器。

## 本地开发（宿主机运行 Go）

1. 本机联调或共享测试先按上文配对。仅在管理员已经分配静态令牌时手动复制 [.env.example](.env.example) 为 `.env` 并填入两项。使用 UTF-8 无 BOM，每行一个 `KEY=value`，不加引号。令牌使用 32 到 480 个可见 ASCII 字符，避免引号和美元符号，建议用 32 个随机字节的十六进制编码。
2. 在 `model-pricing-backend` 执行 `make dev`、`make run` 或 Git Bash 的 `bash scripts/dev-server.sh`。启动时只显示所选环境。没有文件时仍可开发其他功能，采集停用。脚本清除宿主机继承的采集地址、执行和反向令牌，仅在本机模式加载独立的 `.catalog-business.env`。直接运行 Go 则由调用者提供进程环境。
3. `.env.local` 存在时优先使用该文件的地址和令牌，只接受 `http://127.0.0.1:3080`。缺项或格式错误会阻止启动。要切回测试服务器上的 Agent，确认已配置 `.env`，将 `.env.local` 改名为 `.env.local.disabled` 并重启 BSS。恢复原名并重启即可切回本机。三个文件均由 Git 忽略。

## 本地开发（Docker 运行 BSS）

[本机 Docker 启动脚本](../local/start.ps1) 按 `.env.local`、`.env`、停用采集的顺序选择，只有本机模式加载反向业务令牌。手工使用其他 Compose 项目时，以下示例仅配置执行方向。保留原 Compose 项目、基础文件、其他覆盖文件和原有环境文件，一次只选一行，显式追加该行的 `--env-file` 和最后一个 `-f`。下表路径相对 BSS 仓库根目录。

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
