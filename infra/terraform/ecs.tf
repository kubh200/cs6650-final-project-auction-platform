# ECS Cluster

resource "aws_ecs_cluster" "main" {
  name = "${var.project_name}-cluster"
}

# API Task Definition

resource "aws_ecs_task_definition" "api" {
  count = var.api_image_tag != null ? 1 : 0

  family                   = "${var.project_name}-api"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = var.api_cpu
  memory                   = var.api_memory

  execution_role_arn = local.execution_role_arn
  task_role_arn      = local.api_task_role_arn

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "X86_64"
  }

  container_definitions = jsonencode([
    {
      name      = "api"
      image     = "${aws_ecr_repository.api.repository_url}:${var.api_image_tag}"
      essential = true

      stopTimeout = 30

      portMappings = [
        {
          containerPort = var.api_port
          hostPort      = var.api_port
          protocol      = "tcp"
        }
      ]

      environment = [
        {
          name  = "APP_ENV"
          value = var.environment
        },
        {
          name  = "PORT"
          value = tostring(var.api_port)
        },
        {
          name  = "LOG_LEVEL"
          value = "info"
        },
        {
          name  = "AWS_REGION"
          value = var.aws_region
        },
        {
          name  = "STORE_BACKEND"
          value = "dynamodb"
        },
        {
          name  = "AUCTIONS_TABLE"
          value = aws_dynamodb_table.auctions.name
        },
        {
          name  = "EVENT_BACKEND"
          value = "sqs"
        },
        {
          name  = "EVENTS_QUEUE_URL"
          value = aws_sqs_queue.events.url
        }
      ]

      logConfiguration = {
        logDriver = "awslogs"

        options = {
          awslogs-group         = aws_cloudwatch_log_group.api.name
          awslogs-region        = var.aws_region
          awslogs-stream-prefix = "api"
        }
      }
    }
  ])
}

# Worker Task Definition

resource "aws_ecs_task_definition" "worker" {
  count = var.worker_image_tag != null ? 1 : 0

  family                   = "${var.project_name}-worker"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = var.worker_cpu
  memory                   = var.worker_memory

  execution_role_arn = local.execution_role_arn
  task_role_arn      = local.worker_task_role_arn

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "X86_64"
  }

  container_definitions = jsonencode([
    {
      name      = "worker"
      image     = "${aws_ecr_repository.worker.repository_url}:${var.worker_image_tag}"
      essential = true

      stopTimeout = 60

      environment = [
        {
          name  = "APP_ENV"
          value = var.environment
        },
        {
          name  = "LOG_LEVEL"
          value = "info"
        },
        {
          name  = "AWS_REGION"
          value = var.aws_region
        },
        {
          name  = "AUCTIONS_TABLE"
          value = aws_dynamodb_table.auctions.name
        },
        {
          name  = "EVENTS_QUEUE_URL"
          value = aws_sqs_queue.events.url
        },
        {
          name  = "WORKER_CONCURRENCY"
          value = tostring(var.worker_concurrency)
        },
        {
          name  = "WORKER_BATCH_SIZE"
          value = "10"
        },
        {
          name  = "WORKER_WAIT_TIME_SECONDS"
          value = tostring(var.sqs_wait_time)
        },
        {
          name  = "WORKER_VISIBILITY_TIMEOUT_SECONDS"
          value = "0"
        },
        {
          name  = "WORKER_STATS_INTERVAL"
          value = "10s"
        },
        {
          name  = "WORKER_FAULT_SKIP_DELETE_RATE"
          value = tostring(var.worker_fault_skip_delete_rate)
        }
      ]

      logConfiguration = {
        logDriver = "awslogs"

        options = {
          awslogs-group         = aws_cloudwatch_log_group.worker.name
          awslogs-region        = var.aws_region
          awslogs-stream-prefix = "worker"
        }
      }
    }
  ])
}

# API ECS Service

resource "aws_ecs_service" "api" {
  count = var.api_image_tag != null ? 1 : 0

  name            = "${var.project_name}-api-service"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.api[0].arn
  desired_count   = var.api_desired_count

  launch_type      = "FARGATE"
  platform_version = "1.4.0"

  deployment_minimum_healthy_percent = 100
  deployment_maximum_percent         = 200

  health_check_grace_period_seconds = 30
  wait_for_steady_state             = true

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.ecs.id]
    assign_public_ip = true
  }

  load_balancer {
    target_group_arn = aws_lb_target_group.api.arn
    container_name   = "api"
    container_port   = var.api_port
  }

  depends_on = [
    aws_lb_listener.http,
    aws_route_table_association.public,
    aws_iam_role_policy_attachment.execution,
    aws_iam_role_policy.api
  ]
}

# Worker ECS Service

resource "aws_ecs_service" "worker" {
  count = var.worker_image_tag != null ? 1 : 0

  name            = "${var.project_name}-worker-service"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.worker[0].arn
  desired_count   = var.worker_desired_count

  launch_type      = "FARGATE"
  platform_version = "1.4.0"

  deployment_minimum_healthy_percent = 100
  deployment_maximum_percent         = 200

  wait_for_steady_state = true

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.worker.id]
    assign_public_ip = true
  }

  depends_on = [
    aws_route_table_association.public,
    aws_iam_role_policy_attachment.execution,
    aws_iam_role_policy.worker
  ]
}