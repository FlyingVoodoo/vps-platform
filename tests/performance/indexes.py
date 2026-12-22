"""Generate Markdown on stdout. Run only on an isolated #13 dataset."""
import json
import os
from pathlib import Path
import statistics
import subprocess
import sys

queries = {
    "Истечение": """SELECT id, instance_id, email, region_code, ends_at
FROM public.v_active_rentals
WHERE ends_at >= '2026-03-01' AND ends_at < '2026-03-02'
ORDER BY ends_at, id""",
    "Доход": """SELECT n.region_id, date_trunc('month', b.created_at AT TIME ZONE 'UTC') AS month,
count(*), public.checked_amount(sum(b.total_minor))
FROM public.v_invoices b JOIN public.rentals r ON r.id=b.rental_id
JOIN public.instances i ON i.id=r.instance_id JOIN public.compute_nodes n ON n.id=i.node_id
WHERE b.created_at >= '2026-03-01' AND b.created_at < '2026-03-02'
GROUP BY month, n.region_id HAVING count(*)>=1""",
    "История": """SELECT i.id, i.name, i.created_at, n.region_id, r.ends_at
FROM public.v_instances i JOIN public.compute_nodes n ON n.id=i.node_id
JOIN public.rentals r ON r.instance_id=i.id WHERE i.user_id = 42
ORDER BY i.created_at DESC NULLS LAST, i.id ASC LIMIT 20""",
    "INSERT": """INSERT INTO instances(user_id,node_id,plan_id,name,created_at)
SELECT 42,1,1,'probe-'||i,'2026-03-01' FROM generate_series(1,1000) i""",
    "UPDATE": """UPDATE rentals SET ends_at = ends_at + interval '1 day'
WHERE id BETWEEN 1 AND 4000 AND closed_at IS NULL""",
}
migration = Path(__file__).resolve().parents[2] / "database/migrations/007_performance_indexes.sql"
up, down = migration.read_text(encoding="utf-8").split("-- +goose Down")
indexes = ("rentals_open_end_idx", "wallet_charge_time_idx", "instances_user_history_idx")
repeats = 5
sql = ["""BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL ROLE vps_owner;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL lock_timeout = '3s';
SET LOCAL statement_timeout = '120s';
DO $$ BEGIN
    IF (SELECT count(*) FROM rentals) < 100000 THEN
        RAISE EXCEPTION 'Load #13 first';
    END IF;
END $$;
ANALYZE rentals, instances, invoices, wallet_transactions, plan_prices, users, regions, compute_nodes;"""]
for phase in range(2):
    sql.append(up if phase else down)
    sql.append("SET LOCAL ROLE vps_owner;")
    for query in queries.values():
        for _ in range(repeats + 1):
            sql.extend(["SAVEPOINT sample;",
                        f"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) {query};",
                        "ROLLBACK TO sample;", "RELEASE sample;"])
sql.extend([f"SELECT pg_relation_size('public.{name}');" for name in indexes])
sql.append("ROLLBACK;")

if not os.getenv("PGDATABASE", "").startswith("vps_perf"):
    sys.exit("Set PGDATABASE to a dedicated vps_perf* database with migration 007")
out = subprocess.run(["psql", "-XqAt", "-v", "ON_ERROR_STOP=1"], input="\n".join(sql),
                     text=True, check=True, stdout=subprocess.PIPE).stdout
decoder = json.JSONDecoder()
samples = {}
for phase in ("До", "После"):
    for name in queries:
        runs = []
        for _ in range(repeats + 1):
            out = out.lstrip()
            data, end = decoder.raw_decode(out)
            out = out[end:]
            runs.append(data[0])
        samples[phase, name] = runs[1:]


def plan_lines(node, indent=""):
    label = node["Node Type"]
    for field in ("Relation Name", "Index Name", "Index Cond", "Filter"):
        if field in node:
            label += " " + node[field]
    yield f"{indent}{label} rows={node['Actual Rows']} loops={node['Actual Loops']}"
    for child in node.get("Plans", []):
        yield from plan_lines(child, indent + "  ")


print("# Сравнение индексов\n")
print("| Запрос | Этап | Медиана, мс | Shared hit | Read | Dirtied | Все замеры, мс |")
print("|---|---|---:|---:|---:|---:|---|")
plans = []
for name in queries:
    for phase in ("До", "После"):
        runs = samples[phase, name]
        times = [r["Execution Time"] for r in runs]
        median = statistics.median(times)
        plan = runs[times.index(median)]["Plan"]
        buffers = " | ".join(str(plan["Shared " + k + " Blocks"]) for k in ("Hit", "Read", "Dirtied"))
        print(f"| {name} | {phase} | {median} | {buffers} | {', '.join(map(str, times))} |")
        plans.append(f"{name}, {phase}\n" + "\n".join(plan_lines(plan)))
print("\n## Размеры в байтах\n")
for name, size in zip(indexes, out.split(), strict=True):
    print(f"- {name} — {size}")
print("\n## Деревья медианных планов\n\n```text")
print("\n\n".join(plans))
print("```")
