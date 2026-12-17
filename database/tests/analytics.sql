\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL ROLE vps_owner;
SET LOCAL timezone = 'UTC';

INSERT INTO public.users (id, email, password_hash, role, created_at) VALUES
    (50001, 'admin@example.test', 'unused', 'admin', '2025-01-01'),
    (50002, 'active@example.test', 'unused', 'user', '2025-01-01'),
    (50003, 'former@example.test', 'unused', 'user', '2025-01-01');
INSERT INTO public.wallets (user_id) VALUES (50001), (50002), (50003);
INSERT INTO public.regions (id, code, name) VALUES (50001, 'test', 'Test');
INSERT INTO public.compute_nodes (id, region_id, name, enabled) VALUES
    (50001, 50001, 'used', true), (50002, 50001, 'empty', false);
INSERT INTO public.node_resources (node_id, total_cpu, total_ram, total_disk, used_cpu, used_ram, used_disk)
VALUES (50001, 8, 8192, 81920, 2, 2048, 20480), (50002, 8, 8192, 81920, 0, 0, 0);
INSERT INTO public.plans (id, code, cpu, ram_mib, disk_mib) VALUES
    (50001, 'small', 2, 2048, 20480), (50002, 'large', 4, 4096, 40960);
INSERT INTO public.plan_prices (id, plan_id, daily_price_minor, valid_from, valid_to) VALUES
    (50001, 50001, 800, '2025-01-01', '2025-02-01'),
    (50002, 50001, 1000, '2025-02-01', NULL),
    (50003, 50002, 1500, '2025-01-01', NULL);

SET LOCAL ROLE vps_app;
DO $$
BEGIN
    BEGIN
        PERFORM public.refresh_monthly_revenue(50002);
        RAISE EXCEPTION 'non-admin refresh accepted';
    EXCEPTION WHEN SQLSTATE 'P1004' THEN NULL;
    END;
    PERFORM public.refresh_monthly_revenue(50001);
END;
$$;
CREATE TEMP TABLE before_refresh AS TABLE public.mv_refresh_state;

SET LOCAL ROLE vps_owner;
INSERT INTO public.instances (id, user_id, node_id, plan_id, name, status, created_at, terminated_at) VALUES
    (50001, 50002, 50001, 50001, 'a', 'active', '2025-02-01', NULL),
    (50002, 50003, 50001, 50002, 'b', 'terminated', '2025-02-02', '2025-02-03');
INSERT INTO public.rentals (id, instance_id, starts_at, ends_at, closed_at) VALUES
    (50001, 50001, '2025-02-01', '2025-02-04', NULL),
    (50002, 50002, '2025-02-02', '2025-02-03', '2025-02-03');
INSERT INTO public.invoices (id, rental_id, plan_price_id, period_start, period_end,
                             daily_price_minor, days, total_minor, request_id, created_at) VALUES
    (50001, 50001, 50002, '2025-02-01', '2025-02-02', 1000, 1, 1000,
     '05000000-0000-4000-8000-000000000001', '2025-02-01'),
    (50002, 50001, 50002, '2025-02-02', '2025-02-04', 1000, 2, 2000,
     '05000000-0000-4000-8000-000000000002', '2025-02-01 23:00'),
    (50003, 50002, 50003, '2025-02-02', '2025-02-03', 1500, 1, 1500,
     '05000000-0000-4000-8000-000000000003', '2025-02-02');
INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, request_id, created_at) VALUES
    (50002, 3000, 'topup', '05000000-0000-4000-8000-000000000004', '2025-01-31'),
    (50003, 1500, 'topup', '05000000-0000-4000-8000-000000000005', '2025-01-31');
INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, invoice_id, request_id, created_at)
SELECT i.user_id, -inv.total_minor, 'charge', inv.id, inv.request_id, inv.created_at
FROM public.invoices inv
JOIN public.rentals r ON r.id = inv.rental_id
JOIN public.instances i ON i.id = r.instance_id;

SET LOCAL ROLE vps_app;
SET LOCAL timezone = 'America/Los_Angeles';
\ir ../queries/reports.sql

CREATE TEMP TABLE active AS EXECUTE active_rentals(50001, NULL, 20, 0);
CREATE TEMP TABLE nodes AS EXECUTE utilization(NULL, NULL, 20, 0);
CREATE TEMP TABLE sales AS EXECUTE revenue('2025-02-01 00:00Z', '2025-02-02 00:00Z', 50001, 2, 20, 0);
CREATE TEMP TABLE below_min AS EXECUTE revenue('2025-02-01 00:00Z', '2025-02-02 00:00Z', NULL, 3, 20, 0);
CREATE TEMP TABLE popular AS EXECUTE popular_plans('2025-02-01 00:00Z', '2025-03-01 00:00Z', 50001, 20, 0);
CREATE TEMP TABLE inactive AS EXECUTE inactive_users(false, 20, 0);
CREATE TEMP TABLE expiring AS EXECUTE expiring_rentals('2025-02-04 00:00Z', '2025-02-05 00:00Z', NULL, 50002, 20, 0);
CREATE TEMP TABLE spending AS EXECUTE user_spend('2025-02-01 00:00Z', '2025-03-01 00:00Z', 50002, 20, 0);
CREATE TEMP TABLE second_page AS EXECUTE user_spend('2025-02-01 00:00Z', '2025-03-01 00:00Z', NULL, 1, 1);
CREATE TEMP TABLE prices AS EXECUTE price_history('2025-02-01 00:00Z', '2025-03-01 00:00Z', 50001, 20, 0);

DO $$
BEGIN
    IF (SELECT id FROM active) IS DISTINCT FROM 50001
       OR (SELECT id FROM expiring) IS DISTINCT FROM 50001 THEN
        RAISE EXCEPTION 'expired but active rental missing';
    END IF;
    IF (SELECT cpu_percent FROM nodes WHERE id = 50001) IS DISTINCT FROM 25
       OR (SELECT cpu_percent FROM nodes WHERE id = 50002) IS DISTINCT FROM 0 THEN
        RAISE EXCEPTION 'node utilization';
    END IF;
    IF (SELECT count(*) FROM sales) <> 1 OR EXISTS (SELECT FROM below_min)
       OR NOT EXISTS (SELECT FROM sales WHERE month = DATE '2025-02-01'
                      AND invoice_count = 2 AND revenue_minor = 3000) THEN
        RAISE EXCEPTION 'UTC revenue, interval endpoints or minimum sales';
    END IF;
    IF (SELECT count(*) FROM popular WHERE rank = 1 AND rental_count = 1) <> 2 THEN
        RAISE EXCEPTION 'ranking includes extensions or misses terminated rental';
    END IF;
    IF (SELECT array_agg(id ORDER BY id) FROM inactive) IS DISTINCT FROM ARRAY[50001, 50003]::bigint[] THEN
        RAISE EXCEPTION 'inactive users';
    END IF;
    IF (SELECT spend_minor FROM spending) IS DISTINCT FROM 3000
       OR (SELECT cumulative_spend_minor FROM second_page) IS DISTINCT FROM 4500 THEN
        RAISE EXCEPTION 'spending or cumulative sum before pagination';
    END IF;
    IF (SELECT previous_daily_price_minor FROM prices) IS DISTINCT FROM 800
       OR (SELECT change_minor FROM prices) IS DISTINCT FROM 200 THEN
        RAISE EXCEPTION 'price before report period missing';
    END IF;
    IF EXISTS (SELECT FROM public.mv_monthly_revenue) THEN
        RAISE EXCEPTION 'MV updated before refresh';
    END IF;
END;
$$;

SAVEPOINT before_update;
DO $$
DECLARE
    response jsonb;
BEGIN
    SELECT result INTO STRICT response FROM public.refresh_monthly_revenue(50001);
    IF (SELECT count(*) FROM public.mv_monthly_revenue) <> 1
       OR NOT EXISTS (SELECT FROM public.mv_monthly_revenue
                      WHERE month = DATE '2025-02-01' AND region_id = 50001
                        AND invoice_count = 3 AND revenue_minor = 4500)
       OR NOT EXISTS (SELECT FROM public.mv_refresh_state
                      WHERE view_name = response->>'view'
                        AND source_snapshot_at = transaction_timestamp()
                        AND source_snapshot_at = (response->>'source_snapshot_at')::timestamptz
                        AND refreshed_at = (response->>'refreshed_at')::timestamptz) THEN
        RAISE EXCEPTION 'MV contents or refresh metadata';
    END IF;
END;
$$;
ROLLBACK TO before_update;
DO $$
BEGIN
    IF (SELECT count(*) FROM before_refresh) <> 1
       OR EXISTS (SELECT FROM public.mv_monthly_revenue)
       OR EXISTS (TABLE before_refresh EXCEPT TABLE public.mv_refresh_state) THEN
        RAISE EXCEPTION 'MV or metadata survived rollback';
    END IF;
END;
$$;
ROLLBACK;
