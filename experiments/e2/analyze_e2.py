#!/usr/bin/env python3
"""Summarize an E2 results directory written by run_e2.sh.

Reads runs.csv, each run's Locust <name>_stats.csv, and (when present)
metrics/<name>.json from cmd/cw-metrics. Writes:

  runs-summary.csv  one row per run
  e2-summary.csv    median and range per (workload, tasks)
  e2-summary.md     the same as a Markdown table for the report
  e2-*.png          throughput, latency and scaling-efficiency charts

Scaling efficiency is T(n) / (n * T(1)), using median RPS across repetitions.

Usage: python3 experiments/e2/analyze_e2.py results/e2/<timestamp>
"""

import csv
import json
import statistics
import sys
from collections import defaultdict
from pathlib import Path

BID_ROW = "POST /auctions/[id]/bids"
METRIC_COLUMNS = [
    ("ddb_conditional_failures", "ddb_conditional_check_failed", "value"),
    ("ddb_throttled_requests", "ddb_throttled_requests_updateitem", "value"),
    ("ddb_write_throttle_events", "ddb_write_throttle_events", "value"),
    ("ddb_update_latency_ms", "ddb_updateitem_latency", "value"),
    ("api_cpu_avg_pct", "ecs_api_cpu", "value"),
]


def read_run(out: Path, run: dict) -> dict:
    stats_path = out / f"{run['run_name']}_stats.csv"
    row = {
        "run_name": run["run_name"],
        "workload": run["workload"],
        "tasks": int(run["tasks"]),
        "rep": int(run["rep"]),
        "started_at": run["started_at"],
        "ended_at": run["ended_at"],
    }
    if not stats_path.exists():
        row["missing"] = True
        return row

    outcomes = {}
    with stats_path.open() as handle:
        for stat in csv.DictReader(handle):
            if stat["Name"] == BID_ROW:
                requests = int(stat["Request Count"])
                failures = int(stat["Failure Count"])
                row.update(
                    requests=requests,
                    failures=failures,
                    rps=float(stat["Requests/s"]),
                    p50_ms=float(stat["50%"]),
                    p95_ms=float(stat["95%"]),
                    p99_ms=float(stat["99%"]),
                    avg_ms=float(stat["Average Response Time"]),
                    error_rate=failures / requests if requests else 0.0,
                )
            elif stat["Type"] == "OUTCOME":
                outcomes[stat["Name"]] = int(stat["Request Count"])
    accepted = outcomes.get("bid_accepted", 0)
    too_low = outcomes.get("bid_too_low", 0)
    row["accepted"] = accepted
    row["too_low"] = too_low
    row["accept_ratio"] = accepted / (accepted + too_low) if accepted + too_low else 0.0

    metrics_path = out / "metrics" / f"{run['run_name']}.json"
    if metrics_path.exists():
        metrics = json.loads(metrics_path.read_text()).get("metrics", {})
        for column, key, field in METRIC_COLUMNS:
            if key in metrics:
                row[column] = metrics[key].get(field)
    return row


def median_range(values):
    values = [v for v in values if v is not None]
    if not values:
        return None, None, None
    return statistics.median(values), min(values), max(values)


def aggregate(rows):
    groups = defaultdict(list)
    for row in rows:
        if not row.get("missing") and "rps" in row:
            groups[(row["workload"], row["tasks"])].append(row)

    summary = []
    baseline = {}
    for (workload, tasks), runs in sorted(groups.items()):
        entry = {"workload": workload, "tasks": tasks, "reps": len(runs)}
        for field in ["rps", "p50_ms", "p95_ms", "p99_ms", "error_rate", "accept_ratio"] + [c for c, _, _ in METRIC_COLUMNS]:
            med, low, high = median_range([r.get(field) for r in runs])
            entry[field] = med
            entry[f"{field}_min"] = low
            entry[f"{field}_max"] = high
        if tasks == 1:
            baseline[workload] = entry["rps"]
        summary.append(entry)

    for entry in summary:
        base = baseline.get(entry["workload"])
        entry["scaling_efficiency"] = entry["rps"] / (entry["tasks"] * base) if base else None
    return summary


def write_csv(path: Path, rows):
    if not rows:
        return
    fields = []
    for row in rows:
        for key in row:
            if key not in fields:
                fields.append(key)
    with path.open("w", newline="") as handle:
        writer = csv.DictWriter(handle, fieldnames=fields)
        writer.writeheader()
        writer.writerows(rows)


def fmt(value, digits=1):
    if value is None:
        return "-"
    if isinstance(value, float):
        return f"{value:.{digits}f}"
    return str(value)


def write_markdown(path: Path, summary):
    lines = [
        "| Workload | Tasks | Reps | RPS median (range) | p50 ms | p95 ms | p99 ms | Error rate | Accept ratio | Scaling eff. | DDB cond. failures | DDB throttles |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    for e in summary:
        lines.append(
            f"| {e['workload']} | {e['tasks']} | {e['reps']} "
            f"| {fmt(e['rps'])} ({fmt(e['rps_min'])}–{fmt(e['rps_max'])}) "
            f"| {fmt(e['p50_ms'], 0)} | {fmt(e['p95_ms'], 0)} | {fmt(e['p99_ms'], 0)} "
            f"| {fmt(e['error_rate'] * 100 if e['error_rate'] is not None else None, 2)}% "
            f"| {fmt(e['accept_ratio'], 3)} | {fmt(e['scaling_efficiency'], 2)} "
            f"| {fmt(e.get('ddb_conditional_failures'), 0)} | {fmt(e.get('ddb_throttled_requests'), 0)} |"
        )
    path.write_text("\n".join(lines) + "\n")


def plot(out: Path, summary):
    try:
        import matplotlib

        matplotlib.use("Agg")
        import matplotlib.pyplot as plt
    except ImportError:
        print("matplotlib not installed; skipping charts")
        return

    by_workload = defaultdict(list)
    for entry in summary:
        by_workload[entry["workload"]].append(entry)
    labels = {"low": "Low contention (many auctions)", "high": "High contention (one hot auction)"}

    def chart(filename, ylabel, series_fn, title, ideal=False):
        fig, ax = plt.subplots(figsize=(6, 4))
        for workload, entries in sorted(by_workload.items()):
            entries = sorted(entries, key=lambda e: e["tasks"])
            xs = [e["tasks"] for e in entries]
            for suffix, values in series_fn(entries):
                ax.plot(xs, values, marker="o", label=f"{labels.get(workload, workload)}{suffix}")
        if ideal:
            ax.axhline(1.0, linestyle="--", linewidth=1, color="gray", label="Ideal linear scaling")
        ax.set_xlabel("API tasks")
        ax.set_ylabel(ylabel)
        ax.set_xticks(sorted({e["tasks"] for e in summary}))
        ax.set_title(title)
        ax.grid(alpha=0.3)
        ax.legend(fontsize=8)
        fig.tight_layout()
        fig.savefig(out / filename, dpi=150)
        plt.close(fig)

    chart("e2-throughput.png", "Bids per second (median)",
          lambda es: [("", [e["rps"] for e in es])], "E2 throughput vs. API tasks")
    chart("e2-latency.png", "Latency (ms)",
          lambda es: [(" p95", [e["p95_ms"] for e in es]), (" p99", [e["p99_ms"] for e in es])],
          "E2 tail latency vs. API tasks")
    chart("e2-scaling-efficiency.png", "T(n) / (n·T(1))",
          lambda es: [("", [e["scaling_efficiency"] for e in es])], "E2 scaling efficiency", ideal=True)


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    out = Path(sys.argv[1])
    with (out / "runs.csv").open() as handle:
        runs = list(csv.DictReader(handle))

    rows = [read_run(out, run) for run in runs]
    missing = [r["run_name"] for r in rows if r.get("missing")]
    if missing:
        print(f"warning: no Locust stats for {', '.join(missing)}")

    summary = aggregate(rows)
    write_csv(out / "runs-summary.csv", rows)
    write_csv(out / "e2-summary.csv", summary)
    write_markdown(out / "e2-summary.md", summary)
    plot(out, summary)
    print((out / "e2-summary.md").read_text())


if __name__ == "__main__":
    main()
