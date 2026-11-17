-- A11 measurement support. Load in the SAME psql connection as a11_cases.sql.
-- This script creates only temporary objects; it does not modify business rows.
\set ON_ERROR_STOP on

CREATE TEMP TABLE a11_cases (
    case_name text PRIMARY KEY,
    case_order integer NOT NULL UNIQUE,
    description text NOT NULL,
    sql_before text NOT NULL,
    sql_after text NOT NULL
);
CREATE TEMP TABLE a11_expected_results (
    case_name text PRIMARY KEY,
    result_rows jsonb NOT NULL
);

CREATE FUNCTION pg_temp.a11_measure_stage(p_stage text, p_repeats integer)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
    c record; v_sql text; v_rows jsonb; v_expected jsonb;
    v_plan jsonb; v_warmup jsonb; v_plans jsonb;
    v_cases jsonb := '[]'::jsonb; v_settings jsonb;
    v_differences bigint; i integer; v_row record; v_prepared jsonb;
BEGIN
    IF p_stage NOT IN ('before','after') OR p_repeats < 3 OR p_repeats > 50 THEN
        RAISE EXCEPTION 'Use before/after and 3..50 measured repeats';
    END IF;
    FOR c IN SELECT * FROM a11_cases ORDER BY case_order LOOP
        v_sql := CASE WHEN p_stage='before' THEN c.sql_before ELSE c.sql_after END;
        -- A row loop supports both SELECT and EXECUTE without changing the
        -- measured query. Array order captures its actual ORDER BY result.
        v_rows := '[]'::jsonb;
        FOR v_row IN EXECUTE v_sql LOOP
            v_rows := v_rows || jsonb_build_array(to_jsonb(v_row));
        END LOOP;
        IF p_stage='before' THEN
            INSERT INTO a11_expected_results VALUES(c.case_name,v_rows);
            v_differences := 0;
        ELSE
            SELECT result_rows INTO STRICT v_expected FROM a11_expected_results WHERE case_name=c.case_name;
            SELECT COUNT(*) INTO v_differences FROM (
                (SELECT value FROM jsonb_array_elements(v_expected)
                 EXCEPT ALL SELECT value FROM jsonb_array_elements(v_rows))
                UNION ALL
                (SELECT value FROM jsonb_array_elements(v_rows)
                 EXCEPT ALL SELECT value FROM jsonb_array_elements(v_expected))
            ) differences;
            IF v_differences <> 0 OR v_rows IS DISTINCT FROM v_expected THEN
                RAISE EXCEPTION 'Optimization changed values, multiplicity or order for %', c.case_name;
            END IF;
        END IF;
        IF v_sql LIKE 'EXECUTE %' THEN
            -- Exercise plan_cache_mode=auto before observing the plan, as a
            -- reused pgx connection does; do not force a generic/custom plan.
            FOR i IN 1..10 LOOP EXECUTE v_sql; END LOOP;
        END IF;
        EXECUTE 'EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ' || v_sql INTO v_warmup;
        v_plans := '[]'::jsonb;
        FOR i IN 1..p_repeats LOOP
            EXECUTE 'EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ' || v_sql INTO v_plan;
            v_plans := v_plans || jsonb_build_array(v_plan);
        END LOOP;
        v_cases := v_cases || jsonb_build_array(jsonb_build_object(
            'name',c.case_name,'description',c.description,'sql',v_sql,
            'rows',jsonb_array_length(v_rows),'result_md5',md5(v_rows::text),
            'except_all_differences',v_differences,
            'warmup_plan',v_warmup,'plans',v_plans));
    END LOOP;
    SELECT jsonb_object_agg(name,setting) INTO v_settings FROM pg_settings
      WHERE name IN ('block_size','shared_buffers','work_mem','effective_cache_size',
          'default_statistics_target','max_parallel_workers_per_gather',
          'random_page_cost','seq_page_cost','jit','plan_cache_mode','server_version');
    SELECT COALESCE(jsonb_agg(jsonb_build_object('name',name,
        'generic_plans',generic_plans,'custom_plans',custom_plans) ORDER BY name),'[]'::jsonb)
      INTO v_prepared FROM pg_prepared_statements WHERE name LIKE 'a11_%';
    RETURN jsonb_build_object('stage',p_stage,'server',version(),
        'recorded_at',clock_timestamp(),'reference',(SELECT reference FROM a11_reference),
        'settings',v_settings,'measured_repeats',p_repeats,'prepared_statements',v_prepared,'cases',v_cases);
END;
$$;
