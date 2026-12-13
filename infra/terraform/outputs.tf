output "vpc_id" {
  description = "ID of the auction VPC"
  value       = aws_vpc.main.id
}

output "public_subnet_ids" {
  description = "IDs of the public subnets"
  value       = aws_subnet.public[*].id
}

output "alb_security_group_id" {
  description = "ALB security group ID"
  value       = aws_security_group.alb.id
}

output "ecs_security_group_id" {
  description = "ECS security group ID"
  value       = aws_security_group.ecs.id
}

output "worker_security_group_id" {
  description = "Worker security group ID"
  value       = aws_security_group.worker.id
}

output "auctions_table_name" {
  description = "Name of the DynamoDB auctions table"
  value       = aws_dynamodb_table.auctions.name
}

output "dynamodb_table_arn" {
  description = "ARN of the DynamoDB auctions table"
  value       = aws_dynamodb_table.auctions.arn
}

output "events_queue_url" {
  description = "URL of the auction events queue"
  value       = aws_sqs_queue.events.url
}

output "events_queue_arn" {
  description = "ARN of the auction events queue"
  value       = aws_sqs_queue.events.arn
}

output "events_dlq_url" {
  description = "URL of the dead letter queue"
  value       = aws_sqs_queue.dlq.url
}

output "events_dlq_arn" {
  description = "ARN of the dead letter queue"
  value       = aws_sqs_queue.dlq.arn
}

output "api_ecr_repository_url" {
  description = "ECR repository URL for the auction API"
  value       = aws_ecr_repository.api.repository_url
}

output "worker_ecr_repository_url" {
  description = "ECR repository URL for the SQS worker"
  value       = aws_ecr_repository.worker.repository_url
}

output "alb_dns_name" {
  description = "DNS name of the Application Load Balancer"
  value       = aws_lb.main.dns_name
}

output "alb_url" {
  description = "Public URL of the auction API"
  value       = "http://${aws_lb.main.dns_name}"
}

output "alb_arn" {
  description = "ARN of the Application Load Balancer"
  value       = aws_lb.main.arn
}

output "api_target_group_arn" {
  description = "ARN of the API target group"
  value       = aws_lb_target_group.api.arn
}

output "ecs_cluster_name" {
  description = "Name of the ECS cluster"
  value       = aws_ecs_cluster.main.name
}

output "api_service_name" {
  description = "Name of the API ECS service"
  value       = one(aws_ecs_service.api[*].name)
}

output "worker_service_name" {
  description = "Name of the worker ECS service"
  value       = one(aws_ecs_service.worker[*].name)
}

output "api_task_definition_arn" {
  description = "ARN of the API task definition"
  value       = one(aws_ecs_task_definition.api[*].arn)
}

output "worker_task_definition_arn" {
  description = "ARN of the worker task definition"
  value       = one(aws_ecs_task_definition.worker[*].arn)
}

output "cloudwatch_dashboard_name" {
  description = "Name of the CloudWatch monitoring dashboard"
  value       = one(aws_cloudwatch_dashboard.main[*].dashboard_name)
}