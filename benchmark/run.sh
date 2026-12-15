#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if (( $# )); then echo 'Usage: bash benchmark/run.sh' >&2; exit 2; fi
command -v k6 >/dev/null
command -v curl >/dev/null
export K6_WEB_DASHBOARD_PORT=5665
url="http://127.0.0.1:5665/ui/?endpoint=/"
if curl --noproxy '*' -s --max-time 2 -o /dev/null "$url"; then
  echo 'Port 5665 is in use. Close the previous dashboard and retry.' >&2
  exit 1
fi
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
if [[ ${NO_OPEN:-0} != 1 ]] && command -v powershell.exe >/dev/null; then
  powershell.exe -NoProfile -NonInteractive -Command '
    $url = "http://127.0.0.1:5665/ui/?endpoint=/"
    for ($i = 0; $i -lt 15; $i++) {
      try {
        $page = Invoke-WebRequest -UseBasicParsing -TimeoutSec 2 $url
        if ($page.Content -match "<title>k6 dashboard</title>") { Start-Process $url; exit 0 }
      } catch { if ($i -eq 14) { Write-Warning $_.Exception.Message } }
      Start-Sleep -Milliseconds 500
    }
    Write-Warning "Dashboard unavailable from Windows. Open benchmark/results/saturation.html after the test."
  ' &
fi
echo "Dashboard: $url (close the tab after the final stage to finish export)"
export K6_WEB_DASHBOARD_EXPORT=benchmark/results/saturation.html
k6 run --quiet --no-usage-report --summary-export benchmark/results/saturation.json benchmark/load.js