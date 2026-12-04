# 测试服告警接收配置（本地准备，未部署）

依据 2026-12-02 的测试服部署须知：主机 ysaitest01，10.19.218.33；BSS 使用 Nginx + systemd，服务名 model-bss，用户 dapp，工作目录 /app/model_bss。外部业务入口为 8081，后端仅监听 127.0.0.1:18081。本配置不使用 Docker，不改动已有监听、数据库、Redis、COS 或 DSH 配置。

## 已准备的文件

| 本地文件 | 后续批准部署时的目标 | 说明 |
| --- | --- | --- |
| model-bss.service.d/ops-alert-ingest.conf | /etc/systemd/system/model-bss.service.d/ops-alert-ingest.conf | 增量增加 EnvironmentFile，保留原有其他 drop-in |
| ops-alert-ingest.env.example | 不直接安装 | 公开模板，Token 故意留空，不含可用凭据 |
| .env | /app/model_bss/configs/ops-alert-ingest.env | 本地已准备的测试服专用凭据；禁止提交 Git 或放进公开发布包 |

本地准备命令：使用本机文档 Python 运行 ../prepare_systemd.py。该程序只校验模板和准备本地凭据；重复运行不轮换 Token，不联网、不调用 SSH、不部署、不执行迁移、不重启服务。

私有 .env 受本地文件权限限制并已被 Git 忽略；测试服凭据与当前本机 Docker 的 ../.env 独立。今后传到服务器时，建议 root:root、0600，由 systemd 读取后注入进程，不需要把文件开放为所有用户可读。不要把 Token 写进 YAML、systemd drop-in、群消息、截图、命令参数或公开文档。

## 计划的接收地址

http://10.19.218.33:8081/api/integration/ops-alert-windows

这是基于已有站点入口准备的地址，**不是已部署、已联调或已验证可用的接收地址**。调用方仍需能访问测试网段。现有 /api/ 代理可作为入口，不直接向调用方提供回环端口 18081；上线前核对实际代理路由及 Authorization 转发，不盲目新增重复 Nginx location。

当前地址为文档所记载的内网 HTTP，不是 HTTPS。Bearer 凭据属于敏感信息，不能将此地址作为公网明文接入方案；跨不可信网络使用时，先提供 HTTPS 或经批准的加密网络链路。

## 后续部署的前提（本次均不执行）

1. 获得部署批准，重新核对服务器服务、版本、网络和磁盘，备份程序、数据库及原有配置。
2. 发布包含告警接口的前后端代码。相同 HEAD 版本戳不证明服务器已包含本机未提交的告警代码。
3. 发布前重新核对测试服实际迁移版本，未安装旧告警迁移的环境正常迁移至 99：main 业务迁移为 88–91，告警迁移为 94–99。不要在测试服运行本地 v89→v91 或 v93→v99 兼容脚本，也不要通过 force 跳过迁移。已装旧告警迁移的特殊环境须先核对结构并单独处理。
4. 安全安装专用环境文件和本模块 drop-in，保留现有附件、COS、DSH 等配置；在批准窗口执行 daemon-reload 和重启 model-bss。
5. 经 Nginx 8081 验证：无 Token/错误 Token 返回 401，正确 Token 但参数不完整返回 400，错误来源返回 403；未配置返回 503。完成网络、有效报文及业务验收后，才向对方交付可用地址和凭据。

来源标识：wecom-channel-alerts。鉴权请求头：Authorization: Bearer <测试服专用Token>。告警、恢复使用来源自身的 source_incident_id 关联，来源编号不决定七维归组，具体字段见告警接收接口对接文档 01 v1.12。
