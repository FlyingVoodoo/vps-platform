BEGIN;
SET LOCAL ROLE vps_owner;
SET LOCAL TIME ZONE 'UTC';

DO $$
BEGIN
    IF (SELECT count(*) FROM public.instances) <> 1200
       OR (SELECT count(*) FROM public.rentals) <> 1200
       OR (SELECT count(*) FROM public.v_instances WHERE status = 'terminated') <> 927
       OR (SELECT count(*) FROM public.v_active_rentals) <> 273
       OR (SELECT count(*) FROM public.v_active_rentals WHERE ends_at <= '2026-12-01') <> 33
       OR (SELECT count(*) FROM public.instance_events) <> 2367
       OR (SELECT count(*) FROM public.instance_events WHERE kind = 'extended') <> 240 THEN
        RAISE EXCEPTION 'unexpected rental history';
    END IF;

    IF (SELECT count(*) FROM public.invoices) <> 1440
       OR (SELECT count(*) FROM public.v_invoices) <> 1440
       OR (SELECT count(*) FROM public.wallet_transactions) <> 1559
       OR EXISTS (
           SELECT FROM public.v_invoices v
           JOIN public.plan_prices p ON p.id = v.plan_price_id
           JOIN public.rentals r ON r.id = v.rental_id
           JOIN public.instances i ON i.id = r.instance_id
           LEFT JOIN public.wallet_transactions t ON t.invoice_id = v.id
           WHERE p.plan_id <> i.plan_id OR v.daily_price_minor <> p.daily_price_minor
              OR NOT (tstzrange(p.valid_from, p.valid_to, '[)') @> v.created_at)
              OR t.id IS NULL OR t.user_id <> i.user_id OR t.amount_minor <> -v.total_minor
              OR t.request_id <> v.request_id OR v.period_end <> v.period_start + v.days * interval '24 hours'
              OR v.created_at <> CASE WHEN v.period_start = r.starts_at THEN r.starts_at
                                      ELSE r.starts_at + interval '14 days' END
       ) THEN
        RAISE EXCEPTION 'invoice, price or charge mismatch';
    END IF;

    IF (SELECT sum(balance_minor) FROM public.wallets) <> 87667200 OR EXISTS (
        SELECT FROM public.users u
        LEFT JOIN public.wallets w ON w.user_id = u.id
        LEFT JOIN public.wallet_transactions t ON t.user_id = u.id
        GROUP BY u.id, w.user_id
        HAVING w.balance_minor IS DISTINCT FROM COALESCE(sum(t.amount_minor), 0)
    ) THEN
        RAISE EXCEPTION 'wallet balance differs from ledger';
    END IF;

    IF (SELECT count(*) FROM public.v_node_utilization WHERE used_cpu = 0) <> 2 OR EXISTS (
        SELECT FROM public.compute_nodes n
        LEFT JOIN public.node_resources r ON r.node_id = n.id
        LEFT JOIN public.instances i ON i.node_id = n.id AND i.terminated_at IS NULL
        LEFT JOIN public.plans p ON p.id = i.plan_id
        GROUP BY n.id, r.node_id
        HAVING r.used_cpu IS DISTINCT FROM COALESCE(sum(p.cpu), 0)
            OR r.used_ram IS DISTINCT FROM COALESCE(sum(p.ram_mib), 0)
            OR r.used_disk IS DISTINCT FROM COALESCE(sum(p.disk_mib), 0)
    ) THEN
        RAISE EXCEPTION 'node resources differ from active instances';
    END IF;

    IF (SELECT count(*) FROM public.mv_monthly_revenue) <> 22
       OR (SELECT sum(invoice_count) FROM public.mv_monthly_revenue) <> 1440
       OR (SELECT sum(revenue_minor) FROM public.mv_monthly_revenue) <> 31332800
       OR NOT EXISTS (SELECT FROM public.mv_refresh_state WHERE view_name = 'mv_monthly_revenue') THEN
        RAISE EXCEPTION 'unexpected monthly revenue after seed';
    END IF;
END;
$$;
ROLLBACK;
