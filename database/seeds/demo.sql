-- Снимок на 2026-12-01 UTC. Запускать через psql -v ON_ERROR_STOP=1 после миграций.
-- Время аудита и обновления отчёта отражает фактический момент загрузки.
BEGIN;
SET LOCAL ROLE vps_owner;
SET LOCAL TIME ZONE 'UTC';

-- Остальные бизнес-таблицы зависят от этих трёх по FK.
LOCK TABLE public.users, public.regions, public.plans, public.audit_log IN SHARE ROW EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.users) OR EXISTS (SELECT FROM public.regions)
       OR EXISTS (SELECT FROM public.plans) OR EXISTS (SELECT FROM public.audit_log) THEN
        RAISE EXCEPTION 'Demo seed requires an empty database';
    END IF;
END;
$$;

-- Откат тестов мог оставить пропуски в последовательностях пустых таблиц.
ALTER TABLE public.users ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.regions ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.compute_nodes ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.plans ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.plan_prices ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.instances ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.rentals ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.invoices ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.wallet_transactions ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.instance_events ALTER COLUMN id RESTART WITH 1;
ALTER TABLE public.audit_log ALTER COLUMN id RESTART WITH 1;

-- 1 — администратор, 2..120 — арендаторы, 121 и 122 — пользователи без VPS.
-- Заглушка в password_hash исключает вход по общему паролю.
INSERT INTO public.users (email, password_hash, role, created_at, disabled_at, display_name)
SELECT 'demo' || n || '@example.test', '!', CASE WHEN n = 1 THEN 'admin' ELSE 'user' END,
       '2026-01-01', CASE WHEN n IN (120, 122) THEN timestamptz '2026-11-30' END,
       'Demo ' || n
FROM generate_series(1, 122) AS n
ORDER BY n;

INSERT INTO public.wallets (user_id)
SELECT id FROM public.users;

INSERT INTO public.regions (code, name, enabled) VALUES
    ('msk', 'Москва', true),
    ('spb', 'Санкт-Петербург', true),
    ('archive', 'Архив', false);

INSERT INTO public.compute_nodes (region_id, name, enabled) VALUES
    (1, 'msk-1', true), (1, 'msk-2', true),
    (2, 'spb-1', true), (2, 'spb-2', true),
    (2, 'spb-spare', true), (3, 'archive-1', false);

INSERT INTO public.plans (code, cpu, ram_mib, disk_mib, enabled) VALUES
    ('small',  1, 1024, 20480, true),
    ('medium', 2, 4096, 30720, true),
    ('large',  4, 6144, 65536, true),
    ('legacy', 1, 2048, 10240, false);

INSERT INTO public.plan_prices (plan_id, daily_price_minor, valid_from, valid_to)
SELECT p.id, p.cpu * v.rate, v.valid_from, v.valid_to
FROM public.plans p
CROSS JOIN (VALUES
    (100, timestamptz '2026-01-01', timestamptz '2026-07-01'),
    (120, timestamptz '2026-07-01', NULL)
) AS v(rate, valid_from, valid_to)
ORDER BY p.id, v.valid_from;

-- Каждая пятая аренда продлена, часть остальных просрочена и ещё занимает ресурсы.
WITH starts AS (
    SELECT n, timestamptz '2026-01-01' + n * interval '6 hours' AS started
    FROM generate_series(1, 1200) AS n
), leases AS (
    SELECT n, started,
           CASE WHEN n % 5 = 0 OR n % 29 = 0 THEN NULL
                WHEN n % 11 = 0 THEN started + interval '7 days'
                ELSE started + interval '30 days' END AS closed
    FROM starts
)
INSERT INTO public.instances (user_id, node_id, plan_id, name, status, created_at, terminated_at)
SELECT 2 + (n - 1) % 119, 1 + (n - 1) % 4, 1 + (n - 1) % 3, 'demo-vps-' || n,
       CASE WHEN closed IS NULL THEN 'active' ELSE 'terminated' END, started, closed
FROM leases
ORDER BY n;

INSERT INTO public.rentals (instance_id, starts_at, ends_at, closed_at)
SELECT id, created_at,
       created_at + CASE WHEN id % 5 = 0 THEN interval '395 days' ELSE interval '30 days' END,
       terminated_at
FROM public.instances
ORDER BY id;

-- Продление куплено на 14-й день. Цена выбирается на момент покупки,
-- оплаченный период начинается в конце первоначальных 30 суток.
WITH sales AS (
    SELECT id, instance_id, starts_at AS sold_at, starts_at AS period_start, 30 AS days
    FROM public.rentals
    UNION ALL
    SELECT id, instance_id, starts_at + interval '14 days', starts_at + interval '30 days', 365
    FROM public.rentals
    WHERE ends_at > starts_at + interval '30 days'
)
INSERT INTO public.invoices (rental_id, plan_price_id, period_start, period_end,
                             daily_price_minor, days, total_minor, request_id, created_at)
SELECT s.id, p.id, s.period_start, s.period_start + s.days * interval '24 hours',
       p.daily_price_minor, s.days, p.daily_price_minor * s.days,
       md5('demo-invoice-' || s.id || '-' || s.days)::uuid, s.sold_at
FROM sales s
JOIN public.instances i ON i.id = s.instance_id
JOIN public.plan_prices p ON p.plan_id = i.plan_id
    AND tstzrange(p.valid_from, p.valid_to, '[)') @> s.sold_at
ORDER BY s.sold_at, s.id;

INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, request_id, created_at)
SELECT id, 1000000, 'topup', md5('demo-topup-' || id)::uuid, '2026-01-01 01:00'
FROM public.users
WHERE id BETWEEN 2 AND 120
ORDER BY id;

INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, invoice_id, request_id, created_at)
SELECT i.user_id, -v.total_minor, 'charge', v.id, v.request_id, v.created_at
FROM public.invoices v
JOIN public.rentals r ON r.id = v.rental_id
JOIN public.instances i ON i.id = r.instance_id
ORDER BY v.id;

UPDATE public.wallets w
SET balance_minor = t.balance
FROM (SELECT user_id, SUM(amount_minor) AS balance FROM public.wallet_transactions GROUP BY user_id) t
WHERE t.user_id = w.user_id;

INSERT INTO public.instance_events (instance_id, kind, created_at, details)
SELECT r.instance_id, CASE WHEN v.period_start = r.starts_at THEN 'created' ELSE 'extended' END,
       v.created_at, jsonb_build_object('invoice_id', v.id)
FROM public.invoices v
JOIN public.rentals r ON r.id = v.rental_id
UNION ALL
SELECT id, 'terminated', terminated_at, '{}'::jsonb
FROM public.instances WHERE status = 'terminated'
ORDER BY created_at, instance_id;

INSERT INTO public.node_resources (node_id, total_cpu, total_ram, total_disk, used_cpu, used_ram, used_disk)
SELECT n.id, 256, 512 * 1024, 4096 * 1024,
       COALESCE(SUM(p.cpu), 0), COALESCE(SUM(p.ram_mib), 0), COALESCE(SUM(p.disk_mib), 0)
FROM public.compute_nodes n
LEFT JOIN public.instances i ON i.node_id = n.id AND i.status = 'active'
LEFT JOIN public.plans p ON p.id = i.plan_id
GROUP BY n.id;
COMMIT;

BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL ROLE vps_owner;
SELECT * FROM public.refresh_monthly_revenue(1);
COMMIT;
