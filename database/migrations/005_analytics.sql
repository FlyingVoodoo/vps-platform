-- +goose Up
SET LOCAL ROLE vps_owner;

CREATE VIEW public.v_active_rentals AS
SELECT r.id, u.id AS user_id, u.email, i.id AS instance_id,
       g.id AS region_id, g.code AS region_code, i.plan_id, r.starts_at, r.ends_at
FROM public.rentals r
JOIN public.instances i ON i.id = r.instance_id
JOIN public.users u ON u.id = i.user_id
JOIN public.compute_nodes n ON n.id = i.node_id
JOIN public.regions g ON g.id = n.region_id
WHERE i.status = 'active' AND r.closed_at IS NULL;

CREATE VIEW public.v_node_utilization AS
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

CREATE MATERIALIZED VIEW public.mv_monthly_revenue AS
SELECT date_trunc('month', inv.created_at AT TIME ZONE 'UTC')::date AS month,
       n.region_id, COUNT(*) AS invoice_count, SUM(inv.total_minor) AS revenue_minor
FROM public.invoices inv
JOIN public.rentals r ON r.id = inv.rental_id
JOIN public.instances i ON i.id = r.instance_id
JOIN public.compute_nodes n ON n.id = i.node_id
GROUP BY 1, n.region_id
WITH NO DATA;

CREATE TABLE public.mv_refresh_state (
    view_name text PRIMARY KEY CHECK (view_name = 'mv_monthly_revenue'),
    source_snapshot_at timestamptz NOT NULL,
    refreshed_at timestamptz NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION public.refresh_monthly_revenue(p_actor_id bigint)
RETURNS TABLE (result jsonb)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM public.check_actor(p_actor_id, true);
    IF NOT pg_try_advisory_xact_lock(7307, 1) THEN
        RAISE EXCEPTION 'refresh_in_progress' USING ERRCODE = 'P1013';
    END IF;

    REFRESH MATERIALIZED VIEW public.mv_monthly_revenue;
    RETURN QUERY
    INSERT INTO public.mv_refresh_state (view_name, source_snapshot_at, refreshed_at)
    VALUES ('mv_monthly_revenue', transaction_timestamp(), clock_timestamp())
    ON CONFLICT (view_name) DO UPDATE
    SET source_snapshot_at = EXCLUDED.source_snapshot_at,
        refreshed_at = EXCLUDED.refreshed_at
    RETURNING jsonb_build_object(
        'view', view_name,
        'source_snapshot_at', public.utc_text(source_snapshot_at),
        'refreshed_at', public.utc_text(refreshed_at)
    );
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION public.refresh_monthly_revenue(bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.refresh_monthly_revenue(bigint) TO vps_app;
GRANT SELECT ON public.v_active_rentals, public.v_node_utilization,
                public.mv_monthly_revenue, public.mv_refresh_state TO vps_app;

RESET ROLE;

-- +goose Down
SET LOCAL ROLE vps_owner;

DROP FUNCTION public.refresh_monthly_revenue(bigint);
DROP TABLE public.mv_refresh_state;
DROP MATERIALIZED VIEW public.mv_monthly_revenue;
DROP VIEW public.v_node_utilization;
DROP VIEW public.v_active_rentals;

RESET ROLE;
