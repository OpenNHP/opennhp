# --- Elastic IPs ---
resource "aws_eip" "server" {
  domain = "vpc"
  tags   = { Name = "opennhp-demo-server-eip" }
}

resource "aws_eip" "ac" {
  domain = "vpc"
  tags   = { Name = "opennhp-demo-ac-eip" }
}

resource "aws_eip" "relay" {
  domain = "vpc"
  tags   = { Name = "opennhp-demo-relay-eip" }
}

# --- EC2 Instances ---

# nhp-server (server.opennhp.org). NHP UDP only; the HTTP demo login
# page and its demologin.opennhp.org alias have been retired.
resource "aws_instance" "server" {
  ami                    = data.aws_ami.amazon_linux_2023.id
  instance_type          = var.instance_type
  subnet_id              = aws_subnet.public.id
  vpc_security_group_ids = [aws_security_group.server.id]
  key_name               = aws_key_pair.deploy.key_name

  # Same reasoning as the AC below, and for the same reason it is needed here
  # now: the XDP ingress filter's unit settings (AmbientCapabilities=, the
  # bpffs ExecStartPre) were added to userdata/server.sh, and without
  # ignore_changes the AWS provider would apply that edit in place on the next
  # apply - which stops and starts this instance. The reboot would buy nothing
  # (cloud-init runs userdata once per instance, so the new settings would not
  # be applied by it anyway; the deploy-server drop-in is what installs them on
  # a running host) and would cost an unplanned nhp-server outage, taking the
  # whole demo down with it.
  user_data = templatefile("${path.module}/userdata/server.sh", {
    kernel_preparation_base64 = filebase64("${path.module}/../../scripts/prepare-kernel-containment.sh")
    kernel_mitigation_base64  = filebase64("${path.module}/../../scripts/mitigate-cve-2026-98432.sh")
    deploy_path               = "/home/ec2-user/nhp-server"
    nhp_listen_port           = var.nhp_listen_port
  })

  root_block_device {
    volume_size = 20
    volume_type = "gp3"
  }

  tags = { Name = "opennhp-demo-server" }

  lifecycle {
    # See the user_data comment above. To roll a userdata change onto this
    # host deliberately, replace the instance (taint / -replace) rather than
    # removing this - and be ready to re-associate the EIP, re-deploy, and
    # re-check that the XDP whitelist admits the new host's SSH source before
    # the filter attaches.
    # ami is ignored too: a later reviewed pin must not replace this host
    # during an unrelated apply. Changing the AMI is
    # an explicit act: `terraform apply -replace=aws_instance.<name>`, one host
    # at a time. Replace the relay first only after pinning var.relay_private_ip
    # (or confirming the server's XDP whitelist covers the new address), then
    # touch the server; re-run deploy-demo-v2 afterwards.
    ignore_changes = [user_data, ami]
  }
}

resource "aws_eip_association" "server" {
  instance_id   = aws_instance.server.id
  allocation_id = aws_eip.server.id
}

# nhp-ac (ac.opennhp.org; legacy: acdemo.opennhp.org)
resource "aws_instance" "ac" {
  ami                    = data.aws_ami.amazon_linux_2023.id
  instance_type          = var.instance_type
  subnet_id              = aws_subnet.public.id
  vpc_security_group_ids = [aws_security_group.ac.id]
  key_name               = aws_key_pair.deploy.key_name

  # This is a long-lived pet holding an EIP association, a Let's Encrypt
  # account and the deployed AC state, so userdata edits must not disturb it.
  # Two separate settings are needed for that, and only one of them is a
  # default:
  #   - user_data_replace_on_change stays at its default (false), so an edit
  #     never destroys and recreates the instance.
  #   - ignore_changes = [user_data] below is what keeps a *running* host
  #     untouched. Without it the AWS provider still applies the change in
  #     place, and an in-place user_data update stops and starts the instance
  #     (the userdata itself does not re-run - cloud-init executes it once per
  #     instance - so the reboot buys nothing and costs an AC outage).
  # The consequence of both is that edits to userdata/ac.sh only reach *new*
  # instances - anything a running host needs (the >= 6.6 kernel for
  # eBPF/TCX, the unit's capability set) is applied by the deploy-ac job in
  # .github/workflows/deploy-demo-v2.yml instead.
  user_data = templatefile("${path.module}/userdata/ac.sh", {
    kernel_preparation_base64 = filebase64("${path.module}/../../scripts/prepare-kernel-containment.sh")
    kernel_mitigation_base64  = filebase64("${path.module}/../../scripts/mitigate-cve-2026-98432.sh")
    deploy_path               = "/home/ec2-user/nhp-ac"
  })

  root_block_device {
    volume_size = 20
    volume_type = "gp3"
  }

  tags = { Name = "opennhp-demo-ac" }

  lifecycle {
    # See the user_data comment above. To roll a userdata change onto this
    # host deliberately, replace the instance (taint / -replace) rather than
    # removing this - and be ready to re-associate the EIP and re-deploy.
    # ami is ignored too: a later reviewed pin must not replace this host
    # during an unrelated apply. Changing the AMI is
    # an explicit act: `terraform apply -replace=aws_instance.<name>`, one host
    # at a time. Replace the relay first only after pinning var.relay_private_ip
    # (or confirming the server's XDP whitelist covers the new address), then
    # touch the server; re-run deploy-demo-v2 afterwards.
    ignore_changes = [user_data, ami]
  }
}

resource "aws_eip_association" "ac" {
  instance_id   = aws_instance.ac.id
  allocation_id = aws_eip.ac.id
}

# nhp-relay (relay.opennhp.org + agent.opennhp.org)
resource "aws_instance" "relay" {
  iam_instance_profile   = var.packet_stats_bucket != "" ? aws_iam_instance_profile.packet_stats[0].name : null
  ami                    = data.aws_ami.amazon_linux_2023.id
  instance_type          = var.instance_type
  subnet_id              = aws_subnet.public.id
  vpc_security_group_ids = [aws_security_group.relay.id]
  key_name               = aws_key_pair.deploy.key_name

  # Unpinned by default (null = let AWS choose), which is what makes the
  # nhp-server XDP whitelist carry the whole public subnet: a replacement of
  # this instance would otherwise come back on an address the server does not
  # admit, and the deploy that would fix it reaches the server through this
  # host. Set var.relay_private_ip to the address this instance already has and
  # the deploy narrows the whitelist to the two relay addresses instead. See
  # the variable's comment in variables.tf — a *different* address here forces
  # a replacement.
  private_ip = var.relay_private_ip != "" ? var.relay_private_ip : null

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
  }

  tags = { Name = "opennhp-demo-relay" }

  lifecycle {
    # ami is ignored too: a later reviewed pin must not replace this host
    # during an unrelated apply. Changing the AMI is
    # an explicit act: `terraform apply -replace=aws_instance.<name>`, one host
    # at a time. Replace the relay first only after pinning var.relay_private_ip
    # (or confirming the server's XDP whitelist covers the new address), then
    # touch the server; re-run deploy-demo-v2 afterwards.
    # User-data changes must not power-cycle the SSH jump host. Existing hosts
    # receive persistent configuration through deploy-demo-v2, as server/AC do.
    ignore_changes = [user_data, ami]
  }
}

resource "aws_eip_association" "relay" {
  instance_id   = aws_instance.relay.id
  allocation_id = aws_eip.relay.id
}

