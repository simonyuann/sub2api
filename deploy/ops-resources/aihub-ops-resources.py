#!/usr/bin/python3
"""Local-only snapshot for Sub2API's admin dashboard (Linux, systemd, cgroup v2)."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import sys
import time

SLICE = Path("/sys/fs/cgroup/system.slice")
OUTPUT = Path("/var/lib/aihub-ops/resources.json")
NAMES = {"sub2api": "application", "postgres": "postgres", "redis-server": "redis"}
INTERVAL = 5


def discover():
    # Require one unambiguous Docker scope per executable. Never fold a test
    # database or another replica into production's figures.
    found = {key: [] for key in NAMES.values()}
    for scope in SLICE.glob("docker-*.scope"):
        try:
            pids = (scope / "cgroup.procs").read_text().split()
        except OSError:
            continue
        for pid in pids:
            try:
                name = (Path("/proc") / pid / "comm").read_text().strip()
            except OSError:
                continue
            if name in NAMES:
                found[NAMES[name]].append(scope)
                break
    paths = {k: v[0] for k, v in found.items() if len(v) == 1}
    paths["gateway"] = SLICE / "aihub-gateway-v295.service"
    return paths


def host():
    lines = Path("/proc/stat").read_text().splitlines()
    ticks = list(map(int, lines[0].split()[1:9]))
    cores = sum(s.startswith("cpu") and s[3].isdigit() for s in lines)
    mem = {s.split(":")[0]: int(s.split()[1]) * 1024
           for s in Path("/proc/meminfo").read_text().splitlines()
           if s.startswith(("MemTotal:", "MemAvailable:"))}
    return (sum(ticks), ticks[3] + ticks[4], cores, mem["MemTotal"] - mem["MemAvailable"], mem["MemTotal"])


def services():
    readings = {}
    for name, path in discover().items():
        try:
            cpu = dict(s.split() for s in (path / "cpu.stat").read_text().splitlines())
            limit = (path / "memory.max").read_text().strip()
            readings[name] = (path.stat().st_ino, int(cpu["usage_usec"]),
                              int((path / "memory.current").read_text()),
                              None if limit == "max" else int(limit))
        except (OSError, ValueError, KeyError):
            continue
    return readings


def stats(pct, used, limit):
    return {"cpu_percent": None if pct is None else round(max(0, min(pct, 100)), 2),
            "used_bytes": used, "limit_bytes": limit}


def capture():
    return time.monotonic(), host(), services()


def snapshot(prev, cur):
    ts, h, scopes = cur
    elapsed = ts - prev[0]
    ticks = h[0] - prev[1][0]
    pct = 100 * (1 - (h[1] - prev[1][1]) / ticks) if ticks > 0 else None
    result = {"captured_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
              "cores": h[2], "host": stats(pct, h[3], h[4])}
    for key, (inode, cpu, used, limit) in scopes.items():
        old = prev[2].get(key)
        valid = old and old[0] == inode and old[1] <= cpu and elapsed > 0
        pct = (cpu - old[1]) / (elapsed * 10000 * h[2]) if valid else None
        result[key] = stats(pct, used, limit)
    return result


def main():
    once = "--once" in sys.argv
    prev = capture()
    while True:
        time.sleep(1 if once else INTERVAL)
        cur = capture()
        data = json.dumps(snapshot(prev, cur))
        if once:
            print(data)
            return
        tmp = OUTPUT.with_suffix(".tmp")
        tmp.write_text(data)
        os.replace(tmp, OUTPUT)
        prev = cur


if __name__ == "__main__":
    main()
