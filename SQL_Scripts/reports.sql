-- B09: run after applying the schema (or b09_update_revenue_view.sql).
-- Refresh the cached daily/monthly source explicitly before reporting:
-- REFRESH MATERIALIZED VIEW public.mv_daily_revenue;
-- Club calendar dates use Europe/Moscow, independent of the client TimeZone.
-- Refunded sales are restated in their original paid_at period, not on a
-- presumed refund date. Top-ups and wallet ledger entries are never revenue.

-- B09_REPORT_1: total club revenue by day, from the materialized snapshot.
SELECT
    revenue_date,
    SUM(gross_payment_count)::BIGINT AS gross_payment_count,
    SUM(payment_count)::BIGINT AS payment_count,
    SUM(refunded_payment_count)::BIGINT AS refunded_payment_count,
    SUM(gross_revenue_amount) AS gross_revenue_amount,
    SUM(refunded_revenue_amount) AS refunded_revenue_amount,
    SUM(revenue_amount) AS revenue_amount,
    ROUND(SUM(revenue_amount) / NULLIF(SUM(payment_count), 0), 2) AS average_payment_amount
FROM public.mv_daily_revenue
GROUP BY revenue_date
ORDER BY revenue_date;

-- B09_REPORT_2: total club revenue by month, aggregating the same daily source.
SELECT
    DATE_TRUNC('month', revenue_date::TIMESTAMP)::DATE AS revenue_month,
    SUM(gross_payment_count)::BIGINT AS gross_payment_count,
    SUM(payment_count)::BIGINT AS payment_count,
    SUM(refunded_payment_count)::BIGINT AS refunded_payment_count,
    SUM(gross_revenue_amount) AS gross_revenue_amount,
    SUM(refunded_revenue_amount) AS refunded_revenue_amount,
    SUM(revenue_amount) AS revenue_amount,
    ROUND(SUM(revenue_amount) / NULLIF(SUM(payment_count), 0), 2) AS average_payment_amount
FROM public.mv_daily_revenue
GROUP BY DATE_TRUNC('month', revenue_date::TIMESTAMP)::DATE
ORDER BY revenue_month;

-- B09_REPORT_3: session revenue by zone, tariff and payment method, live data.
SELECT
    z.zone_id,
    z.name AS zone_name,
    t.tariff_id,
    t.name AS tariff_name,
    p.method,
    COUNT(*) AS gross_payment_count,
    COUNT(*) FILTER (WHERE p.status = 'succeeded') AS payment_count,
    COUNT(*) FILTER (WHERE p.status = 'refunded') AS refunded_payment_count,
    SUM(p.amount) AS gross_revenue_amount,
    COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'refunded'), 0) AS refunded_revenue_amount,
    COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'succeeded'), 0) AS revenue_amount,
    ROUND(AVG(p.amount) FILTER (WHERE p.status = 'succeeded'), 2) AS average_payment_amount,
    ROUND(AVG(s.duration_minutes) FILTER (WHERE p.status = 'succeeded'), 2) AS average_duration_minutes
FROM public.payments p
JOIN public.sessions s ON s.session_id = p.session_id
JOIN public.tariffs t ON t.tariff_id = s.tariff_id
JOIN public.places pl ON pl.place_id = s.place_id
JOIN public.zones z ON z.zone_id = pl.zone_id
WHERE p.purpose = 'session'
  AND p.status IN ('succeeded', 'refunded')
  AND p.paid_at IS NOT NULL
GROUP BY z.zone_id, z.name, t.tariff_id, t.name, p.method
ORDER BY revenue_amount DESC, z.zone_id, t.tariff_id, p.method;

-- B09_REPORT_4: goods revenue by day and payment method, one row per payment.
-- Do not join order_items here: that would repeat a whole payment for each line.
SELECT
    (p.paid_at AT TIME ZONE 'Europe/Moscow')::DATE AS revenue_date,
    p.method,
    COUNT(*) AS gross_payment_count,
    COUNT(*) FILTER (WHERE p.status = 'succeeded') AS payment_count,
    COUNT(*) FILTER (WHERE p.status = 'refunded') AS refunded_payment_count,
    SUM(p.amount) AS gross_revenue_amount,
    COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'refunded'), 0) AS refunded_revenue_amount,
    COALESCE(SUM(p.amount) FILTER (WHERE p.status = 'succeeded'), 0) AS revenue_amount,
    ROUND(AVG(p.amount) FILTER (WHERE p.status = 'succeeded'), 2) AS average_payment_amount
FROM public.payments p
JOIN public.food_orders fo ON fo.order_id = p.order_id
WHERE p.purpose = 'order'
  AND p.status IN ('succeeded', 'refunded')
  AND p.paid_at IS NOT NULL
GROUP BY (p.paid_at AT TIME ZONE 'Europe/Moscow')::DATE, p.method
ORDER BY revenue_date, p.method;

-- B09_REPORT_5: most sold products after full refunds, from saved line prices.
WITH order_sales AS (
    SELECT
        oi.product_id,
        p.payment_id,
        p.status,
        oi.quantity,
        oi.unit_price
    FROM public.payments p
    JOIN public.food_orders fo ON fo.order_id = p.order_id
    JOIN public.order_items oi ON oi.order_id = fo.order_id
    WHERE p.purpose = 'order'
      AND p.status IN ('succeeded', 'refunded')
      AND p.paid_at IS NOT NULL
), product_totals AS (
    SELECT
        product_id,
        COUNT(DISTINCT payment_id) FILTER (WHERE status = 'succeeded') AS order_count,
        SUM(quantity) AS gross_quantity,
        COALESCE(SUM(quantity) FILTER (WHERE status = 'refunded'), 0) AS refunded_quantity,
        SUM(CASE WHEN status = 'succeeded' THEN quantity ELSE 0 END) AS sold_quantity,
        SUM(quantity * unit_price) AS gross_revenue_amount,
        COALESCE(SUM(quantity * unit_price) FILTER (WHERE status = 'refunded'), 0) AS refunded_revenue_amount,
        COALESCE(SUM(quantity * unit_price) FILTER (WHERE status = 'succeeded'), 0) AS revenue_amount
    FROM order_sales
    GROUP BY product_id
    HAVING SUM(CASE WHEN status = 'succeeded' THEN quantity ELSE 0 END) > 0
)
SELECT
    DENSE_RANK() OVER (ORDER BY pt.sold_quantity DESC) AS sales_rank,
    pr.product_id,
    pr.sku,
    pr.name,
    pr.category,
    pt.order_count,
    pt.gross_quantity,
    pt.refunded_quantity,
    pt.sold_quantity,
    pt.gross_revenue_amount,
    pt.refunded_revenue_amount,
    pt.revenue_amount,
    ROUND(pt.revenue_amount / NULLIF(pt.sold_quantity, 0), 2) AS average_unit_price,
    ROUND(100.0 * pt.sold_quantity / NULLIF(SUM(pt.sold_quantity) OVER (), 0), 2) AS quantity_share_percent
FROM product_totals pt
JOIN public.products pr ON pr.product_id = pt.product_id
ORDER BY pt.sold_quantity DESC, pt.revenue_amount DESC, pr.product_id;
