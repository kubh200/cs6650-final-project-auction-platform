data "aws_iam_role" "lab" {
  count = var.use_lab_role ? 1 : 0
  name  = var.lab_role_name
}

resource "aws_iam_role" "ecs" {
  for_each = var.use_lab_role ? toset([]) : toset([
    "execution",
    "api",
    "worker"
  ])

  name = "${var.project_name}-${each.key}-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Principal = {
          Service = "ecs-tasks.amazonaws.com"
        }
        Action = "sts:AssumeRole"
      }
    ]
  })
}

resource "aws_iam_role_policy_attachment" "execution" {
  count = var.use_lab_role ? 0 : 1

  role       = aws_iam_role.ecs["execution"].name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}

resource "aws_iam_role_policy" "api" {
  count = var.use_lab_role ? 0 : 1

  name = "${var.project_name}-api-policy"
  role = aws_iam_role.ecs["api"].name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "dynamodb:GetItem",
          "dynamodb:PutItem",
          "dynamodb:UpdateItem"
        ]
        Resource = aws_dynamodb_table.auctions.arn
      },
      {
        Effect = "Allow"
        Action = [
          "sqs:SendMessage"
        ]
        Resource = aws_sqs_queue.events.arn
      }
    ]
  })
}

resource "aws_iam_role_policy" "worker" {
  count = var.use_lab_role ? 0 : 1

  name = "${var.project_name}-worker-policy"
  role = aws_iam_role.ecs["worker"].name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "dynamodb:PutItem"
        ]
        Resource = aws_dynamodb_table.auctions.arn
      },
      {
        Effect = "Allow"
        Action = [
          "sqs:ReceiveMessage",
          "sqs:DeleteMessage",
          "sqs:ChangeMessageVisibility",
          "sqs:GetQueueAttributes"
        ]
        Resource = aws_sqs_queue.events.arn
      }
    ]
  })
}

locals {
  execution_role_arn = var.use_lab_role ? data.aws_iam_role.lab[0].arn : aws_iam_role.ecs["execution"].arn

  api_task_role_arn = var.use_lab_role ? data.aws_iam_role.lab[0].arn : aws_iam_role.ecs["api"].arn

  worker_task_role_arn = var.use_lab_role ? data.aws_iam_role.lab[0].arn : aws_iam_role.ecs["worker"].arn
}