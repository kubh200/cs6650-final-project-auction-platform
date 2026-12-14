# Project Management

This document records how the team moved from the initial auction-service
design to the deployed and evaluated system. The linked commits and documents
are the supporting evidence.

## 1. Initial design and work breakdown

The initial design separated the project into three components so they could be
developed independently:

1. A stateless HTTP API with interchangeable storage and event-publishing
   boundaries.
2. An asynchronous SQS worker that writes durable audit records.
3. Terraform-managed AWS infrastructure for running and observing both
   services.

The team agreed on the [API contract](../docs/api-contract.md),
[infrastructure contract](../docs/infra-contract.md), and
[integration checklist](../docs/integration-checklist.md) before integrating
the components.

| Owner | Primary responsibility | Main deliverables |
| --- | --- | --- |
| Ling Liu | API and correctness integration | HTTP API, DynamoDB conditional writes, SQS publisher, E1 checker/runner, E1b retry experiment, E5 recovery experiment, evidence reconciliation and final report |
| Alice Huang (Ruohui) | Worker and performance tooling | Idempotent SQS audit worker, local DynamoDB/SQS environment, Locust workload, and E2–E4 automation |
| Zijie Chen | Infrastructure and observability | Terraform for VPC, ALB, ECS, ECR, DynamoDB, SQS/DLQ and IAM; CloudWatch dashboard; deployment documentation and integration merges |

These were ownership areas rather than isolated modules. Integration required
shared agreement on environment variables, DynamoDB keys, SQS message fields,
container images, and experiment outputs.

## 2. From design to final system

| Stage | What changed | Evidence |
| --- | --- | --- |
| API and contracts | Implemented the auction endpoints, memory and DynamoDB stores, conditional bid/close transitions, SQS publication, integration check, and E1 correctness checker. | [`8d727cf`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/8d727cf) |
| Worker and load tooling | Added the audit worker, idempotent writes, local emulators, Locust workloads, and E2–E4 runners. | [`36375e6`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/36375e6) |
| AWS deployment | Added Terraform for the runtime environment, followed by monitoring and deployment instructions. | [`bc49e57`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/bc49e57), [`0d70a27`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/0d70a27), [`1ace973`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/1ace973) |
| Integration | Merged worker and infrastructure branches, aligned runtime configuration, deployed the API and worker, and ran the integration checklist. | [`d51695a`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/d51695a), [`3695fbc`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/3695fbc) |
| Evaluation | Automated task-failure recovery, ran E1–E5, and stored request histories, queue samples, ECS/ALB timelines, CloudWatch metrics, and reconciliation reports. | [`f3a8619`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/f3a8619), [`90ff053`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/90ff053) |
| Follow-up experiment | E1 showed correct but highly contended writes, so E1b compared no retry, immediate retry, and backoff with jitter. | [`34019a7`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/34019a7), [`5151862`](https://github.com/kubh200/cs6650-final-project-auction-platform/commit/5151862) |

The final system retained the initial API/worker/infrastructure split, but added
two elements that became necessary during integration: idempotent audit writes
for SQS redelivery and automated reconciliation across client responses, final
DynamoDB state, and audit records.

## 3. Problems and decisions

| Problem encountered | Decision | How we verified it |
| --- | --- | --- |
| Concurrent bids could overwrite newer state. | Use DynamoDB conditional `UpdateItem`; a losing request returns `409` rather than retrying inside the API. | E1 histories were reconciled against final state and audit records. |
| SQS can deliver the same event more than once. | Store audit records by event ID with a conditional write; route poison messages to a DLQ. | E4 injected duplicates and skipped deletes; 201 unique events produced exactly 201 audit records in every run. |
| API throughput and worker throughput are different bottlenecks. | Measure them separately: E2 varies API task count, while E3 varies worker concurrency and measures queue/audit freshness. | Locust results, SQS samples, durable audit counts, and CloudWatch metrics are stored with each run. |
| A healthy deployment could still lose capacity when one task stops. | Run two API replicas behind the ALB and automate a forced task-stop experiment. | E5 recorded ALB health, ECS replacement, request errors, and latency during recovery. |
| E1 preserved correctness but most clients lost the hot-item race. | Add E1b rather than changing server semantics; compare bounded client retry policies. | All retry histories passed reconciliation; amplification and latency were reported with success rate. |
