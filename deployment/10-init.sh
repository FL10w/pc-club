#!/bin/sh
# Executed by the official PostgreSQL image only for a NEW data volume.
set -eu

: "${POSTGRES_DB:?POSTGRES_DB is required}"
: "${POSTGRES_USER:?POSTGRES_USER is required}"
: "${APP_DB_PASSWORD:?APP_DB_PASSWORD is required}"

psql -X --set ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
    --file /opt/pcclub/SQL_Scripts/install.sql

case "${COURSE_SEED:-true}" in
    true)
        psql -X --set ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
            --file /opt/pcclub/SQL_Scripts/coursework_data.sql
        ;;
    false) ;;
    *) printf '%s\n' 'COURSE_SEED must be true or false' >&2; exit 1 ;;
esac

# Provision last: the database healthcheck uses this role as the initialization
# completion marker. Password is read from the environment, never process argv.
psql -X --set ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
    --file /opt/pcclub/SQL_Scripts/app_role.sql
