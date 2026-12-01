# v2 开发 Onboarding（新会话必读）

> 面向接手 v2（对齐产品 v0.2.3）的开发会话。读完本文再看具体任务提示词。
> 最后更新：2026-11-30

## 1. 一句话现状

主链路（供应商申报 → 连通测试门禁 → 审批分派 → 技术接入 → 资源 → 客户报价）已跑通并部署；
**尚未对齐产品 v0.2.3 的主体身份、商务结算、待办投影**，这就是本期 v2 要做的事。

## 2. 代码与部署

| 位置 | 说明 |
|---|---|
| `C:\dongxin\bss-ops-system` | 主仓库（前后端同仓），**不要动 `C:\dongxin\model_bss`（已归档）** |
| `model-pricing-backend` | Go 1.26 + Gin + GORM + PostgreSQL |
| `model-pricing-web` | Vue3 + TS + Pinia + Element Plus |
| `model-pricing-backend/docs` | 现行文档：`README.md` 文档地图、`部署与运维.md`、`接口文档.md`、`ui-ux-guideline.md` |
| 测试服务器 | `10.19.218.33`，systemd `model-bss`，nginx 8081 |
| 发布 | `bash scripts/deploy.sh <tag>`（会自检是否落后 origin/main） |

**开新会话前先执行 `git status`，工作区必须干净**；不要执行 `git pull` / `git fetch` 以外的远端操作，代码由用户自己同步。

## 3. 已实现（不要重复造）

- 供应商登录/注册、准入测试配置组（URL + Key）
- 申报：行级配置组、连通性测试（`protocolprobe`）、**提交门禁 = 全部 PASS**
- 审批与分派、技术接入、资源 `ADMITTED`
- 资源可报价判定：`quote_readiness{eligible, blocked_reasons, warnings}`
- 客户报价（含 XLSX 导出接口、floor 校验）
- 附件：本地目录 / 腾讯云 COS 双后端（`F12AttachmentCOSStore` + 本地兜底）
- 压测参数读平台模板（缺模板 503，不静默兜底）
- 部署：并行构建、`-s -w`、版本自证、落后远端拒绝发布

## 4. 产品基线 v0.2.3 的关键规则（必读）

### 4.1 主体身份（R2/R3/R21）

- 供应商、客户**各自独立主体池**；名称（含曾用名）+ 企业注册编号（= 统一社会信用代码）**池内全域查重**
- 任一冲突拒绝新建；历史重复原样保留，**不自动合并**
- 三条创建路径共用同一校验：内部新增 / 自主注册 / 客户首次报价导出建档
- **不做**主体合并 UI

### 4.2 商务属性（R5/R6/R24）

```
主体属性 subject_attribute  : 国内主体 / 海外主体   ← 单值，必填，不预选
主体结算币种 settle_currency: 国内=CNY，海外=USD   ← 由属性派生，不可独立编辑
税率 tax_rate                : 初始 国内 6% / 海外 0%，可授权编辑
模型计价币种                 : 由**业务平台**决定（国内平台 CNY / 海外平台 USD）
```

**三者不可混用**：主体属性 ≠ 业务平台 ≠ 资源部署节点。一个主体只有一个属性，但可关联国内+海外两个业务平台。

- 不自动换汇；不跨币种汇总
- 税率**不参与**客户模型逐资源毛利计算
- 历史缺属性 → 显示「待核对」，不补造

### 4.3 合同与授信（R6/R16/R17/R19/R30）

- 首次接入时完成；之后由有权内部人员在「档案与办理」维护（新增/续版/删除），不走审批
- 续版沿用资料身份存新版本，旧版本、旧附件、操作历史保留；删除 = 退出有效集合
- 金额按**主体结算币种**记录；**适用业务平台**独立确认（授信可两份：国内平台 / 海外平台）
- 一个主体**一份有效合同**；办理事项内上传需核对主体/类型/平台/指定办理人

### 4.4 工作台待办（R28/R29/R43–45）

- **待审批**：责任显示「超级管理员」角色，不绑人；多名超管同时可见同一条，合并查询按源单据去重
- **已分派办理**：仍是具体人（`assignee_id`），分派后固定不可改派
- 查看他人待办只读，不获得写权

### 4.5 已取消（**不要恢复**）

| 已取消 | 说明 |
|---|---|
| 客户供应资源绑定 / 增绑 / 资源级启停 / 来源配置维护 | 归外部生产平台 |
| 客户零可用风险与恢复公告 | 停止推导，历史留存 |
| 模型新增申报的业务草稿、关联重报 | 空白独立申报 |
| 申报表单中的特殊报价、11 项质量承诺 | 已退出该表单 |

## 5. 红线

1. **金额一律 decimal 字符串**，禁止 float64；系数保留 4 位、倍率最多 3 位（向上取整）。
2. 迁移编号**先 fetch 远端**取最大号再建，服务器无 migrate CLI：`psql -v ON_ERROR_STOP=1 --single-transaction -f`。
3. 不可变版本：换版插新行，旧行保留，不改历史。
4. 提交/审批类写接口必须幂等（`Idempotency-Key`）。
5. 前端判定只信后端字段，不在前端组合推断业务状态。
6. 门禁：`gofmt -s`、`go build ./...`、`go vet`、`vue-tsc --noEmit` 全过；`git status` 只含本批产物。

## 6. 交付格式

```
1) 改了什么（按文件/接口列）
2) 自测命令与结果（贴输出）
3) 迁移编号与是否已在服务器执行
4) commit hash
5) 未做/风险
```

## 7. 与产品契约的关系

产品权威文档在 GitHub `token-operations-demo-c29c1b39` 的 `v0.2.3` 提交下：`domain-rules.md`、`07-permission-and-responsibility-matrix.md`、`12-page-and-interaction-contracts.md`、`token-ops-commercial-billing-contract-v1.md`。

**冲突时以规则编号为准**，不要用 Demo 的默认值替代业务规则。

## 8. 执行环境与 agent 无关性

本文与具体 agent / 模型无关，任何能读写文件并执行命令的助手都可接手。环境要求：

| 依赖 | 要求 | 用途 |
|---|---|---|
| Shell | Windows + Git Bash（POSIX sh） | `scripts/deploy.sh` 是 bash 脚本，cmd/PS 跑不了 |
| Go | 1.26（`GOTOOLCHAIN=auto`） | 后端构建 |
| Node | LTS + npm | 前端构建、`vue-tsc` |
| ssh/scp | `~/.ssh/id_rsa` 且免密 | 发布与服务器排查 |
| psql | 本地不需要，走 `ssh dapp@10.19.218.33 'sudo -u postgres psql ...'` | 迁移与数据核查 |

对 agent 的硬性要求：

1. **不要执行 `git pull`**：允许 `git fetch`（只读）和 `git rebase origin/main`，前提是工作区干净。
   原因：本地凭据在用户手上，非交互 pull 可能卡在认证或冲突；`deploy.sh` 已内置 fetch + behind 检查，发布不需要人工 pull。
2. **只提交、不推送**：交付给 commit hash，由用户决定何时 push（网络不稳时推送会反复失败）。
3. 禁止 `git push --force`、`reset --hard`、`checkout --`。
4. 不改 `configs/config.yaml`，不把密钥写进仓库或日志。
5. 交付前自跑并贴输出：`gofmt -s -l`、`go build ./...`、`go vet ./...`、`vue-tsc --noEmit`。

## 9. 技术办理的顺序（先挂证据，再完成办理）

内部补测与「完成技术办理」有固定顺序，写在这里是为了不再靠口口相传：

1. 审批通过后资源进入 `PENDING_TEST`，此时 CONFIG 节点 `IN_PROGRESS`，**只有该节点办理人**能发测试、能挂证据；
2. 先跑**连通 + 压测**（两者都要，成对才有效），再调
   `POST /api/internal/resources/:id/refresh-test-evidence`（`expected_revision` + `reason`）；
3. 证据挂上之后，再调 `POST /api/internal/resources/:id/admit` 完成技术办理（CONFIG 置 `COMPLETED`）。

**顺序反了会怎样**：`admit` 把 CONFIG 置 `COMPLETED` 后，`RefreshEvidence` 的严格口径（办理人 + 节点在办）
不再满足，办理人自己也会拿到 403。

**已经反了怎么办（合规出口）**：资源 `ever_admitted=true` 且**尚无有效证据**时，持 `M1:E`（平台管理员）
可以对同一资源补挂**一次**，操作会写一条 `ATTACH_TEST_EVIDENCE_POST_ADMISSION` 审计（谁、何时、为什么）。
证据内容不接受客户端指定，仍由服务端按申报行上的一对 job 配对；证据已存在后该出口自动关闭。

> 内部补测打的**是供应商申报时提供的那套 URL/Key**（申报行快照，其次配置组当前值）。
> `test_platform.internal_base_url/internal_api_key` 是规则 11 第三阶段的**运营测试**账号，
> 只在没有供应商目标时兜底；用它会得到 `target_source=OPERATOR_FALLBACK`，
> 指纹与申报行不同源，成对证据判不成 valid —— 不能用来满足准入/报价。
