# Terraform Infrastructure

This directory contains the AWS infrastructure implementation for the
Distributed Online Auction Platform.

The infrastructure has been successfully deployed and smoke-tested
on AWS Academy Learner Lab.

## Infrastructure

- VPC with two public subnets across two Availability Zones
- DynamoDB table
- SQS queue and DLQ
- ECR repositories
- ECS Fargate (2 API tasks and 1 worker task)
- Application Load Balancer
- IAM roles (LabRole by default)
- CloudWatch logs and dashboard

See [Infrastructure Contract](../../docs/infra-contract.md)
for application and infrastructure requirements.

## Prerequisites

- AWS CLI with valid AWS credentials
- Terraform
- Docker
- Go

Use the `integration` branch and verify your AWS credentials:

```bash
aws sts get-caller-identity
```

Use your own Learner Lab account and Terraform state.
Remove any local AWS endpoint overrides before deployment.
Restrict ALB inbound access in `networking.tf` to trusted test clients.

## 1. Build Docker Images

From the repository root:

```bash
docker build --platform linux/amd64 -t online-auction-api:local -f Dockerfile .
docker build --platform linux/amd64 -t online-auction-worker:local -f Dockerfile.worker .
```

## 2. Create Base Infrastructure

```bash
cd infra/terraform
terraform init
terraform validate
terraform plan
terraform apply
```

For a fresh deployment, both image tags must be null.

This creates the base infrastructure, including the ECR repositories.
ECS services are created later, after the images are pushed to ECR.

## 3. Push Images to ECR

Get the repository URLs:

```bash
terraform output -raw api_ecr_repository_url
terraform output -raw worker_ecr_repository_url
```

Log in to ECR:

```bash
aws ecr get-login-password --region us-west-2 | docker login --username AWS --password-stdin <registry>
```

For Windows users, run the login command in CMD if PowerShell fails.

Tag and push both images:

```bash
docker tag online-auction-api:local <api-ecr-url>:v1
docker tag online-auction-worker:local <worker-ecr-url>:v1

docker push <api-ecr-url>:v1
docker push <worker-ecr-url>:v1
```

Replace the placeholders with your Terraform outputs.
ECR tags are immutable, so use a new tag when updating an image.

## 4. Deploy ECS Services

Create `terraform.tfvars` in this directory:

```hcl
api_image_tag    = "v1"
worker_image_tag = "v1"

api_desired_count    = 2
worker_desired_count = 1

worker_concurrency            = 4
worker_fault_skip_delete_rate = 0

enable_cloudwatch_dashboard = true
```

Then run:

```bash
terraform plan
terraform apply
terraform output
```

Both ECS services should become active with a total of three running tasks.

## 5. Verify Deployment

Get the API endpoint:

```bash
terraform output -raw alb_url
```

Test the health endpoint:

```bash
curl <alb-url>/health
```

From the repository root, set `BASE_URL` to the ALB URL and run:

```bash
go run ./cmd/integration-check
```

Expected output:

```text
integration check passed
```

## 6. Experiment Configuration

| Experiment | Terraform Configuration |
| --- | --- |
| E2 - API Scaling | api_desired_count |
| E3 - Worker Concurrency | worker_concurrency |
| E4 - Fault Injection | worker_fault_skip_delete_rate |
| E5 - Failure Recovery | Stop one API ECS task |

CloudWatch dashboard: `online-auction-dashboard`

## 7. Cleanup

Save experiment results and logs before destroying resources.

From the Terraform directory:

```bash
terraform destroy
terraform state list
```

Verify that all project resources have been removed.

Destroying the infrastructure also removes ECR images and DynamoDB data.
Before redeployment, reset both image tags to null and repeat the
deployment process.

Do not commit AWS credentials, Terraform state, plan files,
or terraform.tfvars to GitHub.