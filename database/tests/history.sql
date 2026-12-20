\set ON_ERROR_STOP on
BEGIN;
SET LOCAL ROLE vps_owner;
SET LOCAL timezone = 'UTC';

INSERT INTO public.users (id, email, password_hash, role, created_at)
VALUES (40001, 'history@example.test', 'unused', 'admin', now());
INSERT INTO public.wallets (user_id, balance_minor) VALUES (40001, 0);
INSERT INTO public.regions (id, code, name, enabled) VALUES (40001, 'history', 'History', true);
INSERT INTO public.compute_nodes (id, region_id, name, enabled)
VALUES (40001, 40001, 'history-node', true);
INSERT INTO public.node_resources (node_id, total_cpu, total_ram, total_disk, used_cpu, used_ram, used_disk)
VALUES (40001, 8, 8192, 81920, 0, 0, 0);
INSERT INTO public.plans (id, code, cpu, ram_mib, disk_mib, enabled)
VALUES (40001, 'history', 2, 2048, 20480, true);
INSERT INTO public.plan_prices (id, plan_id, daily_price_minor, valid_from)
VALUES (40001, 40001, 1000, now() - interval '1 day');

SET LOCAL ROLE vps_app;
DO $$
DECLARE
    vm_id bigint;
    future_id bigint;
BEGIN
    BEGIN
        INSERT INTO public.compute_nodes (region_id, name) VALUES (49999, 'missing-region');
        RAISE EXCEPTION 'missing region accepted';
    EXCEPTION WHEN SQLSTATE 'P1002' THEN NULL;
    END;
    BEGIN
        INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from)
        VALUES (49999, 500, now() + interval '1 day');
        RAISE EXCEPTION 'missing plan accepted';
    EXCEPTION WHEN SQLSTATE 'P1002' THEN NULL;
    END;
    PERFORM public.topup_wallet(40001, '04000000-0000-4000-8000-000000000001', 40001, 5000);
    SELECT (result #>> '{instance,id}')::bigint INTO STRICT vm_id
    FROM public.rent_instance(40001, '04000000-0000-4000-8000-000000000002', 40001, 40001, 'history', 3);

    BEGIN
        UPDATE public.node_resources SET total_cpu = 1 WHERE node_id = 40001;
        RAISE EXCEPTION 'capacity below usage accepted';
    EXCEPTION WHEN SQLSTATE 'P1015' THEN NULL;
    END;
    UPDATE public.node_resources SET total_cpu = 2 WHERE node_id = 40001;
    PERFORM public.terminate_instance(40001, vm_id);
    UPDATE public.plans SET enabled = false WHERE id = 40001;
    BEGIN
        UPDATE public.plans SET ram_mib = 1024 WHERE id = 40001;
        RAISE EXCEPTION 'used plan changed after termination';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;

    PERFORM 1 FROM public.plans WHERE id = 40001 FOR UPDATE;
    BEGIN
        INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from, valid_to)
        VALUES (40001, 500, now() - interval '3 days', now() - interval '2 days');
        RAISE EXCEPTION 'backdated price created';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        UPDATE public.plan_prices SET daily_price_minor = 500 WHERE id = 40001;
        RAISE EXCEPTION 'price in effect overwritten';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        DELETE FROM public.plan_prices WHERE id = 40001;
        RAISE EXCEPTION 'price in effect removed';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    UPDATE public.plan_prices SET valid_to = now() + interval '1 day' WHERE id = 40001;
    BEGIN
        UPDATE public.plan_prices SET valid_to = NULL WHERE id = 40001;
        RAISE EXCEPTION 'price reopened';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;

    INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from)
    VALUES (40001, 1100, now() + interval '1 day') RETURNING id INTO future_id;
    BEGIN
        UPDATE public.plan_prices SET valid_from = now() - interval '2 days' WHERE id = future_id;
        RAISE EXCEPTION 'future price backdated';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    UPDATE public.plan_prices SET daily_price_minor = 1200 WHERE id = future_id;
    IF NOT EXISTS (SELECT FROM public.v_invoices
                   WHERE plan_price_id = 40001 AND daily_price_minor = 1000 AND total_minor = 3000
                     AND period_end = period_start + interval '72 hours') THEN
        RAISE EXCEPTION 'a new price changed an existing invoice';
    END IF;
    DELETE FROM public.plan_prices WHERE id = future_id;
END;
$$;

SAVEPOINT before_rename;
UPDATE public.instances SET name = 'rolled-back' WHERE user_id = 40001;
ROLLBACK TO before_rename;
SET LOCAL ROLE vps_owner;

SET CONSTRAINTS invoice_charge IMMEDIATE;
SET CONSTRAINTS invoice_charge DEFERRED;
DO $$
DECLARE
    failed_constraint text;
BEGIN
    IF (SELECT count(*) FROM public.audit_log WHERE entity = 'instances') <> 2
       OR NOT EXISTS (
           SELECT 1 FROM public.audit_log a
           JOIN public.audit_log b USING (entity, entity_id)
           JOIN public.instances i ON i.id = a.entity_id
           WHERE a.entity = 'instances' AND i.user_id = 40001
             AND a.operation = 'INSERT' AND a.old_data IS NULL AND a.new_data->'terminated_at' = 'null'::jsonb
             AND b.operation = 'UPDATE' AND b.old_data = a.new_data AND b.new_data = to_jsonb(i)
             AND b.new_data->>'terminated_at' IS NOT NULL AND b.changed_at >= a.changed_at
       ) THEN
        RAISE EXCEPTION 'unexpected instance audit or rollback';
    END IF;
    IF (SELECT count(*) FROM public.audit_log WHERE entity = 'plan_prices') <> 5
       OR NOT EXISTS (
           SELECT 1 FROM public.audit_log a
           JOIN public.audit_log b USING (entity, entity_id)
           JOIN public.audit_log c USING (entity, entity_id)
           WHERE a.entity = 'plan_prices' AND a.operation = 'INSERT' AND a.old_data IS NULL
             AND a.new_data->>'daily_price_minor' = '1100'
             AND b.operation = 'UPDATE' AND b.old_data = a.new_data
             AND b.new_data->>'daily_price_minor' = '1200'
             AND c.operation = 'DELETE' AND c.old_data = b.new_data AND c.new_data IS NULL
             AND c.changed_at >= b.changed_at AND b.changed_at >= a.changed_at
       ) THEN
        RAISE EXCEPTION 'unexpected price audit';
    END IF;
    BEGIN
        INSERT INTO public.invoices (rental_id, plan_price_id, period_start, days, request_id)
        SELECT id, 40001, ends_at, 1, gen_random_uuid() FROM public.rentals;
        SET CONSTRAINTS invoice_charge IMMEDIATE;
        RAISE EXCEPTION 'invoice without charge accepted';
    EXCEPTION WHEN check_violation THEN
        GET STACKED DIAGNOSTICS failed_constraint = CONSTRAINT_NAME;
        IF failed_constraint <> 'invoice_charge' THEN RAISE; END IF;
    END;
    BEGIN
        WITH bill AS (
            INSERT INTO public.invoices (rental_id, plan_price_id, period_start, days, request_id)
            SELECT id, 40001, ends_at, 1, gen_random_uuid() FROM public.rentals
            RETURNING id, request_id
        )
        INSERT INTO public.wallet_transactions (user_id, amount_minor, invoice_id, request_id, created_at)
        SELECT 40001, -1, id, request_id, now() FROM bill;
        SET CONSTRAINTS invoice_charge IMMEDIATE;
        RAISE EXCEPTION 'wrong charge accepted';
    EXCEPTION WHEN check_violation THEN
        GET STACKED DIAGNOSTICS failed_constraint = CONSTRAINT_NAME;
        IF failed_constraint <> 'invoice_charge' THEN RAISE; END IF;
    END;
    BEGIN
        UPDATE public.invoices SET days = 1 WHERE plan_price_id = 40001;
        RAISE EXCEPTION 'invoice update accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        DELETE FROM public.invoices WHERE plan_price_id = 40001;
        RAISE EXCEPTION 'invoice delete accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        UPDATE public.wallet_transactions SET amount_minor = -1 WHERE user_id = 40001 AND invoice_id IS NOT NULL;
        RAISE EXCEPTION 'ledger update accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        DELETE FROM public.wallet_transactions WHERE user_id = 40001;
        RAISE EXCEPTION 'ledger delete accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        UPDATE public.instance_events SET details = '{}' WHERE instance_id IN (
            SELECT id FROM public.instances WHERE user_id = 40001
        );
        RAISE EXCEPTION 'event update accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
    BEGIN
        DELETE FROM public.audit_log WHERE entity = 'plan_prices' AND entity_id = 40001;
        RAISE EXCEPTION 'audit delete accepted';
    EXCEPTION WHEN SQLSTATE 'P1014' THEN NULL;
    END;
END;
$$;

ROLLBACK;
