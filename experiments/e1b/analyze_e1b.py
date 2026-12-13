#!/usr/bin/env python3
"""Aggregate E1b runs and create a report-ready chart."""

import csv
import statistics
import sys
from pathlib import Path


def main() -> None:
    root = Path(sys.argv[1])
    with (root / "runs.csv").open(newline="", encoding="utf-8") as handle:
        rows = list(csv.DictReader(handle))
    policies = ["no-retry", "immediate", "backoff-jitter"]
    aggregate = []
    for policy in policies:
        group = [row for row in rows if row["policy"] == policy]
        if len(group) != 3:
            raise SystemExit(f"{policy}: expected 3 runs, found {len(group)}")
        aggregate.append({
            "policy": policy,
            "repetitions": len(group),
            "success_rate_mean": statistics.mean(float(row["success_rate"]) for row in group),
            "success_rate_min": min(float(row["success_rate"]) for row in group),
            "success_rate_max": max(float(row["success_rate"]) for row in group),
            "requests_per_success_mean": statistics.mean(float(row["requests_per_success"]) for row in group),
            "completion_p95_ms_mean": statistics.mean(float(row["completion_p95_ms"]) for row in group),
            "conflicts_mean": statistics.mean(float(row["conflicts"]) for row in group),
            "all_correct": all(row["correctness_passed"].lower() == "true" for row in group),
        })
    fields = list(aggregate[0])
    with (root / "e1b-summary.csv").open("w", newline="", encoding="utf-8") as handle:
        writer = csv.DictWriter(handle, fieldnames=fields); writer.writeheader(); writer.writerows(aggregate)
    lines = ["# E1b Retry Policy Under Bid Contention", "", "| Policy | Success rate | Requests/success | Completion p95 | Conflicts | Correct |", "|---|---:|---:|---:|---:|---:|"]
    for row in aggregate:
        lines.append(f"| {row['policy']} | {100*row['success_rate_mean']:.1f}% ({100*row['success_rate_min']:.1f}–{100*row['success_rate_max']:.1f}%) | {row['requests_per_success_mean']:.2f} | {row['completion_p95_ms_mean']:.1f} ms | {row['conflicts_mean']:.1f} | {row['all_correct']} |")
    (root / "e1b-summary.md").write_text("\n".join(lines) + "\n", encoding="utf-8")
    try:
        import matplotlib
        matplotlib.use("Agg")
        import matplotlib.pyplot as plt
    except ImportError:
        print("matplotlib not installed; skipping chart")
        print("\n".join(lines))
        return
    labels = [row["policy"].replace("backoff-", "backoff+\n") for row in aggregate]
    fig, axes = plt.subplots(1, 3, figsize=(11, 3.8))
    axes[0].bar(labels, [100*row["success_rate_mean"] for row in aggregate], color=["#7570b3", "#d95f02", "#1b9e77"])
    axes[0].set(title="Clients succeeding", ylabel="Percent")
    axes[1].bar(labels, [row["requests_per_success_mean"] for row in aggregate], color=["#7570b3", "#d95f02", "#1b9e77"])
    axes[1].set(title="Request amplification", ylabel="HTTP requests / success")
    axes[2].bar(labels, [row["completion_p95_ms_mean"] for row in aggregate], color=["#7570b3", "#d95f02", "#1b9e77"])
    axes[2].set(title="Client completion p95", ylabel="Milliseconds")
    fig.suptitle("E1b — Retry policy under 200-client contention (3 runs each)")
    fig.tight_layout(); fig.savefig(root / "e1b-retry-policy.png", dpi=180); plt.close(fig)
    print("\n".join(lines))


if __name__ == "__main__":
    main()
