# Runs in a new, isolated postgres container. No Compose project or .env required.
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path "$PSScriptRoot/../..").Path
$test = @'
set -euo pipefail
export PGDATA=/tmp/test-cluster PGUSER=app PGDATABASE=model_bss PGHOST=/var/run/postgresql
initdb -D "$PGDATA" -U app -A trust >/dev/null
pg_ctl -D "$PGDATA" -l /tmp/test.log -o "-c listen_addresses=''" -w start
createdb model_bss
sql() { psql -XAtq -v ON_ERROR_STOP=1 -c "$1"; }
verify() { PGOPTIONS='-c default_transaction_read_only=on' bash /bss/verify-db.sh; }
ledger() { sql "SELECT version,dirty,xmin FROM schema_migrations ORDER BY version"; }
reject() {
    before=$(ledger)
    if verify >/tmp/report 2>&1; then
        echo "Unexpected success for $1" >&2
        exit 1
    fi
    [[ $before == "$(ledger)" ]]
    echo "Rejected $1 without changing migration records"
}
bash /bss/init-db.sh >/tmp/bootstrap.log
verify
before=$(ledger)
if bash /bss/init-db.sh >/tmp/retry.log 2>&1; then exit 1; fi
verify
[[ $before == "$(ledger)" ]]
[[ $(sql "SELECT count(*) FROM quote_item WHERE sku_id=40 AND quote_sheet_id IN (27,29)") == 2 ]]
sql "UPDATE schema_migrations SET dirty=true WHERE version=20"
reject dirty
sql "DELETE FROM schema_migrations WHERE version=20"
reject missing
sql "INSERT INTO schema_migrations VALUES (999999,false)"
reject substituted
sql "INSERT INTO schema_migrations VALUES (20,false)"
reject extra
pg_ctl -D "$PGDATA" -w stop
'@
$test.Replace("`r","") | docker run --rm -i --network none --user postgres `
    -v "${repo}/model-pricing-backend/migrations:/bss/migrations:ro" `
    -v "${repo}/model-pricing-backend/migrations:/model-pricing-backend/migrations:ro" `
    -v "${repo}/scripts/check-migrations.sh:/scripts/check-migrations.sh:ro" `
    -v "${PSScriptRoot}/init-db.sh:/bss/init-db.sh:ro" `
    -v "${PSScriptRoot}/demo-quote.sql:/bss/demo-quote.sql:ro" `
    -v "${PSScriptRoot}/verify-db.sh:/bss/verify-db.sh:ro" `
    --entrypoint bash postgres:15-alpine -c "tr -d '\015' | bash"
if ($LASTEXITCODE) { throw 'Isolated BSS migration test failed.' }
