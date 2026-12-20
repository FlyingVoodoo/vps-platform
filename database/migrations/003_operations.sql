-- +goose Up
SET LOCAL ROLE vps_owner;

CREATE TABLE public.operation_requests (
    request_id uuid PRIMARY KEY,
    actor_id bigint NOT NULL REFERENCES public.users ON DELETE RESTRICT ON UPDATE RESTRICT,
    operation text NOT NULL CHECK (operation IN ('rent_instance', 'extend_rental', 'topup_wallet')),
    fingerprint jsonb NOT NULL,
    result jsonb,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- +goose StatementBegin
CREATE FUNCTION public.check_request_result() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT FROM public.operation_requests
               WHERE request_id = NEW.request_id AND result IS NULL) THEN
        RAISE EXCEPTION 'incomplete request';
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER complete_request
AFTER INSERT OR UPDATE ON public.operation_requests
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW WHEN (NEW.result IS NULL)
EXECUTE FUNCTION public.check_request_result();

-- +goose StatementBegin
CREATE FUNCTION public.utc_text(timestamptz) RETURNS text
LANGUAGE sql STABLE STRICT AS $$
    SELECT to_char($1 AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.checked_amount(numeric) RETURNS bigint
LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
    IF $1 > 9223372036854775807 OR $1 < -9223372036854775807 THEN
        RAISE EXCEPTION 'amount_overflow' USING ERRCODE = 'P1012';
    END IF;
    RETURN $1::bigint;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.check_actor(p_actor_id bigint, p_admin boolean DEFAULT false) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    actor public.users;
BEGIN
    IF p_actor_id IS NULL OR p_actor_id < 1 THEN
        RAISE EXCEPTION 'validation_error' USING ERRCODE = 'P1001';
    END IF;
    SELECT * INTO actor FROM public.users WHERE id = p_actor_id FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    ELSIF actor.disabled_at IS NOT NULL THEN
        RAISE EXCEPTION 'user_disabled' USING ERRCODE = 'P1003';
    ELSIF p_admin AND actor.role <> 'admin' THEN
        RAISE EXCEPTION 'forbidden' USING ERRCODE = 'P1004';
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.claim_request(p_actor_id bigint, p_request_id uuid, p_operation text, p_args jsonb)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    saved public.operation_requests;
    payload jsonb := p_args || jsonb_build_object('version', 1, 'operation', p_operation, 'actor_id', p_actor_id);
BEGIN
    INSERT INTO public.operation_requests (request_id, actor_id, operation, fingerprint)
    VALUES (p_request_id, p_actor_id, p_operation, payload)
    ON CONFLICT (request_id) DO NOTHING;

    SELECT * INTO STRICT saved FROM public.operation_requests WHERE request_id = p_request_id FOR UPDATE;
    IF saved.fingerprint <> payload THEN
        RAISE EXCEPTION 'idempotency_conflict' USING ERRCODE = 'P1011';
    END IF;
    -- Исторические проводки из seed не имеют снимка HTTP-ответа.
    IF saved.result IS NULL AND EXISTS (
        SELECT FROM public.wallet_transactions WHERE request_id = p_request_id
    ) THEN
        RAISE EXCEPTION 'idempotency_conflict' USING ERRCODE = 'P1011';
    END IF;
    RETURN saved.result;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION public.instance_json(p_id bigint) RETURNS jsonb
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
CREATE FUNCTION public.topup_wallet(p_actor_id bigint, p_request_id uuid, p_user_id bigint, p_amount_minor bigint)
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

-- Обе операции фиксируют оплату и событие только после блокировок кошелька и каталога.
-- +goose StatementBegin
CREATE FUNCTION public.charge_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint,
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
CREATE FUNCTION public.rent_instance(p_actor_id bigint, p_request_id uuid, p_region_id bigint,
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
CREATE FUNCTION public.extend_rental(p_actor_id bigint, p_request_id uuid, p_instance_id bigint, p_days integer)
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

-- Вызывается после блокировки экземпляра, аренды, тарифа и ресурсов.
-- +goose StatementBegin
CREATE FUNCTION public.close_instance(p_id bigint) RETURNS jsonb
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
CREATE FUNCTION public.terminate_instance(p_actor_id bigint, p_instance_id bigint)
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
CREATE FUNCTION public.expire_rentals(p_actor_id bigint, p_limit integer DEFAULT 20)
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

REVOKE ALL ON FUNCTION public.check_request_result(), public.utc_text(timestamptz),
    public.checked_amount(numeric), public.check_actor(bigint, boolean),
    public.claim_request(bigint, uuid, text, jsonb), public.instance_json(bigint),
    public.charge_rental(bigint, uuid, bigint, bigint, integer, timestamptz, text),
    public.close_instance(bigint), public.topup_wallet(bigint, uuid, bigint, bigint),
    public.rent_instance(bigint, uuid, bigint, bigint, text, integer),
    public.extend_rental(bigint, uuid, bigint, integer),
    public.terminate_instance(bigint, bigint), public.expire_rentals(bigint, integer) FROM PUBLIC;

GRANT EXECUTE ON FUNCTION public.checked_amount(numeric),
    public.topup_wallet(bigint, uuid, bigint, bigint),
    public.rent_instance(bigint, uuid, bigint, bigint, text, integer),
    public.extend_rental(bigint, uuid, bigint, integer),
    public.terminate_instance(bigint, bigint), public.expire_rentals(bigint, integer) TO vps_app;
RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;
DROP FUNCTION public.expire_rentals(bigint, integer), public.terminate_instance(bigint, bigint),
    public.extend_rental(bigint, uuid, bigint, integer),
    public.rent_instance(bigint, uuid, bigint, bigint, text, integer),
    public.topup_wallet(bigint, uuid, bigint, bigint), public.close_instance(bigint),
    public.charge_rental(bigint, uuid, bigint, bigint, integer, timestamptz, text),
    public.instance_json(bigint), public.claim_request(bigint, uuid, text, jsonb),
    public.check_actor(bigint, boolean), public.checked_amount(numeric), public.utc_text(timestamptz);
DROP TABLE public.operation_requests;
DROP FUNCTION public.check_request_result();
RESET ROLE;
