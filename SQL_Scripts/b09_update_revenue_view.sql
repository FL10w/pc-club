-- Existing databases only: replace the existing MV without touching tables.
-- No CASCADE: downstream dependencies must not be silently removed.
-- Refunds restate the original Moscow sale day, not a presumed refund date.
-- Keep the original five column names, followed by gross/refund breakdowns.
BEGIN;

DROP MATERIALIZED VIEW IF EXISTS public.mv_daily_revenue;

CREATE MATERIALIZED VIEW public.mv_daily_revenue AS
SELECT
    (paid_at AT TIME ZONE 'Europe/Moscow')::DATE AS revenue_date,
    purpose,
    method,
    COUNT(*) FILTER (WHERE status = 'succeeded') AS payment_count,
    SUM(CASE WHEN status = 'succeeded' THEN amount ELSE 0.00::NUMERIC END) AS revenue_amount,
    COUNT(*) AS gross_payment_count,
    COUNT(*) FILTER (WHERE status = 'refunded') AS refunded_payment_count,
    SUM(amount) AS gross_revenue_amount,
    SUM(CASE WHEN status = 'refunded' THEN amount ELSE 0.00::NUMERIC END) AS refunded_revenue_amount
FROM public.payments
WHERE status IN ('succeeded', 'refunded')
  AND purpose IN ('session', 'order')
  AND paid_at IS NOT NULL
GROUP BY (paid_at AT TIME ZONE 'Europe/Moscow')::DATE, purpose, method;

CREATE UNIQUE INDEX uq_mv_daily_revenue_key
    ON public.mv_daily_revenue(revenue_date, purpose, method);

COMMIT;
