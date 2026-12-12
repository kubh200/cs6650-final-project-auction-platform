# Teardown Runbook

Run this after experiments and demos so AWS resources do not continue charging.
Do not destroy a shared environment until the team confirms that experiment
artifacts and evidence have been saved.

## 1. Preserve evidence

- export Locust CSVs and correctness-checker output
- save required CloudWatch screenshots or metric exports
- record the deployed Git SHA and Terraform outputs
- verify that no report depends on live-only data

Do not copy Terraform state, secrets, or credentials into the evidence folder.

## 2. Confirm target account and state

```bash
aws sts get-caller-identity
cd infra/terraform
terraform init
terraform state list
```

Stop if the account, region, backend, or listed resources are not the intended
course environment.

## 3. Review the destroy plan

```bash
terraform plan -destroy -out=destroy.tfplan
```

Have a second teammate verify the target account and resource list. Then run:

```bash
terraform apply destroy.tfplan
```

## 4. Verify cleanup

Check that the following project resources are gone:

- ALB, listeners, and target groups
- ECS API and worker services, tasks, and cluster
- DynamoDB table
- SQS queue and DLQ
- project CloudWatch log groups and alarms
- project security groups and IAM roles/policies
- any NAT Gateway created specifically for the project

ECR images and Terraform state storage may be intentionally retained. Their
retention policy must be explicit in Terraform or the team README. Empty and
remove them separately only after confirming they are not needed for grading.

## 5. Record completion

Add the cleanup time, operator, AWS account suffix, region, and verification
result to the team's experiment notes. If `terraform destroy` is incomplete,
record every remaining resource and owner rather than assuming cleanup worked.
