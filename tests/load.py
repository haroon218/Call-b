#!/usr/bin/env python3
"""Load: many callers at once while the panel is in use. load.py [calls] [workers]. Takes about a minute."""
import sys, time, threading, statistics as st
from live import *
N, W = int((sys.argv + ["60"])[1]), int((sys.argv + ["", "24"])[2])
old = sql("SELECT coalesce(max_channels,0) FROM companies WHERE id=1"); sql("UPDATE companies SET max_channels=500 WHERE id=1")
lat, bad, stop = {}, [], threading.Event()
PATHS = ["/desk", "/floor", "/r/contacts?size=50", "/r/deals?size=100", "/inbox?status=open", "/calls?size=50", "/reports/calls?days=30"]
def user(i):
    n = i
    while not stop.is_set():
        p = PATHS[n % len(PATHS)]; n += 1; t = time.time()
        try: api("admin", "GET", p)
        except Exception as e: bad.append((p, str(e)[:120])); time.sleep(.2); continue
        lat.setdefault(p, []).append((time.time() - t) * 1000)
try:
    time.sleep(6); api("admin", "GET", "/desk"); first = last_id(); t0 = time.time()
    for i in range(N): call_in("922135550101", "stay", f"92310{i:07d}")
    ts = [threading.Thread(target=user, args=(i,)) for i in range(W)]; [t.start() for t in ts]
    peak = 0; up = None
    while time.time() - t0 < 25:
        live = int(sql(f"SELECT count(*) FROM calls WHERE id>{first} AND ended_at IS NULL")); peak = max(peak, live)
        if peak >= N and up is None: up = time.time() - t0
        time.sleep(.5)
    waiting = len(next(q for q in api("admin", "GET", "/floor")["queues"] if q["name"] == "Sales")["waiting"])
    stop.set(); [t.join() for t in ts]; took = time.time() - t0
    print(f"calls at once: {peak} of {N}" + (f", all up after {up:.1f}s" if up else "") + f", waiting in the queue: {waiting}")
    print(f"requests: {sum(map(len, lat.values()))} in {took:.0f}s ({sum(map(len, lat.values())) / took:.0f}/s, {W} at a time), errors: {len(bad)}", bad[:3])
    for p, v in lat.items(): v.sort(); print(f"  {p:28} median {st.median(v):6.0f} ms   95% {v[int(len(v) * .95)]:6.0f} ms")
finally:
    stop.set(); world("channel request hangup all"); sql(f"UPDATE companies SET max_channels={old or 0} WHERE id=1")
    wait("all calls to end", lambda: sql(f"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM calls WHERE ended_at IS NULL)"), 25)
    print("left over channels:", pbx("core show channels count").splitlines()[0])
