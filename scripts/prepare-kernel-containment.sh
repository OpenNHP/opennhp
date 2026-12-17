#!/usr/bin/env bash
# Download firewall tools only on a qualified vendor kernel.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin

# Keep the host policy when the temporary CVE override is retired.
sysctl -w net.mptcp.enabled=0
enabled="$(sysctl -n net.mptcp.enabled)"
[[ "$enabled" == 0 ]]
policy=/etc/sysctl.d/90-layerv-mptcp.conf
setting='net.mptcp.enabled = 0'
tmp=$(mktemp "$policy.XXXXXX")
trap 'rm -f -- "$tmp"' EXIT
echo "$setting" > "$tmp"
chmod 0644 "$tmp"
[[ ! -d "$policy" ]]
mv -f -- "$tmp" "$policy"
trap - EXIT
[[ "$(< "$policy")" == "$setting" ]]

if ! command -v iptables >/dev/null 2>&1; then
  running_kernel="$(uname -r)"
  case "$running_kernel" in
    6.1.189-236.400.amzn2023.x86_64) expected_package="kernel-$running_kernel" ;;
    6.12.113-138.209.amzn2023.x86_64|6.12.115-140.210.amzn2023.x86_64) expected_package="kernel6.12-$running_kernel" ;;
    *) echo "FATAL: unqualified kernel $running_kernel cannot download containment tools" >&2; exit 1 ;;
  esac
  if ! owner="$(rpm -qf "/boot/vmlinuz-$running_kernel" --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}')" || [[ "$owner" != "$expected_package" ]]; then
    echo 'FATAL: running kernel does not match its qualified vendor package' >&2
    exit 1
  fi
  dnf install -y iptables-nft </dev/null
fi
