#!/usr/bin/python3
"""Benchmark raw ssh vs sshkeep on the same 10-step remote task.

Usage: bench.py --host HOST [--runs 3] [--sshkeep ~/.local/bin/sshkeep] [--json out.json]
Stdlib only. In raw-ssh mode each step opens a new connection and must restate
cwd/env (what an agent actually has to write).
"""
import argparse
import json
import os
import statistics
import subprocess
import time

SETUP = "rm -rf /tmp/sshkeep-bench; mkdir -p /tmp/sshkeep-bench/app; cd /tmp/sshkeep-bench/app; export APP=/tmp/sshkeep-bench/app"
SSH_PREFIX = "cd /tmp/sshkeep-bench/app && export APP=/tmp/sshkeep-bench/app && "
# 10 dependent everyday steps (rely on cwd + $APP)
STEPS = [
    "seq 1 5000 > data.txt",
    "wc -l < $APP/data.txt",
    "grep -c 7 data.txt || true",
    "mkdir -p out && mv data.txt out/",
    "ls out",
    "echo ok > out/status",
    "cat out/status",
    "du -k out",
    "pwd",
    "rm -rf /tmp/sshkeep-bench",
]


def timed(cmd):
    t = time.perf_counter()
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    return time.perf_counter() - t, p.returncode


def run_ssh(host):
    """One ssh connection per step, cwd/env restated every time."""
    cmd_bytes = len(SETUP)
    subprocess.run(["ssh", host, SETUP], capture_output=True, timeout=60)
    times = []
    for i, s in enumerate(STEPS):
        c = s if i == len(STEPS) - 1 else SSH_PREFIX + s
        cmd_bytes += len(c)
        dt, rc = timed(["ssh", host, c])
        times.append(dt)
    return times, cmd_bytes


def run_sshkeep(host, tool):
    """One persistent session, commands sent as-is."""
    cmd_bytes = len(SETUP)
    subprocess.run([tool, "run", host, SETUP], capture_output=True, timeout=60)
    times = []
    for s in STEPS:
        cmd_bytes += len(s)
        dt, rc = timed([tool, "run", host, s])
        times.append(dt)
    subprocess.run([tool, "close", host], capture_output=True, timeout=30)
    return times, cmd_bytes


def run_one_shot(host):
    """Single ssh call chaining all steps with &&."""
    allc = SETUP + " && " + " && ".join(STEPS[:-1])
    dt, rc = timed(["ssh", host, allc])
    cmd_bytes = len(allc)
    subprocess.run(["ssh", host, "rm -rf /tmp/sshkeep-bench"], capture_output=True, timeout=30)
    return dt, cmd_bytes


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", required=True)
    ap.add_argument("--runs", type=int, default=3)
    ap.add_argument("--sshkeep", default=os.path.expanduser("~/.local/bin/sshkeep"))
    ap.add_argument("--json")
    a = ap.parse_args()

    hand = [timed(["ssh", a.host, "true"])[0] for _ in range(3)]
    ssh_runs, keep_runs, one_runs = [], [], []
    ssh_bytes = keep_bytes = one_bytes = 0
    for _ in range(a.runs):
        t, b = run_ssh(a.host)
        ssh_runs.append(t); ssh_bytes = b
        t, b = run_sshkeep(a.host, a.sshkeep)
        keep_runs.append(t); keep_bytes = b
        d, b = run_one_shot(a.host)
        one_runs.append(d); one_bytes = b

    per_step_ssh = [statistics.median(r[i] for r in ssh_runs) for i in range(len(STEPS))]
    per_step_keep = [statistics.median(r[i] for r in keep_runs) for i in range(len(STEPS))]
    res = {
        "host": a.host,
        "runs": a.runs,
        "steps": STEPS,
        "handshake_median": round(statistics.median(hand), 3),
        "ssh": {"per_step": [round(x, 3) for x in per_step_ssh],
                "total_median": round(statistics.median([sum(r) for r in ssh_runs]), 3),
                "cmd_bytes": ssh_bytes},
        "sshkeep": {"per_step": [round(x, 3) for x in per_step_keep],
                    "total_median": round(statistics.median([sum(r) for r in keep_runs]), 3),
                    "cmd_bytes": keep_bytes},
        "oneshot": {"total_median": round(statistics.median(one_runs), 3), "cmd_bytes": one_bytes},
    }
    print(json.dumps(res, indent=2))
    if a.json:
        json.dump(res, open(a.json, "w"), indent=2)


if __name__ == "__main__":
    main()
