variable "packet_stats_bucket" {
  description = "Aggregate-only upload bucket. Empty disables the live collector."
  type        = string
  default     = ""
  validation {
    condition     = var.packet_stats_bucket == "" || var.packet_stats_bucket == "layerv-stats-production"
    error_message = "packet_stats_bucket must be empty or layerv-stats-production to match bootstrap/packet-writer-boundary.json."
  }
}

data "aws_caller_identity" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
}

resource "aws_iam_role" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  name  = "opennhp-packet-stats-writer"
  # The executor can manage this role but cannot broaden or remove its cap.
  permissions_boundary = "arn:aws:iam::${data.aws_caller_identity.packet_stats[0].account_id}:policy/opennhp-packet-stats-boundary"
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
