#!/usr/bin/env python3
"""Reproduce A11 in a generated, disposable PostgreSQL database. Stdlib only.

No schema or data is loaded into --admin-dsn's database. The connected role
needs CREATEDB and permission to install btree_gist. Only the exact random
database created by this invocation can be dropped by this script.
"""

import argparse
import datetime as dt
import json
import os
from pathlib import Path
import re
import statistics
import subprocess
import sys
import tempfile
import time
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit
import uuid


ROOT = Path(__file__).resolve().parents[1]


def quote_sql(value):
    return "'" + str(value).replace("'", "''") + "'"


def database_dsn(admin_dsn, database):
    if admin_dsn.startswith(("postgres://", "postgresql://")):
        parsed = urlsplit(admin_dsn)
        query = urlencode([(key, val) for key, val in parse_qsl(parsed.query) if key != "dbname"])
        return urlunsplit((parsed.scheme, parsed.netloc, "/" + database, query, parsed.fragment))
    return admin_dsn + " dbname=" + database


def run_psql(executable, dsn, sql=None, file=None, timeout=1800):
    env = os.environ.copy()
    env["PGCLIENTENCODING"] = "UTF8"
    # PGDATABASE is a database *name*, not a connection URI. Pass conninfo
    # explicitly; -w prevents a background benchmark from waiting for a prompt.
    # Prefer a passwordless DSN plus PGPASSWORD/.pgpass for non-local servers.
    args = [executable, "-X", "-q", "-A", "-t", "-w", "--dbname", dsn,
            "-v", "ON_ERROR_STOP=1"]
    if file:
        args += ["-f", str(file)]
    try:
        proc = subprocess.run(args, input=sql, capture_output=True, text=True,
                              encoding="utf-8", env=env, timeout=timeout)
    except subprocess.TimeoutExpired as exc:
        raise RuntimeError("psql exceeded the benchmark timeout") from exc
    if proc.returncode:
        # A server error can mention usernames/hosts, but never repeat the DSN.
        detail = proc.stderr.replace(dsn, "<connection>").strip()
        raise RuntimeError("psql failed: " + detail)
    return proc.stdout


def include(path):
    return "\\ir '" + str(path.resolve()).replace("\\", "/").replace("'", "''") + "'\n"


def marker_json(output, marker):
    match = re.search(r"^" + marker + r"\r?\n(.*?)\r?\n" + marker + r"_END$", output, re.M | re.S)
    if not match:
        raise RuntimeError("measurement output marker not found: " + marker)
    return json.loads(match.group(1))


def visit(node):
    yield node
    for child in node.get("Plans", []):
        yield from visit(child)


def summarize(stage):
    result = {}
    for case in stage["cases"]:
        plans = [plan[0] for plan in case["plans"]]
        times = [plan["Execution Time"] for plan in plans]
        ordered = sorted(range(len(times)), key=lambda index: times[index])
        representative = plans[ordered[len(ordered) // 2]]
        root = representative["Plan"]
        nodes = list(visit(root))
        leaves = [node for node in nodes if not node.get("Plans")]
        result[case["name"]] = {
            "median_execution_ms": statistics.median(times),
            "execution_ms": times,
            "median_planning_ms": statistics.median(plan["Planning Time"] for plan in plans),
            "estimated_total_cost": root["Total Cost"],
            "estimated_rows": root["Plan Rows"],
            "actual_rows": root["Actual Rows"],
            "shared_hit_blocks": root.get("Shared Hit Blocks", 0),
            "shared_read_blocks": root.get("Shared Read Blocks", 0),
            "temp_read_blocks": root.get("Temp Read Blocks", 0),
            "temp_written_blocks": root.get("Temp Written Blocks", 0),
            "scan_rows_visited": sum((node.get("Actual Rows", 0)
                                      + node.get("Rows Removed by Filter", 0)
                                      + node.get("Rows Removed by Index Recheck", 0))
                                     * node.get("Actual Loops", 1) for node in leaves),
            "node_types": sorted({node["Node Type"] for node in nodes}),
            "indexes": sorted({node["Index Name"] for node in nodes if node.get("Index Name")}),
            "representative_run": ordered[len(ordered) // 2] + 1,
            "result_md5": case["result_md5"],
            "except_all_differences": case["except_all_differences"],
        }
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--admin-dsn", default=os.environ.get("TEST_POSTGRES_URL"),
                        help="admin connection, defaults to TEST_POSTGRES_URL; its database is not modified")
    parser.add_argument("--psql", default="psql", help="path to psql executable")
    parser.add_argument("--scale", type=int, default=1)
    parser.add_argument("--reference", default=dt.datetime.now(dt.timezone.utc).replace(
        hour=0, minute=0, second=0, microsecond=0).isoformat())
    parser.add_argument("--repeats", type=int, default=5)
    parser.add_argument("--migration", type=Path, default=ROOT / "SQL_Scripts/a11_performance.sql")
    parser.add_argument("--cases", type=Path, default=ROOT / "SQL_Scripts/performance/a11_cases.sql")
    parser.add_argument("--output", type=Path, default=ROOT / "docs/a11-plans")
    parser.add_argument("--keep-database", action="store_true", help="retain generated database for manual diagnostics")
    options = parser.parse_args()
    if not options.admin_dsn:
        parser.error("set TEST_POSTGRES_URL or provide --admin-dsn")
    if options.scale < 1 or not 3 <= options.repeats <= 50:
        parser.error("scale must be positive; repeats must be 3..50")
    reference = dt.datetime.fromisoformat(options.reference.replace("Z", "+00:00"))
    if reference.tzinfo is None:
        parser.error("reference must include a timezone")
    reference = reference.astimezone(dt.timezone.utc).isoformat()
    for path in [options.migration, options.cases, ROOT / "SQL_Scripts/performance/a11_seed.sql"]:
        if not path.is_file():
            parser.error("required SQL file is missing: " + str(path))

    name = "pcclub_a11_" + uuid.uuid4().hex
    if not re.fullmatch(r"pcclub_a11_[0-9a-f]{32}", name):
        raise RuntimeError("unsafe generated database name")
    isolated_dsn = database_dsn(options.admin_dsn, name)
    created = False
    started = time.monotonic()
    try:
        run_psql(options.psql, options.admin_dsn, sql='CREATE DATABASE "' + name + '";')
        created = True
        print("Created isolated database " + name, flush=True)
        # The current install driver may already include A11. Exclude only A11
        # so baseline still contains every preceding A/B migration and index.
        baseline = ""
        for line in (ROOT / "SQL_Scripts/install.sql").read_text(encoding="utf-8").splitlines():
            if line.strip().startswith("\\ir "):
                child = line.strip()[4:].strip().strip("'\"")
                if not Path(child).name.lower().startswith("a11"):
                    baseline += include(ROOT / "SQL_Scripts" / child)
        sql = "\\set ON_ERROR_STOP on\nSET client_min_messages=warning;\nSET TIME ZONE 'UTC';\n"
        sql += baseline
        sql += "\\set a11_scale " + str(options.scale) + "\n"
        sql += "\\set a11_reference " + quote_sql(reference) + "\n"
        sql += include(ROOT / "SQL_Scripts/performance/a11_seed.sql")
        # A stable read-heavy baseline must have the same visibility/statistics
        # state in both stages. No planner switches or OS cache flush are used.
        sql += "VACUUM (ANALYZE);\n"
        sql += "CREATE TEMP TABLE a11_reference(reference timestamptz NOT NULL);\n"
        sql += "INSERT INTO a11_reference VALUES (" + quote_sql(reference) + "::timestamptz);\n"
        sql += include(ROOT / "SQL_Scripts/performance/a11_measure.sql")
        sql += include(options.cases)
        sql += "\\echo A11_COUNTS\nSELECT jsonb_object_agg(relname,n) FROM ("
        sql += "SELECT 'users' relname,count(*) n FROM users UNION ALL SELECT 'zones',count(*) FROM zones "
        sql += "UNION ALL SELECT 'places',count(*) FROM places UNION ALL SELECT 'devices',count(*) FROM devices "
        sql += "UNION ALL SELECT 'sessions',count(*) FROM sessions UNION ALL SELECT 'reservations',count(*) FROM reservations "
        sql += "UNION ALL SELECT 'payments',count(*) FROM payments UNION ALL SELECT 'audit_log',count(*) FROM audit_log) counts;\n\\echo A11_COUNTS_END\n"
        sql += "\\echo A11_BEFORE\nSELECT pg_temp.a11_measure_stage('before'," + str(options.repeats) + ");\n\\echo A11_BEFORE_END\n"
        sql += include(options.migration)
        sql += include(options.migration)  # repeatability is part of reproduction
        sql += "ANALYZE public.places; ANALYZE public.sessions;\n"
        sql += "\\echo A11_AFTER\nSELECT pg_temp.a11_measure_stage('after'," + str(options.repeats) + ");\n\\echo A11_AFTER_END\n"
        sql += "\\echo A11_INDEXES\nSELECT jsonb_agg(jsonb_build_object('table',tablename,'name',indexname,'definition',indexdef,'size_bytes',pg_relation_size(quote_ident(schemaname)||'.'||quote_ident(indexname))) ORDER BY tablename,indexname) FROM pg_indexes WHERE schemaname='public' AND tablename IN ('places','sessions','reservations');\n\\echo A11_INDEXES_END\n"
        with tempfile.TemporaryDirectory(prefix="pcclub-a11-") as directory:
            script = Path(directory) / "experiment.sql"
            script.write_text(sql, encoding="utf-8")
            output = run_psql(options.psql, isolated_dsn, file=script)
        before = marker_json(output, "A11_BEFORE")
        after = marker_json(output, "A11_AFTER")
        report = {
            "experiment": "A11 availability and session history",
            "database": name,
            "elapsed_seconds": round(time.monotonic() - started, 3),
            "scale": options.scale,
            "reference": reference,
            "counts": marker_json(output, "A11_COUNTS"),
            "indexes": marker_json(output, "A11_INDEXES"),
            "method": {"warmups": 1, "prepared_executions_before_each_stage": 10,
                       "measured_repeats": options.repeats,
                       "cache": "warm; no server restart or OS cache flush",
                       "plan_selection": "literal parameters, optimizer settings unchanged",
                       "equivalence": "EXCEPT ALL both directions plus exact ordered JSON equality"},
            "summary": {"before": summarize(before), "after": summarize(after)},
            "before": before,
            "after": after,
        }
        options.output.mkdir(parents=True, exist_ok=True)
        (options.output / "results.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        for stage in [before, after]:
            for case in stage["cases"]:
                run = report["summary"][stage["stage"]][case["name"]]["representative_run"]
                plan = case["plans"][run - 1]
                path = options.output / (case["name"] + "-" + stage["stage"] + ".json")
                path.write_text(json.dumps(plan, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print("Saved real plans and result checks to " + str(options.output), flush=True)
        print(json.dumps({"counts": report["counts"], "summary": report["summary"]}, ensure_ascii=False, indent=2))
    finally:
        if created and not options.keep_database:
            if not re.fullmatch(r"pcclub_a11_[0-9a-f]{32}", name):
                raise RuntimeError("refusing to drop an unowned database")
            run_psql(options.psql, options.admin_dsn, sql='DROP DATABASE "' + name + '" WITH (FORCE);')
            print("Dropped owned database " + name, flush=True)
        elif created:
            print("Retained owned database " + name + " (--keep-database)", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
