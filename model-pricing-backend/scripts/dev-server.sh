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

unset MODEL_BSS_AGENT_WEB_ORIGIN MODEL_BSS_AGENT_EXECUTION_TOKEN MODEL_BSS_AGENT_CATALOG_TOKEN
invalid() {
  echo "Invalid $profile. Check the Agent origin and dedicated execution token in deploy/model-capture/README.md." >&2
  exit 1
}

validate_token() {
  local LC_ALL=C
  [[ $1 =~ ^[!-~]+$ && $1 != *'$'* && $1 != *"'"* && $1 != *'"'* ]] || invalid
  (( ${#1} >= 32 && ${#1} <= 480 )) || invalid
}

if [[ -e "$profile" || -L "$profile" ]]; then
  [[ -f "$profile" && -r "$profile" && ! -L "$profile" ]] || invalid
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
  validate_token "${MODEL_BSS_AGENT_EXECUTION_TOKEN:-}"
  if [[ "$profile" == "$dir/.env.local" ]]; then
    [[ ${MODEL_BSS_AGENT_WEB_ORIGIN:-} == http://127.0.0.1:3080 ]] || invalid
    if [[ -e "$dir/.catalog-business.env" || -L "$dir/.catalog-business.env" ]]; then
      profile="$dir/.catalog-business.env"
      [[ -f "$profile" && -r "$profile" && ! -L "$profile" ]] || invalid
      while IFS= read -r line || [[ -n "$line" ]]; do
        line=${line%$'\r'}
        case "$line" in
          ''|'#'*) continue ;;
          MODEL_BSS_AGENT_CATALOG_TOKEN=*)
            [[ -z ${MODEL_BSS_AGENT_CATALOG_TOKEN+x} ]] || invalid
            MODEL_BSS_AGENT_CATALOG_TOKEN=${line#*=} ;;
          *) invalid ;;
        esac
      done < "$profile"
      validate_token "${MODEL_BSS_AGENT_CATALOG_TOKEN:-}"
      [[ "$MODEL_BSS_AGENT_EXECUTION_TOKEN" != "$MODEL_BSS_AGENT_CATALOG_TOKEN" ]] || invalid
      export MODEL_BSS_AGENT_CATALOG_TOKEN
    fi
    echo "Model capture uses the local Agent."
  else
    [[ ${MODEL_BSS_AGENT_WEB_ORIGIN:-} =~ ^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$ ]] || invalid
    if [[ -n ${BASH_REMATCH[1]} ]]; then
      port=${BASH_REMATCH[1]#:}
      (( 10#$port > 0 && 10#$port <= 65535 )) || invalid
    fi
    echo "Model capture uses the Agent on the configured test server."
  fi
  export MODEL_BSS_AGENT_WEB_ORIGIN MODEL_BSS_AGENT_EXECUTION_TOKEN
else
  echo "Model capture disabled. Configure deploy/model-capture/.env for the Agent on the test server." >&2
fi
exec go run ./cmd/server
