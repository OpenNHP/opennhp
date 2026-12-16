# One isolated boot at a time. The workflow checks both creation and removal
# against a reviewed plan. Never attach a demo service group or an EIP here.
variable "rehearsal" {
  type    = string
  default = "none"
  validation {
    condition     = contains(["none", "server", "ac", "keep-server", "keep-ac", "keep-group-server", "keep-group-ac", "remove-server", "remove-ac"], var.rehearsal)
    error_message = "Select one rehearsal role or its cleanup operation."
  }
}

locals {
  rehearsal_role = trimprefix(trimprefix(var.rehearsal, "keep-"), "group-")
}

resource "aws_security_group" "rehearsal" {
  for_each    = toset(contains(["server", "ac"], local.rehearsal_role) ? [local.rehearsal_role] : [])
  name_prefix = "opennhp-rehearsal-${each.key}-"
  vpc_id      = aws_vpc.demo.id
  ingress     = []

  # AL2023 package downloads. No service traffic or inbound SSH by default.
  egress {
    protocol    = "tcp"
    from_port   = 443
    to_port     = 443
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_instance" "rehearsal" {
  for_each                    = { for role, sg in aws_security_group.rehearsal : role => sg if !startswith(var.rehearsal, "keep-group-") }
  ami                         = data.aws_ami.amazon_linux_2023.id
  instance_type               = var.instance_type
  subnet_id                   = aws_subnet.public.id
  associate_public_ip_address = true
  vpc_security_group_ids      = [aws_security_group.rehearsal[each.key].id]
  key_name                    = aws_key_pair.deploy.key_name
  tags                        = { Name = "opennhp-rehearsal-${each.key}" }

  user_data = templatefile("${path.module}/userdata/${each.key}.sh", {
    kernel_preparation_base64 = filebase64("${path.module}/../../scripts/prepare-kernel-containment.sh")
    kernel_mitigation_base64  = filebase64("${path.module}/../../scripts/mitigate-cve-2026-98432.sh")
    deploy_path               = "/home/ec2-user/nhp-${each.key}"
    nhp_listen_port           = var.nhp_listen_port
  })

  metadata_options {
    http_tokens = "required"
  }

  root_block_device {
    encrypted             = true
    volume_size           = 20
    volume_type           = "gp3"
    delete_on_termination = true
  }
}
