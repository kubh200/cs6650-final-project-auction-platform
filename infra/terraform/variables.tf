variable "aws_region" {
  description = "AWS region for deployment"
  type        = string
  default     = "us-west-2"
}

variable "project_name" {
  description = "Name of the auction project"
  type        = string
  default     = "online-auction"
}

variable "environment" {
  description = "Deployment environment"
  type        = string
  default     = "dev"
}

variable "vpc_cidr" {
  description = "CIDR block for the VPC"
  type        = string
  default     = "10.0.0.0/16"
}

variable "public_subnet_cidrs" {
  description = "CIDR blocks for public subnets"
  type        = list(string)
  default     = ["10.0.1.0/24", "10.0.2.0/24"]
}

variable "api_port" {
  description = "Port exposed by the auction API"
  type        = number
  default     = 8080
}

# DynamoDB configuration

variable "dynamodb_table_name" {
  description = "Name of the DynamoDB auctions table"
  type        = string
  default     = "Auctions"
}

# SQS configuration

variable "sqs_visibility_timeout" {
  description = "SQS message visibility timeout in seconds"
  type        = number
  default     = 30
}

variable "sqs_max_receive_count" {
  description = "Maximum message deliveries before moving to DLQ"
  type        = number
  default     = 5
}

variable "sqs_wait_time" {
  description = "SQS long polling wait time in seconds"
  type        = number
  default     = 20
}

# IAM configuration

variable "use_lab_role" {
  description = "Use the existing AWS Academy Learner Lab IAM role"
  type        = bool
  default     = true
}

variable "lab_role_name" {
  description = "Name of the existing Learner Lab IAM role"
  type        = string
  default     = "LabRole"
}

# ECS image configuration

variable "api_image_tag" {
  description = "Docker image tag for the auction API"
  type        = string
  default     = null
}

variable "worker_image_tag" {
  description = "Docker image tag for the SQS worker"
  type        = string
  default     = null
}

# API ECS configuration

variable "api_cpu" {
  description = "CPU units allocated to each API task"
  type        = number
  default     = 256
}

variable "api_memory" {
  description = "Memory allocated to each API task in MiB"
  type        = number
  default     = 512
}

variable "api_desired_count" {
  description = "Desired number of API ECS tasks"
  type        = number
  default     = 2
}

# Worker ECS configuration

variable "worker_cpu" {
  description = "CPU units allocated to each worker task"
  type        = number
  default     = 256
}

variable "worker_memory" {
  description = "Memory allocated to each worker task in MiB"
  type        = number
  default     = 512
}

variable "worker_desired_count" {
  description = "Desired number of worker ECS tasks"
  type        = number
  default     = 1
}

# Worker experiment configuration

variable "worker_concurrency" {
  description = "Number of concurrent SQS consumers per worker"
  type        = number
  default     = 4

  validation {
    condition = (
      var.worker_concurrency >= 1 &&
      var.worker_concurrency <= 256 &&
      floor(var.worker_concurrency) == var.worker_concurrency
    )
    error_message = "Worker concurrency must be an integer between 1 and 256."
  }
}

variable "worker_fault_skip_delete_rate" {
  description = "Probability of skipping message deletion for E4 experiment"
  type        = number
  default     = 0

  validation {
    condition = (
      var.worker_fault_skip_delete_rate >= 0 &&
      var.worker_fault_skip_delete_rate <= 1
    )
    error_message = "Fault skip delete rate must be between 0 and 1."
  }
}

variable "enable_cloudwatch_dashboard" {
  description = "Enable the CloudWatch monitoring dashboard"
  type        = bool
  default     = false
}