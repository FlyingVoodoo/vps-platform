-- +goose Up
SET LOCAL ROLE vps_owner;

-- Диапазон окончания незакрытых аренд в v_active_rentals.
CREATE INDEX rentals_open_end_idx ON public.rentals (ends_at, id)
    WHERE closed_at IS NULL;

-- В v_invoices попадают только списания, связанные со счётом.
CREATE INDEX wallet_charge_time_idx ON public.wallet_transactions (created_at)
    INCLUDE (invoice_id) WHERE invoice_id IS NOT NULL;

-- История VPS одного владельца, при равном времени сначала меньший id.
CREATE INDEX instances_user_history_idx ON public.instances
    (user_id, created_at DESC NULLS LAST, id ASC);

RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;
DROP INDEX public.instances_user_history_idx;
DROP INDEX public.wallet_charge_time_idx;
DROP INDEX public.rentals_open_end_idx;
RESET ROLE;
