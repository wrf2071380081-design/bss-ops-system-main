# 新人上手指南

> 读完这一份就能开工。**先看第 0 节**，再看自己负责的那块。
> 最后更新：2026-12-15。历史文档在 `docs/_archive/`，**不要按那里面的内容写代码**（多数已失效）。

---

## 0. 五分钟版

```
这是什么：BSS 模型管理与定价系统（Go + Vue + PostgreSQL）
管什么：  标准模型目录 → 供应商申报/报价 → 测试与接入 → 客户报价 → 审批 → 开通
现在状态：v0.3.3 需求已出（docs/0.3.3/），当前代码是 v0.2.x 基线
你该做：  按 0.3.3 需求改造，先看 docs/0.3.3/ 和"与现状差距"那节
```

**三条最重要的纪律**：

1. **金额一律 decimal 字符串**，禁止 float64
2. **不可变版本**：改配置 = 旧版置失效 + 插新版，不原地改
3. **不信文档，只信真库**——文档写的字段/表可能已经不在

---

## 1. 环境

### 三套环境

| 环境 | 地址 | 用途 |
|---|---|---|
| **生产** | `http://175.178.180.116/` | 对外，**动之前必须备份** |
| **测试** | `http://10.19.218.33:8081` | 需企业 VPN；内有测试数据 |
| **本地** | `127.0.0.1:8080` + docker PG `5433` | 日常开发 |

### 本地起服务

```bash
# 数据库（docker，需先启动 Docker Desktop）
docker start model_bss_pg          # host 5433 / db model_bss / user app / 无密码

# 后端
cd model-pricing-backend
bash scripts/dev-server.sh         # 读 configs/config.yaml，可用 make dev

# 前端
cd model-pricing-web
npm run dev                        # 5173，代理到 8080
```

### 配置要点（`model-pricing-backend/configs/config.yaml`）

```yaml
db:
  host: 127.0.0.1 / port: 5433（本地）
test_platform:
  base_url: https://llm-inspector-cn.ayakurayuki.cc   # 公网，不用连 VPN
  token:    cons-...                                   # 找负责人要
  stress_template: "bss压力测试02"
sms:
  mode: fixed      # 本地用固定码，别用 real（会真发短信扣费）
```

> `configs/config.yaml` **不在 git 里**（含密钥），需要找负责人要一份。

模型采集按[联调场景](../deploy/model-capture/README.md)选择配置。所有组员都可以用 `deploy/model-capture/.env` 连接共享测试 Agent，或用同目录的 `.env.local` 联调本机 Agent。`make dev` 和 `make run` 优先读取 `.env.local`，Docker 需显式选择配置，直接执行 `go run ./cmd/server` 不加载这两个文件。

---

## 2. 部署

### 铁律

```
① 前后端必须同时发（只发一边会出现"页面调旧接口"）
② 迁移只能用 psql 手跑（服务器没有 migrate CLI）
③ 后端在服务器上编译（本地交叉编译也行，但服务器脚本已备好）
④ 前端必须本地构建（服务器内存小，跑不动 vite）
```

### 后端

```bash
# 打包（只含已提交代码）
git archive --format=tar.gz -o /tmp/src.tar.gz HEAD:model-pricing-backend
scp /tmp/src.tar.gz <server>:/tmp/

# 服务器编译（腾讯云有 /tmp/tc-build.sh，注意它会 sed go.mod 的 1.26.0 → 1.26）
ssh <server> "bash /tmp/tc-build.sh"

# 替换 + 重启
ssh <server> "sudo cp /tmp/bss-server-new /opt/bss/bin/server.new &&
  sudo chmod 755 /opt/bss/bin/server.new &&
  sudo mv -f /opt/bss/bin/server.new /opt/bss/bin/server &&
  sudo systemctl restart bss && systemctl is-active bss"
```

### 前端

```bash
cd model-pricing-web
npm run build && rm -f dist/mockServiceWorker.js
tar czf /tmp/web.tar.gz -C dist .
# 腾讯云：解到 /opt/bss-web/dist，保 755，reload nginx
# 测试服务器：解到 release 目录，切 current 软链
```

### 迁移

```bash
scp 000XXX_xxx.up.sql <server>:/tmp/
ssh <server> "sudo -n -u postgres psql -d model_bss -v ON_ERROR_STOP=1 -f /tmp/000XXX_xxx.up.sql"
ssh <server> "sudo -n -u postgres psql -d model_bss -c 'UPDATE schema_migrations SET version=XXX, dirty=false'"
```

**注意**：有些表是 `postgres` 建的，`model_bss` 用户改不了（会报 `must be owner`）——**这类迁移要用 `sudo -u postgres` 跑**。

---

## 3. 业务口径（写代码前必须知道）

### 三个系统分工

```
BSS 营帐（本项目）  管钱：主数据 + 双边定价，唯一权威源
llm-inspector       管质量：连通性/压测
Agent 网关          管杠杆：智能体调用
```

### 不可变版本

```
任何"配置类"数据（价格、成本、模型资料）都是：
  version_no + valid_from/valid_to + is_current
  改 = 旧版置 is_current=false + 插新版
  值没变 = 不建新版本
```

### 成本与定价

```
成本基线 unit_cost = unit_price × (1+loss_rate) × (1+channel_rate)
底价     floor     = unit_cost / (1 - min_gross_margin)
四因子   价格 .55 / 稳定 .25 / 配额 .12 / 兼容 .08
主供应商 Total 最高者；平手按成本升序 → id 升序
```

**注意口径边界**：上面是**成本域（M5）**的算法。
**报价明细（M9）不用它**——报价里的「采购价」= 官方基准价 × 采购系数（`resource.coefficient`），
两者是两套东西，不要混用。

### 角色（2026-12-11 收敛后只有 6 个）

```
LEADER    领导：全权限 + 审批 + 账号管理
SALES     销售：客户、报价
OPS       运营：标准模型、成本、资源
FINANCE   财务：结算、汇率锁
TECH      技术：接口配置、接入
BUSINESS  商务：采购、合同授信
```

**互斥**：SALES ↔ OPS、SALES ↔ BUSINESS（防自己定价自己卖）

### 数据可见性

```
看：全开（内部有 audit_log 可追溯）
改：按责任（主体责任人 / 当前办理人 / LEADER / OPS）
```

**没有 data_scope 了**（2026-12-14 删除，它从来没生效过）。

### 压测判定

```
通过 = 有效成功率 ≥ 99.5%
**不看**平台的 pressure_passed（它把 RPS 混进去算）
```

### 待办

```
审批类：责任人是「领导岗位」（LEADER 池，谁办都行）
其他类：指派到具体人
已办只算自己办过的；别人办完不进你的已办
```

---

## 4. 代码地图

### 后端

```
cmd/server/            启动、依赖注入（runtime 文件按域拆分）
internal/api/          HTTP 层：路由 + handler + DTO
internal/domain/       业务规则（不碰 SQL）
internal/infra/        基础设施：PG 读写、测试平台、COS
internal/repo/         查询仓储（GORM + 原生 SQL）
pkg/perm/              权限点 + 角色判定（唯一事实源，启动时校验库）
```

**关键约定**：

```
pkg/perm/perm.go      60 个权限点 M1-M12 × {V,E,A,C,P}，启动时 ValidateInDB
middleware.OperatorFrom(c)   取当前操作员（角色集合在这里）
repo 层的行级过滤靠 OperatorFrom 拼 WHERE
pkg/fieldmask.Apply   按角色删敏感键（只删不脱敏）
```

### 前端

```
src/views/internal/     内部门户（按域分目录）
src/views/supplier/     供应商门户
src/domain/labels.ts    所有枚举的中文名（**历史 code 要保留**）
src/stores/session.ts   权限快照（改角色要重新登录才生效）
```

### 四个门户隔离

```
/api/internal  /api/supplier  /api/customer
portal_type 物理隔离，中间件按门户拦
```

---

## 5. 十个高频坑（都踩过）

| # | 坑 | 说明 |
|---|---|---|
| 1 | **`ErrReadContract` 文案误导** | 全仓 550 处 return 它，报这个不一定是模型坏了 |
| 2 | **手工插标准模型要核对 jsonb 类型** | `api_access` 等应为 `array`，DDL 默认 `'{}'` 不可信，写成 object 会整行「资料异常」 |
| 3 | **snapshot 里也有一份 official_id/name** | 只改表列不改 snapshot，详情接口返回旧值 |
| 4 | **「资料异常」≠「待补齐」** | 前者=读不出来（结构坏），后者=字段空（运营问题） |
| 5 | **压测模板参数启动时拉取** | 平台改模板 → 必须重启服务 |
| 6 | **go test 在沙箱内崩 0xc0000409** | 必须沙箱外跑 |
| 7 | **改 role_permission / 角色要重新登录** | 权限快照在会话里 |
| 8 | **迁移 owner 问题** | 老表是 postgres 建的，改动要用 `sudo -u postgres` |
| 9 | **配置组未选协议** | 平台会按默认（含 Anthropic）探测，上游不支持就 404/inconclusive |
| 10 | **file_id 是 path 形式** | `contracts/2026/12/xxx.pdf`，不是 `f12:v1:<hex>` |

---

## 6. 0.3.3 要做什么（重点）

**完整需求见 `docs/0.3.3/`**（需求清单 + 变更说明 + 原型 HTML）。这里只说**和当前代码差别最大的三处**：

### ① 配置组 → 逐行（需求 01，P0）

```
现在： test_config_group 一组 = URL+Key+手选协议，组内模型继承
改后： 统一模型表，每行独立填 URL/Key/系数
       协议由系统自动识别（不选手填）
       改某行 URL 只让该行失效（不是整组）
```

**影响**：`submission_row` 要挂 URL/Key，`test_config_group` 降级为历史兼容。

### ② 币种从主体下沉到单据（需求 10，P0）

```
现在： 主体有一个"结算币种"，合同/授信从它派生
改后： 合同填合同币种、授信填授信币种，各自独立
       模型计价仍按平台：国内 CNY / 海外 USD
```

**影响**：`contract` / `credit` 加币种列，主体币种字段退出。

### ③ 报价单不再有版本（需求 07，P0）

```
现在： 同编号可"编辑并重新导出" → v1/v2
改后： 每次导出独立编号，原单不可变
```

**影响**：报价单生成 + 审批引用要改成"引用具体单号+模型行"。

### 开发顺序（按依赖）

```
基础：10（币种）+ 01/04 的检测契约
   ↓
供应商链：01 → 03（04 协同）；02、05 配套
   ↓
客户链：06 → 07 → 09；08 随 07/09
   ↓
11 和页面收尾
```

---

## 7. 文档在哪

```
docs/
  onboarding.md        ← 本文件
  0.3.3/               ← 本期需求（清单 + 变更说明 + 原型）
  ops-owner-maintenance.md   运维归属
  告警归属维护说明.md
  _archive/            ← 历史文档，只作参考，不要按它写代码
    2026-09/ 2026-10/ 2026-11/

model-pricing-backend/docs/
  README.md            ← 后端文档索引
  接口文档.md          ← 接口清单（部分可能滞后，以代码为准）
  部署与运维.md        ← 部署细节
  ui-ux-guideline.md   ← UI 规范
  _archive/            ← 旧设计文档
```

**遇到文档和代码不一致**：**以代码和真库为准**，然后把文档改对（别让别人再踩）。

---

## 8. 提交前自检

```bash
□ gofmt -s -l（无输出）
□ go build ./...
□ go test -count=1 -vet=off ./internal/...（有 DB 用例需先起 docker）
□ npx vue-tsc --noEmit（无输出）
□ npm run build（成功）
□ git status（只含本次改动）
□ 迁移文件：幂等 + down 能回滚
```
