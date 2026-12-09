#!/usr/bin/env bash
# 四类文件（合同 / 营业执照 / 资质 / 报告）的 COS 自检。
#
#   ./scripts/check_cos.sh
#
# 凭据来源（按优先级）：
#   1. 当前环境变量 COS_SECRET_ID / COS_SECRET_KEY / COS_REGION / COS_BUCKET
#   2. 同目录 .env.local / 仓库根 .env.local（不进 git）
#
# 没配凭据时脚本会明确打印 SKIP 并以 **退出码 3** 结束——
# 「没验证」和「验证通过」必须能区分开，不能假装绿。
#
# 退出码：0=四类全 PASS；1=有 FAIL；3=因缺凭据跳过。
set -euo pipefail

cd "$(dirname "$0")/.."

for envfile in .env.local ../.env.local; do
  if [[ -f "$envfile" ]]; then
    # shellcheck disable=SC1090
    set -a; source "$envfile"; set +a
    echo "loaded $envfile"
    break
  fi
done

if [[ -z "${COS_SECRET_ID:-}" || -z "${COS_SECRET_KEY:-}" || -z "${COS_REGION:-}" || -z "${COS_BUCKET:-}" ]]; then
  echo "SKIP  未配置 COS（COS_SECRET_ID / COS_SECRET_KEY / COS_REGION / COS_BUCKET）"
  echo "      未做任何验证。要跑通请把凭据写进 .env.local 或 export 后重试。"
  exit 3
fi

exec go run ./cmd/coscheck
