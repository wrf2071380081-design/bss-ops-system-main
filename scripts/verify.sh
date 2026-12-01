#!/usr/bin/env bash
# 分档校验：把"门禁"从人工敲 6 条命令变成一个脚本，按需要选档。
#
# 用法：
#   bash scripts/verify.sh quick        # 迭代期：只跑受影响面（默认）
#   bash scripts/verify.sh full         # 交付前：全量门禁
#   bash scripts/verify.sh probe        # 本地起后端 + 关键接口冒烟（需先 bash scripts/verify.sh probe up/down）
#   bash scripts/verify.sh quick HEAD~1 # 指定比较基线（默认 HEAD：只看未提交的改动）
#
# 设计原则：
#   1) 迭代期跑受影响面，交付期跑全量——不牺牲强度，只是不重复做无用功；
#   2) gofmt 只检查"本次改动的 Go 文件"，且先把 CRLF 归一成 LF 再判（仓库里 CRLF 文件会让 gofmt -l 整片飘红）；
#   3) vue-tsc 开增量缓存（--incremental + tsBuildInfoFile），第二次起显著变快；不修改 tsconfig.json，避免与其他会话冲突；
#   4) 所有子项的耗时都打印出来，便于定位慢在哪一步。

set -uo pipefail
MODE="${1:-quick}"
BASE="${2:-HEAD}"
FULL="${FULL:-0}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BACKEND="$REPO_ROOT/model-pricing-backend"
FRONTEND="$REPO_ROOT/model-pricing-web"
TSBUILD="$FRONTEND/node_modules/.tmp/vue-tsc.tsbuildinfo"

fail=0
# 已知既有失败用例（本次改动前就是红的，不计入本批结论）。
# 2026-12-01：最后一条（TestInternalRetestUsesServerPlatformTargetAndCurrentOperator）
# 已修好——它用 category=stress，而单测进程里没有压测模板，handler 先返回 503，
# 根本走不到它要断言的目标来源与办理人校验；改成 connectivity 后即通过。
# 白名单因此清空：门禁重新变成「有任何失败就算红」。
KNOWN_FAIL=""
step() { echo; echo "== $1"; }
mark() { if [ "$1" -ne 0 ]; then echo "   ✗ 失败（退出码 $1）"; fail=1; else echo "   ✓ 通过"; fi; }

# ---------- 受影响的 Go 包 ----------
# 注意：不要用 `xargs -n1 dirname`——Windows Git Bash 下 xargs 会因 ARG_MAX 断言失败
# （xargs: assertion "bc_ctl.arg_max >= LINE_MAX" failed），导致这一步静默跳过。
affected_pkgs() {
  ( cd "$REPO_ROOT" && git diff --name-only "$BASE" -- model-pricing-backend \
      | grep '\.go$' \
      | while IFS= read -r f; do dirname "$f"; done | sort -u \
      | sed 's|^model-pricing-backend/*||' | sed 's|^$|.|' | sed 's|^\([^./]\)|./\1|' )
}

# ---------- 1. gofmt（仅本次改动的 Go 文件，CRLF 先归一） ----------
gofmt_check() {
  step "gofmt -s（仅本次改动的 Go 文件，CRLF 已归一）"
  local files out=0 f
  files="$( cd "$REPO_ROOT" && git diff --name-only "$BASE" -- 'model-pricing-backend/*.go' )"
  if [ -z "$files" ]; then echo "   （本次没有改动的 Go 文件，跳过）"; return 0; fi
  for f in $files; do
    [ -f "$REPO_ROOT/$f" ] || continue
    # 去掉 CR 再喂给 gofmt，避免整仓 CRLF 导致的假红
    if [ -n "$(sed 's/\r$//' "$REPO_ROOT/$f" | gofmt -s -d /dev/stdin 2>/dev/null)" ]; then
      echo "   需要 gofmt: $f"; out=1
    fi
  done
  [ "$out" -eq 0 ] && echo "   （无输出）"
  return $out
}

# ---------- 2. Go 构建 / vet / 测试 ----------
go_build() { step "go build ./..."; ( cd "$BACKEND" && go build ./... ); mark $?; }
# 注意：go vet ./... 在受限沙箱里可能报 0xc0000409（编译期崩溃，非代码问题）；
# 遇到时分包跑或用不受限环境执行。
go_vet() {
  step "go vet（受影响包${FULL:+/全量}）"
  if [ "$FULL" = "1" ]; then ( cd "$BACKEND" && go vet ./... ); mark $?
  else local p; p="$(affected_pkgs | tr '\n' ' ')"; [ -z "$p" ] && { echo "   （无受影响包，跳过）"; return 0; }
    ( cd "$BACKEND" && go vet $p ); mark $?; fi
}
go_test() {
  step "go test（受影响包${FULL:+/全量}）"
  local log=/tmp/gotest-$$.log
  if [ "$FULL" = "1" ]; then
    ( cd "$BACKEND" && go test -count=1 -vet=off ./... > "$log" 2>&1 ); local rc=$?
  else
    local p; p="$(affected_pkgs | tr '\n' ' ')"
    if [ -z "$p" ]; then echo "   （无受影响包，跳过）"; return 0; fi
    ( cd "$BACKEND" && go test -count=1 -vet=off $p > "$log" 2>&1 ); local rc=$?
  fi
  if [ $rc -eq 0 ]; then echo "   （全绿）"; rm -f "$log"; return 0; fi
  # 已知既有失败白名单：这些用例在本次改动前就是红的，不计入本批结论
  local bad
  bad=$(grep -E "^--- FAIL|^FAIL\s" "$log" | grep -oE "Test[A-Za-z0-9_]+" | sort -u | grep -v "^FAIL$" || true)
  local unknown=0 t
  for t in $bad; do
    case " ${KNOWN_FAIL:-} " in *" $t "*) : ;; *) unknown=1; echo "   ✗ $t" ;; esac
  done
  if [ "$unknown" -eq 0 ] && [ -n "$bad" ]; then
    echo "   （仅既有失败用例红：$(echo $bad | tr '\n' ' ')，不计本批）"
    rm -f "$log"; return 0
  fi
  echo "   完整日志：$log"
  mark $rc
  return $rc
}

# ---------- 3. 前端类型检查（增量）与测试 ----------
vue_tsc() {
  step "vue-tsc --noEmit（增量缓存）"
  mkdir -p "$(dirname "$TSBUILD")"
  ( cd "$FRONTEND" && npx vue-tsc --noEmit --incremental --tsBuildInfoFile "$TSBUILD" ); mark $?
}
web_test() { step "node tests/run.mjs"; ( cd "$FRONTEND" && node tests/run.mjs > /tmp/webtest-$$.log 2>&1 ); local rc=$?
  tail -8 /tmp/webtest-$$.log | grep -E "^# (tests|pass|fail)" || true
  if [ $rc -ne 0 ]; then echo "   完整日志：/tmp/webtest-$$.log"; else rm -f /tmp/webtest-$$.log; fi; mark $rc; }

# ---------- 4. 本地接口冒烟 ----------
probe() {
  step "本地冒烟（后端 8080）"
  local base="http://127.0.0.1:8080"
  local code
  code=$(curl -s --noproxy '*' -o /dev/null -w "%{http_code}" --max-time 3 "$base/healthz")
  if [ "$code" != "200" ]; then echo "   ✗ 后端未启动（healthz=$code）。先起后端："; echo "     cd $BACKEND && CONFIG_PATH=configs/config.yaml go run ./cmd/server"; return 1; fi
  echo "   ✓ healthz 200"
  local tok
  tok=$(curl -s --noproxy '*' --max-time 6 -X POST "$base/api/internal/auth/login" \
        -H 'Content-Type: application/json' -d '{"login_id":"smoke_admin","password":"1234"}' \
        | python -c "import sys,json;print(json.load(sys.stdin)['data']['token'])" 2>/dev/null)
  if [ -z "$tok" ]; then echo "   ✗ 内部登录失败（smoke_admin / 1234）"; return 1; fi
  echo "   ✓ 内部登录成功"
  for p in "supplier-entities?page=1&size=5" "supplier-entities?page=1&size=5&pending_claim=1" "workbench/inbox?page=1&size=5" "customer-workspace/quotes"; do
    code=$(curl -s --noproxy '*' -o /dev/null -w "%{http_code}" --max-time 6 "$base/api/internal/$p" -H "Authorization: Bearer $tok")
    if [ "$code" = "200" ]; then echo "   ✓ /api/internal/$p → 200"; else echo "   ✗ /api/internal/$p → $code"; fail=1; fi
  done
  return 0
}

t0=$(date +%s)
case "$MODE" in
  quick)
    gofmt_check; mark $?
    go_test
    vue_tsc
    ;;
  full)
    FULL=1
    gofmt_check; mark $?
    go_build
    go_vet
    go_test
    vue_tsc
    web_test
    ;;
  probe)
    probe
    ;;
  *)
    echo "未知档位：$MODE（可用 quick|full|probe）"; exit 2
    ;;
esac
t1=$(date +%s)
echo; echo "== 总耗时 $((t1-t0)) 秒"
[ "$fail" -eq 0 ] && echo "结果：全部通过" || { echo "结果：有失败项"; exit 1; }
