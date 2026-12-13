# Experiments evidence (E1–E5)

This folder is the submission-facing index for experiment code, results, charts, and the five-page report. All formal experiments ran on AWS `us-west-2` on 2026-12-13 using deployed image commit `1ace9738b8dc`. Each configuration used three independent repetitions.

## Results at a glance

| Experiment | Formal runs | Primary result |
|---|---:|---|
| E1 correctness | 12 | 12/12 checker passes; final state, successful responses, and audit records reconciled |
| E1b retry policy | 9 | backoff+jitter averaged 13.5% client success and 74.62 requests/success; all 9 correctness checks passed |
| E2 API scaling | 18 | 1→4 tasks: high 151.5→661.4 RPS, low 70.1→345.3 RPS; 0 configs with unexpected errors; 0 DDB throttles |
| E3 worker capacity | 6 | concurrency 1→8 reduced mean p95 audit freshness 20.9s→0.58s |
| E4 idempotency/DLQ | 3 | every run: 201 unique = 201 audits despite 150 duplicates; 5/5 poison messages reached DLQ |
| E5 task recovery | 3 | full recovery 48.7–50.4s; 0 HTTP 5xx/service errors; at least one healthy target throughout |

## Where to find each graded artifact

- Report: [experiment-report.pdf](experiment-report.pdf) (5 pages)
- Compact machine-readable summaries: `summaries/e1.csv` through `summaries/e5.csv`
- Charts: `charts/`
- Per-run raw evidence: `raw/e1/`, `raw/e1b/`, and `raw/e2/` through `raw/e5/`
- Experiment automation: `cmd/e1-runner`, `cmd/correctness-check`, `experiments/e2`, `cmd/e3-runner`, `cmd/e4-runner`, and `cmd/e5-runner`

## Reproduction and log policy

Run each experiment using the repository documentation/Make targets, then execute:

```bash
python3 experiments/analyze_all.py
```

The raw directory contains request/operation logs, runner configuration, correctness reports, queue samples, ECS/ALB timelines, and CloudWatch exports. Terraform state, credentials, and local `terraform.tfvars` are deliberately excluded.

## Limitations

Results represent one AWS region/account, one load-generator host, short trials, and three repetitions. E1 is an evidence-based history checker rather than a formal proof. E1b's backoff+jitter result varied from 9.5% to 21.5% success, so it is evidence of a promising tradeoff rather than statistical proof of superiority. E5 covers a single ECS task loss, not AZ or regional failure; five client-generated `context canceled` rows at workload shutdown are classified separately from service errors. SQS counters are approximate, so E3 uses both queue depth and durable audit completion.
