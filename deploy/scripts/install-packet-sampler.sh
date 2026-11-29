#!/bin/bash
set -euo pipefail

# The application deploy supplies the sampler; bootstrap installs the same dependency.
if ! command -v bpftool >/dev/null; then
  dnf install -y bpftool
fi
command -v bpftool >/dev/null
install -o root -g root -m 0755 /tmp/packet-counter-export.py /usr/local/bin/nhp-packet-counter
sudoers=$(mktemp)
trap 'rm -f "$sudoers"' EXIT
printf '%s\n' 'ec2-user ALL=(root) NOPASSWD: /usr/local/bin/nhp-packet-counter --sample' > "$sudoers"
visudo -cf "$sudoers"
install -o root -g root -m 0440 "$sudoers" /etc/sudoers.d/nhp-packet-counter
