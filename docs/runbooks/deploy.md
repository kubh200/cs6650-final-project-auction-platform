# Deployment Runbook

This is the operator sequence for the planned Terraform/ECS implementation.
Commands that depend on unfinished Terraform are documented now so the team can
keep one repeatable workflow as resources are added.

## Preconditions

- AWS CLI authenticated to the intended course account
- Docker running
- Terraform installed
- AWS region and account confirmed
- no teammate currently running `terraform apply`
- application tests passing on the exact commit to deploy

Verify identity before changing AWS resources:

```bash
aws sts get-caller-identity
```

## 1. Review infrastructure changes

```bash
cd infra/terraform
terraform fmt -check
terraform init
terraform validate
terraform plan -out=auction.tfplan
```

Have a teammate review the plan. Do not commit `auction.tfplan` or state files.

## 2. Create base resources

Apply the reviewed plan:

```bash
terraform apply auction.tfplan
```

Record the outputs and verify that ECR, DynamoDB, SQS/DLQ, ECS, ALB, IAM, and
CloudWatch resources are in the expected region.

## 3. Build and publish images

Use an immutable tag such as the Git commit SHA, not only `latest`.

```bash
git rev-parse --short=12 HEAD
terraform output -raw api_ecr_repository_url
aws ecr get-login-password --region us-west-2 | docker login --username AWS --password-stdin <account>.dkr.ecr.us-west-2.amazonaws.com
docker build -t auction-api:<git-sha> .
docker tag auction-api:<git-sha> <api-ecr-url>:<git-sha>
docker push <api-ecr-url>:<git-sha>
```

Build and push the worker image in the same way after it exists.

## 4. Deploy ECS task definitions

Set the image tags through Terraform variables, review the new plan, and apply.
Wait for service stability:

```bash
aws ecs wait services-stable \
  --cluster <cluster-name> \
  --services <api-service-name> <worker-service-name>
```

## 5. Verify

```bash
curl "http://$(terraform output -raw alb_dns_name)/health"
```

Complete every smoke-test item in `docs/integration-checklist.md`. If a task
does not become healthy, inspect ECS stopped-task reason, CloudWatch logs,
security groups, target group health, task role, and environment variables in
that order.

## Rollback

Re-deploy the last known-good immutable image tag. Avoid editing running tasks
manually because Terraform must remain the source of truth. If the deployment
created unsafe or unexpectedly expensive resources, follow the teardown
runbook instead.
