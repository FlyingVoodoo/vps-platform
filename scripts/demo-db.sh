#!/usr/bin/env bash
# Separate, disposable Compose project for the database demonstration.
set -euo pipefail
cd "$(dirname "$0")/.."
mode=${1:-perf}
case "$mode" in
    perf) command -v python3 >/dev/null ;;
    race) test -f tests/concurrency/reserve_test.go || {
        echo 'Missing tests/concurrency/reserve_test.go (#14)' >&2
        exit 1
    }
    command -v go >/dev/null ;;
    *) echo 'Usage: bash scripts/demo-db.sh [perf|race]' >&2; exit 2 ;;
esac
command -v psql >/dev/null
project="demo-$mode-$(openssl rand -hex 8)"
export POSTGRES_DB="vps_$mode" POSTGRES_USER=vps_local POSTGRES_PORT=0
POSTGRES_PASSWORD=$(openssl rand -hex 24)
JWT_SECRET=$(openssl rand -base64 32)
MIGRATOR_PASSWORD=$(openssl rand -hex 24)
APP_PASSWORD=$(openssl rand -hex 24)
MONITOR_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD JWT_SECRET MIGRATOR_PASSWORD APP_PASSWORD MONITOR_PASSWORD
compose=(docker compose --env-file .env.example -p "$project")
echo "Temporary Compose project: $project"
trap '"${compose[@]}" down -v' EXIT
"${compose[@]}" up -d --wait db
"${compose[@]}" run --rm --no-deps bootstrap
"${compose[@]}" run --rm --build --no-deps migrate up
address=$("${compose[@]}" port db 5432)
[[ $address =~ ^127\.0\.0\.1:[1-9][0-9]*$ ]] || exit 1
export PGHOST=127.0.0.1 PGPORT="${address##*:}" PGDATABASE="$POSTGRES_DB"
export PGUSER="$POSTGRES_USER" PGPASSWORD="$POSTGRES_PASSWORD" PGSSLMODE=disable
unset PGSERVICE PGHOSTADDR
if [[ $mode == race ]]; then
    (cd backend && go test -count=1 -v ../tests/concurrency/reserve_test.go)
else
    bash scripts/large.sh 100000 42
    psql -X -v ON_ERROR_STOP=1 -c 'SELECT count(*),sum(total_minor) FROM public.v_invoices'
    python3 tests/performance/indexes.py
    psql -X -v ON_ERROR_STOP=1 -c "SELECT indexname FROM pg_indexes WHERE schemaname='public'
        AND indexname IN ('rentals_open_end_idx','wallet_charge_time_idx','instances_user_history_idx')"
fi
