#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mode=${1:-all}
case "$mode" in
  load|stress|spike|compare|all) ;;
  *) echo 'Usage: bash benchmark/run.sh [load|stress|spike|compare|all]' >&2; exit 2 ;;
esac
command -v k6 >/dev/null
export APP_PORT=28439 COURSE_SEED=false
POSTGRES_PASSWORD=$(openssl rand -hex 24)
APP_DB_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD APP_DB_PASSWORD
project="pcclub-bench-$(openssl rand -hex 6)"
dc() { docker compose --env-file /dev/null -f compose.yaml -p "$project" "$@"; }
sql() { dc exec -T db psql -X -v ON_ERROR_STOP=1 -U pcclub_owner -d pcclub "$@"; }
trap 'dc down -v --rmi local' EXIT
dc up --build --wait
sql -1 -v rows=200000 -f /opt/pcclub/SQL_Scripts/benchmark_seed.sql
mkdir -p benchmark/results
export K6_WEB_DASHBOARD=true K6_WEB_DASHBOARD_HOST=127.0.0.1 K6_WEB_DASHBOARD_PERIOD=1s
export NO_PROXY=127.0.0.1 no_proxy=127.0.0.1
status=0
run() {
  local file="benchmark/results/${2:-$1}"
  echo "${file}: http://127.0.0.1:5665"
  K6_WEB_DASHBOARD_EXPORT="$file.html" k6 run --quiet --no-usage-report \
    -e PROFILE="$1" --summary-export "$file.json" benchmark/load.js || {
      local code=$?
      if [[ $code != 99 ]]; then exit "$code"; fi
      status=99
    }
}
if [[ $mode == compare || $mode == all ]]; then
  sql -c 'DROP INDEX reservations_user_start, sessions_place_start, payments_user_date;'
  run load baseline
  sql -1 -c 'CREATE INDEX reservations_user_start ON reservations(user_id,starts_at DESC,reservation_id);
             CREATE INDEX sessions_place_start ON sessions(place_id,started_at DESC,session_id);
             CREATE INDEX payments_user_date ON payments(user_id,paid_at DESC,payment_id);'
  run load
fi
case "$mode" in
  all) run stress; run spike ;;
  compare) ;;
  *) run "$mode" ;;
esac
exit "$status"