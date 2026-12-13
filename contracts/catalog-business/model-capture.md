# BSS 模型抓取与审核

手动更新、DSH 模型抓取命令和 DSH 平台计划提交同一类批次。BSS 保存批次、厂商结果、候选值、对照版本、审核决定和入库回执。Agent 保存计划并执行官方采集。采集回传成功后，BSS 可以独立展示和审核。

## 员工接口

`/api/internal/model-capture` 延续现有 `catalog-update-v1` 响应结构。抓取范围包括在库模型、指定正式模型、指定厂商以及全部已接入厂商。内部员工可审核。发起抓取与正式入库分别沿用现有维护权限，确认入库使用相同请求的 `Idempotency-Key`。

| 请求 | 职责 |
| --- | --- |
| POST /tasks | 保存用户选择、请求标识和厂商任务 |
| GET /queue | 查询批次及模型候选，可按厂商筛选。带候选 ID 时返回字段和引用证据 |
| POST /decisions | 记录逐模型的字段采纳、拒绝或重新抓取 |
| POST /assist | 用候选 ID、版本及字段 ID 申请 DSH 辅助核对，BSS 从已存候选取证 |
| POST /sync | 在 BSS 事务内确认当前正式版本，合并尚未入库的已通过字段并生成回执 |

## Agent 接口

Agent 使用 BSS 采集服务凭据访问 `/api/agent/model-capture`。由 DSH 员工触发时使用员工会话。平台任务按固定计划触发标识提交，记录计划 ID 和应执行时间。

| 请求 | 职责 |
| --- | --- |
| POST /start | 接收 DSH 员工或平台计划的批次请求 |
| POST /claim | 上报 Agent 厂商能力并领取一个厂商任务。BSS 返回批次 ID、厂商、作用范围、相关正式模型的官方 ID 及本次领取标识 |
| POST /result | 回传相同批次、厂商和领取标识及结构化模型、字段证据和完成状态。重试同一交付应返回原结果 |

上游模型 API ID 保持原文。收到型号后，BSS 依据厂商和原始 ID 查找已确认映射或匹配正式记录。证据不充分或无法区分的型号进入核对。BSS 负责正式模型 ID、正式版本以及平台名称。供应商模型、资源及报价继续从现有正式模型路径读取。

## 比较与正式写入

BSS 用固定规则比较同一型号的结构化字段。Token 缩写规范化为整数，金额按十进制比较。价格匹配考虑计费项、币种、单位及计价基数和条件。相同价格的格式差异只展示为对照。缺失证据保留原资料。厂商来源冲突和现行正式字段无法表达的条件保留在候选。

核对弹窗可对有官方摘录的身份疑点、资料冲突和复杂计费按需调用 DSH 平台模型。BSS 只发送所选字段的官方摘录和必要对照，Agent 通过配置的模型返回说明、待核实问题和原文引用。引用须匹配给定摘录。BSS 迁移 000107 新增独立的 `capture_assistance` 表，保存请求员工、时间、候选和正式基线版本。字段审核状态、候选版本和正式数据继续走各自的流程。

可分别启用 BSS 的 `MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED` 和 Agent Web 的 `BSS_AGENT_MODEL_CAPTURE_ASSIST_ENABLED`。BSS 通过 `MODEL_BSS_AGENT_WEB_ORIGIN` 和现有采集服务凭据调用 Agent。模型不可用时，人工审核继续可用。相同候选版本重复打开时复用说明。

正式更新使用同一条 BSS 模型的版本条件和现有业务服务。已有正式标识与平台展示名通过标准模型维护流程调整，抓取页保留官方名称原文。已核验模型由维护人走现有维护及核验流程。新建前检查可能影响供应商当前 Excel 匹配的已有启用模型名称或调用标识。针对抓取候选的歧义处理仅发生在新入库入口。

同一候选允许分次入库。通过的字段可先同步，剩余字段继续待审。成功后将本次字段标为已入库，将正式模型 ID 与新版本记录为同一候选后续同步的基线。新候选首次入库需先通过原厂、官方 ID、名称和类型审核。

## 切换与历史

先在隔离环境应用 BSS 迁移 000106 和 Agent 迁移 000024。Agent 用待交付表保留尚未收到 BSS 回执的结果。该表可在回执成功后清理。验证手动和计划触发、回传、逐字段核对、正式新增或更新及故障隔离。现有 BSS 历史表继续按原权限只读查询。

切换时先处理旧在途任务，备份两个库。从 Agent 平台目录运行 `node scripts/export-shared-catalog.mjs <目录>/model-capture-history.json`，通过 Agent 的运行环境提供 `BSS_AGENT_DIRECTORY_DATABASE_URL`。在导出文件所在目录使用 `psql -f <BSS 后端目录>/scripts/import-model-capture-history.sql` 导入同环境 BSS。导入只写采集业务表，保留原审核决定和入库回执，已同步记录只作为历史。原 BSS 私人批次继续由旧的只读路径提供。

统一链路同时启用 BSS `MODEL_BSS_MODEL_CAPTURE_ENABLED=true`、Agent Web 与 Runtime `BSS_AGENT_MODEL_CAPTURE_ENABLED=true`，以及前端构建 `VITE_BSS_MODEL_CAPTURE_ENABLED=true`。Agent 继续使用现有 BSS 采集地址及双方对应的 `BSS_AGENT_CATALOG_BUSINESS_TOKEN` 和 `MODEL_BSS_AGENT_CATALOG_TOKEN`。设置 `BSS_AGENT_MODEL_CAPTURE_REVIEW_URL` 指向员工可访问的 BSS 工作台完整地址，带 `?catalogReview=1`。DSH 命令沿用 `BSS_EMPLOYEE_CRAWL_COMMAND_ENABLED=1`。

确认没有旧平台执行任务后运行统一模式。Agent Web 第一次上报厂商能力后即可创建任务。新版正式入库可单独用 BSS `MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED=true` 开启。回切前先暂停调度和入库，以免同一批次由两个处理方执行。保留正式模型和已提交审核历史。
