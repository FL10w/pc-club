\set ON_ERROR_STOP on
\if :{?rows}
\else
\set rows 120000
\endif
BEGIN;
SET LOCAL jit=off;
\ir benchmark_seed.sql

DROP INDEX reservations_user_start, sessions_place_start, payments_user_date;
PREPARE booking_history AS SELECT to_jsonb(t) FROM reservations t
    WHERE user_id=900042 ORDER BY starts_at DESC,reservation_id LIMIT 50;
PREPARE place_history AS SELECT to_jsonb(t) FROM sessions t
    WHERE place_id=900042 ORDER BY started_at DESC,session_id LIMIT 50;
PREPARE payment_history AS SELECT to_jsonb(t) FROM payments t
    WHERE user_id=900042 ORDER BY paid_at DESC,payment_id LIMIT 50;

\echo === Before / booking history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE booking_history;
\echo === Before / place history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE place_history;
\echo === Before / payment history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE payment_history;

CREATE INDEX reservations_user_start ON reservations(user_id,starts_at DESC,reservation_id);
CREATE INDEX sessions_place_start ON sessions(place_id,started_at DESC,session_id);
CREATE INDEX payments_user_date ON payments(user_id,paid_at DESC,payment_id);

\echo === After / booking history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE booking_history;
\echo === After / place history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE place_history;
\echo === After / payment history ===
EXPLAIN (ANALYZE, BUFFERS) EXECUTE payment_history;
ROLLBACK;
