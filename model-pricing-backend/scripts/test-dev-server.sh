#!/usr/bin/env bash
# Exercise dev-server.sh with isolated files and a fake Go executable.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
base=$(cd "${TMPDIR:-/tmp}" && pwd -P)
temp=$(mktemp -d "$base/bss-capture.XXXXXXXX")
[[ "$temp" == "$base"/bss-capture.???????? ]] || exit 1
trap 'cd "$base" && rm -rf -- "$temp"' EXIT
cd "$temp"
dir=deploy/model-capture
mkdir -p "$dir" backend/scripts
cp "$root/model-pricing-backend/scripts/dev-server.sh" backend/scripts/
export PATH="$PWD:$PATH"
export MODEL_BSS_AGENT_CATALOG_TOKEN=external
cat >go <<'EOF'
#!/usr/bin/env bash
set -eu
case "$MODE" in
  disabled) [[ -z ${MODEL_BSS_AGENT_EXECUTION_TOKEN:-} && -z ${MODEL_BSS_AGENT_CATALOG_TOKEN:-} ]] ;;
  shared) [[ $MODEL_BSS_AGENT_WEB_ORIGIN == https://agent.invalid:8443 && -z ${MODEL_BSS_AGENT_CATALOG_TOKEN:-} ]] ;;
  local) [[ $MODEL_BSS_AGENT_WEB_ORIGIN == http://127.0.0.1:3080 && $MODEL_BSS_AGENT_CATALOG_TOKEN == "$catalog" ]] ;;
  invalid) exit 0 ;; # Any call to Go should fail the test.
esac
EOF
chmod +x go
catalog=$(printf 'b%.0s' {1..64})
export catalog
token=$(printf 'e%.0s' {1..64})
MODE=disabled bash backend/scripts/dev-server.sh
printf 'MODEL_BSS_AGENT_CATALOG_TOKEN=%s\n' "$catalog" > "$dir/.catalog-business.env"
printf 'MODEL_BSS_AGENT_WEB_ORIGIN=https://agent.invalid:8443\nMODEL_BSS_AGENT_EXECUTION_TOKEN=%s\n' "$token" > "$dir/.env"
MODE=shared bash backend/scripts/dev-server.sh
printf 'MODEL_BSS_AGENT_WEB_ORIGIN=http://127.0.0.1:3080\nMODEL_BSS_AGENT_EXECUTION_TOKEN=%s\n' "$token" > "$dir/.env.local"
MODE=local bash backend/scripts/dev-server.sh
printf 'MODEL_BSS_AGENT_CATALOG_TOKEN=%s\n' "$token" > "$dir/.catalog-business.env"
if MODE=invalid bash backend/scripts/dev-server.sh 2>/dev/null; then exit 1; fi
echo 'Development shell profile tests passed.'
