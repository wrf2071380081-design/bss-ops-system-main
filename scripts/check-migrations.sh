#!/usr/bin/env bash
# check-migrations.sh —— 对比「迁移文件」与「库里已执行」，输出差集
#
# 为什么需要它（2026-12-17）：
#   本项目没有 migrate CLI，迁移靠手工 psql -f + 手工插 schema_migrations。
#   手工方式没有任何自动检查：漏跑一个迁移不会报错，直到某个接口报「列不存在」。
#   迁移号还从 6 位连号改成了 14 位时间戳，中间会出现大片空号，更容易漏。
#
# 用法：
#   bash scripts/check-migrations.sh                  # 本地 docker（默认 model_bss_pg）
#   bash scripts/check-migrations.sh --docker <容器名>
#   bash scripts/check-migrations.sh --ssh <user@host>  # 远端（需免密，配 sudo psql 时用 --ssh-sudo）
#   bash scripts/check-migrations.sh --psql "psql -U app -d model_bss"
#
# 输出：
#   空        → 数据库已是最新
#   列出 up   → 这些文件未登记，先核实历史基线与实际结构
#
# 退出码：0=无差异，1=有未执行，2=参数/连接错误

set -uo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../model-pricing-backend/migrations" && pwd)"
MODE="docker"
TARGET="model_bss_pg"
DB="model_bss"
PGUSER="app"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --docker) MODE="docker"; TARGET="${2:?容器名}"; shift 2 ;;
    --ssh)    MODE="ssh";    TARGET="${2:?user@host}"; shift 2 ;;
    --ssh-sudo) MODE="ssh-sudo"; TARGET="${2:?user@host}"; shift 2 ;;
    --psql)   MODE="psql";   TARGET="${2:?psql 命令}"; shift 2 ;;
    --db)     DB="${2:?库名}"; shift 2 ;;
    --dir)    DIR="${2:?迁移目录}"; shift 2 ;;
    -h|--help) sed -n '2,25p' "$0"; exit 0 ;;
    *) echo "未知参数: $1（--help 看用法）" >&2; exit 2 ;;
  esac
done

# ---------- 1) 文件里有哪些版本 ----------
# 兼容两种命名：6 位连号（000113_xxx）与 14 位时间戳（20261217143000_xxx）
if [[ ! -d "$DIR" ]]; then
  echo "迁移目录不存在: $DIR" >&2; exit 2
fi
shopt -s nullglob
export LC_ALL=C
versions=()
for path in "$DIR"/*.up.sql "$DIR"/*.down.sql; do
  name="${path##*/}"
  if [[ ! "$name" =~ ^([0-9]{6}|[0-9]{14})_(.+)\.(up|down)\.sql$ ]]; then
    echo "迁移文件名不合法: $name" >&2; exit 2
  fi
  v=${BASH_REMATCH[1]}
  stem=${path%.*.sql}
  if [[ ! -f "$stem.up.sql" || ! -f "$stem.down.sql" ]]; then
    echo "迁移缺少配对文件: $name" >&2; exit 2
  fi
  if [[ ${#v} == 6 && "$v" > 000116 ]]; then
    echo "000116 后请使用 14 位时间戳: $name" >&2; exit 2
  fi
  if [[ "$name" == *.up.sql ]]; then versions+=("$v"); fi
done
FILES="$(printf '%s\n' "${versions[@]}" | sort)"
duplicates="$(printf '%s\n' "$FILES" | uniq -d)"
if [[ -n "$duplicates" ]]; then
  echo "迁移版本重复: $duplicates" >&2; exit 2
fi
if [[ -z "$FILES" ]]; then
  echo "目录里没有 *.up.sql: $DIR" >&2; exit 2
fi

# ---------- 2) 库里跑了哪些 ----------
sql="select case when dirty is not false then 'dirty:' || version::text when version < 1000000 then lpad(version::text,6,'0') else version::text end from public.schema_migrations order by version"
case "$MODE" in
  docker)
    RAN="$(docker exec -i "$TARGET" psql -U "$PGUSER" -d "$DB" -Atc "$sql" 2>/dev/null)" \
      || { echo "连不上 docker 容器 $TARGET（试试 --docker <容器名>）" >&2; exit 2; } ;;
  ssh)
    RAN="$(ssh -o BatchMode=yes "$TARGET" "psql -d '$DB' -Atc \"$sql\"" 2>/dev/null)" \
      || { echo "连不上 $TARGET（需免密 + psql 可用）" >&2; exit 2; } ;;
  ssh-sudo)
    RAN="$(ssh -o BatchMode=yes "$TARGET" "sudo -n -u postgres psql -d '$DB' -Atc \"$sql\"" 2>/dev/null)" \
      || { echo "连不上 $TARGET 或 sudo psql 不可用" >&2; exit 2; } ;;
  psql)
    RAN="$($TARGET -Atc "$sql" 2>/dev/null)" \
      || { echo "psql 命令失败: $TARGET" >&2; exit 2; } ;;
esac

if [[ "$RAN" == *dirty:* ]]; then
  echo "迁移存在脏记录，请核实后再执行" >&2; exit 2
fi
if [[ -z "$RAN" ]]; then
  echo "schema_migrations 是空的（或连接到了空库）" >&2; exit 2
fi
RAN="$(echo "$RAN" | tr -d '\r' | sort -u)"

# ---------- 3) 差集 ----------
# 注意：两边都按字符串比较。6 位号 lpad 到 6 位，14 位号保持原样，
# 字符串序天然是「6 位在前、14 位在后」，与迁移的时间先后一致。
PENDING="$(comm -23 <(echo "$FILES") <(echo "$RAN") 2>/dev/null)"

if [[ -z "$PENDING" ]]; then
  echo "OK：数据库已是最新（文件 $(echo "$FILES" | wc -l) 个，已执行 $(echo "$RAN" | wc -l) 条）"
  exit 0
fi

echo "以下迁移未登记，请核对基线与实际结构后再执行："
echo "$PENDING" | while read -r v; do
  [[ -z "$v" ]] && continue
  matches=("$DIR"/"${v}"_*.up.sql)
  echo "  ${v}  ${matches[0]##*/}"
done
echo
if [[ "$MODE" != docker ]]; then
  echo "请按 docs/迁移规范.md 在目标库执行并逐条登记。"
  exit 1
fi
echo "执行方式（手工，项目无 migrate CLI）："
echo "  docker exec -i $TARGET psql -U $PGUSER -d $DB -X -v ON_ERROR_STOP=1 -f - < <上面的文件>"
echo "  docker exec -i $TARGET psql -U $PGUSER -d $DB -c \"insert into schema_migrations(version,dirty) values (<版本>,false)\""
echo
echo "⚠️  第二步不能漏：只 psql -f 不插记录，下次会重复执行"
exit 1
