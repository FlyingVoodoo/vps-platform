#!/usr/bin/env bash
set -euo pipefail

docker compose --env-file .env.example exec -T db \
    mkdir -p /tmp/vps-ci-sql

docker compose --env-file .env.example cp \
    database/. db:/tmp/vps-ci-sql/

for i in constraints.sql history.sql operations.sql analytics.sql; do
    echo "Running $i"

    docker compose --env-file .env.example exec -T db \
        psql -U vps_local -d vps -X -v ON_ERROR_STOP=1 \
        -f "/tmp/vps-ci-sql/tests/$i"
done