# 告警接收本地部署

测试服务器采用 Nginx + systemd，不是本机 Docker。对应的本地准备材料见 systemd/README.md；仅准备配置，不自动发布。请勿将下述本机 Docker 配置直接安装到测试服。

来源标识：wecom-channel-alerts。专用 Token 保存在本目录的 .env，通过 env_file 注入 API 容器，不使用员工账号，也不在页面显示。文件已配置 Git 忽略并限制为生成账号访问，不应加入代码提交或对外文档。

本目录 config.yaml 为当前本机 Docker 的 API 环境覆盖文件。后续更新镜像时保留该覆盖文件；不要单独用基础 Compose 配置重建 API 而漏掉来源配置。不同服务器需按实际目录和部署方式配置来源及凭据，不直接复用本机绝对路径。

接收路径：POST /api/integration/ops-alert-windows，鉴权 Authorization: Bearer <专用Token>。对外完整测试地址仍待服务器信息确认；localhost 只能用于本机验证。凭据通过安全渠道单独交付，不复制到群消息、日志或接口文档。

看板右上角「⋯ → 告警接收记录」可查询接收摘要，要求内部员工身份及 M12:V。摘要不含 Token、原始报文或内部 digest，也不是完整请求审计：同一消息的重送不新增记录，鉴权和参数失败不写入当前接收表。

模拟推送、真实入库、前端展示及恢复闭环的一键隔离验收，见 [全流程验证说明](verification.md)。

向当前本机 BSS 真实入库并保留多组模拟数据的结果及运行方式，见 [本地保留数据验收](local-simulation.md)。该流程需显式指定写入参数，不会自动清除模拟事件。
