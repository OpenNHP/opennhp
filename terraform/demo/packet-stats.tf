variable "packet_stats_bucket" {
  description = "Production aggregate upload bucket. Empty is valid only before bootstrap; stop the collector through its service, not by clearing this value."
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

# Creation is operator-only so the executor cannot choose an external trust.
import {
  for_each = var.packet_stats_bucket != "" ? toset(["writer"]) : toset([])
  to       = aws_iam_role.packet_stats[0]
  id       = "opennhp-packet-stats-writer"
}

resource "aws_iam_role" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  name  = "opennhp-packet-stats-writer"
  # The executor can manage this role but cannot broaden or remove its cap.
  permissions_boundary = "arn:aws:iam::${data.aws_caller_identity.packet_stats[0].account_id}:policy/opennhp-packet-stats-boundary"
  assume_role_policy   = file("${path.module}/bootstrap/packet-writer-trust.json")
  lifecycle {
    prevent_destroy = true
  }
}

# The organization guardrail reserves policy writes for operators.
import {
  for_each = var.packet_stats_bucket != "" ? toset(["writer"]) : toset([])
  to       = aws_iam_role_policy.packet_stats[0]
  id       = "opennhp-packet-stats-writer:opennhp-packet-stats-upload"
}

resource "aws_iam_role_policy" "packet_stats" {
  count  = var.packet_stats_bucket != "" ? 1 : 0
  name   = "opennhp-packet-stats-upload"
  role   = aws_iam_role.packet_stats[0].id
  policy = file("${path.module}/bootstrap/packet-writer-boundary.json")
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_iam_instance_profile" "packet_stats" {
  count = var.packet_stats_bucket != "" ? 1 : 0
  name  = "opennhp-packet-stats-writer"
  role  = aws_iam_role.packet_stats[0].name
  lifecycle {
    prevent_destroy = true
  }
}
