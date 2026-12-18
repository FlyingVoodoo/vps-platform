-- Synthetic data from database/tests/analytics.sql in DB PR #32, migration 006.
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

INSERT INTO public.instances (id, user_id, node_id, plan_id, name, created_at, terminated_at) VALUES
    (50001, 50002, 50001, 50001, 'a', '2025-02-01', NULL),
    (50002, 50003, 50001, 50002, 'b', '2025-02-02', '2025-02-03');
INSERT INTO public.rentals (id, instance_id, starts_at, ends_at, closed_at) VALUES
    (50001, 50001, '2025-02-01', '2025-02-04', NULL),
    (50002, 50002, '2025-02-02', '2025-02-03', '2025-02-03');
INSERT INTO public.invoices (id, rental_id, plan_price_id, period_start, days, request_id) VALUES
    (50001, 50001, 50002, '2025-02-01', 1, '05000000-0000-4000-8000-000000000001'),
    (50002, 50001, 50002, '2025-02-02', 2, '05000000-0000-4000-8000-000000000002'),
    (50003, 50002, 50003, '2025-02-02', 1, '05000000-0000-4000-8000-000000000003');
INSERT INTO public.wallet_transactions (user_id, amount_minor, invoice_id, request_id, created_at) VALUES
    (50002, 3000, NULL, '05000000-0000-4000-8000-000000000004', '2025-01-31'),
    (50003, 1500, NULL, '05000000-0000-4000-8000-000000000005', '2025-01-31'),
    (50002, -1000, 50001, '05000000-0000-4000-8000-000000000001', '2025-02-01'),
    (50002, -2000, 50002, '05000000-0000-4000-8000-000000000002', '2025-02-01 23:00'),
    (50003, -1500, 50003, '05000000-0000-4000-8000-000000000003', '2025-02-02');

SET CONSTRAINTS invoice_charge IMMEDIATE;
