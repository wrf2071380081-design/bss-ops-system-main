#!/usr/bin/env bash
# Invoked only by postgres' initdb, never by the startup verifier.
(
set -euo pipefail
export LC_ALL=C
sql=(psql -Xq -v ON_ERROR_STOP=1 -h /var/run/postgresql -U app -d model_bss)
# Only the temporary initdb server has listen_addresses = ''.
"${sql[@]}" <<'SQL'
DO $$
BEGIN
  IF current_setting('listen_addresses') <> '' OR EXISTS (
    SELECT FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public'
  ) THEN
    RAISE EXCEPTION 'Refusing to initialize an existing BSS database';
  END IF;
END $$;
CREATE TABLE public.schema_migrations (version bigint PRIMARY KEY, dirty boolean NOT NULL);
SQL

for file in /bss/migrations/*.up.sql; do
  name=${file##*/}
  [[ $name =~ ^([0-9]{6}|[0-9]{14})_.+\.up\.sql$ ]] || { echo "Invalid migration $name" >&2; exit 1; }
  version=${BASH_REMATCH[1]}
  echo "Applying $name"
  "${sql[@]}" -c "INSERT INTO public.schema_migrations(version,dirty) VALUES ($version,true)"
  if [[ $name == 000020_cost_factor_demo.up.sql ]]; then
    "${sql[@]}" -1 -f /bss/demo-quote.sql
  fi
  "${sql[@]}" -f "$file"
  "${sql[@]}" -c "UPDATE public.schema_migrations SET dirty=false WHERE version=$version"
done
)
