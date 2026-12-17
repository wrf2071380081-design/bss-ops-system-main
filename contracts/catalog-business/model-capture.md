# BSS 模型抓取与审核

手动更新、DSH 模型抓取命令和 DSH 平台计划提交同一类批次。BSS 保存批次、厂商结果、候选值、对照版本、审核决定和入库回执。Agent 保存计划并执行官方采集。采集回传成功后，BSS 可以独立展示和审核。

## 员工接口

单个候选的审核详情返回 `fields` 和 `contextFields`。批次为价格专项时，`priceOnly` 为真。新模型的建档身份需另行勾选。核对界面根据类型补出的空行只供查看，不参与待审计数或提交。未取得的字段保留正式值。

正式模型身份、版本和访问权限都能核实时，详情可附带只读 `internalInfo`，其中 `standardModelId` 标识关联记录，`checkedAt` 是核验日期。有商业基准查看权限时，`pricingBasis` 可显示有效版本、币种和计价项数。以上资料不随审核决定写入。

`/api/internal/model-capture` 延续现有 `catalog-update-v1` 响应结构。抓取范围包括在库模型、指定正式模型、指定厂商以及全部已接入厂商。内部员工可审核。发起抓取与正式入库分别沿用现有维护权限，确认入库使用相同请求的 `Idempotency-Key`。

| 请求 | 职责 |
| --- | --- |
| POST /tasks | 保存用户选择、请求标识和厂商任务。试抓使用 `scope.kind=trial`，填写 `vendorName`、`officialUrl`，可填写 `catalogUrl`、`pricingUrl`，回执包含 `vendorId` |
| GET /queue | 查询批次及模型候选，可按厂商筛选。带候选 ID 时返回字段和引用证据 |
| POST /decisions | 记录逐模型的字段采纳、拒绝或重新抓取 |
| POST /assist | 用候选 ID、版本及字段 ID 申请 DSH 辅助核对，BSS 从已存候选取证 |
| POST /sync | 在 BSS 事务内确认当前正式版本，合并尚未入库的已通过字段并生成回执。新增候选可用 `identityOnly: true` 仅将已确认的原厂、官方 ID 和名称写入正式库 |
| POST /vendors/enable | 模型维护人员提交 `vendorId`、勾选的 `urls: string[]` 和 `priceRegion`（`CN_MAINLAND` 或 `INTERNATIONAL`）。至少一个已核验入口必须有官方型号原文证据 |

试抓厂商先进入共享审核。启用后才会出现在厂商选择列表，以及后续的全量和定时采集范围。试抓与启用分别记录在采集模块，正式模型仍经原有审核及入库流程。

试抓结果通过 `snapshot.sourceProfile` 提供 `sources`（最多 64 项）和 `priceRegion`。每项包含 `url`、`kind`（`catalog`、`pricing`、`release`、`api`、`detail`、`docs` 或 `mcp`）、`verified`，已核验的 MCP 可附只读工具名称 `tools`。审核队列在 `vendorRuns[].sourceProfile` 展示这些入口。BSS 用该批次的官方 ID、原文、时间、摘要和来源地址计算 `identityEvidence` 并在启用时复核。员工可同时确认待核实的外域地址，未确认前不访问。

启用后 `capture_vendors.onboarding` 保存选中入口、未选的 `excludedUrls` 和价格区域，后续抓取及智能补全通过 `vendorSource` 复用。原试抓批次在队列中显示已选入口和 `confirmed: true`。国内厂商限定中国大陆人民币公开价，区域未知（`UNKNOWN`）时试抓价格只供参考，确认区域后重新抓取才能审核新价格。

## 对话价格更新与手动补全

两种操作均要求员工拥有 `M1:E`，复用 BSS 员工会话。全量价格更新由 `POST /api/agent/model-capture/start` 携带员工身份和 `scope: {"kind":"prices"}` 发起，覆盖 BSS 已启用的厂商。新型号有可审价格时保留建档身份项。其他字段继续由常规采集维护。

| 员工请求 | 返回内容 |
| --- | --- |
| GET /api/internal/model-capture/prices/{batchId} | 仅发起人可查。进度、按计费项统计的上涨、下降、新增、持平及待核实数量，按模型统计的未取得价格数，以及变更示例 |
| POST /api/internal/model-capture/prefill | `name`、`officialId` 至少提供一项，空白视为未填。弹窗须选择 `company`，对话可推断厂商。`modelType`、`officialUrl` 选填 |
| GET /api/internal/model-capture/prefill/{taskId} | 仅发起人可查。返回 `taskId`、`status`、可选提示、`issues`、歧义选项或模型草稿。匹配已有记录时可带 `existingModelId` 和 `differences` |

仅名称命中在库记录时，BSS 可给 Agent 传 `officialIdHint` 作为搜索线索，保留员工实际提交的 `officialId`。名称与 ID 冲突或有多个可能版本时返回 `AMBIGUOUS` 和 `choices`，等待选择。用于展示的占位名称不能自动写入草稿。手动新增保存仍要求厂商、类型、名称和官方 ID 齐全。

`officialUrl` 仅用作本次查询的线索。仅允许厂商登记范围内的公开 HTTPS 文档，链接不适用时继续从官方入口查找。准确匹配单一型号后，`RUNNING` 可携带递增的 `revision` 和当前累计 `model` 快照。客户端按任务和版本去重，保留人工编辑，变更型号或链接后丢弃过期结果。旧版仅返回终态草稿也可使用。输入模态允许 `FILE`，输出模态及模型类型不使用该枚举。智能补全不会修改商业计价基准。

BSS 通过独立执行凭据向 Agent Web 的 `POST /internal/bss/model-capture/prefill` 传递由服务端确定的 `actorId` 和型号线索，查询时只传 `actorId`、`taskId`。状态包括 `QUEUED`、`RUNNING`、`SUCCEEDED`、`AMBIGUOUS`、`FAILED`。任务结束后在同一 Agent Web 进程保留 30 分钟。补全结果不写共享审核队列。弹窗只更新草稿，正式写入仍经原有手动保存流程。

## 全部在库模型

手动更新提交 `scope.kind=all`。BSS 优先使用已确认的原厂映射，再按厂商及别名和官方 ID 定位。全厂商发现、平台定时发现和指定单模型的范围保持独立。

- `GET /queue` 可返回 `inventoryPreview`，包含在库总数 `total`、可定位数 `locatable`、跳过数 `skipped` 和 `reasons[]`。每项含 `code`、`reason`、`count`，原因按厂商未接入、未启用、缺少官方 ID、映射冲突分类。预览仅供参考，任务创建时重新计算。
- 新在库批次保存创建时的 `inventoryPreview`。批次和各 `vendorRuns[]` 的 `coverage` 按正式模型去重。目标数 `target` 等于成功 `succeeded`、未匹配 `unmatched`、失败 `failed` 和待处理数之和。跳过的模型不计入目标。成功表示已收到可关联的型号，不代表所有规格和价格均已取得。旧批次缺失的统计不按零处理。
- 提交任务时， `job.modelIds` 限定本厂商的原厂 ID。可选 `job.targetModels[]` 逐项使用 `officialId` 标识任务内原厂 ID，并提供名称、厂商、类型及过滤后的官方来源。缺少提示时仍按任务 ID 采集。链接必须通过原厂地址校验。
- BSS 拉取并校验结果时只接受原厂 ID 精确命中且能关联到目标正式模型的资料。相似版本、重复 ID 和范围外型号不得生成新增候选。多个已确认别名指向同一模型时只计一次成功。厂商执行失败时未取得的目标计为失败，厂商已执行但未核实的目标计为未匹配。未取得资料不清空原值。

## Agent 接口

首轮厂商任务全部结束后，BSS 在同一事务内为 `vendors`、`discover`、`all`、`prices` 批次的可重试失败厂商重新排队一次。已交付候选的厂商、部分完成和成功结果保持原状。Agent 通过 `snapshot.failure` 提供分类、耗时、可选 HTTP 状态和 `retryable`。明确标为 `false` 时跳过重试。重试使用新的尝试标识，原结果仍可幂等读取，查询结果的 `vendorRuns[].autoRetried` 标明重试进度。

### 同环境业务触发与独立执行

DSH 员工对话和平台计划经 `POST /api/agent/model-capture/start` 向本环境 BSS 创建批次。使用反向业务凭据，员工手动触发另带本环境员工会话，计划任务带计划 ID 和应执行时间。

所有批次均由所属 BSS 后台调度。BSS 访问 Agent Web 的 `/internal/bss/model-capture`，使用独立 `Authorization: Bearer <执行令牌>`。每个 BSS 实例对应独立的稳定客户端 ID，由服务端按令牌确定。Agent 无需回调开发机。停用旧版领取与回传接口。

仅共享测试环境可启用开发机自助配对。初始化脚本向 `POST /internal/bss/model-capture/enroll` 发送空正文和 `Authorization: Pair <32 字节随机值的十六进制表示>`。这个临时值只保留在发起进程中。202 返回 `code` 和 `approvalUrl`，脚本每 3 秒使用相同请求查询一次。员工在测试 Agent 的 `/employee/capture-pair` 确认配对码，服务端重新向配对的 BSS 校验员工会话与 M1:V、M1:E 权限。五分钟内确认后，下一次查询返回 200 和 `token`，只能领取一次。脚本成功验证能力后保存令牌，后续仍用原有 Bearer 协议。每次新授权独立分配客户端，有效期 30 天。配对码只保存在单个 Web 进程，重启后重新配对。静态客户端和生产部署不依赖登记接口。

| 相对路径 | 职责 |
| --- | --- |
| GET /capabilities | 返回 `protocol: capture-execution-v1`、`vendors` 与 `supportsVendorSources: true`。BSS 检查协议并刷新厂商能力 |
| POST /execute | 提交 `{protocol,job}`，最多 8 MiB。job 包含 batchId、vendor、scope、modelIds、attempt（UUID），可携带已有型号、已确认来源及缺失提示。试抓及已启用的自定义厂商带 vendorSource |
| GET /execute/{taskId} | 与提交返回相同的 `{taskId,status,count}`。状态为 QUEUED、RUNNING、SUCCEEDED、PARTIAL、FAILED 或 CANCELLED |
| GET /execute/{taskId}/result?offset=0 | 成功、部分成功或失败时返回 `{result,nextOffset?}`。按 nextOffset 取下一页。首页含摘要和可选快照，后续页摘要为空且无快照。每页最多 20 个型号、4 MiB，总计最多 64 MiB |
| POST /execute/{taskId}/cancel | 取消所属任务，已有终态的任务保留结果 |

同一客户端以 `job.attempt` 为任务 ID。重发相同内容返回原任务，内容变化返回 409。未授权返回 403，跨客户端或已过期返回 404，队列已满返回 429。Agent 单进程使用持久卷中独立的 `capture-execution-v1` 目录，重启后重新调度未完成采集，每客户端最多同时执行 2 个任务，全局 4 个。终态保留 24 小时。

BSS 发送前保存目标和请求。中断后按原任务继续查询，逐页校验批次、厂商、尝试 ID、状态和数量。完整拉取后由本地事务处理候选和审核。浏览器断开不影响批次执行。切换目标前排空在途批次。

仅当 `scope.kind=model` 时，提交的 `job.targetModel` 可附带当前正式模型的 `name`、`company`、`officialId`，以及可选的 `modelType`、`nativeIds` 和 `sources`。`nativeIds` 只包含该厂商与该模型已确认的原始 ID。`sources` 每项只含 `kind` 和 `url`，限官网、官方文档或官方定价的公开 HTTPS 链接，排除用户凭据、查询参数和片段。提示读取失败或超时时省略 `targetModel`，任务范围和原有 `job.modelIds` 不变。

上游模型 API ID 保持原文。收到型号后，BSS 依据厂商和原始 ID 查找已确认映射或匹配正式记录。证据不充分或无法区分的型号进入核对。BSS 负责正式模型 ID、正式版本以及平台名称。供应商模型、资源及报价继续从现有正式模型路径读取。

## 比较与正式写入

BSS 用固定规则比较同一型号的结构化字段。Token 缩写规范化为整数，金额按十进制比较。价格匹配考虑计费项、币种、单位及计价基数和条件。相同价格的格式差异只展示为对照。本轮无有效值时保留原资料。已经抓到且可写入的字段如果只缺原文证据，返回 `requiresConfirmation: true`，员工核对后可在审核请求对应模型的 `acknowledgedFieldIds` 中确认这些字段。厂商来源冲突、身份歧义及正式字段无法表达的条件仍留在候选中。

核对弹窗可对有官方摘录的身份疑点、资料冲突和复杂计费按需调用 DSH 平台模型。BSS 只发送所选字段的官方摘录和必要对照，Agent 通过配置的模型返回说明、待核实问题和原文引用。引用须匹配给定摘录。BSS 迁移 000115 新增独立的 `capture_assistance` 表，保存请求员工、时间、候选和正式基线版本。字段审核状态、候选版本和正式数据继续走各自的流程。

可分别启用 BSS 的 `MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED` 和 Agent Web 的 `BSS_AGENT_MODEL_CAPTURE_ASSIST_ENABLED`。BSS 通过 `MODEL_BSS_AGENT_WEB_ORIGIN` 和独立执行凭据调用 Agent。模型不可用时，人工审核继续可用。相同候选版本重复打开时复用说明。

Agent 已配置 DSH 平台模型时，新版采集可在固定解析之后调用模型补查官方规格和计费，或对已知官网表头变化做受验证的修复。计费补查须核对原始型号、原文和来源哈希，未经过规则解析的计费只作为结构化审核参考。可以用 Agent Web 的 `BSS_AGENT_MODEL_CAPTURE_EXTRACTION_ENABLED=false` 单独关闭抓取期间的模型调用。单模型审核弹窗会优先分析至多三条适合核对的差异，公式和金额仍以固定比较结果及官方证据为准。其他候选、审核及供应商业务不等待模型。

正式更新使用同一条 BSS 模型的版本条件和现有业务服务。已有正式标识与平台展示名通过标准模型维护流程调整，抓取页保留官方名称原文。已核验模型由维护人走现有维护及核验流程。新建前检查可能影响供应商当前 Excel 匹配的已有启用模型名称或调用标识。针对抓取候选的歧义处理仅发生在新入库入口。

同一候选允许分次入库。通过的字段可先同步，剩余字段继续待审。成功后将本次字段标为已入库，将正式模型 ID 与新版本记录为同一候选后续同步的基线。首次建档需确认原厂、官方 ID 和名称。类型尚未核实时先建档为未启用，运营标准模型列表显示「类型待补齐」。运营后来确认有据的类型并同步时，在同一条记录补齐并启用。供应商选型沿用现行查询范围。

## 切换与历史

先在隔离环境按序应用 BSS 主线迁移至 000113（授信状态及合同结算币种），再应用模型抓取迁移 000114、000115、000116 和 Agent 迁移 000024。切换前排空旧版待交付表并保留历史数据。验证手动和计划触发、回传、逐字段核对、正式新增或更新及故障隔离。现有 BSS 历史表继续按原权限只读查询。

仅已执行旧版模型抓取 000106–000108 或 000113–000115、且尚无主线授信状态和合同结算币种列的库：暂停写入并备份，在常规迁移前从 BSS 后端目录对该库运行 `psql -X -f scripts/upgrade-legacy-model-capture.sql`。脚本按旧结构校验，补齐主线迁移和缺失的抓取迁移，在同一事务中补齐授信状态、约束、索引与合同结算币种后逐条登记到 000116。仅适用于单行旧版本记录，已逐条登记的库应先核对历史记录。普通主线库不要运行此脚本；不可直接强制改版本号或回退删除已有抓取表。

切换时先处理旧在途任务，备份两个库。从 Agent 平台目录运行 `node scripts/export-shared-catalog.mjs <目录>/model-capture-history.json`，通过 Agent 的运行环境提供 `BSS_AGENT_DIRECTORY_DATABASE_URL`。在导出文件所在目录使用 `psql -f <BSS 后端目录>/scripts/import-model-capture-history.sql` 导入同环境 BSS。导入只写采集业务表，保留原审核决定和入库回执，已同步记录只作为历史。原 BSS 私人批次继续由旧的只读路径提供。

采集统一使用 BSS `model-capture` 接口，不需要前端本地配置或版本开关。BSS 使用 `MODEL_BSS_AGENT_WEB_ORIGIN` 和 `MODEL_BSS_AGENT_EXECUTION_TOKEN` 连接 Agent Web，后者通过 `BSS_AGENT_EXECUTION_CLIENTS` 登记各客户端。仅同环境 DSH 反向调用时，Agent Web 通过 `BSS_AGENT_GO_ORIGIN`（缺省使用 `BSS_EMPLOYEE_AUTH_ORIGIN`）访问 BSS。为 BSS API 的 `MODEL_BSS_AGENT_CATALOG_TOKEN` 和 Agent 的 `BSS_AGENT_CATALOG_BUSINESS_TOKEN` 配置相同的独立随机凭据，至少 32 个字符。将 `BSS_AGENT_MODEL_CAPTURE_REVIEW_URL` 设为员工可访问的 BSS 工作台地址，带 `?catalogReview=1`。

停用旧任务执行器，核对 Agent 库 `agent_catalog.shared_schedule` 的周期和启停状态。BSS 主动取得 Agent Web 厂商能力后即可创建任务。正式入库仍要求员工权限及 BSS 独立写入许可 `MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED=true`。旧接口只保留已授权的历史查询。
