# E1b Retry Policy Under Bid Contention

| Policy | Success rate | Requests/success | Completion p95 | Conflicts | Correct |
|---|---:|---:|---:|---:|---:|
| no-retry | 0.5% (0.5–0.5%) | 200.00 | 707.9 ms | 199.0 | True |
| immediate | 10.2% (8.5–12.0%) | 87.83 | 5097.8 ms | 955.0 | True |
| backoff-jitter | 13.5% (9.5–21.5%) | 74.62 | 5409.7 ms | 942.7 | True |
