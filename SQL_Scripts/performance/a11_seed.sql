-- A11 benchmark data ONLY: run after install.sql in an empty, disposable DB.
-- psql -v ON_ERROR_STOP=1 -v a11_scale=1 \
--      -v a11_reference=2026-11-17T00:00:00Z -d pcclub_a11_<random> -f this_file
-- Scale 1: 5,000 places, 100,000 historical sessions + matching cash payments,
-- 100,000 historical reservations, 20 future booking days and up to 500 active sessions.
-- All application constraints, financial triggers and audit writers stay enabled.
-- Repetition intentionally fails: recreate an empty disposable DB instead.
\set ON_ERROR_STOP on
\if :{?a11_scale}
\else
  \set a11_scale 1
\endif
\if :{?a11_future_days}
\else
  \set a11_future_days 20
\endif
SET TIME ZONE 'UTC';
\if :{?a11_reference}
\else
  SELECT date_trunc('day', clock_timestamp())::text AS a11_reference \gset
\endif

SELECT set_config('a11.scale', :'a11_scale', false),
       set_config('a11.future_days', :'a11_future_days', false),
       set_config('a11.reference', :'a11_reference', false);

BEGIN ISOLATION LEVEL READ COMMITTED;
DO $$
DECLARE v_table record; v_has_rows boolean;
BEGIN
    IF current_database() !~ '^pcclub_a11_[a-z0-9_]+$' THEN
        RAISE EXCEPTION 'A11 data may only be loaded into a disposable pcclub_a11_* database';
    END IF;
    IF current_setting('a11.scale')::integer NOT BETWEEN 1 AND 20
       OR current_setting('a11.future_days')::integer NOT BETWEEN 1 AND 365 THEN
        RAISE EXCEPTION 'A11 scale must be 1..20; future_days must be 1..365';
    END IF;
    -- Parse the reference before any insert, rather than halfway through seeding.
    PERFORM current_setting('a11.reference')::timestamptz;
    FOR v_table IN
        SELECT c.relname FROM pg_catalog.pg_class c
        JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
        WHERE n.nspname='public' AND c.relkind IN ('r','p')
    LOOP
        EXECUTE format('SELECT EXISTS(SELECT 1 FROM public.%I LIMIT 1)',v_table.relname)
           INTO v_has_rows;
        IF v_has_rows THEN
            RAISE EXCEPTION 'A11 requires an empty database; table % already contains data',v_table.relname;
        END IF;
    END LOOP;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_trigger
               WHERE NOT tgisinternal AND tgrelid IN (
                   'public.sessions'::regclass,'public.reservations'::regclass,
                   'public.payments'::regclass,'public.audit_log'::regclass)
                 AND tgenabled NOT IN ('O','A')) THEN
        RAISE EXCEPTION 'A11 requires all application triggers to be enabled';
    END IF;
END;
$$;

INSERT INTO public.zones(zone_id,name,description)
SELECT g,'A11 zone '||g,'Synthetic performance fixture; not production usage'
FROM generate_series(1,20) g;

INSERT INTO public.users(user_id,username,email,password_hash)
SELECT g,'a11-user-'||g,'a11-'||g||'@example.test','benchmark-only-not-a-password'
FROM generate_series(1,10000*current_setting('a11.scale')::integer) g;

INSERT INTO public.places(place_id,zone_id,place_number)
SELECT g,((g-1)%20)+1,((g-1)/20)+1
FROM generate_series(1,5000*current_setting('a11.scale')::integer) g;

INSERT INTO public.devices(device_id,place_id,inventory_code,cpu,gpu,ram_gb,storage_gb,operating_system)
SELECT g,g,'A11-PC-'||g,
       CASE WHEN g%3=0 THEN 'AMD Ryzen 7 7800X3D' ELSE 'Intel Core i5-13600K' END,
       CASE WHEN g%5=0 THEN 'GeForce RTX 4070' ELSE 'GeForce RTX 4060' END,
       CASE WHEN g%3=0 THEN 32 ELSE 16 END,1000,'Windows 11'
FROM generate_series(1,5000*current_setting('a11.scale')::integer) g;

INSERT INTO public.tariffs(tariff_id,zone_id,name,duration_minutes,price)
SELECT g,g,'A11 hourly',60,100+(g-1)*5 FROM generate_series(1,20) g;

-- Historical records use immutable price snapshots and terminal statuses.
-- Each place has 20 non-overlapping, one-hour visits on different days.
-- The first historical visit is cancelled, the remaining nineteen completed.
-- Even cancelled fixture visits retain their real successful cash payment;
-- this is a terminal session history, not a simulated wallet refund.
INSERT INTO public.sessions(session_id,user_id,place_id,tariff_id,duration_minutes,
                           started_at,planned_end_at,ended_at,base_price,
                           discount_amount,total_price,status,created_at,updated_at)
SELECT g,((g-1)%(10000*cfg.scale))+1,pl.place_id,pl.zone_id,60,
       ts.started_at,ts.started_at+interval '1 hour',
       ts.started_at+CASE WHEN ((g-1)/(5000*cfg.scale))%20=0
                          THEN interval '10 minutes' ELSE interval '1 hour' END,
       100+(pl.zone_id-1)*5,0,100+(pl.zone_id-1)*5,
       CASE WHEN ((g-1)/(5000*cfg.scale))%20=0 THEN 'cancelled' ELSE 'completed' END,
       ts.started_at,ts.started_at+interval '1 hour'
FROM generate_series(1,100000*current_setting('a11.scale')::integer) g
CROSS JOIN (SELECT current_setting('a11.scale')::integer AS scale,
                   current_setting('a11.reference')::timestamptz AS reference) cfg
JOIN public.places pl ON pl.place_id=((g-1)%(5000*cfg.scale))+1
CROSS JOIN LATERAL (
    SELECT cfg.reference-interval '90 days'
           +((g-1)/(5000*cfg.scale))*interval '1 day'
           +((pl.place_id-1)%10)*interval '1 hour' AS started_at
) ts;

INSERT INTO public.payments(user_id,session_id,amount,purpose,method,status,
                            external_reference,created_at,paid_at)
SELECT s.user_id,s.session_id,s.total_price,'session',
       CASE WHEN s.session_id%3=0 THEN 'cash' ELSE 'card' END,
       'succeeded','A11-SESSION-'||s.session_id,s.started_at,s.started_at
FROM public.sessions s;

-- Complete the deferred payment/ledger checks while the session batch is small
-- enough to inspect. No constraints are bypassed or disabled.
SET CONSTRAINTS ALL IMMEDIATE;
SET CONSTRAINTS ALL DEFERRED;

-- Historical reservations deliberately contain several terminal outcomes. They
-- do not reserve time or overlap live claims under the existing partial GiST.
INSERT INTO public.reservations(reservation_id,user_id,place_id,starts_at,ends_at,
                                status,note,created_at,updated_at)
SELECT g,((g-1)%(10000*cfg.scale))+1,((g-1)%(5000*cfg.scale))+1,
       ts.starts_at,ts.starts_at+interval '1 hour',
       CASE WHEN g%10=0 THEN 'cancelled' WHEN g%10=1 THEN 'no_show' ELSE 'completed' END,
       'A11 historical reservation',ts.starts_at-interval '1 day',ts.starts_at+interval '1 hour'
FROM generate_series(1,100000*current_setting('a11.scale')::integer) g
CROSS JOIN (SELECT current_setting('a11.scale')::integer AS scale,
                   current_setting('a11.reference')::timestamptz AS reference) cfg
CROSS JOIN LATERAL (
    SELECT cfg.reference-interval '90 days'
           +((g-1)/(5000*cfg.scale))*interval '1 day'
           +interval '12 hours' AS starts_at
) ts;

-- Some hardware and one zone are unavailable. These changes happen after
-- historical visits, before future claims, which are created only on usable PCs.
-- Zone 20 and place 2500 stay usable for the documented selective queries.
UPDATE public.zones SET is_active=false WHERE zone_id=19;
UPDATE public.places SET status=CASE WHEN place_id%97=0 THEN 'retired' ELSE 'maintenance' END
WHERE place_id<=4500*current_setting('a11.scale')::integer
  AND (place_id%41=0 OR place_id%97=0) AND place_id<>2500;
UPDATE public.devices SET status=CASE WHEN place_id%89=0 THEN 'retired' ELSE 'maintenance' END
WHERE place_id<=4500*current_setting('a11.scale')::integer
  AND (place_id%37=0 OR place_id%89=0) AND place_id<>2500;

-- Eight busy groups and two free groups in EACH zone; round-robin zone IDs
-- avoid making a whole chosen zone artificially full. Twenty daily slots per
-- eligible place model advance bookings without any interval intersections.
INSERT INTO public.reservations(reservation_id,user_id,place_id,starts_at,ends_at,status,note)
SELECT 100000*cfg.scale+row_number() OVER(ORDER BY day_no,p.place_id),
       p.place_id,p.place_id,
       cfg.reference+(day_no*interval '1 day')+interval '12 hours',
       cfg.reference+(day_no*interval '1 day')+interval '13 hours',
       CASE WHEN (p.place_id+day_no)%3=0 THEN 'pending' ELSE 'confirmed' END,
       'A11 future reservation'
FROM public.places p
JOIN public.zones z ON z.zone_id=p.zone_id
JOIN public.devices d ON d.place_id=p.place_id
CROSS JOIN (SELECT current_setting('a11.scale')::integer AS scale,
                   current_setting('a11.reference')::timestamptz AS reference) cfg
CROSS JOIN generate_series(1,current_setting('a11.future_days')::integer) day_no
WHERE p.place_id<=4500*cfg.scale AND ((p.place_id-1)/20)%10<8
  AND p.status='active' AND z.is_active AND d.status='working';

-- Active sessions use the real clock, captured once. The last 10% of places
-- have no live bookings. Alternating groups are overdue and still active;
-- this exercises A06's unbounded overdue interval without falsifying history.
INSERT INTO public.sessions(session_id,user_id,place_id,tariff_id,duration_minutes,
                           started_at,planned_end_at,base_price,discount_amount,total_price,status)
SELECT 100000*cfg.scale+g,5000*cfg.scale+g,p.place_id,p.zone_id,60,
       cfg.active_reference-CASE WHEN ((g-1)/20)%2=0 THEN interval '2 hours' ELSE interval '15 minutes' END,
       cfg.active_reference-CASE WHEN ((g-1)/20)%2=0 THEN interval '1 hour' ELSE -interval '45 minutes' END,
       100+(p.zone_id-1)*5,0,100+(p.zone_id-1)*5,'active'
FROM generate_series(1,500*current_setting('a11.scale')::integer) g
CROSS JOIN (SELECT current_setting('a11.scale')::integer AS scale,
                   date_trunc('second',statement_timestamp()) AS active_reference) cfg
JOIN public.places p ON p.place_id=4500*cfg.scale+g
JOIN public.zones z ON z.zone_id=p.zone_id AND z.is_active;

INSERT INTO public.payments(user_id,session_id,amount,purpose,method,status,
                            external_reference,created_at,paid_at)
SELECT s.user_id,s.session_id,s.total_price,'session','cash','succeeded',
       'A11-SESSION-'||s.session_id,s.started_at,s.started_at
FROM public.sessions s WHERE s.status='active';

-- Explicit IDs make cases repeatable; keep ordinary future INSERTs valid too.
SELECT setval(pg_get_serial_sequence('public.zones','zone_id'),(SELECT max(zone_id) FROM public.zones));
SELECT setval(pg_get_serial_sequence('public.users','user_id'),(SELECT max(user_id) FROM public.users));
SELECT setval(pg_get_serial_sequence('public.places','place_id'),(SELECT max(place_id) FROM public.places));
SELECT setval(pg_get_serial_sequence('public.devices','device_id'),(SELECT max(device_id) FROM public.devices));
SELECT setval(pg_get_serial_sequence('public.tariffs','tariff_id'),(SELECT max(tariff_id) FROM public.tariffs));
SELECT setval(pg_get_serial_sequence('public.reservations','reservation_id'),(SELECT max(reservation_id) FROM public.reservations));
SELECT setval(pg_get_serial_sequence('public.sessions','session_id'),(SELECT max(session_id) FROM public.sessions));
COMMIT;

-- Statistics and visibility maps are part of both baseline and optimized runs.
-- No planner methods are disabled. This is fixture preparation, not a speedup.
VACUUM (ANALYZE) public.zones;
VACUUM (ANALYZE) public.users;
VACUUM (ANALYZE) public.places;
VACUUM (ANALYZE) public.devices;
VACUUM (ANALYZE) public.tariffs;
VACUUM (ANALYZE) public.reservations;
VACUUM (ANALYZE) public.sessions;
VACUUM (ANALYZE) public.payments;
VACUUM (ANALYZE) public.audit_log;

SELECT current_setting('a11.reference')::timestamptz AS a11_reference,
       current_setting('a11.scale')::integer AS scale,
       (SELECT count(*) FROM public.users) AS users,
       (SELECT count(*) FROM public.places) AS places,
       (SELECT count(*) FROM public.devices) AS devices,
       (SELECT count(*) FROM public.sessions) AS sessions,
       (SELECT count(*) FROM public.sessions WHERE status='active') AS active_sessions,
       (SELECT count(*) FROM public.payments) AS payments,
       (SELECT count(*) FROM public.reservations) AS reservations,
       (SELECT count(*) FROM public.reservations WHERE status IN ('pending','confirmed')) AS live_reservations,
       (SELECT count(*) FROM public.audit_log) AS audit_rows;
