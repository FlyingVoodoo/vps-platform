-- Последние два аргумента — limit и offset. NULL снимает необязательный фильтр.
-- region_id, user_id
PREPARE active_rentals(bigint, bigint, integer, bigint) AS
SELECT *
FROM public.v_active_rentals
WHERE ($1 IS NULL OR region_id = $1) AND ($2 IS NULL OR user_id = $2)
ORDER BY ends_at, id
LIMIT $3 OFFSET $4;

-- region_id, enabled
PREPARE utilization(bigint, boolean, integer, bigint) AS
SELECT *
FROM public.v_node_utilization
WHERE ($1 IS NULL OR region_id = $1) AND ($2 IS NULL OR enabled = $2)
ORDER BY id
LIMIT $3 OFFSET $4;

-- from, to, region_id, min_sales
PREPARE revenue(timestamptz, timestamptz, bigint, bigint, integer, bigint) AS
WITH sales AS (
    SELECT n.region_id, date_trunc('month', inv.created_at AT TIME ZONE 'UTC')::date AS month,
           inv.total_minor
    FROM public.v_invoices inv
    JOIN public.rentals r ON r.id = inv.rental_id
    JOIN public.instances i ON i.id = r.instance_id
    JOIN public.compute_nodes n ON n.id = i.node_id
    WHERE inv.created_at >= $1 AND inv.created_at < $2
      AND ($3 IS NULL OR n.region_id = $3)
)
SELECT region_id, month, COUNT(*) AS invoice_count,
       public.checked_amount(SUM(total_minor)) AS revenue_minor
FROM sales
GROUP BY month, region_id
HAVING COUNT(*) >= COALESCE($4, 0)
ORDER BY month, region_id
LIMIT $5 OFFSET $6;

-- from, to, region_id
PREPARE popular_plans(timestamptz, timestamptz, bigint, integer, bigint) AS
SELECT p.id, p.code, COUNT(*) AS rental_count,
       RANK() OVER (ORDER BY COUNT(*) DESC) AS rank
FROM public.rentals r
JOIN public.instances i ON i.id = r.instance_id
JOIN public.plans p ON p.id = i.plan_id
WHERE r.starts_at >= $1 AND r.starts_at < $2
  AND ($3 IS NULL OR EXISTS (
      SELECT 1 FROM public.compute_nodes n
      WHERE n.id = i.node_id AND n.region_id = $3
  ))
GROUP BY p.id
ORDER BY rank, p.id
LIMIT $4 OFFSET $5;

-- disabled
PREPARE inactive_users(boolean, integer, bigint) AS
SELECT u.id, u.email, u.disabled_at, u.created_at
FROM public.users u
WHERE ($1 IS NULL OR (u.disabled_at IS NOT NULL) = $1)
  AND NOT EXISTS (
      SELECT 1 FROM public.instances i
      WHERE i.user_id = u.id AND i.terminated_at IS NULL
  )
ORDER BY u.id
LIMIT $2 OFFSET $3;

-- from, to, region_id, user_id
PREPARE expiring_rentals(timestamptz, timestamptz, bigint, bigint, integer, bigint) AS
SELECT *
FROM public.v_active_rentals
WHERE ends_at >= $1 AND ends_at < $2
  AND ($3 IS NULL OR region_id = $3) AND ($4 IS NULL OR user_id = $4)
ORDER BY ends_at, id
LIMIT $5 OFFSET $6;

-- from, to, user_id
PREPARE user_spend(timestamptz, timestamptz, bigint, integer, bigint) AS
WITH spending AS (
    SELECT u.id, u.email, COUNT(*) AS invoice_count, SUM(inv.total_minor) AS spend_minor
    FROM public.v_invoices inv
    JOIN public.rentals r ON r.id = inv.rental_id
    JOIN public.instances i ON i.id = r.instance_id
    JOIN public.users u ON u.id = i.user_id
    WHERE inv.created_at >= $1 AND inv.created_at < $2
      AND ($3 IS NULL OR u.id = $3)
    GROUP BY u.id
)
SELECT id, email, invoice_count, public.checked_amount(spend_minor) AS spend_minor,
       public.checked_amount(SUM(spend_minor) OVER (
           ORDER BY spend_minor DESC, id ROWS UNBOUNDED PRECEDING
       )) AS cumulative_spend_minor
FROM spending
ORDER BY spend_minor DESC, id
LIMIT $4 OFFSET $5;

-- from, to, plan_id
PREPARE price_history(timestamptz, timestamptz, bigint, integer, bigint) AS
WITH prices AS (
    SELECT id, plan_id, daily_price_minor, valid_from, valid_to,
           LAG(daily_price_minor) OVER (
               PARTITION BY plan_id ORDER BY valid_from, id
           ) AS previous_daily_price_minor
    FROM public.plan_prices
    WHERE $3 IS NULL OR plan_id = $3
)
SELECT prices.*, daily_price_minor - previous_daily_price_minor AS change_minor
FROM prices
WHERE valid_from >= $1 AND valid_from < $2
ORDER BY valid_from, id
LIMIT $4 OFFSET $5;
