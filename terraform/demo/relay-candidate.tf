variable "stage_relay_candidate" {
  description = "Create a separate Relay for the reviewed migration."
  type        = bool
  default     = false
}

resource "aws_security_group" "relay_candidate" {
  count       = var.stage_relay_candidate ? 1 : 0
  name_prefix = "opennhp-demo-relay-candidate-"
  description = "Staged Relay SSH through the current Relay"
  vpc_id      = aws_vpc.demo.id

  ingress {
    description     = "SSH from the current Relay security group"
    from_port       = 22
    to_port         = 22
    protocol        = "tcp"
    security_groups = [aws_security_group.relay.id]
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_instance" "relay_candidate" {
  count                       = var.stage_relay_candidate ? 1 : 0
  ami                         = data.aws_ami.amazon_linux_2023.id
  instance_type               = var.instance_type
  subnet_id                   = aws_subnet.public.id
  associate_public_ip_address = true
  vpc_security_group_ids      = [aws_security_group.relay_candidate[0].id]
  key_name                    = aws_key_pair.deploy.key_name

  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }

  user_data = templatefile("${path.module}/userdata/relay.sh", {
    kernel_preparation_base64 = filebase64("${path.module}/../../scripts/prepare-kernel-containment.sh")
    kernel_mitigation_base64  = filebase64("${path.module}/../../scripts/mitigate-cve-2026-98432.sh")
    deploy_path               = "/home/ec2-user/nhp-relay"
  })

  root_block_device {
    volume_size = 20
    volume_type = "gp3"
    encrypted   = true
  }

  tags = { Name = "opennhp-demo-relay-candidate" }

  lifecycle {
    ignore_changes  = [user_data, ami]
    prevent_destroy = true
  }
}
