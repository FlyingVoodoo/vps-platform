\set ON_ERROR_STOP on
BEGIN;
SET LOCAL ROLE vps_owner;

INSERT INTO public.users (id, email, password_hash, role, disabled_at) VALUES
    (30001, 'admin@example.test', '!', 'admin', NULL),
    (30002, 'user@example.test', '!', 'user', NULL),
    (30003, 'disabled@example.test', '!', 'user', now());
INSERT INTO public.wallets (user_id) VALUES (30001), (30002), (30003);
INSERT INTO public.regions (id, code, name) VALUES (30001, 'test', 'Test');
INSERT INTO public.compute_nodes (id, region_id, name) VALUES (30001, 30001, 'Node');
INSERT INTO public.node_resources (node_id, total_cpu, total_ram, total_disk)
VALUES (30001, 8, 8192, 102400);
INSERT INTO public.plans (id, code, cpu, ram_mib, disk_mib) VALUES
    (30001, 'test', 2, 6144, 10240), (30002, 'no-price', 1, 512, 1024);
INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from)
VALUES (30001, 1000, now() - interval '1 day');

SET LOCAL ROLE vps_app;
DO $$
DECLARE
    topup_id uuid := gen_random_uuid();
    rent_id uuid := gen_random_uuid();
    extend_id uuid := gen_random_uuid();
    vm bigint;
    initial jsonb;
    renewed jsonb;
    deposit jsonb;
    closed jsonb;
BEGIN
    BEGIN
        PERFORM public.rent_instance(30002, rent_id, 30001, 30001, '  ', 1);
        RAISE EXCEPTION 'blank name';
    EXCEPTION WHEN SQLSTATE 'P1001' THEN NULL;
    END;
    BEGIN
        PERFORM public.topup_wallet(30002, topup_id, 30002, 5000);
        RAISE EXCEPTION 'topup by user';
    EXCEPTION WHEN SQLSTATE 'P1004' THEN NULL;
    END;
    BEGIN
        PERFORM public.rent_instance(30003, rent_id, 30001, 30001, 'vps', 1);
        RAISE EXCEPTION 'disabled actor';
    EXCEPTION WHEN SQLSTATE 'P1003' THEN NULL;
    END;
    BEGIN
        PERFORM public.rent_instance(30002, rent_id, 30001, 30002, 'vps', 1);
        RAISE EXCEPTION 'missing price';
    EXCEPTION WHEN SQLSTATE 'P1006' THEN NULL;
    END;
    BEGIN
        PERFORM public.rent_instance(30002, rent_id, 30001, 30001, 'vps', 1);
        RAISE EXCEPTION 'empty wallet';
    EXCEPTION WHEN SQLSTATE 'P1007' THEN NULL;
    END;
    IF EXISTS (SELECT FROM public.instances) OR EXISTS (SELECT FROM public.invoices)
       OR EXISTS (SELECT FROM public.node_resources WHERE (used_cpu, used_ram, used_disk) <> (0, 0, 0)) THEN
        RAISE EXCEPTION 'reservation survived failure';
    END IF;

    SELECT result INTO STRICT deposit FROM public.topup_wallet(30001, topup_id, 30002, 5000) WHERE NOT replayed;
    IF deposit #>> '{wallet,balance_minor}' IS DISTINCT FROM '5000'
       OR deposit #>> '{transaction,kind}' IS DISTINCT FROM 'topup'
       OR (deposit->'transaction') ? 'request_id' THEN
        RAISE EXCEPTION 'topup result';
    END IF;
    BEGIN
        PERFORM public.topup_wallet(30001, gen_random_uuid(), 30002, 9223372036854775807);
        RAISE EXCEPTION 'overflow';
    EXCEPTION WHEN SQLSTATE 'P1012' THEN NULL;
    END;
    SELECT result INTO STRICT initial
    FROM public.rent_instance(30002, rent_id, 30001, 30001, 'vps', 2) WHERE NOT replayed;
    vm := (initial #>> '{instance,id}')::bigint;
    IF initial #>> '{wallet,balance_minor}' IS DISTINCT FROM '3000'
       OR initial #>> '{instance,status}' IS DISTINCT FROM 'active'
       OR initial #>> '{invoice,daily_price_minor}' IS DISTINCT FROM '1000'
       OR initial #>> '{invoice,total_minor}' IS DISTINCT FROM '2000'
       OR initial #>> '{invoice,period_end}' IS DISTINCT FROM initial #>> '{instance,rental,ends_at}'
       OR NOT EXISTS (SELECT FROM public.v_wallet_transactions
                      WHERE kind = 'charge' AND amount_minor = -2000 AND request_id = rent_id)
       OR initial #>> '{instance,rental,starts_at}' IS DISTINCT FROM initial #>> '{invoice,created_at}'
       OR NOT (initial #>> '{invoice,created_at}') LIKE '%Z'
       OR (initial->'invoice') ? 'request_id' THEN
        RAISE EXCEPTION 'rent result';
    END IF;
    BEGIN
        PERFORM public.extend_rental(30001, gen_random_uuid(), vm, 1);
        RAISE EXCEPTION 'foreign instance';
    EXCEPTION WHEN SQLSTATE 'P1002' THEN NULL;
    END;
    BEGIN
        PERFORM public.rent_instance(30002, rent_id, 30001, 30001, 'vps ', 2);
        RAISE EXCEPTION 'changed payload';
    EXCEPTION WHEN SQLSTATE 'P1011' THEN NULL;
    END;
    BEGIN
        PERFORM public.topup_wallet(30001, rent_id, 30002, 1);
        RAISE EXCEPTION 'global UUID';
    EXCEPTION WHEN SQLSTATE 'P1011' THEN NULL;
    END;
    BEGIN
        PERFORM public.rent_instance(30002, gen_random_uuid(), 30001, 30001, 'second', 1);
        RAISE EXCEPTION 'oversubscription';
    EXCEPTION WHEN SQLSTATE 'P1008' THEN NULL;
    END;
    UPDATE public.plans SET enabled = false WHERE id = 30001;
    BEGIN
        PERFORM public.rent_instance(30002, gen_random_uuid(), 30001, 30001, 'second', 1);
        RAISE EXCEPTION 'disabled plan';
    EXCEPTION WHEN SQLSTATE 'P1005' THEN NULL;
    END;
    SELECT result INTO STRICT renewed FROM public.extend_rental(30002, extend_id, vm, 1) WHERE NOT replayed;
    IF renewed #>> '{invoice,period_start}' IS DISTINCT FROM initial #>> '{invoice,period_end}'
       OR renewed #>> '{wallet,balance_minor}' IS DISTINCT FROM '2000' THEN
        RAISE EXCEPTION 'extend result';
    END IF;
    SELECT result INTO STRICT closed FROM public.terminate_instance(30002, vm) WHERE NOT replayed;
    IF closed->>'status' IS DISTINCT FROM 'terminated'
       OR closed->>'terminated_at' IS DISTINCT FROM closed #>> '{rental,closed_at}'
       OR NOT EXISTS (SELECT FROM public.terminate_instance(30002, vm) WHERE replayed AND result = closed)
       OR NOT EXISTS (SELECT FROM public.topup_wallet(30001, topup_id, 30002, 5000) WHERE replayed AND result = deposit)
       OR NOT EXISTS (SELECT FROM public.rent_instance(30002, rent_id, 30001, 30001, 'vps', 2) WHERE replayed AND result = initial)
       OR NOT EXISTS (SELECT FROM public.extend_rental(30002, extend_id, vm, 1) WHERE replayed AND result = renewed) THEN
        RAISE EXCEPTION 'unexpected replay';
    END IF;
    BEGIN
        PERFORM public.extend_rental(30002, gen_random_uuid(), vm, 1);
        RAISE EXCEPTION 'terminated instance';
    EXCEPTION WHEN SQLSTATE 'P1009' THEN NULL;
    END;
END;
$$;

SET CONSTRAINTS ALL IMMEDIATE;
SET CONSTRAINTS ALL DEFERRED;
SET LOCAL ROLE vps_owner;
DO $$
BEGIN
    IF (SELECT count(*) FROM public.operation_requests) <> 3
       OR (SELECT count(*) FROM public.invoices) <> 2
       OR (SELECT count(*) FROM public.instance_events) <> 3
       OR (SELECT count(*) FROM public.wallet_transactions) <> 3
       OR (SELECT sum(amount_minor) FROM public.wallet_transactions) <> 2000
       OR (SELECT balance_minor FROM public.wallets WHERE user_id = 30002) <> 2000
       OR EXISTS (SELECT FROM public.node_resources WHERE (used_cpu, used_ram, used_disk) <> (0, 0, 0)) THEN
        RAISE EXCEPTION 'extra side effects';
    END IF;
END;
$$;

SAVEPOINT paid;
UPDATE public.plans SET enabled = true WHERE id = 30001;
SELECT replayed FROM public.rent_instance(30002, gen_random_uuid(), 30001, 30001, 'rollback', 1);
ROLLBACK TO paid;

DO $$
BEGIN
    IF (SELECT count(*) FROM public.operation_requests) <> 3
       OR (SELECT count(*) FROM public.instances) <> 1
       OR (SELECT count(*) FROM public.rentals) <> 1
       OR (SELECT count(*) FROM public.invoices) <> 2
       OR (SELECT count(*) FROM public.instance_events) <> 3
       OR (SELECT count(*) FROM public.wallet_transactions) <> 3
       OR (SELECT balance_minor FROM public.wallets WHERE user_id = 30002) <> 2000
       OR EXISTS (SELECT FROM public.node_resources WHERE (used_cpu, used_ram, used_disk) <> (0, 0, 0)) THEN
        RAISE EXCEPTION 'partial rollback';
    END IF;
END;
$$;

-- Истёкшие VPS, в том числе у отключённого владельца.
INSERT INTO public.instances (id, user_id, node_id, plan_id, name, created_at)
VALUES (31001, 30002, 30001, 30002, 'one', now() - interval '2 days'),
       (31002, 30003, 30001, 30002, 'two', now() - interval '2 days');
INSERT INTO public.rentals (instance_id, starts_at, ends_at)
SELECT id, created_at, now() - interval '1 day' FROM public.instances WHERE terminated_at IS NULL;
UPDATE public.node_resources SET used_cpu = 2, used_ram = 1024, used_disk = 2048;
SET LOCAL ROLE vps_app;
DO $$
DECLARE
    batch jsonb;
BEGIN
    BEGIN
        PERFORM public.extend_rental(30002, gen_random_uuid(), 31001, 1);
        RAISE EXCEPTION 'expired rental';
    EXCEPTION WHEN SQLSTATE 'P1010' THEN NULL;
    END;
    SELECT result INTO STRICT batch FROM public.expire_rentals(30001, 1);
    IF batch #>> '{items,0,id}' IS DISTINCT FROM '31001' OR batch->>'has_more' IS DISTINCT FROM 'true' THEN
        RAISE EXCEPTION 'first batch';
    END IF;
    SELECT result INTO STRICT batch FROM public.expire_rentals(30001);
    IF batch #>> '{items,0,id}' IS DISTINCT FROM '31002' OR batch->>'has_more' IS DISTINCT FROM 'false' THEN
        RAISE EXCEPTION 'last batch';
    END IF;
    IF (SELECT result->>'processed' FROM public.expire_rentals(30001)) IS DISTINCT FROM '0'
       OR EXISTS (SELECT FROM public.node_resources WHERE (used_cpu, used_ram, used_disk) <> (0, 0, 0)) THEN
        RAISE EXCEPTION 'repeat expire';
    END IF;
END;
$$;
ROLLBACK;
