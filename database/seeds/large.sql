\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL ROLE vps_owner;
SET LOCAL TIME ZONE 'UTC';
LOCK TABLE users, regions, plans, audit_log IN SHARE ROW EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM users) OR EXISTS (SELECT FROM regions)
       OR EXISTS (SELECT FROM plans) OR EXISTS (SELECT FROM audit_log) THEN
        RAISE EXCEPTION 'Large seed requires an empty database';
    END IF;
END $$;

CREATE TEMP TABLE batch (
    n integer PRIMARY KEY CHECK (n BETWEEN 1 AND :rows),
    tenant integer NOT NULL CHECK (tenant BETWEEN 2 AND 1001),
    day_no integer NOT NULL CHECK (day_no BETWEEN 0 AND 299),
    node_no integer NOT NULL CHECK (node_no BETWEEN 0 AND 3)
) ON COMMIT DROP;
\copy batch FROM pstdin CSV
CREATE TEMP TABLE expected ON COMMIT DROP AS SELECT :rows AS n;
DO $$
BEGIN
    IF (SELECT count(*) FROM batch) <> (SELECT n FROM expected) THEN
        RAISE EXCEPTION 'Incomplete batch';
    END IF;
END $$;

-- Reset only identities in the empty test database. RESTART is transactional.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['users','regions','compute_nodes','plans','plan_prices',
            'instances','rentals','invoices','wallet_transactions','instance_events','audit_log']
    LOOP
        EXECUTE format('ALTER TABLE public.%I ALTER COLUMN id RESTART WITH 1', t);
    END LOOP;
END $$;

INSERT INTO users(email,password_hash,role,created_at)
SELECT 'load'||i||'@example.test','!',CASE WHEN i=1 THEN 'admin' ELSE 'user' END,'2025-12-01'
FROM generate_series(1,1001) i ORDER BY i;
INSERT INTO wallets(user_id) SELECT id FROM users;
INSERT INTO regions(code,name) VALUES ('load','Load');
INSERT INTO compute_nodes(region_id,name) SELECT 1,'node-'||i FROM generate_series(1,4) i ORDER BY i;
INSERT INTO plans(code,cpu,ram_mib,disk_mib) VALUES ('load',1,512,1024);
INSERT INTO plan_prices(plan_id,daily_price_minor,valid_from) VALUES (1,100,'2025-12-01');

INSERT INTO instances(user_id,node_id,plan_id,name,created_at,terminated_at)
SELECT tenant,node_no+1,1,'load-'||n,started,
       CASE WHEN n%4<>0 THEN started+interval '30 days' END
FROM (SELECT *, timestamptz '2026-01-01'+day_no*interval '1 day' AS started FROM batch) b
ORDER BY n;
INSERT INTO rentals(instance_id,starts_at,ends_at,closed_at)
SELECT id,created_at,created_at+interval '30 days',terminated_at FROM instances ORDER BY id;
INSERT INTO invoices(rental_id,plan_price_id,period_start,days,request_id)
SELECT id,1,starts_at,30,md5('bill-'||id)::uuid FROM rentals ORDER BY id;
INSERT INTO wallet_transactions(user_id,amount_minor,request_id,created_at)
SELECT id,3000::bigint*:rows,md5('credit-'||id)::uuid,'2025-12-02' FROM users WHERE id>1 ORDER BY id;
INSERT INTO wallet_transactions(user_id,amount_minor,invoice_id,request_id,created_at)
SELECT i.user_id,-3000,b.id,b.request_id,i.created_at
FROM invoices b JOIN rentals r ON r.id=b.rental_id JOIN instances i ON i.id=r.instance_id ORDER BY b.id;
UPDATE wallets w SET balance_minor=t.balance
FROM (SELECT user_id,sum(amount_minor) AS balance FROM wallet_transactions GROUP BY user_id) t
WHERE w.user_id=t.user_id;
INSERT INTO instance_events(instance_id,kind,created_at,details)
SELECT id,'created',created_at,jsonb_build_object('invoice_id',id) FROM instances
UNION ALL SELECT id,'terminated',terminated_at,'{}'::jsonb FROM instances WHERE terminated_at IS NOT NULL
ORDER BY 1,3;
INSERT INTO node_resources(node_id,total_cpu,total_ram,total_disk,used_cpu,used_ram,used_disk)
SELECT n.id,:rows,:rows*512,:rows*1024,count(i.id),count(i.id)*512,count(i.id)*1024
FROM compute_nodes n LEFT JOIN instances i ON i.node_id=n.id AND i.terminated_at IS NULL GROUP BY n.id;
SET CONSTRAINTS ALL IMMEDIATE;
SELECT * FROM refresh_monthly_revenue(1);

DO $$
DECLARE size integer := (SELECT n FROM expected);
BEGIN
    IF (SELECT count(*) FROM rentals) <> size OR (SELECT count(*) FROM instances) <> size
       OR (SELECT count(*) FROM v_invoices) <> size
       OR (SELECT sum(revenue_minor) FROM mv_monthly_revenue) IS DISTINCT FROM 3000::bigint*size
       OR (SELECT count(*) FROM instance_events) <> 2*size-size/4
       OR EXISTS (SELECT FROM wallets w LEFT JOIN wallet_transactions t ON t.user_id=w.user_id
                  GROUP BY w.user_id HAVING w.balance_minor <> coalesce(sum(t.amount_minor),0))
       OR EXISTS (SELECT FROM node_resources r LEFT JOIN instances i
                  ON i.node_id=r.node_id AND i.terminated_at IS NULL LEFT JOIN plans p ON p.id=i.plan_id
                  GROUP BY r.node_id HAVING r.used_cpu<>coalesce(sum(p.cpu),0)
                  OR r.used_ram<>coalesce(sum(p.ram_mib),0) OR r.used_disk<>coalesce(sum(p.disk_mib),0)) THEN
        RAISE EXCEPTION 'Large seed invariant violated';
    END IF;
END $$;
COMMIT;
