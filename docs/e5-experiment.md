# E5 Automated Task-Failure and Recovery Experiment

E5 tests whether two stateless API tasks behind the ALB remain available when
one task is stopped, and measures how quickly ECS restores full capacity.

The runner creates low-contention auctions, generates a fixed-rate GET workload,
stops one running API task, samples ECS and ALB health once per second, waits for
a different replacement task and three consecutive fully healthy samples, and
continues the load after recovery.

```bash
export BASE_URL=$(terraform -chdir=infra/terraform output -raw alb_url)
export TARGET_GROUP_ARN=$(terraform -chdir=infra/terraform output -raw api_target_group_arn)
export ALB_ARN=$(terraform -chdir=infra/terraform output -raw alb_arn)
export CLUSTER=$(terraform -chdir=infra/terraform output -raw ecs_cluster_name)
export API_SERVICE=$(terraform -chdir=infra/terraform output -raw api_service_name)

make e5 BASE_URL=$BASE_URL TARGET_GROUP_ARN=$TARGET_GROUP_ARN ALB_ARN=$ALB_ARN LABEL=rep-1
```

Run at least three repetitions with the same `-rps`, warmup, and recovery
settings. Each run writes:

```text
results/e5/<run-id>-<label>/
├── requests.csv
├── timeline.csv
├── summary.json
└── cloudwatch.json
```

Report minimum healthy targets, replacement-seen time, full-recovery time,
request/network error counts, and before/during/after p95 and p99 latency.

The command intentionally calls `ecs:StopTask`. Confirm the AWS account,
cluster, and service before running it. It refuses to begin unless at least two
API tasks are running and every target is healthy.
