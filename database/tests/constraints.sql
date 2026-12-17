BEGIN;
SET LOCAL ROLE vps_app;

INSERT INTO public.users (email, password_hash, role)
VALUES ('client@example.test', '!', 'user');
INSERT INTO public.wallets (user_id) SELECT id FROM public.users WHERE email = 'client@example.test';
INSERT INTO public.regions (name, code) VALUES ('Region', 'region');
INSERT INTO public.compute_nodes (region_id, name) SELECT id, 'test' FROM public.regions;
INSERT INTO public.node_resources (node_id, total_cpu, total_ram, total_disk)
SELECT id, 4, 4096, 10000 FROM public.compute_nodes;
INSERT INTO public.plans (code, cpu, ram_mib, disk_mib) VALUES ('cpu1', 1, 512, 1000);

DO $$
DECLARE
    plan bigint := (SELECT id FROM public.plans);
BEGIN
    INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from, valid_to)
    VALUES (plan, 100, now() + interval '1 day', now() + interval '2 days'),
           (plan, 200, now() + interval '2 days', NULL);
    BEGIN
        INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from)
        VALUES (plan, 250, now() + interval '3 days');
        RAISE EXCEPTION 'пересечение цен';
    EXCEPTION WHEN exclusion_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO public.users (email, password_hash, role)
        VALUES ('client@example.test', '!', 'admin');
        RAISE EXCEPTION 'повторный email';
    EXCEPTION WHEN unique_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO public.wallets (user_id) VALUES (-1);
        RAISE EXCEPTION 'нет пользователя';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
    BEGIN
        UPDATE public.node_resources SET used_cpu = 1;
        RAISE EXCEPTION 'прямая запись used_cpu';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
        UPDATE public.wallets SET balance_minor = 1;
        RAISE EXCEPTION 'прямая запись баланса';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
        DELETE FROM public.wallet_transactions;
        RAISE EXCEPTION 'прямое удаление проводок';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
END;
$$;

SET LOCAL ROLE vps_owner;
DO $$
BEGIN
    BEGIN
        UPDATE public.node_resources SET used_ram = total_ram + 1;
        RAISE EXCEPTION 'превышение ёмкости';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        UPDATE public.wallets SET balance_minor = -1;
        RAISE EXCEPTION 'отрицательный баланс';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        INSERT INTO public.wallet_transactions (user_id, kind, amount_minor, request_id, created_at)
        SELECT user_id, 'topup', -1, gen_random_uuid(), now() FROM public.wallets;
        RAISE EXCEPTION 'отрицательное пополнение';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
END;
$$;
ROLLBACK;
