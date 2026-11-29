#!/usr/bin/env python3
"""Demonstrate three complete workflows against your running LOCAL demo API.

Creates separate records with unique names; never deletes existing data.
Only Python's standard library is required. No database credentials are used.
"""
import argparse
from datetime import timedelta
from email.utils import parsedate_to_datetime
import json
import time
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import ProxyHandler, Request, build_opener
import uuid


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://127.0.0.1:8080")
    args = parser.parse_args()
    base = args.base_url.rstrip("/")
    if urlsplit(base).hostname not in ("localhost", "127.0.0.1", "::1"):
        parser.error("use a local demonstration server; this script writes test records")
    opener = build_opener(ProxyHandler({}))

    def server_time():
        with opener.open(base + "/health", timeout=5) as health:
            return parsedate_to_datetime(health.headers["Date"])

    def request(method, path, body=None, expected=200, headers=None):
        payload = None if body is None else json.dumps(body).encode("utf-8")
        req = Request(base + path, data=payload, method=method,
                      headers={"Content-Type": "application/json", **(headers or {})})
        try:
            with opener.open(req, timeout=15) as response:
                status, raw = response.status, response.read()
        except HTTPError as error:
            status, raw = error.code, error.read()
        if status != expected:
            raise RuntimeError(f"{method} {path}: expected {expected}, got {status}: {raw.decode()}")
        return json.loads(raw) if raw else None

    tag = uuid.uuid4().hex[:12]
    user = request("POST", "/api/users", {"username": "def-" + tag,
                   "email": tag + "@example.test", "password": "demonstration-only"}, 201)
    uid = user["user_id"]
    wallet = f"/api/users/{uid}"
    zone = request("POST", "/api/zones", {"name": "Defense " + tag}, 201)
    place = request("POST", "/api/places", {"zone_id": zone["zone_id"], "place_number": 1}, 201)
    request("POST", "/api/devices", {"place_id": place["place_id"], "cpu": "Demo CPU", "gpu": "Demo GPU", "ram_gb": 16}, 201)
    tariff = request("POST", "/api/tariffs", {"zone_id": zone["zone_id"], "name": "Demo minute", "duration_minutes": 1, "price": 75}, 201)
    key = {"Idempotency-Key": "def-" + tag}
    first = request("POST", wallet + "/balance/topups", {"amount": 100, "method": "card"}, 201, key)
    replay = request("POST", wallet + "/balance/topups", {"amount": 100, "method": "card"}, 200, key)
    assert first["payment_id"] == replay["payment_id"] and replay["replayed"]
    assert request("GET", wallet + "/balance")["balance"] == 100

    starts = server_time() + timedelta(seconds=3)
    ends = starts + timedelta(minutes=3)
    booking = request("POST", "/api/reservations", {"user_id": uid, "place_id": place["place_id"],
                      "starts_at": starts.isoformat(), "ends_at": ends.isoformat()}, 201)
    booking_path = f"/api/reservations/{booking['reservation_id']}"
    request("POST", booking_path + "/confirm")
    # Wait for the server's clock, not just elapsed time on the client.
    deadline = time.monotonic() + 20
    while server_time() <= starts:
        if time.monotonic() >= deadline:
            raise RuntimeError("API server clock did not reach the reservation start")
        time.sleep(0.2)
    body = {"user_id": uid, "place_id": place["place_id"], "tariff_id": tariff["tariff_id"],
            "duration_minutes": 1, "reservation_id": booking["reservation_id"], "payment_method": "balance"}
    started = request("POST", "/api/sessions", body)
    request("POST", "/api/sessions", body, 409)
    session_path = f"/api/sessions/{started['session_id']}"
    assert request("GET", booking_path)["status"] == "confirmed"
    request("POST", session_path + "/complete")
    ended = request("GET", session_path)["ended_at"]
    request("POST", session_path + "/complete")
    assert request("GET", session_path)["ended_at"] == ended
    assert request("GET", booking_path)["status"] == "completed"
    assert request("GET", wallet + "/balance")["balance"] == 25

    products = [request("POST", "/api/products", {"sku": f"DEF-{tag}-{i}", "name": f"Demo {i}",
                        "category": "demo", "price": price, "stock_quantity": 5}, 201)
                for i, price in enumerate((5, 10))]
    order = request("POST", "/api/orders", {"user_id": uid, "items": [
        {"product_id": products[0]["product_id"], "quantity": 2},
        {"product_id": products[1]["product_id"], "quantity": 1}]}, 201)
    order_path = f"/api/orders/{order['order_id']}"
    request("POST", order_path + "/pay", {"payment_method": "balance"})
    request("POST", order_path + "/pay", {"payment_method": "balance"}, 409)
    assert request("GET", wallet + "/balance")["balance"] == 5
    assert [request("GET", f"/api/products/{p['product_id']}")["stock_quantity"] for p in products] == [3, 4]
    history = request("GET", wallet + "/transactions")
    assert len(history) == 3 and sorted(r["amount"] for r in history) == [-75, -20, 100]
    now = server_time()
    period = urlencode({"from": (now - timedelta(days=31)).isoformat(), "to": (now + timedelta(minutes=1)).isoformat()})
    for name in ("zone-utilization", "reservation-trends", "tariff-usage"):
        assert isinstance(request("GET", "/api/reports/" + name + "?" + period), list)
    print(json.dumps({"result": "PASS", "user_id": uid, "reservation_id": booking["reservation_id"],
                      "session_id": started["session_id"], "order_id": order["order_id"],
                      "balance": 5, "ledger_entries": len(history), "stock": [3, 4], "reports": 3}, indent=2))


if __name__ == "__main__":
    main()
