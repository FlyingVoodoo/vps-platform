#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
rows=${1:-100000}
seed=${2:-42}
if ! [[ $rows =~ ^[1-9][0-9]{0,5}$ && $seed =~ ^[0-9]{1,9}$ ]]; then
    echo 'Usage: bash scripts/large.sh [rows:1..999999] [seed:0..999999999]' >&2
    exit 2
fi
: "${PGDATABASE:?Select an empty test database via PGDATABASE}"
# Park–Miller: intermediates fit exactly in a double, independent of awk rand().
awk -v n="$rows" -v seed="$seed" 'BEGIN {
    x = seed + 1
    for (i = 1; i <= n; i++) {
        x = (16807 * x) % 2147483647
        printf "%d,%d,%d,%d\n", i, 2+x%1000, int(x/1000)%300, x%4
    }
}' | psql -X -v rows="$rows" -f database/seeds/large.sql
