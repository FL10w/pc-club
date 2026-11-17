-- Two existing A-module queries plus controls; psql loads this after a11_measure.sql.
-- Fixed reference is shared with the dataset so before/after use identical times.
\set ON_ERROR_STOP on

PREPARE a11_sessions(bigint,bigint,bigint,bigint,text,integer,integer) AS
SELECT session_id,user_id,place_id,tariff_id,reservation_id,discount_id,duration_minutes,
       started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status,created_at,updated_at
FROM public.sessions
WHERE ($1::bigint IS NULL OR user_id=$1) AND ($2::bigint IS NULL OR place_id=$2)
  AND ($3::bigint IS NULL OR tariff_id=$3) AND ($4::bigint IS NULL OR reservation_id=$4)
  AND ($5::text IS NULL OR status=$5)
ORDER BY started_at DESC,session_id DESC LIMIT $6 OFFSET $7;

PREPARE a11_availability(timestamptz,timestamptz,bigint,integer,integer) AS
SELECT place_id,zone_id,zone_name,place_number,device_id,cpu,gpu,ram_gb
FROM public.find_available_places($1,$2,$3)
ORDER BY place_id ASC LIMIT $4 OFFSET $5;

INSERT INTO a11_cases(case_name,case_order,description,sql_before,sql_after)
SELECT name,ord,description,query,query FROM (
    SELECT 'availability_zone'::text AS name,1 AS ord,
           'A06 availability, active zone 20, first page'::text AS description,
           format($q$SELECT place_id,zone_id,zone_name,place_number,device_id,cpu,gpu,ram_gb
             FROM public.find_available_places(%L::timestamptz,%L::timestamptz,20)
             ORDER BY place_id ASC LIMIT 50 OFFSET 0$q$,reference+interval '1 day 12 hours 15 minutes',reference+interval '1 day 12 hours 45 minutes') AS query
      FROM a11_reference
    UNION ALL
    SELECT 'availability_all',2,'A06 control: all active zones, first page',
           format($q$SELECT place_id,zone_id,zone_name,place_number,device_id,cpu,gpu,ram_gb
             FROM public.find_available_places(%L::timestamptz,%L::timestamptz,NULL)
             ORDER BY place_id ASC LIMIT 50 OFFSET 0$q$,reference+interval '1 day 12 hours 15 minutes',reference+interval '1 day 12 hours 45 minutes')
      FROM a11_reference
    UNION ALL
    SELECT 'availability_zone_offset',3,'A06 control: zone 20, second page',
           format($q$SELECT place_id,zone_id,zone_name,place_number,device_id,cpu,gpu,ram_gb
             FROM public.find_available_places(%L::timestamptz,%L::timestamptz,20)
             ORDER BY place_id ASC LIMIT 50 OFFSET 50$q$,reference+interval '1 day 12 hours 15 minutes',reference+interval '1 day 12 hours 45 minutes')
      FROM a11_reference
    UNION ALL
    SELECT 'sessions_place',4,'A08 session history for place 2500, all statuses, first page',
           $q$SELECT session_id,user_id,place_id,tariff_id,reservation_id,discount_id,duration_minutes,
             started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status,created_at,updated_at
             FROM public.sessions WHERE (NULL::bigint IS NULL OR user_id=NULL)
             AND (2500::bigint IS NULL OR place_id=2500)
             AND (NULL::bigint IS NULL OR tariff_id=NULL)
             AND (NULL::bigint IS NULL OR reservation_id=NULL)
             AND (NULL::text IS NULL OR status=NULL)
             ORDER BY started_at DESC,session_id DESC LIMIT 50 OFFSET 0$q$
    UNION ALL
    SELECT 'sessions_user',5,'A08 control: user 500, existing user-started index',
           $q$SELECT session_id,user_id,place_id,tariff_id,reservation_id,discount_id,duration_minutes,
             started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status,created_at,updated_at
             FROM public.sessions WHERE (500::bigint IS NULL OR user_id=500)
             AND (NULL::bigint IS NULL OR place_id=NULL)
             AND (NULL::bigint IS NULL OR tariff_id=NULL)
             AND (NULL::bigint IS NULL OR reservation_id=NULL)
             AND (NULL::text IS NULL OR status=NULL)
             ORDER BY started_at DESC,session_id DESC LIMIT 50 OFFSET 0$q$
    UNION ALL
    SELECT 'sessions_all',6,'A08 control: unfiltered first page',
           $q$SELECT session_id,user_id,place_id,tariff_id,reservation_id,discount_id,duration_minutes,
             started_at,planned_end_at,ended_at,base_price,discount_amount,total_price,status,created_at,updated_at
             FROM public.sessions WHERE (NULL::bigint IS NULL OR user_id=NULL)
             AND (NULL::bigint IS NULL OR place_id=NULL)
             AND (NULL::bigint IS NULL OR tariff_id=NULL)
             AND (NULL::bigint IS NULL OR reservation_id=NULL)
             AND (NULL::text IS NULL OR status=NULL)
             ORDER BY started_at DESC,session_id DESC LIMIT 50 OFFSET 0$q$
) cases;

INSERT INTO a11_cases
SELECT 'sessions_place_offset',7,'A08 control: place 2500, offset 10',
       replace(sql_before,'OFFSET 0','OFFSET 10'),replace(sql_after,'OFFSET 0','OFFSET 10')
FROM a11_cases WHERE case_name='sessions_place';

INSERT INTO a11_cases
SELECT 'sessions_place_prepared_auto',8,'A08 actual typed optional-OR statement reused with plan_cache_mode=auto',
       'EXECUTE a11_sessions(NULL,2500,NULL,NULL,NULL,50,0)',
       'EXECUTE a11_sessions(NULL,2500,NULL,NULL,NULL,50,0)';

INSERT INTO a11_cases
SELECT 'availability_zone_prepared_auto',9,'A06 typed function call reused with plan_cache_mode=auto',
       format('EXECUTE a11_availability(%L,%L,20,50,0)',reference+interval '1 day 12 hours 15 minutes',reference+interval '1 day 12 hours 45 minutes'),
       format('EXECUTE a11_availability(%L,%L,20,50,0)',reference+interval '1 day 12 hours 15 minutes',reference+interval '1 day 12 hours 45 minutes')
FROM a11_reference;
