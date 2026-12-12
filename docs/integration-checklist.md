# Integration and Correctness Checklist

Record the date, Git commit, container image tag, Terraform workspace/state,
and tester for every deployed run. Keep raw Locust CSVs and CloudWatch evidence
under a dated experiment directory or the team's shared evidence folder.

## Before deployment

- [ ] `go test ./...` passes.
- [ ] Docker image builds and runs as a non-root user.
- [ ] `GET /health` returns `200` from the container.
- [ ] No credentials, `.env`, Terraform state, or private keys are tracked.
- [ ] Terraform plan has been reviewed by a second teammate.
- [ ] API and Terraform agree on port, environment variables, table keys, and
      queue URL.

## Smoke test after deployment

- [ ] `make integration BASE_URL=http://<alb-dns-name>` passes.
- [ ] ALB reports at least two healthy API targets.
- [ ] Create an auction returns `201`.
- [ ] Strongly consistent GET returns the created auction.
- [ ] A bid below `next_minimum_bid_cents` returns `409`.
- [ ] A valid bid returns `200` and advances price, winner, next minimum, and
      version.
- [ ] Closing twice returns the same final state.
- [ ] A bid after close returns `409`.
- [ ] A successful mutation produces one audit record after SQS processing.
- [ ] Replaying the same event does not create another audit record.

## Contention correctness

- [ ] Run at least 50, 200, and 500 concurrent clients against one auction.
- [ ] Final price equals the maximum accepted bid.
- [ ] Accepted prices strictly increase when ordered by committed version.
- [ ] Final winner matches the final accepted bid.
- [ ] No bid is accepted after the committed close operation.
- [ ] Audit record count equals unique accepted events after the queue drains.
- [ ] Repeat each experiment at least three times and report median and range.

## Scaling and failure evidence

- [ ] Run the same workload with 1, 2, and 4 API tasks.
- [ ] Capture RPS, p50, p95, p99, and error rate.
- [ ] Capture DynamoDB conditional failures and throttles.
- [ ] Compare at least two worker concurrency settings.
- [ ] Record queue depth, oldest-message age, and drain time.
- [ ] During steady load, stop one API task and record 5xx duration, ALB health,
      replacement time, and recovery latency.

## Sign-off

- [ ] Ling: API responses and final DynamoDB state are correct.
- [ ] Zijie: infrastructure, IAM, monitoring, and teardown are reproducible.
- [ ] Ruohui: events, load generation, and experiment data reconcile.
- [ ] Another teammate followed both runbooks without undocumented steps.
