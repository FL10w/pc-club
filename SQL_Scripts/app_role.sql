-- Provision after install.sql / upgrade.sql as a database administrator.
-- psql reads APP_DB_PASSWORD from the process environment; no password is saved
-- in this file. Reapply after schema migrations to review/currently grant rights.
\set ON_ERROR_STOP on
\getenv app_password APP_DB_PASSWORD
\if :{?app_password}
\else
  \echo APP_DB_PASSWORD must be set before provisioning pcclub_app.
  \quit 3
\endif

BEGIN;
SELECT set_config('pcclub.provision_password', :'app_password', true) IS NOT NULL;

DO $$
DECLARE
    v_role pg_catalog.pg_roles%ROWTYPE;
    v_password text := current_setting('pcclub.provision_password');
BEGIN
    IF char_length(v_password) < 16 OR v_password ~ '[[:cntrl:]]' THEN
        RAISE EXCEPTION 'APP_DB_PASSWORD must contain at least 16 characters without control characters';
    END IF;

    SELECT * INTO v_role FROM pg_catalog.pg_roles WHERE rolname='pcclub_app';
    IF FOUND THEN
        -- Never repurpose an unrelated global role or hide elevated membership.
        IF pg_catalog.shobj_description(v_role.oid,'pg_authid') IS DISTINCT FROM
              'pc-club application role; managed by SQL_Scripts/app_role.sql'
           OR EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members WHERE member=v_role.oid)
           OR EXISTS (SELECT 1 FROM pg_catalog.pg_database WHERE datdba=v_role.oid)
           OR EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspowner=v_role.oid)
           OR EXISTS (SELECT 1 FROM pg_catalog.pg_class WHERE relowner=v_role.oid) THEN
            RAISE EXCEPTION 'Existing pcclub_app is not the unprivileged managed application role';
        END IF;
    ELSE
        CREATE ROLE pcclub_app;
    END IF;

    EXECUTE format('ALTER ROLE pcclub_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD %L',v_password);
    COMMENT ON ROLE pcclub_app IS 'pc-club application role; managed by SQL_Scripts/app_role.sql';
    EXECUTE format('REVOKE CREATE, TEMPORARY ON DATABASE %I FROM PUBLIC',current_database());
    EXECUTE format('REVOKE ALL ON DATABASE %I FROM pcclub_app',current_database());
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO pcclub_app',current_database());
END;
$$;

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
REVOKE ALL ON SCHEMA public FROM pcclub_app;
GRANT USAGE ON SCHEMA public TO pcclub_app;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM pcclub_app;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO pcclub_app;
GRANT INSERT, UPDATE, DELETE ON public.users, public.zones, public.places,
    public.devices, public.tariffs, public.discounts, public.products,
    public.order_items TO pcclub_app;
GRANT INSERT, UPDATE ON public.reservations, public.sessions,
    public.food_orders TO pcclub_app;
GRANT INSERT ON public.payments, public.balance_transactions,
    public.audit_log TO pcclub_app;

REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM pcclub_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO pcclub_app;

-- Balance corrections are an administrative SQL operation, not an API method.
-- PUBLIC execute would otherwise let any login invoke the procedure directly.
REVOKE EXECUTE ON PROCEDURE public.adjust_user_balance(bigint,numeric,numeric,text,bigint) FROM PUBLIC;
REVOKE EXECUTE ON PROCEDURE public.adjust_user_balance(bigint,numeric,numeric,text,bigint) FROM pcclub_app;

COMMIT;
\unset app_password
