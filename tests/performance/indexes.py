"""Generate Markdown on stdout. Run only on an isolated #13 dataset."""
import json
import os
import statistics
import subprocess
import sys

queries = {
    "Истечение": """SELECT id, ends_at FROM rentals
WHERE closed_at IS NULL AND ends_at >= '2026-03-01' AND ends_at < '2026-03-02'
ORDER BY ends_at, id""",
    "Доход": """SELECT sum(total_minor) FROM v_invoices
WHERE created_at >= '2026-03-01' AND created_at < '2026-03-02'""",
    "История": """SELECT id, name, created_at FROM instances WHERE user_id = 42
ORDER BY created_at DESC, id DESC LIMIT 20""",
    "INSERT": """INSERT INTO instances(user_id,node_id,plan_id,name,created_at)
SELECT 42,1,1,'probe-'||i,'2026-03-01' FROM generate_series(1,1000) i""",
    "UPDATE": """UPDATE rentals SET ends_at = ends_at + interval '1 day'
WHERE id BETWEEN 1 AND 4000 AND closed_at IS NULL""",
}
indexes = {
    "exp_probe": "rentals (ends_at, id) WHERE closed_at IS NULL",
    "income_probe": "wallet_transactions (created_at, invoice_id)",
    "history_probe": "instances (user_id, created_at DESC, id DESC)",
}
repeats = 5
sql = ["""BEGIN;
SET LOCAL ROLE vps_owner;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL statement_timeout = '120s';
DO $$ BEGIN
    IF (SELECT count(*) FROM rentals) < 100000 THEN
        RAISE EXCEPTION 'Load #13 first';
    END IF;
END $$;
ANALYZE rentals, instances, invoices, wallet_transactions, plan_prices;"""]
for phase in range(2):
    if phase:
        for name, spec in indexes.items():
            sql.append(f"CREATE INDEX {name} ON {spec};")
    for query in queries.values():
        for _ in range(repeats + 1):
            sql.extend(["SAVEPOINT sample;",
                        f"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) {query};",
                        "ROLLBACK TO sample;", "RELEASE sample;"])
sql.extend([f"SELECT pg_relation_size('{name}');" for name in indexes])
sql.append("ROLLBACK;")

if not os.getenv("PGDATABASE"):
    sys.exit("Set PGDATABASE to an isolated test database")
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
