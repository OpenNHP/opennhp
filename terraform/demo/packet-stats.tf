variable "packet_stats_bucket" {
  description = "Aggregate-only upload bucket. Empty disables the live collector."
  type        = string
  default     = ""
  validation {
    condition     = var.packet_stats_bucket == "" || can(regex("^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$", var.packet_stats_bucket))
    error_message = "packet_stats_bucket must be an S3 bucket name."
  }
}

resource "aws_iam_role" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  name  = "opennhp-packet-stats-writer"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Principal = { Service = "ec2.amazonaws.com" }, Action = "sts:AssumeRole" }]
  })
}

resource "aws_iam_role_policy" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  role  = aws_iam_role.packet_stats[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow", Action = ["s3:PutObject"],
      Resource = "arn:aws:s3:::${var.packet_stats_bucket}/packet-input/opennhp/*"
    }]
  })
}

resource "aws_iam_instance_profile" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  name  = "opennhp-packet-stats-writer"
  role  = aws_iam_role.packet_stats[0].name
}
