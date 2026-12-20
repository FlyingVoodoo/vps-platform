-- +goose Up
SET LOCAL ROLE vps_owner;

-- +goose StatementBegin
CREATE FUNCTION public.audit_row() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET timezone = 'UTC'
AS $$
BEGIN
    INSERT INTO public.audit_log (entity, entity_id, operation, changed_at, old_data, new_data)
    VALUES (TG_TABLE_NAME, CASE WHEN TG_OP = 'DELETE' THEN OLD.id ELSE NEW.id END,
            TG_OP, clock_timestamp(),
            CASE WHEN TG_OP <> 'INSERT' THEN to_jsonb(OLD) END,
            CASE WHEN TG_OP <> 'DELETE' THEN to_jsonb(NEW) END);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_instances
AFTER INSERT OR UPDATE OR DELETE ON public.instances
FOR EACH ROW EXECUTE FUNCTION public.audit_row();

CREATE TRIGGER audit_plan_prices
AFTER INSERT OR UPDATE OR DELETE ON public.plan_prices
FOR EACH ROW EXECUTE FUNCTION public.audit_row();

-- +goose StatementBegin
CREATE FUNCTION public.reject_history_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'history_conflict' USING ERRCODE = 'P1014';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER protect_invoices
BEFORE UPDATE OR DELETE ON public.invoices
FOR EACH ROW EXECUTE FUNCTION public.reject_history_change();

CREATE TRIGGER protect_ledger
BEFORE UPDATE OR DELETE ON public.wallet_transactions
FOR EACH ROW EXECUTE FUNCTION public.reject_history_change();

CREATE TRIGGER protect_events
BEFORE UPDATE OR DELETE ON public.instance_events
FOR EACH ROW EXECUTE FUNCTION public.reject_history_change();

CREATE TRIGGER protect_audit
BEFORE UPDATE OR DELETE ON public.audit_log
FOR EACH ROW EXECUTE FUNCTION public.reject_history_change();

-- +goose StatementBegin
CREATE FUNCTION public.protect_used_plan() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.cpu, NEW.ram_mib, NEW.disk_mib) IS DISTINCT FROM (OLD.cpu, OLD.ram_mib, OLD.disk_mib)
       AND EXISTS (SELECT 1 FROM public.instances WHERE plan_id = OLD.id) THEN
        RAISE EXCEPTION 'history_conflict' USING ERRCODE = 'P1014';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER protect_used_plan
BEFORE UPDATE OF cpu, ram_mib, disk_mib ON public.plans
FOR EACH ROW EXECUTE FUNCTION public.protect_used_plan();

-- +goose StatementBegin
CREATE FUNCTION public.check_node_region() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM public.regions WHERE id = NEW.region_id FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER check_node_region
BEFORE INSERT ON public.compute_nodes
FOR EACH ROW EXECUTE FUNCTION public.check_node_region();

-- +goose StatementBegin
CREATE FUNCTION public.check_node_capacity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.total_cpu < NEW.used_cpu OR NEW.total_ram < NEW.used_ram OR NEW.total_disk < NEW.used_disk THEN
        RAISE EXCEPTION 'capacity_conflict' USING ERRCODE = 'P1015';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER check_node_capacity
BEFORE UPDATE OF total_cpu, total_ram, total_disk ON public.node_resources
FOR EACH ROW EXECUTE FUNCTION public.check_node_capacity();

-- +goose StatementBegin
CREATE FUNCTION public.protect_price_history() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    t_op timestamptz;
BEGIN
    IF TG_OP = 'INSERT' THEN
        -- Исторические интервалы загружает владелец при начальном наполнении.
        IF pg_has_role('vps_owner', 'USAGE') THEN
            RETURN NEW;
        END IF;
        PERFORM 1 FROM public.plans WHERE id = NEW.plan_id FOR UPDATE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'not_found' USING ERRCODE = 'P1002';
        END IF;
        IF NEW.valid_from < clock_timestamp() THEN
            RAISE EXCEPTION 'history_conflict' USING ERRCODE = 'P1014';
        END IF;
        RETURN NEW;
    END IF;

    -- Перед UPDATE и DELETE клиент берёт FOR UPDATE на plans до блокировки строки цены.
    t_op := clock_timestamp();
    IF OLD.valid_from > t_op
       AND NOT EXISTS (SELECT 1 FROM public.invoices WHERE plan_price_id = OLD.id) THEN
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        ELSIF NEW.valid_from >= t_op THEN
            RETURN NEW;
        END IF;
    ELSIF OLD.valid_from <= t_op AND TG_OP = 'UPDATE' AND NEW.daily_price_minor = OLD.daily_price_minor
          AND NEW.valid_from = OLD.valid_from AND NEW.valid_to > t_op
          AND (OLD.valid_to IS NULL OR NEW.valid_to < OLD.valid_to) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'history_conflict' USING ERRCODE = 'P1014';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER protect_price_history
BEFORE INSERT OR UPDATE OR DELETE ON public.plan_prices
FOR EACH ROW EXECUTE FUNCTION public.protect_price_history();

REVOKE ALL ON FUNCTION public.audit_row(), public.reject_history_change(),
    public.protect_used_plan(), public.check_node_region(), public.check_node_capacity(), public.protect_price_history() FROM PUBLIC;

RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;

DROP TRIGGER protect_price_history ON public.plan_prices;
DROP TRIGGER check_node_region ON public.compute_nodes;
DROP TRIGGER check_node_capacity ON public.node_resources;
DROP TRIGGER protect_used_plan ON public.plans;
DROP TRIGGER protect_audit ON public.audit_log;
DROP TRIGGER protect_events ON public.instance_events;
DROP TRIGGER protect_ledger ON public.wallet_transactions;
DROP TRIGGER protect_invoices ON public.invoices;
DROP TRIGGER audit_plan_prices ON public.plan_prices;
DROP TRIGGER audit_instances ON public.instances;

DROP FUNCTION public.protect_price_history();
DROP FUNCTION public.check_node_region();
DROP FUNCTION public.check_node_capacity();
DROP FUNCTION public.protect_used_plan();
DROP FUNCTION public.reject_history_change();
DROP FUNCTION public.audit_row();

RESET ROLE;
