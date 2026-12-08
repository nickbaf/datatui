#!/usr/bin/env python3
"""Generate realistic, deterministic demo logs for datatui screenshots.

Writes one file per "pod" (so datatui shows a SOURCES section) covering a
two-hour window with a couple of incidents baked in, so the histogram has
visible error spikes:

  * ~35 min in: payments loses its database for ~6 minutes (error spike)
  * ~80 min in: a bad checkout deploy causes slow requests (warn bump)
  * ~100 min in: a short burst of 503s from the gateway
  * last ~6 min: the database trouble starts again (the newest lines are red)

usage: gendata.py OUTDIR [--lines 300000] [--seed 7]
"""
import argparse
import json
import math
import os
import random
from datetime import datetime, timedelta, timezone

PODS = [
    ("checkout", "checkout-766c7d6879-jwcrf"),
    ("checkout", "checkout-766c7d6879-q8p2x"),
    ("payments", "payments-5f9d8b7c4-hx7mn"),
    ("payments", "payments-5f9d8b7c4-lk2zt"),
    ("cart", "cart-84c6dd9f5b-r4vwd"),
    ("auth", "auth-6b7f9c8d9-tn5qs"),
    ("search", "search-79d4b6f8c-m2kjp"),
    ("gateway", "gateway-5c8f7d6b4-9xwqa"),
]
WEIGHTS = [1] * len(PODS)  # equal sizes: files finish loading together (see docs)

PATHS = {
    "checkout": ["/api/v1/checkout", "/api/v1/checkout/confirm", "/api/v1/orders"],
    "payments": ["/api/v1/payments", "/api/v1/payments/authorize", "/api/v1/refunds"],
    "cart": ["/api/v1/cart", "/api/v1/cart/items"],
    "auth": ["/login", "/oauth/token", "/api/v1/session"],
    "search": ["/api/v1/search", "/api/v1/suggest"],
    "gateway": ["/healthz", "/api/v1/products", "/api/v1/cart", "/api/v1/search"],
}
REGIONS = ["eu-west-1", "eu-west-1", "us-east-1"]
PROVIDERS = ["stripe", "adyen"]


def bump(t, center, width):
    """Smooth 0..1 bump centred at `center` minutes, `width` minutes wide."""
    d = (t - center) / width
    return math.exp(-d * d * 4)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("outdir")
    ap.add_argument("--lines", type=int, default=300000)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--ext", default="", help="file extension, e.g. .log")
    ap.add_argument("--end", default="2026-12-08T15:42:00+00:00",
                    help="timestamp of the last line (fixed so shots are reproducible)")
    a = ap.parse_args()
    r = random.Random(a.seed)
    os.makedirs(a.outdir, exist_ok=True)
    end = datetime.fromisoformat(a.end)
    span = timedelta(hours=2)
    start = end - span
    files = {pod: open(os.path.join(a.outdir, pod + a.ext), "w") for _, pod in PODS}

    # Traffic shape: a slow wave, a faster wobble and per-minute noise so
    # the histogram has texture instead of a flat wall.
    total_s = span.total_seconds()
    step = total_s / a.lines
    noise = [r.uniform(0.75, 1.25) for _ in range(int(total_s // 60) + 2)]
    t = 0.0
    while True:
        minute = t / 60.0
        rate = (1 + 0.35 * math.sin(minute / 8.0) + 0.15 * math.sin(minute / 2.3)) * noise[int(minute)]
        t += r.expovariate(1.0) * step / rate
        if t >= total_s:
            break
        now = start + timedelta(seconds=t)
        minute = t / 60.0
        svc, pod = r.choices(PODS, WEIGHTS)[0]

        db_outage = bump(minute, 36, 7) if svc in ("payments", "checkout") else 0.0
        # ...and it is happening again right now (last few minutes).
        if svc in ("payments", "checkout") and minute > 114:
            db_outage = max(db_outage, min(0.45, (minute - 114) / 8))
        slow = bump(minute, 81, 10) if svc in ("checkout", "cart", "gateway") else 0.0
        gw503 = bump(minute, 101, 2.5) if svc == "gateway" else 0.0

        x = r.random()
        if x < 0.006 + 0.55 * db_outage + 0.35 * gw503:
            lvl = "error"
        elif x < 0.04 + 0.55 * db_outage + 0.35 * gw503 + 0.30 * slow:
            lvl = "warn"
        elif x < 0.22:
            lvl = "debug"
        else:
            lvl = "info"

        ts = now.strftime("%Y-%m-%dT%H:%M:%S.") + f"{now.microsecond // 1000:03d}Z"
        rec = {"ts": ts, "level": lvl, "service": svc, "msg": ""}
        trace = f"{r.getrandbits(64):016x}"
        path = r.choice(PATHS[svc])
        if lvl == "error":
            if gw503 > 0.2:
                up = r.choice(["search", "cart", "checkout"])
                rec["msg"] = f"upstream {up} returned 503"
                rec["upstream"] = up
                rec["http"] = {"method": "GET", "path": path, "status": 503}
            elif db_outage > 0.2 and r.random() < 0.7:
                db = r.randint(0, 2)
                rec["msg"] = f"connection to db-{db}.internal:5432 failed: timeout after {r.randint(1000, 5000)}ms"
                rec["db"] = {"host": f"db-{db}.internal", "pool": "primary", "attempt": r.randint(1, 5)}
            elif svc == "payments" or r.random() < 0.3:
                rec["msg"] = "payment declined by provider"
                rec["order_id"] = f"ord_{r.randint(0, 999999):06d}"
                rec["provider"] = r.choice(PROVIDERS)
                rec["amount"] = round(r.uniform(5, 480), 2)
            else:
                rec["msg"] = "panic recovered"
                rec["error"] = {"type": "NilPointerDereference",
                                "stack": "main.(*Handler).ServeHTTP()\n\thandler.go:142"}
        elif lvl == "warn":
            ms = r.randint(800, 4200) if slow > 0.2 or db_outage > 0.2 else r.randint(800, 2000)
            if db_outage > 0.2 and r.random() < 0.5:
                rec["msg"] = f"retrying db query (attempt {r.randint(2, 5)})"
            else:
                rec["msg"] = f"slow request took {ms}ms"
            rec["http"] = {"method": r.choice(["GET", "GET", "POST"]), "path": path}
            rec["latency_ms"] = ms
        elif lvl == "debug":
            rec["msg"] = f"cache {r.choice(['hit', 'hit', 'miss'])} for key user:{r.randint(1, 5000)}"
        else:
            if svc == "gateway" and path == "/healthz":
                rec["msg"] = "GET /healthz 200"
            else:
                rec["msg"] = "request completed"
                rec["http"] = {"method": r.choice(["GET", "GET", "GET", "POST", "PUT"]),
                               "path": path,
                               "status": r.choice([200, 200, 200, 200, 201, 204, 404])}
                rec["latency_ms"] = int(r.lognormvariate(3.6, 0.6))
                rec["user"] = {"id": r.randint(1, 2400), "region": r.choice(REGIONS)}
        rec["trace_id"] = trace
        rec["version"] = "v2.14.1" if svc != "checkout" or minute < 75 else "v2.15.0"
        files[pod].write(json.dumps(rec, separators=(",", ":")) + "\n")

    for f in files.values():
        f.close()


if __name__ == "__main__":
    main()
