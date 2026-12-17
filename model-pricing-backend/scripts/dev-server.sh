#!/usr/bin/env bash
# Each developer profile owns both values. Never pair a local URL with a shared credential.
set +x
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
dir=../deploy/model-capture
profile="$dir/.env"
if [[ -e "$dir/.env.local" || -L "$dir/.env.local" ]]; then
  profile="$dir/.env.local"
fi

unset MODEL_BSS_AGENT_WEB_ORIGIN MODEL_BSS_AGENT_EXECUTION_TOKEN
invalid() {
  echo "Invalid $profile. Check the Agent origin and dedicated execution token in deploy/model-capture/README.md." >&2
  exit 1
}

if [[ -e "$profile" || -L "$profile" ]]; then
  [[ -f "$profile" && -r "$profile" ]] || invalid
  while IFS= read -r line || [[ -n "$line" ]]; do
    line=${line%$'\r'}
    case "$line" in
      ''|'#'*) continue ;;
      MODEL_BSS_AGENT_WEB_ORIGIN=*)
        [[ -z ${MODEL_BSS_AGENT_WEB_ORIGIN+x} ]] || invalid
        MODEL_BSS_AGENT_WEB_ORIGIN=${line#*=} ;;
      MODEL_BSS_AGENT_EXECUTION_TOKEN=*)
        [[ -z ${MODEL_BSS_AGENT_EXECUTION_TOKEN+x} ]] || invalid
        MODEL_BSS_AGENT_EXECUTION_TOKEN=${line#*=} ;;
      *) invalid ;;
    esac
  done < "$profile"
  [[ ${MODEL_BSS_AGENT_EXECUTION_TOKEN:-} =~ ^[!-~]+$ ]] || invalid
  (( ${#MODEL_BSS_AGENT_EXECUTION_TOKEN} >= 32 && ${#MODEL_BSS_AGENT_EXECUTION_TOKEN} <= 480 )) || invalid
  [[ "$MODEL_BSS_AGENT_EXECUTION_TOKEN" != "${MODEL_BSS_AGENT_CATALOG_TOKEN:-}" ]] || invalid
  if [[ "$profile" == "$dir/.env.local" ]]; then
    [[ ${MODEL_BSS_AGENT_WEB_ORIGIN:-} == http://127.0.0.1:3080 ]] || invalid
    echo "Model capture uses the local Agent."
  else
    [[ ${MODEL_BSS_AGENT_WEB_ORIGIN:-} =~ ^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$ ]] || invalid
    echo "Model capture uses the configured test Agent."
  fi
  export MODEL_BSS_AGENT_WEB_ORIGIN MODEL_BSS_AGENT_EXECUTION_TOKEN
else
  echo "Model capture disabled. Configure deploy/model-capture/.env for the shared test Agent." >&2
fi
exec go run ./cmd/server
