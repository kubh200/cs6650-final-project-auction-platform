# Terraform Integration Point

Infrastructure ownership lives here. The initial API baseline intentionally
does not create AWS resources before the infrastructure owner agrees on state
management, naming, and account/region.

The first Terraform milestone should provision only:

1. DynamoDB table
2. SQS queue and DLQ
3. ECR repositories
4. ECS cluster, API task/service, and worker task/service
5. ALB, target group, listener, and security groups
6. least-privilege IAM roles
7. CloudWatch log groups

Use `docs/infra-contract.md` for container settings, table schema, IAM actions,
and required outputs. Autoscaling, dashboards, custom DNS, and CI/CD are later
milestones.
