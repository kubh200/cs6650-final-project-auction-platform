# E1b Retry Policy Under Bid Contention

E1b measures the benefit and cost of client retry behavior when 200 clients
race to advance one auction. It compares no retry, immediate retry, and
exponential backoff with full jitter. Every policy is repeated three times.

All clients submit amount `1` on their first attempt. After a `409 bid_too_low`,
retrying clients read the strongly consistent current auction state and bid
`current_price + min_increment`. Immediate retry does so without a client-side
delay. Full jitter waits uniformly in `[0, min(10ms * 2^(attempt-2), 200ms)]`.
Each client stops after its first success or five attempts.

## Run the complete matrix

```bash
BASE_URL=http://<alb-dns> \
AUCTIONS_TABLE=Auctions \
AWS_REGION=us-west-2 \
./experiments/e1b/run_e1b.sh
```

The script runs all nine trials, performs final-state/audit reconciliation,
and creates raw attempt logs, compact summaries, and a comparison chart under
`results/e1b/<timestamp>/`.

Primary metrics are successful-client rate, bid attempts and total HTTP
requests per successful client, conditional conflicts, and client completion
p95. Correctness must pass for every trial. Request amplification includes bid
attempts plus retry reads.

This experiment evaluates one hot auction and a bounded five-attempt policy;
it does not claim that every auction should distribute wins equally. It also
does not measure long-duration retry traffic or geographically different
client latencies.
