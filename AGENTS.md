# AGENTS.md

本仓库是 BSS 模型管理平台（Go + Vue3 + PostgreSQL）。
以下约定适用于所有 AI 编码/审核工具。

---

## 一、先读什么

| 场景 | 读这个 |
|---|---|
| **接手任何任务前** | `docs/onboarding.md`（架构、部署、十个高频坑） |
| **做 0.3.3 需求** | `docs/0.3.3/design/README.md` → 该需求的 `NN-*-设计.md` |
| **要写代码实现设计** | `docs/0.3.3/design/实现约定-给AI.md` |
| **要审核设计文档** | `docs/0.3.3/design/审核指引.md` |
| **跨需求对接** | `docs/0.3.3/design/接口对齐清单.md` |

---

## 二、铁律

```
1. 事实优先级：代码 > 数据库 > 产品文档 > 交互原型 > 设计文档
   设计文档里写"大概率已有 XX"是推测，动手前必须 grep/psql 验证

2. 改代码前先确认标识真实存在
   grep -rn "路由/字段" internal/...
   psql -c "select column_name from information_schema.columns where table_name='xxx'"

3. 只改设计文档「改动清单」里列出的文件；想动别的先说明

4. 数据库：不加设计里没有的字段/表/索引；不删有数据的列
   （本项目原则：改语义、改显示名，不删列）

5. 迁移必须幂等（IF NOT EXISTS）+ 带 down 脚本

6. 金额一律 decimal / numeric，禁止 float64
```

---

## 三、完成定义

```
□ 设计文档的改动清单全部完成
□ 验收要点逐条通过
□ gofmt -s 无输出
□ go build ./... 通过
□ go test -count=1 -vet=off ./internal/... 通过
□ npx vue-tsc --noEmit 无输出
□ npm run build 通过
□ git status 只含本任务的改动
```

**go test 必须在沙箱外跑**（沙箱内会崩 0xc0000409）。

---

## 四、Windows 环境注意

**Go 构建**：默认 GOCACHE 在 `AppData` 下会被拒绝访问，必须指定可写目录：

```bash
export GOCACHE=/c/tmp/gocache && mkdir -p $GOCACHE
CGO_ENABLED=0 GOTOOLCHAIN=auto go build -buildvcs=false ./...
```

中文输出乱码是终端编码问题，不是文件问题：

```powershell
# PowerShell
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

# cmd
chcp 65001
```

**更稳的做法**：不要依赖终端里的中文输出，用文件读取工具直接读文件。

仓库里有大量中文文件名（`交付反馈-*.md` 等），`rg`/`ls` 在 GBK 终端下必然乱码。

---

## 五、目录速览

```
model-pricing-backend/     Go 后端
  internal/api/            路由与 handler（router*.go 是路由事实源）
  internal/domain/         领域逻辑
  internal/infra/supplypg/ 数据访问
  migrations/              编号到 000112（生产已执行）

model-pricing-web/         Vue3 前端
  src/views/internal/      内部门户页面
  src/api/                 接口封装
  src/router/internal.ts   前端路由事实源

docs/                     文档
  0.3.3/design/           本次需求的设计文档
  onboarding.md           项目交接
```
