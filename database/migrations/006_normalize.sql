-- +goose Up
SET LOCAL ROLE vps_owner;
SELECT pg_advisory_xact_lock(7307, 1);
LOCK TABLE public.instances, public.rentals, public.plan_prices, public.invoices,
           public.wallet_transactions IN ACCESS EXCLUSIVE MODE;

-- Старый снимок должен точно восстанавливаться из версии цены и списания.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM public.invoices b
        JOIN public.plan_prices p ON p.id = b.plan_price_id
        JOIN public.rentals r ON r.id = b.rental_id
        JOIN public.instances i ON i.id = r.instance_id
        LEFT JOIN public.wallet_transactions t ON t.invoice_id = b.id
        WHERE p.plan_id <> i.plan_id OR p.daily_price_minor <> b.daily_price_minor
           OR NOT (tstzrange(p.valid_from, p.valid_to, '[)') @> b.created_at)
           OR t.id IS NULL OR t.user_id <> i.user_id OR t.amount_minor <> -b.total_minor
           OR t.request_id <> b.request_id OR t.created_at <> b.created_at
    ) THEN
        RAISE EXCEPTION '006: invoice differs from its price or charge';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP MATERIALIZED VIEW public.mv_monthly_revenue;

CREATE OR REPLACE VIEW public.v_active_rentals AS
SELECT r.id, u.id AS user_id, u.email, i.id AS instance_id,
       g.id AS region_id, g.code AS region_code, i.plan_id, r.starts_at, r.ends_at
FROM public.rentals r
JOIN public.instances i ON i.id = r.instance_id
JOIN public.users u ON u.id = i.user_id
JOIN public.compute_nodes n ON n.id = i.node_id
JOIN public.regions g ON g.id = n.region_id
WHERE i.terminated_at IS NULL AND r.closed_at IS NULL;

CREATE OR REPLACE VIEW public.v_node_utilization AS
WITH capacities AS (
    SELECT n.id, n.region_id, n.name, n.enabled,
           nr.total_cpu, nr.total_ram AS total_ram_mib, nr.total_disk AS total_disk_mib,
           COALESCE(SUM(p.cpu), 0)::integer AS used_cpu,
           COALESCE(SUM(p.ram_mib), 0)::integer AS used_ram_mib,
           COALESCE(SUM(p.disk_mib), 0)::integer AS used_disk_mib
    FROM public.compute_nodes n
    JOIN public.node_resources nr ON nr.node_id = n.id
    LEFT JOIN public.instances i ON i.node_id = n.id AND i.terminated_at IS NULL
    LEFT JOIN public.plans p ON p.id = i.plan_id
    GROUP BY n.id, nr.node_id
)
SELECT capacities.*,
       ROUND(100.0 * used_cpu / total_cpu, 2) AS cpu_percent,
       ROUND(100.0 * used_ram_mib / total_ram_mib, 2) AS ram_percent,
       ROUND(100.0 * used_disk_mib / total_disk_mib, 2) AS disk_percent
FROM capacities;

ALTER TABLE public.instances DROP COLUMN status;
ALTER TABLE public.wallet_transactions
    DROP COLUMN kind,
    ADD CONSTRAINT wallet_transactions_sign CHECK (
        (amount_minor > 0 AND invoice_id IS NULL) OR (amount_minor < 0 AND invoice_id IS NOT NULL)
    );
ALTER TABLE public.invoices
    DROP COLUMN daily_price_minor, DROP COLUMN total_minor,
    DROP COLUMN period_end, DROP COLUMN created_at;

-- Сначала создаётся счёт, затем в этой же транзакции проходит оплата.
-- +goose StatementBegin
CREATE FUNCTION public.check_invoice_charge() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF NOT EXISTS (
        SELECT FROM public.rentals r
        JOIN public.instances i ON i.id = r.instance_id
        JOIN public.plan_prices p ON p.plan_id = i.plan_id
        JOIN public.wallet_transactions t ON t.user_id = i.user_id
        WHERE r.id = NEW.rental_id AND p.id = NEW.plan_price_id
          AND t.invoice_id = NEW.id AND t.request_id = NEW.request_id
          AND t.amount_minor = -public.checked_amount(p.daily_price_minor::numeric * NEW.days)
          AND tstzrange(p.valid_from, p.valid_to, '[)') @> t.created_at
    ) THEN
        RAISE EXCEPTION 'missing or inconsistent invoice charge'
            USING ERRCODE = '23514', CONSTRAINT = 'invoice_charge';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION public.check_invoice_charge() FROM PUBLIC;

CREATE CONSTRAINT TRIGGER invoice_charge
AFTER INSERT ON public.invoices
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION public.check_invoice_charge();

CREATE VIEW public.v_instances AS
SELECT id, user_id, node_id, plan_id, name,
       CASE WHEN terminated_at IS NULL THEN 'active' ELSE 'terminated' END AS status,
       created_at, terminated_at
FROM public.instances;

CREATE VIEW public.v_wallet_transactions AS
SELECT id, user_id, amount_minor,
       CASE WHEN amount_minor > 0 THEN 'topup' ELSE 'charge' END AS kind,
       invoice_id, request_id, created_at
FROM public.wallet_transactions;

CREATE VIEW public.v_invoices AS
SELECT b.id, b.rental_id, b.plan_price_id, b.period_start,
       b.period_start + b.days * interval '24 hours' AS period_end,
       p.daily_price_minor, b.days,
       public.checked_amount(p.daily_price_minor::numeric * b.days) AS total_minor,
       b.request_id, t.created_at
FROM public.invoices b
JOIN public.plan_prices p ON p.id = b.plan_price_id
JOIN public.wallet_transactions t ON t.invoice_id = b.id;

GRANT SELECT ON public.v_instances, public.v_wallet_transactions, public.v_invoices TO vps_app;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.instance_json(p_id bigint) RETURNS jsonb
LANGUAGE sql STABLE AS $$
    SELECT jsonb_build_object(
        'id', i.id, 'user_id', i.user_id, 'node_id', i.node_id, 'region_id', n.region_id,
        'plan_id', i.plan_id, 'name', i.name, 'status', i.status,
        'created_at', public.utc_text(i.created_at), 'terminated_at', public.utc_text(i.terminated_at),
        'rental', jsonb_build_object(
            'id', r.id, 'starts_at', public.utc_text(r.starts_at),
            'ends_at', public.utc_text(r.ends_at), 'closed_at', public.utc_text(r.closed_at)
        )
    )
    FROM public.v_instances i
    JOIN public.rentals r ON r.instance_id = i.id
    JOIN public.compute_nodes n ON n.id = i.node_id
    WHERE i.id = p_id
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.topup_wallet(p_actor_id bigint, p_request_id uuid, p_user_id bigint, p_amount_minor bigint)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    balance bigint;
    entry public.wallet_transactions;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_user_id IS NULL OR p_user_id < 1
       OR p_amount_minor IS NULL OR p_amount_minor < 1 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM id FROM public.users WHERE id IN (p_actor_id, p_user_id) ORDER BY id FOR SHARE;
    PERFORM public.check_actor(p_actor_id, true);
    response := public.claim_request(p_actor_id, p_request_id, 'topup_wallet',
        jsonb_build_object('user_id', p_user_id, 'amount_minor', p_amount_minor));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    SELECT balance_minor INTO balance FROM public.wallets WHERE user_id = p_user_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    balance := public.checked_amount(balance::numeric + p_amount_minor);
    UPDATE public.wallets SET balance_minor = balance WHERE user_id = p_user_id;
    INSERT INTO public.wallet_transactions (user_id, amount_minor, request_id, created_at)
    VALUES (p_user_id, p_amount_minor, p_request_id, clock_timestamp())
    RETURNING * INTO entry;

    response := jsonb_build_object(
        'transaction', (to_jsonb(entry) - 'request_id') || jsonb_build_object(
            'kind', 'topup', 'created_at', public.utc_text(entry.created_at)),
        'wallet', jsonb_build_object('user_id', p_user_id, 'balance_minor', balance, 'currency', 'RUB')
    );
    UPDATE public.operation_requests SET result = response WHERE request_id = p_request_id;
    RETURN QUERY SELECT response, false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.charge_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint,
    p_plan_id bigint, p_days integer, p_time timestamptz, p_event text)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    price public.plan_prices;
    bill public.v_invoices;
    bill_id bigint;
    lease public.rentals;
    amount bigint;
    balance bigint;
    response jsonb;
BEGIN
    SELECT * INTO price FROM public.plan_prices
    WHERE plan_id = p_plan_id AND tstzrange(valid_from, valid_to, '[)') @> p_time;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'price_unavailable' USING ERRCODE = 'P1006';
    END IF;
    amount := public.checked_amount(price.daily_price_minor::numeric * p_days);
    UPDATE public.wallets SET balance_minor = balance_minor - amount
    WHERE user_id = p_actor_id AND balance_minor >= amount
    RETURNING balance_minor INTO balance;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'insufficient_funds' USING ERRCODE = 'P1007';
    END IF;

    IF p_event = 'created' THEN
        INSERT INTO public.rentals (instance_id, starts_at, ends_at)
        VALUES (p_instance_id, p_time, p_time + p_days * interval '24 hours')
        RETURNING * INTO lease;
    ELSE
        UPDATE public.rentals SET ends_at = ends_at + p_days * interval '24 hours'
        WHERE instance_id = p_instance_id RETURNING * INTO STRICT lease;
    END IF;

    INSERT INTO public.invoices (rental_id, plan_price_id, period_start, days, request_id)
    VALUES (lease.id, price.id, lease.ends_at - p_days * interval '24 hours', p_days, p_request_id)
    RETURNING id INTO bill_id;
    INSERT INTO public.wallet_transactions (user_id, amount_minor, invoice_id, request_id, created_at)
    VALUES (p_actor_id, -amount, bill_id, p_request_id, p_time);
    SELECT * INTO STRICT bill FROM public.v_invoices WHERE id = bill_id;
    INSERT INTO public.instance_events (instance_id, kind, created_at, details)
    VALUES (p_instance_id, p_event, p_time, jsonb_build_object('invoice_id', bill.id));

    response := jsonb_build_object(
        'instance', public.instance_json(p_instance_id),
        'invoice', (to_jsonb(bill) - 'request_id') || jsonb_build_object(
            'period_start', public.utc_text(bill.period_start), 'period_end', public.utc_text(bill.period_end),
            'created_at', public.utc_text(bill.created_at)),
        'wallet', jsonb_build_object('user_id', p_actor_id, 'balance_minor', balance, 'currency', 'RUB')
    );
    UPDATE public.operation_requests SET result = response WHERE request_id = p_request_id;
    RETURN response;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.rent_instance(p_actor_id bigint, p_request_id uuid, p_region_id bigint,
    p_plan_id bigint, p_name text, p_days integer)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    plan public.plans;
    region_enabled boolean;
    candidates bigint[];
    candidate bigint;
    vm_id bigint;
    t_op timestamptz;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_region_id IS NULL OR p_region_id < 1 OR p_plan_id IS NULL
       OR p_plan_id < 1 OR p_name IS NULL OR p_name !~ '\S' OR length(p_name) > 100
       OR p_days IS NULL OR p_days NOT BETWEEN 1 AND 365 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    response := public.claim_request(p_actor_id, p_request_id, 'rent_instance',
        jsonb_build_object('region_id', p_region_id, 'plan_id', p_plan_id, 'name', p_name, 'days', p_days));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    PERFORM 1 FROM public.wallets WHERE user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    SELECT enabled INTO region_enabled FROM public.regions WHERE id = p_region_id FOR SHARE;
    SELECT * INTO plan FROM public.plans WHERE id = p_plan_id FOR SHARE;
    IF NOT FOUND OR region_enabled IS NULL THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    ELSIF NOT region_enabled OR NOT plan.enabled THEN
        RAISE EXCEPTION 'catalog_disabled' USING ERRCODE = 'P1005';
    END IF;
    PERFORM id FROM public.plan_prices WHERE plan_id = p_plan_id ORDER BY id FOR SHARE;
    candidates := ARRAY(
        SELECT id FROM public.compute_nodes
        WHERE region_id = p_region_id AND enabled ORDER BY id FOR SHARE
    );
    FOREACH candidate IN ARRAY candidates LOOP
        PERFORM node_id FROM public.node_resources WHERE node_id = candidate FOR UPDATE;
        UPDATE public.node_resources
        SET used_cpu = used_cpu + plan.cpu,
            used_ram = used_ram + plan.ram_mib,
            used_disk = used_disk + plan.disk_mib
        WHERE node_id = candidate AND total_cpu - used_cpu >= plan.cpu
          AND total_ram - used_ram >= plan.ram_mib AND total_disk - used_disk >= plan.disk_mib;
        EXIT WHEN FOUND;
        candidate := NULL;
    END LOOP;
    IF candidate IS NULL THEN
        RAISE EXCEPTION 'insufficient_resources' USING ERRCODE = 'P1008';
    END IF;

    t_op := clock_timestamp();
    INSERT INTO public.instances (user_id, node_id, plan_id, name, created_at)
    VALUES (p_actor_id, candidate, p_plan_id, p_name, t_op)
    RETURNING id INTO vm_id;
    RETURN QUERY SELECT public.charge_rental(p_actor_id, p_request_id, vm_id, p_plan_id, p_days, t_op, 'created'), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.extend_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint, p_days integer)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    vm public.instances;
    lease public.rentals;
    t_op timestamptz;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_instance_id IS NULL OR p_instance_id < 1
       OR p_days IS NULL OR p_days NOT BETWEEN 1 AND 365 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    IF NOT EXISTS (SELECT FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id) THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    response := public.claim_request(p_actor_id, p_request_id, 'extend_rental',
        jsonb_build_object('instance_id', p_instance_id, 'days', p_days));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    PERFORM 1 FROM public.wallets WHERE user_id = p_actor_id FOR UPDATE;
    SELECT * INTO vm FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    SELECT * INTO STRICT lease FROM public.rentals WHERE instance_id = p_instance_id FOR UPDATE;
    IF vm.terminated_at IS NOT NULL OR lease.closed_at IS NOT NULL THEN
        RAISE EXCEPTION 'rental_not_active' USING ERRCODE = 'P1009';
    END IF;
    PERFORM id FROM public.plans WHERE id = vm.plan_id FOR SHARE;
    PERFORM id FROM public.plan_prices WHERE plan_id = vm.plan_id ORDER BY id FOR SHARE;
    t_op := clock_timestamp();
    IF lease.ends_at <= t_op THEN
        RAISE EXCEPTION 'rental_expired' USING ERRCODE = 'P1010';
    END IF;
    RETURN QUERY SELECT public.charge_rental(p_actor_id, p_request_id, vm.id, vm.plan_id, p_days, t_op, 'extended'), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.close_instance(p_id bigint) RETURNS jsonb
LANGUAGE plpgsql AS $$
DECLARE
    vm public.instances;
    t_op timestamptz := clock_timestamp();
BEGIN
    UPDATE public.instances SET terminated_at = t_op
    WHERE id = p_id AND terminated_at IS NULL RETURNING * INTO STRICT vm;
    UPDATE public.rentals SET closed_at = t_op WHERE instance_id = p_id;
    UPDATE public.node_resources nr
    SET used_cpu = nr.used_cpu - p.cpu, used_ram = nr.used_ram - p.ram_mib,
        used_disk = nr.used_disk - p.disk_mib
    FROM public.plans p WHERE p.id = vm.plan_id AND nr.node_id = vm.node_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'missing node resources';
    END IF;
    INSERT INTO public.instance_events (instance_id, kind, created_at)
    VALUES (p_id, 'terminated', t_op);
    RETURN public.instance_json(p_id);
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.terminate_instance(p_actor_id bigint, p_instance_id bigint)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    vm public.instances;
BEGIN
    IF p_instance_id IS NULL OR p_instance_id < 1 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    SELECT * INTO vm FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    PERFORM id FROM public.rentals WHERE instance_id = vm.id FOR UPDATE;
    IF vm.terminated_at IS NOT NULL THEN
        RETURN QUERY SELECT public.instance_json(vm.id), true;
        RETURN;
    END IF;
    PERFORM id FROM public.plans WHERE id = vm.plan_id FOR SHARE;
    PERFORM node_id FROM public.node_resources WHERE node_id = vm.node_id FOR UPDATE;
    RETURN QUERY SELECT public.close_instance(vm.id), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.expire_rentals(p_actor_id bigint, p_limit integer DEFAULT 20)
RETURNS TABLE (result jsonb)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    cutoff timestamptz := transaction_timestamp();
    batch bigint[];
    vm_id bigint;
    items jsonb := '[]';
BEGIN
    IF p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id, true);
    batch := ARRAY(
        SELECT i.id FROM public.instances i JOIN public.rentals r ON r.instance_id = i.id
        WHERE i.terminated_at IS NULL AND r.closed_at IS NULL AND r.ends_at <= cutoff
        ORDER BY i.id LIMIT p_limit FOR UPDATE OF i, r
    );
    PERFORM id FROM public.plans
    WHERE id IN (SELECT plan_id FROM public.instances WHERE id = ANY(batch))
    ORDER BY id FOR SHARE;
    PERFORM node_id FROM public.node_resources
    WHERE node_id IN (SELECT i.node_id FROM public.instances i WHERE i.id = ANY(batch))
    ORDER BY node_id FOR UPDATE;
    FOREACH vm_id IN ARRAY batch LOOP
        IF EXISTS (SELECT FROM public.rentals WHERE instance_id = vm_id AND closed_at IS NULL AND ends_at <= cutoff) THEN
            items := items || public.close_instance(vm_id);
        END IF;
    END LOOP;
    RETURN QUERY SELECT jsonb_build_object(
        'cutoff', public.utc_text(cutoff), 'items', items, 'processed', jsonb_array_length(items),
        'has_more', EXISTS (
            SELECT FROM public.instances i JOIN public.rentals r ON r.instance_id = i.id
            WHERE i.terminated_at IS NULL AND r.closed_at IS NULL AND r.ends_at <= cutoff
        )
    );
END;
$$;
-- +goose StatementEnd

CREATE MATERIALIZED VIEW public.mv_monthly_revenue AS
SELECT date_trunc('month', inv.created_at AT TIME ZONE 'UTC')::date AS month,
       n.region_id, COUNT(*) AS invoice_count, SUM(inv.total_minor) AS revenue_minor
FROM public.v_invoices inv
JOIN public.rentals r ON r.id = inv.rental_id
JOIN public.instances i ON i.id = r.instance_id
JOIN public.compute_nodes n ON n.id = i.node_id
GROUP BY 1, n.region_id
WITH NO DATA;

GRANT SELECT ON public.mv_monthly_revenue TO vps_app;

-- Обновляем только ранее заполненный срез. Пустая установка ждёт первого refresh.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.mv_refresh_state) THEN
        REFRESH MATERIALIZED VIEW public.mv_monthly_revenue;
        UPDATE public.mv_refresh_state
        SET source_snapshot_at = transaction_timestamp(), refreshed_at = clock_timestamp()
        WHERE view_name = 'mv_monthly_revenue';
    END IF;
END;
$$;
-- +goose StatementEnd

RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;
SELECT pg_advisory_xact_lock(7307, 1);
LOCK TABLE public.instances, public.rentals, public.plan_prices, public.invoices,
           public.wallet_transactions IN ACCESS EXCLUSIVE MODE;

DROP MATERIALIZED VIEW public.mv_monthly_revenue;

DROP TRIGGER invoice_charge ON public.invoices;
DROP FUNCTION public.check_invoice_charge();

-- Восстановление колонок при откате не должно создавать события аудита.
ALTER TABLE public.instances DISABLE TRIGGER audit_instances;
ALTER TABLE public.instances ADD COLUMN status text;
UPDATE public.instances SET status = CASE WHEN terminated_at IS NULL THEN 'active' ELSE 'terminated' END;
ALTER TABLE public.instances
    ALTER COLUMN status SET NOT NULL,
    ADD CONSTRAINT instances_status_check CHECK (status IN ('active', 'terminated')),
    ADD CONSTRAINT instances_check CHECK ((status = 'terminated') = (terminated_at IS NOT NULL));
ALTER TABLE public.instances ENABLE TRIGGER audit_instances;

ALTER TABLE public.wallet_transactions DISABLE TRIGGER protect_ledger;
ALTER TABLE public.wallet_transactions ADD COLUMN kind text;
UPDATE public.wallet_transactions SET kind = CASE WHEN amount_minor > 0 THEN 'topup' ELSE 'charge' END;
ALTER TABLE public.wallet_transactions
    DROP CONSTRAINT wallet_transactions_sign,
    ALTER COLUMN kind SET NOT NULL,
    ADD CONSTRAINT wallet_transactions_check CHECK (
        (kind = 'topup' AND amount_minor > 0 AND invoice_id IS NULL)
        OR (kind = 'charge' AND amount_minor < 0 AND invoice_id IS NOT NULL)
    );
ALTER TABLE public.wallet_transactions ENABLE TRIGGER protect_ledger;

ALTER TABLE public.invoices DISABLE TRIGGER protect_invoices;
ALTER TABLE public.invoices ADD COLUMN daily_price_minor bigint, ADD COLUMN total_minor bigint,
    ADD COLUMN period_end timestamptz, ADD COLUMN created_at timestamptz;
UPDATE public.invoices b
SET daily_price_minor = v.daily_price_minor, total_minor = v.total_minor,
    period_end = v.period_end, created_at = v.created_at
FROM public.v_invoices v WHERE v.id = b.id;
ALTER TABLE public.invoices
    ALTER COLUMN daily_price_minor SET NOT NULL, ALTER COLUMN total_minor SET NOT NULL,
    ALTER COLUMN period_end SET NOT NULL, ALTER COLUMN created_at SET NOT NULL,
    ADD CONSTRAINT invoices_daily_price_minor_check CHECK (daily_price_minor > 0),
    ADD CONSTRAINT invoices_check CHECK (total_minor = daily_price_minor::numeric * days),
    ADD CONSTRAINT invoices_check1 CHECK (period_end = period_start + days * interval '24 hours');
ALTER TABLE public.invoices ENABLE TRIGGER protect_invoices;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.instance_json(p_id bigint) RETURNS jsonb
LANGUAGE sql STABLE AS $$
    SELECT jsonb_build_object(
        'id', i.id, 'user_id', i.user_id, 'node_id', i.node_id, 'region_id', n.region_id,
        'plan_id', i.plan_id, 'name', i.name, 'status', i.status,
        'created_at', public.utc_text(i.created_at), 'terminated_at', public.utc_text(i.terminated_at),
        'rental', jsonb_build_object(
            'id', r.id, 'starts_at', public.utc_text(r.starts_at),
            'ends_at', public.utc_text(r.ends_at), 'closed_at', public.utc_text(r.closed_at)
        )
    )
    FROM public.instances i
    JOIN public.rentals r ON r.instance_id = i.id
    JOIN public.compute_nodes n ON n.id = i.node_id
    WHERE i.id = p_id
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.topup_wallet(p_actor_id bigint, p_request_id uuid, p_user_id bigint, p_amount_minor bigint)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    balance bigint;
    entry public.wallet_transactions;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_user_id IS NULL OR p_user_id < 1
       OR p_amount_minor IS NULL OR p_amount_minor < 1 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM id FROM public.users WHERE id IN (p_actor_id, p_user_id) ORDER BY id FOR SHARE;
    PERFORM public.check_actor(p_actor_id, true);
    response := public.claim_request(p_actor_id, p_request_id, 'topup_wallet',
        jsonb_build_object('user_id', p_user_id, 'amount_minor', p_amount_minor));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    SELECT balance_minor INTO balance FROM public.wallets WHERE user_id = p_user_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    balance := public.checked_amount(balance::numeric + p_amount_minor);
    UPDATE public.wallets SET balance_minor = balance WHERE user_id = p_user_id;
    INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, request_id, created_at)
    VALUES (p_user_id, p_amount_minor, 'topup', p_request_id, clock_timestamp())
    RETURNING * INTO entry;

    response := jsonb_build_object(
        'transaction', (to_jsonb(entry) - 'request_id') || jsonb_build_object('created_at', public.utc_text(entry.created_at)),
        'wallet', jsonb_build_object('user_id', p_user_id, 'balance_minor', balance, 'currency', 'RUB')
    );
    UPDATE public.operation_requests SET result = response WHERE request_id = p_request_id;
    RETURN QUERY SELECT response, false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.charge_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint,
    p_plan_id bigint, p_days integer, p_time timestamptz, p_event text)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    price public.plan_prices;
    bill public.invoices;
    lease public.rentals;
    amount bigint;
    balance bigint;
    response jsonb;
BEGIN
    SELECT * INTO price FROM public.plan_prices
    WHERE plan_id = p_plan_id AND tstzrange(valid_from, valid_to, '[)') @> p_time;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'price_unavailable' USING ERRCODE = 'P1006';
    END IF;
    amount := public.checked_amount(price.daily_price_minor::numeric * p_days);
    UPDATE public.wallets SET balance_minor = balance_minor - amount
    WHERE user_id = p_actor_id AND balance_minor >= amount
    RETURNING balance_minor INTO balance;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'insufficient_funds' USING ERRCODE = 'P1007';
    END IF;

    IF p_event = 'created' THEN
        INSERT INTO public.rentals (instance_id, starts_at, ends_at)
        VALUES (p_instance_id, p_time, p_time + p_days * interval '24 hours')
        RETURNING * INTO lease;
    ELSE
        UPDATE public.rentals SET ends_at = ends_at + p_days * interval '24 hours'
        WHERE instance_id = p_instance_id RETURNING * INTO STRICT lease;
    END IF;

    INSERT INTO public.invoices (rental_id, plan_price_id, period_start, period_end,
                                 daily_price_minor, days, total_minor, request_id, created_at)
    VALUES (lease.id, price.id, lease.ends_at - p_days * interval '24 hours', lease.ends_at,
            price.daily_price_minor, p_days, amount, p_request_id, p_time)
    RETURNING * INTO bill;
    INSERT INTO public.wallet_transactions (user_id, amount_minor, kind, invoice_id, request_id, created_at)
    VALUES (p_actor_id, -amount, 'charge', bill.id, p_request_id, p_time);
    INSERT INTO public.instance_events (instance_id, kind, created_at, details)
    VALUES (p_instance_id, p_event, p_time, jsonb_build_object('invoice_id', bill.id));

    response := jsonb_build_object(
        'instance', public.instance_json(p_instance_id),
        'invoice', (to_jsonb(bill) - 'request_id') || jsonb_build_object(
            'period_start', public.utc_text(bill.period_start), 'period_end', public.utc_text(bill.period_end),
            'created_at', public.utc_text(bill.created_at)),
        'wallet', jsonb_build_object('user_id', p_actor_id, 'balance_minor', balance, 'currency', 'RUB')
    );
    UPDATE public.operation_requests SET result = response WHERE request_id = p_request_id;
    RETURN response;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.rent_instance(p_actor_id bigint, p_request_id uuid, p_region_id bigint,
    p_plan_id bigint, p_name text, p_days integer)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    plan public.plans;
    region_enabled boolean;
    candidates bigint[];
    candidate bigint;
    vm_id bigint;
    t_op timestamptz;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_region_id IS NULL OR p_region_id < 1 OR p_plan_id IS NULL
       OR p_plan_id < 1 OR p_name IS NULL OR p_name !~ '\S' OR length(p_name) > 100
       OR p_days IS NULL OR p_days NOT BETWEEN 1 AND 365 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    response := public.claim_request(p_actor_id, p_request_id, 'rent_instance',
        jsonb_build_object('region_id', p_region_id, 'plan_id', p_plan_id, 'name', p_name, 'days', p_days));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    PERFORM 1 FROM public.wallets WHERE user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    SELECT enabled INTO region_enabled FROM public.regions WHERE id = p_region_id FOR SHARE;
    SELECT * INTO plan FROM public.plans WHERE id = p_plan_id FOR SHARE;
    IF NOT FOUND OR region_enabled IS NULL THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    ELSIF NOT region_enabled OR NOT plan.enabled THEN
        RAISE EXCEPTION 'catalog_disabled' USING ERRCODE = 'P1005';
    END IF;
    PERFORM id FROM public.plan_prices WHERE plan_id = p_plan_id ORDER BY id FOR SHARE;
    candidates := ARRAY(
        SELECT id FROM public.compute_nodes
        WHERE region_id = p_region_id AND enabled ORDER BY id FOR SHARE
    );
    FOREACH candidate IN ARRAY candidates LOOP
        PERFORM node_id FROM public.node_resources WHERE node_id = candidate FOR UPDATE;
        UPDATE public.node_resources
        SET used_cpu = used_cpu + plan.cpu,
            used_ram = used_ram + plan.ram_mib,
            used_disk = used_disk + plan.disk_mib
        WHERE node_id = candidate AND total_cpu - used_cpu >= plan.cpu
          AND total_ram - used_ram >= plan.ram_mib AND total_disk - used_disk >= plan.disk_mib;
        EXIT WHEN FOUND;
        candidate := NULL;
    END LOOP;
    IF candidate IS NULL THEN
        RAISE EXCEPTION 'insufficient_resources' USING ERRCODE = 'P1008';
    END IF;

    t_op := clock_timestamp();
    INSERT INTO public.instances (user_id, node_id, plan_id, name, status, created_at)
    VALUES (p_actor_id, candidate, p_plan_id, p_name, 'active', t_op)
    RETURNING id INTO vm_id;
    RETURN QUERY SELECT public.charge_rental(p_actor_id, p_request_id, vm_id, p_plan_id, p_days, t_op, 'created'), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.extend_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint, p_days integer)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    vm public.instances;
    lease public.rentals;
    t_op timestamptz;
    response jsonb;
BEGIN
    IF p_request_id IS NULL OR p_instance_id IS NULL OR p_instance_id < 1
       OR p_days IS NULL OR p_days NOT BETWEEN 1 AND 365 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    IF NOT EXISTS (SELECT FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id) THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    response := public.claim_request(p_actor_id, p_request_id, 'extend_rental',
        jsonb_build_object('instance_id', p_instance_id, 'days', p_days));
    IF response IS NOT NULL THEN
        RETURN QUERY SELECT response, true;
        RETURN;
    END IF;

    PERFORM 1 FROM public.wallets WHERE user_id = p_actor_id FOR UPDATE;
    SELECT * INTO vm FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    SELECT * INTO STRICT lease FROM public.rentals WHERE instance_id = p_instance_id FOR UPDATE;
    IF vm.status <> 'active' OR lease.closed_at IS NOT NULL THEN
        RAISE EXCEPTION 'rental_not_active' USING ERRCODE = 'P1009';
    END IF;
    PERFORM id FROM public.plans WHERE id = vm.plan_id FOR SHARE;
    PERFORM id FROM public.plan_prices WHERE plan_id = vm.plan_id ORDER BY id FOR SHARE;
    t_op := clock_timestamp();
    IF lease.ends_at <= t_op THEN
        RAISE EXCEPTION 'rental_expired' USING ERRCODE = 'P1010';
    END IF;
    RETURN QUERY SELECT public.charge_rental(p_actor_id, p_request_id, vm.id, vm.plan_id, p_days, t_op, 'extended'), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.close_instance(p_id bigint) RETURNS jsonb
LANGUAGE plpgsql AS $$
DECLARE
    vm public.instances;
    t_op timestamptz := clock_timestamp();
BEGIN
    UPDATE public.instances SET status = 'terminated', terminated_at = t_op
    WHERE id = p_id AND status = 'active' RETURNING * INTO STRICT vm;
    UPDATE public.rentals SET closed_at = t_op WHERE instance_id = p_id;
    UPDATE public.node_resources nr
    SET used_cpu = nr.used_cpu - p.cpu, used_ram = nr.used_ram - p.ram_mib,
        used_disk = nr.used_disk - p.disk_mib
    FROM public.plans p WHERE p.id = vm.plan_id AND nr.node_id = vm.node_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'missing node resources';
    END IF;
    INSERT INTO public.instance_events (instance_id, kind, created_at)
    VALUES (p_id, 'terminated', t_op);
    RETURN public.instance_json(p_id);
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.terminate_instance(p_actor_id bigint, p_instance_id bigint)
RETURNS TABLE (result jsonb, replayed boolean)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    vm public.instances;
BEGIN
    IF p_instance_id IS NULL OR p_instance_id < 1 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id);
    SELECT * INTO vm FROM public.instances WHERE id = p_instance_id AND user_id = p_actor_id FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    PERFORM id FROM public.rentals WHERE instance_id = vm.id FOR UPDATE;
    IF vm.status = 'terminated' THEN
        RETURN QUERY SELECT public.instance_json(vm.id), true;
        RETURN;
    END IF;
    PERFORM id FROM public.plans WHERE id = vm.plan_id FOR SHARE;
    PERFORM node_id FROM public.node_resources WHERE node_id = vm.node_id FOR UPDATE;
    RETURN QUERY SELECT public.close_instance(vm.id), false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.expire_rentals(p_actor_id bigint, p_limit integer DEFAULT 20)
RETURNS TABLE (result jsonb)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    cutoff timestamptz := transaction_timestamp();
    batch bigint[];
    vm_id bigint;
    items jsonb := '[]';
BEGIN
    IF p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    PERFORM public.check_actor(p_actor_id, true);
    batch := ARRAY(
        SELECT i.id FROM public.instances i JOIN public.rentals r ON r.instance_id = i.id
        WHERE i.status = 'active' AND r.closed_at IS NULL AND r.ends_at <= cutoff
        ORDER BY i.id LIMIT p_limit FOR UPDATE OF i, r
    );
    PERFORM id FROM public.plans
    WHERE id IN (SELECT plan_id FROM public.instances WHERE id = ANY(batch))
    ORDER BY id FOR SHARE;
    PERFORM node_id FROM public.node_resources
    WHERE node_id IN (SELECT i.node_id FROM public.instances i WHERE i.id = ANY(batch))
    ORDER BY node_id FOR UPDATE;
    FOREACH vm_id IN ARRAY batch LOOP
        IF EXISTS (SELECT FROM public.rentals WHERE instance_id = vm_id AND closed_at IS NULL AND ends_at <= cutoff) THEN
            items := items || public.close_instance(vm_id);
        END IF;
    END LOOP;
    RETURN QUERY SELECT jsonb_build_object(
        'cutoff', public.utc_text(cutoff), 'items', items, 'processed', jsonb_array_length(items),
        'has_more', EXISTS (
            SELECT FROM public.instances i JOIN public.rentals r ON r.instance_id = i.id
            WHERE i.status = 'active' AND r.closed_at IS NULL AND r.ends_at <= cutoff
        )
    );
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE VIEW public.v_active_rentals AS
SELECT r.id, u.id AS user_id, u.email, i.id AS instance_id,
       g.id AS region_id, g.code AS region_code, i.plan_id, r.starts_at, r.ends_at
FROM public.rentals r
JOIN public.instances i ON i.id = r.instance_id
JOIN public.users u ON u.id = i.user_id
JOIN public.compute_nodes n ON n.id = i.node_id
JOIN public.regions g ON g.id = n.region_id
WHERE i.status = 'active' AND r.closed_at IS NULL;

CREATE OR REPLACE VIEW public.v_node_utilization AS
WITH capacities AS (
    SELECT n.id, n.region_id, n.name, n.enabled,
           nr.total_cpu, nr.total_ram AS total_ram_mib, nr.total_disk AS total_disk_mib,
           COALESCE(SUM(p.cpu), 0)::integer AS used_cpu,
           COALESCE(SUM(p.ram_mib), 0)::integer AS used_ram_mib,
           COALESCE(SUM(p.disk_mib), 0)::integer AS used_disk_mib
    FROM public.compute_nodes n
    JOIN public.node_resources nr ON nr.node_id = n.id
    LEFT JOIN public.instances i ON i.node_id = n.id AND i.status = 'active'
    LEFT JOIN public.plans p ON p.id = i.plan_id
    GROUP BY n.id, nr.node_id
)
SELECT capacities.*,
       ROUND(100.0 * used_cpu / total_cpu, 2) AS cpu_percent,
       ROUND(100.0 * used_ram_mib / total_ram_mib, 2) AS ram_percent,
       ROUND(100.0 * used_disk_mib / total_disk_mib, 2) AS disk_percent
FROM capacities;

DROP VIEW public.v_invoices, public.v_wallet_transactions, public.v_instances;

CREATE MATERIALIZED VIEW public.mv_monthly_revenue AS
SELECT date_trunc('month', inv.created_at AT TIME ZONE 'UTC')::date AS month,
       n.region_id, COUNT(*) AS invoice_count, SUM(inv.total_minor) AS revenue_minor
FROM public.invoices inv
JOIN public.rentals r ON r.id = inv.rental_id
JOIN public.instances i ON i.id = r.instance_id
JOIN public.compute_nodes n ON n.id = i.node_id
GROUP BY 1, n.region_id
WITH NO DATA;

GRANT SELECT ON public.mv_monthly_revenue TO vps_app;

-- Обновляем только ранее заполненный срез. Пустая установка ждёт первого refresh.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.mv_refresh_state) THEN
        REFRESH MATERIALIZED VIEW public.mv_monthly_revenue;
        UPDATE public.mv_refresh_state
        SET source_snapshot_at = transaction_timestamp(), refreshed_at = clock_timestamp()
        WHERE view_name = 'mv_monthly_revenue';
    END IF;
END;
$$;
-- +goose StatementEnd

RESET ROLE;
