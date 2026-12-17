#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
# No SQL writes or migration replay. Reject extra records as well as missing ones.
report=$(bash /scripts/check-migrations.sh --psql 'psql -X -v ON_ERROR_STOP=1') || {
  printf '%s\n' "$report" >&2
  exit 1
}
files=(/model-pricing-backend/migrations/*.up.sql)
actual=$(psql -XAt -v ON_ERROR_STOP=1 -c 'SELECT count(*) FROM public.schema_migrations')
if [[ $actual != ${#files[@]} ]]; then
  echo 'Unexpected BSS migration records. Verify the baseline manually.' >&2
  exit 1
fi
printf '%s\n' "$report"
