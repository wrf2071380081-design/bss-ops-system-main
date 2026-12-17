# 本机 Docker 开发环境

在 BSS 仓库根目录运行 PowerShell 命令。需要本机 Docker、Linux 容器和支持 `gw_priority` 的 Compose（建议 2.33.1 或更新）。首次构建需能拉取基础镜像、Go 和 npm 依赖。脚本只用于本机开发，端口绑定 127.0.0.1。

## 只运行 BSS 或使用测试服务器上的 Agent

只需要克隆 BSS。先按[共享接入说明](../model-capture/README.md)连接 VPN 并核验测试证书。首次运行初始化命令时按终端提示在测试服务器上的 Agent 员工页面确认一次配对码，脚本自动领取本机令牌。已有本机配对或手工配置时会保留原值。仅开发普通业务可以加 `-SkipSharedAgent` 跳过首次登记。

```powershell
.\deploy\local\init.ps1
# 以后启动、重建代码、停止分别使用
.\deploy\local\start.ps1
.\deploy\local\start.ps1 -Build
.\deploy\local\stop.ps1
```

默认 Web 为 http://127.0.0.1:5173/，API 为 http://127.0.0.1:8080/，PostgreSQL 使用 5433。首次运行可加 `-WebPort 5174 -ApiPort 8081 -DbPort 5434`。已生成的 [本机配置](.env.example) 由 `deploy/local/.env` 保存，重复执行沿用原值。这个文件只管理 BSS 端口和数据库密码。

启动时按 `deploy/model-capture/.env.local`、`deploy/model-capture/.env`、未配置的顺序选择。文件无效时停止并报告原因。Agent 离线时保留当前连接目标，其他 BSS 业务仍可运行。切换前先等现有任务结束，再按[联调说明](../model-capture/README.md)调整文件并重新运行启动脚本。

BSS 后端负责提交任务、轮询、取回结果和本地保存。已有内网 HTTPS 网关能转发全部采集路径且证书受 API 容器信任时可直接复用。组员电脑无需开放入站端口。测试服务器上的 Agent 发起的定时任务和对话仍指向测试 BSS。

## 两个仓库一起开发

首次部署可从同级 Agent 仓库直接启动两端。

```powershell
..\bss-ops-system-agent\enterprise\agent-platform\deploy\init-local.ps1
```

该命令配对两套独立令牌并调用本仓库初始化程序。默认项目为 `bss-local-main` 和 `bss-local-agent`，共用网络 `bss-agent-link`。若已有其他项目占用网络或端口，请保留旧项目和卷，使用独立目录与端口，并为两端指定相同的 `-Instance`。例如先在独立 BSS 仓库执行 `.\deploy\local\init.ps1 -Instance dev2 -ApiPort 8081 -WebPort 5174 -DbPort 5434`，再在对应 Agent 仓库执行 `.\enterprise\agent-platform\deploy\init-local.ps1 -Instance dev2 -AgentPort 3081`。此时网络为 `dev2-link`。后续启停仍传相同的实例名。

## 数据保护与故障排查

- 首次初始化仅在空 PostgreSQL 卷执行仓库的 up 迁移。迁移 000020 依赖历史演示报价，[演示脚本](demo-quote.sql)仅在新库为它准备数据。开发库使用固定短信模式，不得部署至服务器。
- 每次启动 API 前用只读连接执行 `scripts/check-migrations.sh` 并核对登记数量。缺失、失败或额外登记会阻止启动。已有库不自动补登、不自动重放 SQL。先备份、核实实际结构和迁移历史，再单独升级。
- `stop.ps1` 保留数据卷和文件。旧环境继续使用原项目及启动参数。切勿用本脚本覆盖旧库、删除密码文件或使用 `down -v`。
- 查看数据库日志可执行 `docker compose -p bss-local-main -f deploy/local/compose.yaml logs --tail 60 db`。用 `.\deploy\local\test-db.ps1` 在隔离环境验证数据库检查逻辑。
