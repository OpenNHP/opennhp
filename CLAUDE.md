# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

OpenNHP is a Go-based Zero Trust security toolkit implementing two core protocols:
- **NHP (Network-infrastructure Hiding Protocol)**: Conceals server ports, IPs, and domains from unauthorized access
- **DHP (Data-content Hiding Protocol)**: Ensures data security via encryption and confidential computing

The system follows NIST Zero Trust Architecture with three core components that communicate via encrypted UDP packets using the Noise Protocol Framework.

## Git Commit Requirements

All commits must be signed with a verified GPG or SSH key. Unsigned commits will fail CI checks.

```bash
# Sign commits (if not configured globally)
git commit -S -m "your message"

# Amend to sign an existing commit
git commit --amend --no-edit -S
```

## Build Commands

```bash
# Full build (all components + SDKs + plugins + archive)
make

# Build individual components
make agentd      # Build nhp-agent daemon
make serverd     # Build nhp-server daemon
make acd         # Build nhp-ac (access controller) daemon
make db          # Build nhp-db daemon
make kgc         # Build nhp-kgc (key generation center)

# Build with eBPF support (requires clang)
make ebpf

# Build plugins
make plugins

# Initialize/tidy modules
make init
```

## Running Tests

```bash
# Run tests in the nhp module
cd nhp && go test ./...

# Run tests in the endpoints module
cd endpoints && go test ./...

# Run specific test file
cd nhp && go test -v ./test/packet_test.go

# Run benchmark tests
cd nhp && go test -bench=. ./core/benchmark/
```

## Code Formatting

**IMPORTANT**: All Go code must be properly formatted before committing. CI will fail if formatting is incorrect.

### Before Committing

Always run these commands on modified Go files:

```bash
# Format code with gofmt
gofmt -w <file.go>

# Fix import grouping with goimports
goimports -w <file.go>

# Or format all files in a directory
gofmt -w ./path/to/package/
goimports -w ./path/to/package/
```

### Import Grouping Style

Imports must be organized into three groups separated by blank lines:

1. Standard library imports
2. External third-party imports
3. Internal project imports

```go
import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pelletier/go-toml/v2"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/log"
)
```

### Verify Formatting

Check if files need formatting (no output means properly formatted):

```bash
gofmt -l <file.go>
goimports -l <file.go>
```

### Install goimports

If `goimports` is not installed:

```bash
go install golang.org/x/tools/cmd/goimports@latest
```

## Docker Development

```bash
# Build and run the full stack
cd docker && docker-compose up --build

# Individual service testing
docker-compose up nhp-server
docker-compose up nhp-ac
docker-compose up nhp-agent
```

## Architecture

### Module Structure

The codebase uses two separate Go modules with a local replace directive:

- **`nhp/`**: Core protocol library
  - `core/`: Packet handling, cryptography, device management, Noise Protocol implementation
  - `common/`: Shared types and message definitions (AgentKnockMsg, ServerKnockAckMsg, etc.)
  - `utils/`: Utility functions
  - `plugins/`: Plugin handler interfaces (PluginHandler interface)
  - `log/`: Logging infrastructure
  - `etcd/`: Distributed configuration support

- **`endpoints/`**: Daemon implementations (depends on nhp module)
  - `agent/`: NHP-Agent - client that sends knock requests
  - `server/`: NHP-Server - authenticates and authorizes requests
  - `ac/`: NHP-AC - access controller that manages firewall rules
  - `db/`: NHP-DB - Data Broker for DHP
  - `kgc/`: Key Generation Center for IBC (Identity-Based Cryptography)
  - `relay/`: TCP relay functionality

### Core Concepts

**Device Types** (defined in `nhp/core/device.go`):
- `NHP_AGENT`: Client initiating access requests
- `NHP_SERVER`: Central authentication/authorization server
- `NHP_AC`: Access controller managing network rules
- `NHP_DB`: Data Broker for DHP
- `NHP_RELAY`: Packet relay

**Packet Types** (defined in `nhp/core/packet.go`):
- `NHP_KNK`: Agent knock request
- `NHP_ACK`: Server knock acknowledgment
- `NHP_AOP`: Server-to-AC operation request
- `NHP_ART`: AC operation result
- `NHP_REG`/`NHP_RAK`: Agent registration flow
- `DHP_*`: Data Hiding Protocol messages

**Cipher Schemes** (in `nhp/core/crypto.go`):
- `CIPHER_SCHEME_CURVE`: Curve25519 + AES-256-GCM + BLAKE2s
- `CIPHER_SCHEME_GMSM`: SM2 + SM4-GCM + SM3 (Chinese national standards)

### Configuration

All daemons use TOML configuration files in their respective `etc/` directories:
- `config.toml`: Base configuration (private key, listen address, log level)
- `server.toml`: Remote server/peer definitions
- `resource.toml`: Protected resources and auth service providers
- `http.toml`: HTTP server settings (for nhp-server)

### Plugin System

Server plugins implement the `PluginHandler` interface (`nhp/plugins/serverpluginhandler.go`) and are built as Go plugins (`.so` files). See `examples/server_plugin/` for reference implementation.

Key plugin methods:
- `AuthWithNHP()`: Handle NHP protocol authentication
- `AuthWithHttp()`: Handle HTTP-based authentication
- `RegisterAgent()`: Agent registration
- `ListService()`: Service discovery

### Key Generation

All daemons support the `keygen` command:
```bash
./nhp-serverd keygen --curve  # Generate Curve25519 keys
./nhp-serverd keygen --sm2    # Generate SM2 keys (default)
```

## Demo Deployment (AWS)

The `terraform/demo/` stack provisions the public demo (nhp-server, nhp-ac,
nhp-relay + nginx + Let's Encrypt) in `us-east-2` on the OpenNHP demo AWS
account. The state bucket is configured at `terraform init` time via
`-backend-config="bucket=$TF_STATE_BUCKET"` (workflows read the
`TF_STATE_BUCKET` repo variable) so the account ID is not committed in source.
All secrets live in a single AWS Secrets Manager secret: **`opennhp/demo`**.

> **The nhp-server has no public HTTP/HTTPS surface.** It used to serve a demo
> login page (`/plugins/example?action=login&resid=demo`) on 443 via nginx,
> reachable as `auth-plugin.opennhp.org` and the legacy alias
> `demologin.opennhp.org`. That surface is retired at three layers: the
> `tcp/443` ingress is gone from `aws_security_group.server`
> (`terraform/demo/security-groups.tf`), the `demologin` CNAME is gone from
> `terraform/demo/dns.tf`, and `deploy/config-templates/server/http.toml` sets
> `EnableHttp = false` so `nhp-serverd` never binds `127.0.0.1:8443`. The
> `deploy-server` job tears down any leftover `/etc/nginx/conf.d/server.conf`.
> The server host *serves* only the NHP UDP knock port (plus SSH from the relay
> jump host) — the security group admits more than that, and the XDP filter drops
> the rest (see *All-ports exposure* below); `deploy/nginx/server.conf.template` is kept for
> reference but is no longer deployed. Re-enabling the login page requires
> undoing all of these together.
> Its DNS names are retired with it: `auth-plugin.opennhp.org` and the legacy
> alias `demologin.opennhp.org` no longer resolve at all — the A record moved to
> `server.opennhp.org` first, because `server` was a CNAME to `auth-plugin` and
> dropping the target alone would have taken the live name with it.
> `auth-plugin` appears in older certificate transparency logs, which cannot be
> withdrawn, so leaving it resolving would keep handing out the nhp-server's
> public IP to anyone reading them; `server.opennhp.org` never appeared in a
> per-host certificate (it was a CNAME alias, and CT records SANs).
> A record's type cannot be changed in place — the Cloudflare provider has to
> delete the record and create it again, and it refuses to create a record
> whose name is taken — so moving a name from one record type to another takes
> two applies, and the name stops resolving in between. An apply that dies in
> that window leaves the record in Cloudflare and out of the state; a
> *confirmed* `infra-demo` apply adopts such records back into the state
> before it plans, while a plan run only reports what it would adopt (a plan
> run must stay read-only — it is unattended and needs no confirmation). The
> adoption stops for a human when the live record's type is not the one the
> configuration declares, when a name holds more than one record of that type,
> or when the state cannot be read (see *Retired hostnames (DNS)* in
> `terraform/demo/RUNBOOK.md`).

**NHP knock port.** The UDP port `nhp-serverd` listens on for knocks is
`var.nhp_listen_port` in `terraform/demo/variables.tf` — that variable is the
single source of truth. `terraform/demo/security-groups.tf` derives both
`aws_security_group.server` and `aws_security_group.ac` from it, and the
`deploy-demo-v2` `configure` job reads it via `terraform output` and renders it
into `server/config.toml`, `ac/server.toml`, and `relay/config.toml` via
`${NHP_SERVER_PORT}`. To change the port: edit `var.nhp_listen_port`, run
`infra-demo apply` first (so the security group rule is in place), then run
`deploy-demo-v2` — the order matters, because the rendered config tracks the
applied state, never the source-default.

**All-ports exposure (deliberate).** `aws_security_group.server` is opened to
`0.0.0.0/0` on every tcp port **except 22**, every udp port and icmp while
`var.server_open_all_ports` is `true` (opt-in, default `false`; set it through the `infra-demo` `open_all_ports`
input once the attach gate is green, and `infra-demo` refuses it in a plan that
creates or replaces `aws_instance.server`). That is intentional and is
for observation: scans must reach the NIC so the XDP filter can count them
(`[NHP-STAT]`, `[NHP-SCAN]`). In this mode **the XDP filter is the only inbound
control on everything but tcp/22** — the security group is no longer the
narrower layer — and it is fail-open and its link is not pinned, so the filter
is detached on *every* `deploy-demo-v2` run (the daemon is stopped and
restarted), failed deploy, crash, `systemctl restart`, reboot and failed load,
not only on a new or replaced instance. During each of those windows the host
is exposed to the internet on every udp port, every tcp port except 22, and
icmp: chronyd, the SSM/cloud-init agents and anything else listening. **tcp/22
is deliberately carved out of the open range** and stays restricted to the relay
SG at the security-group layer, so sshd never depends on a fail-open filter;
the cost is that tcp/22 scans never reach the NIC and are not counted. Other IP
protocols (GRE, ESP, ...) are not opened. What the filter still lets through to the host from any source in this
mode: the knock port, SSH from the whitelist, UDP 67→68 (DHCP client), UDP
123→123 (chronyd), non-first IPv4 fragments and ICMP frag-needed. Those are
accepted exposure, not narrowed. `infra-demo` also SSHes to the existing server through the relay before an `apply` with `open_all_ports` and refuses unless an XDP program is attached (`Require an attached XDP filter before opening all ports`); it is a point-in-time check, so the windows above remain accepted exposure. Order is the *reverse* of the knock-port rule: run `deploy-demo-v2` first
and confirm `Verify the XDP ingress filter attached` is green, then
`infra-demo apply`. Rollback is `server_open_all_ports = false` plus
`infra-demo apply`, which returns the security group exactly to udp/knock-port +
tcp/22 from the relay SG; recovery of an unfiltered host is still
`aws ec2 reboot-instances`. `aws_instance.{server,ac,relay}` carry
`ignore_changes = [user_data, ami]` so bootstrap edits do not stop/start a live host and a later image-pin change does not replace a live host. Use the reviewed `relay_maintenance` path only after recovery and SSH continuity are verified. Follow `terraform/demo/RUNBOOK.md`.

**All-ports exposure on the AC (deliberate).** `aws_security_group.ac` is opened
the same way, under `var.ac_open_all_ports` (the `infra-demo` `open_ac_all_ports`
input, **opt-in, default `false`** like the server's), and for the same reason —
only harder: a packet the security group drops never reaches the NIC, so the
AC's XDP filter never sees it, never counts it, and the AC's column on
stats.opennhp.org undercounts the attacks (in the narrow posture only tcp/443
and the knock port are reachable, so most scans are gone before the filter can
see them). The AC's filter (`nhp_ac_xdp.c`, attached by `nhp-acd` in
`FilterMode = 1`) is then the only inbound control on everything but tcp/22;
tcp/22 stays restricted to the relay SG.

The filter has to be as narrow as the server's for that to hold, and it now
is. UDP is admitted only by the 67→68 (DHCP) and 123→123 (NTP) port pairs and
by the answers to the host's own queries (the AC's conn_track, plus the
kernel's socket table for a socket bound below the ephemeral range). IPv6 is
filtered rather than passed, a non-first IPv4 fragment is not judged by bytes
that are not a header, and an ICMP echo reply needs the same whitelist entry
the echo request does. `nhp/utils/ebpf/xdpfilter_test.go` pins each of those.

**The two client-protocol pairs can be narrowed to a source address.** The
67→68 and 123→123 pairs are admitted by port pair alone, because their
answers arrive on a socket the kernel cannot tell from a listener
(dhclient's raw AF_PACKET socket, chronyd's bound udp/123 socket), so the
filter has to admit them before it can ask who sent them. `DhcpServerIP` and
`NtpServerIP` in the AC's `etc/config.toml` narrow each pair to one address
or CIDR prefix; both default to empty, which narrows nothing — the pair is
admitted from any source, exactly as before the settings existed — so a
deployment that says nothing keeps the behaviour it had. The demo leaves
them unset: the peer addresses are a property of the VPC, not of the
repository, and a wrong DHCP peer costs the host its lease, its address and
its reachability, on a host with no break-glass path. Read the real address
out of the daemon's own log before turning it on. A value that cannot be
parsed stops the AC from starting rather than being quietly ignored. The v6
tree's DHCPv6 and NTPv6 pairs are deliberately not narrowed: a 128-bit range
is a different knob, and the demo's AC has no IPv6 address at all.

**tcp/22 is passed on both address families.** The v6 tree has the same SSH
exception the v4 tree has, and for the same reason: the security group is the
layer that restricts SSH (on the AC it carves tcp/22 out of the open range and
leaves it to the relay's group), so a filter that dropped v4 ssh and passed v6
ssh would lock out every operator who manages the AC over IPv6. This is the
same exposure the v4 path has always accepted; the v6 tree is otherwise closed
(the demo's AC has no IPv6 address at all). `DisableIPv6Filter = true` in the
AC's `etc/config.toml` turns the whole v6 tree off, back to passing every v6
packet — a decision with a cost, so it is not the default; the loader logs a
`Warning` when it is set. A v6 tree that has no knob cannot be turned off by a
deployment that needs it.

**The AC's audit logs are bounded by the AC's own configuration.** The legacy
`nhp_deny-*.log` / `nhp_accept-*.log` family used to be kept for as long as the
host lived. It now has three bounds — `AuditLogRetentionDays`,
`AuditLogRetentionBytes` and `AuditLogDailyEventBytes` — and **all three
default to `0` (= unbounded)**, so a deployment that says nothing keeps what it
had and a deployment that reads those files as a compliance trail does not lose
history at an upgrade nobody asked for. The demo asks for the bounds
(14 days / 64 MiB / 16 MiB per day) in
`deploy/config-templates/ac/config.toml`, because its group is open to the whole
internet and its disk is small.

The kernel-side rate limit is *not* one of those knobs and does not depend on
them. The audit ring is fed behind a budget whatever the files are allowed to
grow to: a per-class bucket per action class, **plus a global cap for the deny
channel and a separate one for the accept channel** (`NHP_LEGACY_DENY_GLOBAL_SLOT`
and `NHP_LEGACY_ACCEPT_GLOBAL_SLOT` in `nhp/ebpf/xdp/nhp_xdp_stats.h`). Two
channels, not one, because a flood of drops must not be able to spend the
allowance of the log that records what was *admitted* — otherwise the audit
trail of who got in disappears exactly when the host is under attack. Admits
are rare and already bounded by the knock rate. The log is therefore a
rate-bounded sample either way; the three knobs bound how much of that sample
is kept and how much of it is written.

What the AC has that the server does not is the fail-closed netfilter backstop
(`deploy/scripts/nhp-ac-backstop.sh`, `BACKSTOP_PORTS="443"`), which keeps the
protected resource shut while the XDP link is detached — i.e. it covers the
fail-open windows the link has whenever `nhp-acd` is restarting. **It covers
tcp/443 and nothing else**: in every one of those windows every other port on
the AC is unfiltered, exactly as on the server.
`deploy-demo-v2` establishes that the filter is attached (`Verify the AC's XDP
ingress filter attached`) and reports whether the group is actually wide open
(`Check the AC's security group is open to the internet`); `infra-demo` refuses
to widen a group whose host has no XDP program attached. Neither group is open
by default in the pipeline — tick the input to open one, untick it to go back
to the narrow posture.

**Binding a privileged port from `User=ec2-user`.** Because `nhp-serverd` runs
unprivileged on the demo host and `443 < 1024`, the unit cannot rely on
`CAP_NET_BIND_SERVICE` — granting it would leave the daemon with a non-empty
ambient cap set, breaking the `Verify the XDP loader gave its capabilities back`
gate (`CapAmb` must be 0, `CapPrm/CapEff` must be `v & ~BPF == 0`). Instead,
`deploy-server` adds an `ExecStartPre=+/sbin/sysctl -q -w
net.ipv4.ip_unprivileged_port_start=443` to the drop-in, and writes
`/etc/sysctl.d/99-nhp-server.conf` for persistence. The same line is in
`terraform/demo/userdata/server.sh` so new hosts start the same way; the two
must stay in sync (see the note above about `ignore_changes = [user_data]`).
Relaxing that floor widens the range any unprivileged process on the host
may bind to, but the XDP filter is what limits the host's inbound exposure
now that `aws_security_group.server` is deliberately open to all ports (see
*All-ports exposure* above), together
with the fact that this host runs a single service. The filter is fail-open by
design, which is why the attach gate in `deploy-server` matters. A rollback that moves the port out of the
privileged range must therefore remove `/etc/sysctl.d/99-nhp-server.conf`
and restore the kernel default (1024); the deploy job does this
automatically when `NHP_LISTEN_PORT >= 1024`.

#### Deploy binaries are built in an Amazon Linux 2023 container

The three demo hosts run Amazon Linux 2023, whose glibc is **2.34**.
New hosts use the reviewed image pin in `terraform/demo/ami.tf`. `deploy-demo-v2` builds
`nhp-serverd` / `nhp-acd` / `nhp-relayd` and the server plugins inside
`docker/Dockerfile.al2023-builder` — an `amazonlinux:2023` image carrying the
`GO_VERSION` toolchain — not on the runner, because the daemons are **cgo**
builds and the glibc they link against is a floor on the glibc they can run on.

Both halves of that are load-bearing:

- **cgo cannot be dropped**, at least for `nhp-serverd`. It loads its auth
  plugins with `plugin.Open` (`nhp/plugins/serverpluginhandler.go`), and Go's
  `plugin` package is a stub without cgo: the daemon starts clean and then
  fails every plugin load with `plugin: not implemented`, which is the loss of
  authentication, not of a feature. Host and `.so` are built in one container
  for the same reason `scripts/check-plugin-deps.sh` exists.
- **The builder cannot be newer than the target.** When `ubuntu-latest` moved
  past glibc 2.34 the deploy stopped the running daemons, uploaded binaries
  that exec'd into ``/lib64/libc.so.6: version `GLIBC_2.38' not found``, and
  left nhp-serverd and nhp-acd down — the AC's fail-closed backstop holding
  tcp/443 shut — on a run whose only symptom was a red `systemctl is-active`.

`scripts/check-glibc-compat.sh` re-checks every ELF the job ships (the three
daemons, every plugin `.so`, the `demoapp` binary from `Dockerfile.demoapp`)
against `TARGET_GLIBC` in the workflow env, and the same step asserts
`nhp-serverd` is still dynamically linked against libc so that "make the glibc
check pass" cannot be answered with `CGO_ENABLED=0`. It runs before the upload,
so a mismatch fails `build` and no deploy job stops anything. The eBPF objects
are BPF bytecode with no libc in them and are still compiled on the runner.
Raise `TARGET_GLIBC` only when the demo AMI itself moves.

#### The kernel's verdict on a new eBPF object

Compiling an eBPF object proves nothing about it: the kernel's verifier
decides whether a program is loadable at all, and it can refuse a program
that compiled without a warning (an instruction or complexity limit, a helper
the program type does not allow). On the AC a refused object is an outage —
`nhp-acd` cannot start, the fail-closed backstop keeps tcp/443 shut — and on
the server it is a silent loss of protection, because `nhp-serverd` falls
open. Two gates answer the question before anything acts on it:

- **Every PR**: the `ebpf-verifier` job in `.github/workflows/ubuntu-build.yml`
  builds the three objects and loads them into the runner's kernel — through
  `nhp-ebpf-verify`, which asks the kernel the way the daemon asks it and
  prints the verifier log, and through the Go load tests, which run the
  programs against packets. It runs as root: a load without CAP_BPF is
  refused with EPERM, and the load tests used to *skip* in that case, which
  is exactly how a verifier rejection could reach a deploy unnoticed. They now
  fail instead of skipping when the process holds the privilege (`requireCaps`
  in `nhp/utils/ebpf/privileged_linux_test.go`).
- **Every deploy**: `deploy-demo-v2` loads the new objects on the host with
  the same tool, on the AL2023 kernel the demo runs, *before* it stops the
  running daemon. The programs are never attached, the load pins into a
  directory of its own and removes it again, so the running filter's maps are
  neither reused nor touched; a refusal aborts the deploy with the service
  still up.

The PR gate asks about a fourth object as well: the AC's XDP object is
tracked in the source tree (`endpoints/ac/main/etc/nhp_ac_xdp.o`), because a
run started from there loads it from there — the loader's object paths are
relative to the working directory (`endpoints/ac/ebpf/ebpfegine.go` asks for
`etc/nhp_ac_xdp.o`) — and not from the release directory the job builds. It
is a build artifact of a toolchain the repository does not pin, so it is
loaded into the runner's kernel as well: an object nobody loads is an object
nobody knows, and a refusal of it would surface only on the machine that
runs from the source tree, where the fail-closed backstop then keeps tcp/443
shut. `nhp/utils/ebpf/acxdp_tracked_test.go` keeps it equal to what the
current source builds (same maps, same programs, same constants), so a stale
copy cannot be committed unnoticed.

**The rename transition keeps the deployed pair matched.** The AC's XDP
object was renamed `nhp_ebpf_xdp.o` → `nhp_ac_xdp.o` (the program itself did
not change), and a host upgraded in place can be running the pre-rename
binary, which asks for the legacy name and has no fallback. Two pieces cover
it. The daemon falls back to the legacy file when the new one is absent
(`acProgObjPath`, `endpoints/ac/ebpf/ebpfegine.go`) and says so in a
`Warning`, so an in-place upgrade still starts instead of leaving the
fail-closed backstop holding tcp/443 shut. And `deploy-demo-v2` ships the
verified object under **both** names on a deploy that does not replace the
binary — a config-only deploy uploads `tc_egress.o` unconditionally, so
leaving the old `nhp_ebpf_xdp.o` in place would pair the new TC object with a
stale XDP object, a pair the verify gate never saw and one the loader
refuses when the shared pinned maps disagree on their shape. The extra copy
is inert for the new binary (it prefers `nhp_ac_xdp.o`) and the next binary
deploy removes it.

The load goes through the loader the daemons use (`nhp/utils/ebpf`), not
through `bpftool`, and that is not a preference:

- `bpftool`'s libbpf refuses these objects outright — *"program
  `xdp_white_prog` is static and not supported"* — because the programs are
  declared `static` in the C sources. A gate built on it never asked the
  kernel anything: it reported its own plumbing. (cilium/ebpf, which the
  daemons use, does support them.)
- `bpftool` sets no libbpf pin root, so a `LIBBPF_PIN_BY_NAME` map lands in
  `/sys/fs/bpf/<name>` — the very entries the running daemon pins into. The
  load would open the live `conn_track`, `spp` and `nhp_relay_ips` and bind
  the throwaway program to them, and a new map would be pinned in the live
  directory and left there.

`nhp-ebpf-verify` (`nhp/utils/ebpf/cmd/ebpfverify`, `make ebpf-verify`) does
what the daemon does — `LoadCollectionSpec`, the `.rodata` constants, the
load — and stops before the attach. The constants are the ones the daemon
writes (the server's knock port and datagram floor, the AC's IPv6 knob and
the two source narrowings), so the verdict is about the program that will be
attached. The manual equivalent is in
[terraform/demo/RUNBOOK.md](terraform/demo/RUNBOOK.md) under *The kernel's
verdict on a new eBPF object*.

#### nhp-server eBPF/XDP ingress filter

`nhp-serverd` attaches `nhp/ebpf/xdp/nhp_server_xdp.c` at startup and enforces
the same shape at the driver: UDP on the knock port (≥ `NhpMinFrameBytes`), SSH
only from the addresses in `etc/xdp.toml`, the replies to flows the host itself
opened, and nothing else — IPv6 and non-first fragments included. It parses no
NHP protocol; identity is still decided by the Noise handshake in user space.
The AC's per-knock program and the shared loader
(`nhp/utils/ebpf/engine_linux.go`) are the same code path, selected by
`EngineLoadParams.Variant`.

Invariants. Each one is load-bearing and most were paid for once already; the
reasoning, and the incident behind each, is in
[terraform/demo/RUNBOOK.md](terraform/demo/RUNBOOK.md) under *nhp-server ingress
filter (XDP)*.

- **Attaching is opt-in; `etc/xdp.toml` is the opt-in.** No file, an unparsable
  one, `Enabled = false`, or a `RelayIPs` whose entries do not all parse as IPv4
  addresses or prefixes ⇒ nothing is attached and the host keeps the exposure it
  had before the filter existed. `loadXdpConfig`/`startXdpFilter` in
  `endpoints/server/config.go` also refuse in front of a non-loopback HTTP or
  metrics listener, and `updateHttpConfig` refuses the mirror case — starting
  such a listener while the filter is attached.
- **The whitelist must cover the SSH source, and there is no break-glass path.**
  A list rendered empty, or without an entry containing the address the host
  sees SSH arrive from, means detaching the root volume or rebuilding the
  instance. Entries are host addresses or CIDR prefixes in an LPM trie; one
  unparsable entry fails the whole list rather than being skipped.
- **Refusal reasons stay limited to the ones that protect SSH reachability.**
  With `server_open_all_ports = true` the filter is the only inbound control, so
  every new reason to refuse attaching is a way to leave all ports open. Telemetry
  settings (`ScanReportIntervalSeconds`, `ScanReportTopN`) never decide this: an
  out-of-range value is logged and disables only the `[NHP-SCAN]` summary
  (`resolveScanReport`), and the filter attaches anyway. The DHCP and NTP source
  narrowings (`DhcpServerIP`, `NtpServerIP`) never decide it either: they are
  defence in depth, so an unusable value is logged at Critical, that pair keeps
  the object's own default (any source) and the filter attaches
  (`xdpSourceNets`, `setServerSourceNets`). A setting that cannot narrow a pair
  must not become a reason to leave every port open — the AC, whose failure
  direction is closed, is the one that may refuse.
- **The whitelist is installed before the program is attached**, as
  `EngineLoadParams.RelayIPs`, never written afterwards. Startup therefore never
  calls `applyXdpConfig`; that path is the config watcher's, and it always has a
  live filter and a working list to fall back on.
- **A reload never weakens a working whitelist.** `applyXdpConfig` keeps the
  active list on any refusal, and `ReplaceRelayIPs` is all-or-nothing against
  the map as well as the file: it adds before it sweeps, rolls back its own adds
  on a failed `Update`, and refuses a map it cannot read.
- **Loading is fail-open**, and `deploy-server`'s `Verify the XDP ingress filter
  attached` is what stops that from being a silent loss of protection. Every
  fallible step happens before `link.AttachXDP`, and any error after it detaches.
- **The filter must let the host's own traffic back in.** Replies to the
  daemon's own flows via `bpf_sk_lookup_{tcp,udp}` (connected sockets only,
  never listening ones); DHCP (67→68) and NTP by port pair, because their
  clients have no connected socket. Dropping the DHCP answer costs the host its
  address and every port with it, about an hour after a deploy that verified
  clean.
- **The two client-protocol pairs can be narrowed to a source address.**
  `DhcpServerIP` and `NtpServerIP` in `etc/xdp.toml` narrow the 67→68 and the
  123→123 pair to one address or CIDR prefix each; both default to empty,
  which narrows nothing and keeps the behaviour the filter had before the
  settings existed. The demo leaves them unset (the peer addresses are a
  property of the VPC, and a wrong DHCP peer costs the host its lease and
  its address); read the real one out of `nhp_server_xdp-*.log` before
  turning it on. A value that cannot be parsed is logged at Critical and
  that pair keeps its default, and **the filter attaches anyway** — see the
  refusal-reasons invariant above: these two settings are defence in depth,
  and with `server_open_all_ports = true` the filter is the only inbound
  control on every port but tcp/22, so a typo here must not cost the host
  its filter. The AC's half is the other way round (an unusable value stops
  the AC), because the AC's failure direction is closed.
- **The capabilities go back on every path, including the ones that never
  load.** `dropLoaderPrivileges` (`nhp/utils/ebpf/caps_linux.go`) subtracts
  `CAP_BPF`, `CAP_NET_ADMIN` and `CAP_PERFMON` from ambient, permitted,
  effective and inheritable — keeping CAP_BPF only where
  `kernel.unprivileged_bpf_disabled` makes bpf(2) privileged and the reload path
  still needs to write the map — process-wide, not just on the calling thread.
  A subtraction, never an assignment of a fixed set: on the demo unit those
  three *are* the whole grant, so what is left is nothing, but nhp-serverd also
  runs as root in `docker/Dockerfile.server`, where resetting to the empty set
  would silently and irreversibly take away CAP_DAC_OVERRIDE (volume-mounted
  config owned by another uid) and CAP_NET_BIND_SERVICE (an `http.toml` reload
  rebinding 80/443) on a host that never opted into filtering at all.
  The unit grants all three as *ambient* capabilities before any of this code
  runs, so a host that declines to filter is holding them too: `loadXdpConfig`
  therefore defers `DropLoaderPrivileges` across all of its returns, not just
  the loader's. A load that *failed*, and every refusal that never reached the
  loader, keeps nothing, CAP_BPF included — there is no map to reload, and that
  is the state the daemon stays in for the life of the process. The drop is
  once-guarded and the loader goes first, so the attach path's answer is the one
  that decides CAP_BPF.
- **The event log is bounded**, because every line in it is a packet someone
  else chose to send: per-class and global token buckets in the C, bulk classes
  counted but never written per packet, a daily byte budget in the writer, exact
  `[NHP-STAT]` totals regardless, and 14-day / 256 MiB retention.
- **Recovery starts with a reboot** (`aws ec2 reboot-instances`, no SSH needed):
  DHCP runs before `nhp-serverd`, so tcp/22 is open for the window before the
  filter is re-attached. Volume surgery is only for a wrong *whitelist* on a
  host that does have its address.

The gates run before anything is scp'd or restarted — the `configure` job's
Terraform/DNS resolution and containment check, `deploy-server`'s
`Check this job's own SSH source is in the XDP whitelist`, and the refusals in
`startXdpFilter`, `applyXdpConfig` and `ParseRelayPrefixes`
(`nhp/utils/ebpf/relayips.go`). A red run with the demo still up is the intended
outcome of any of them.

Capabilities (`CAP_BPF CAP_NET_ADMIN CAP_PERFMON`) plus a root `ExecStartPre`
that prepares `/sys/fs/bpf` come from `terraform/demo/userdata/server.sh` on new
hosts and from a systemd drop-in installed by `deploy-server` on existing
ones — keep the two in sync. `aws_instance.server` carries
`lifecycle { ignore_changes = [user_data] }` for the same reason
`aws_instance.ac` does: an in-place `user_data` update stops and starts the
instance, and cloud-init would not re-run the script anyway, so a userdata edit
would cost an nhp-server outage and change nothing on the host.

Verification procedure (netns rehearsal, pre-deploy baseline, the same commands
after the deploy, recovery paths):
`terraform/demo/VERIFY-server-xdp.zh-cn.md`.

#### XDP attack stats site (stats.opennhp.org)

Daily summaries of the nhp-server XDP ingress filter's `[NHP-DROP]` events are
published at `https://stats.opennhp.org/`. Static HTML + JSON, no third-party
resources, fully offline-built from the same `logs/nhp_server_xdp-YYYY-MM-DD.log`
files the daemon writes (and the daemon's per-packet retention is the only
window: 14 days, see *nhp-server eBPF/XDP ingress filter* above). The homepage
leads with a hero total of all-time blocked packets (plus a `Since` date) that
`countup.js` counts up; that script is generated into the web root by
`xdplog-report site`, loaded same-origin, and is one of the two the CSP permits
(`script-src 'self'`, the other being `totalnumber.js`, which the homepage also
loads so it can quote its own `NHP_TOTAL_ATTACK_BLOCKED`). It is progressive
enhancement — the number is already in the HTML for readers without JS, without
that CSP, or with reduced motion.

**One documented exception to self-containment.** The homepage `<head>` carries a
meta description, a canonical URL and the Open Graph / Twitter card tags
(`og:title` / `og:description` / `og:url` / `og:type` / `og:image`, plus
`twitter:card`), so a search result or a chat link renders with a real
description. Those tag values are absolute URLs, which is what
`assertSelfContained` (`site_test.go`) has to allow for: it fails on any
absolute URL that is **not** `siteURL` rather than on absolute URLs at all, and
it separately rejects any `<script src>` that is not a relative path. A crawler
reads those tags, the browser never fetches them, so they do not make the page
depend on anything off-host. The `<title>` is deliberately not the `<h1>`:
`siteDocumentTitle` ("Zero Trust in Action: Live Attacks on OpenNHP Servers")
is what a tab and a search result show, `siteTitle` ("Invisible Server, Visible
Attacks") is the heading and `og:title`. `og:image` points at `/og.png` in the
web root, which has to exist there for social previews to render anything.

The homepage subtitle also links out to `projectURL` (https://opennhp.org) and
`datasetURL` (https://github.com/OpenNHP/nhp-dataset, where the raw logs are
archived for research). These are the only other absolute URLs the test
accepts, and only as an `<a href>`: navigation, never fetched. The same URL
anywhere else (a `<script src>`, an `<img>`) still fails.

**Publishing floor.** `xdplog-report site` publishes nothing before `-since`
(default `2026-10-16`, `defaultSiteSince` in `site.go`): those days get no
detail page, no index row, and no share of the total. The XDP filter was
attached after that log was written, so the earlier record is partial and
counting it would understate the totals by an unquantifiable amount. A `-since`
that excludes every discovered day is refused **before anything is deleted**, so
a typo can neither blank a populated index nor leave a site of dead links;
`-since ""` publishes everything, for local debugging. A site that already
served a day below the floor is migrated by `unpublishDay` (`site.go`): the next
run deletes that day's `d/<source>/<day>.{html,json}`, drops its `state.json`
entry and re-renders the index — a page left in the web root is still reachable
at its old URL, so unlinked is not unpublished. That deletion is the only thing
the subcommand removes; raw logs and the collector cache are never touched, and
a page it cannot delete fails the run after the index is written. The deletions
run only once every publishable day has succeeded and immediately before that
index is written, and the index is written before `state.json`: any run that
gives up — an unreadable log, an empty index it refuses to publish — leaves the
site it was serving intact, links and total unchanged, instead of removing pages
the old index still points at. **The homepage's Source column renders `server`
as `nhp-server`** (`sourceLabel` in `render_index.go`) while `index.json` keeps
the raw directory name — `source` is a published field and renaming it breaks
existing parsers.

**History baseline.** `xdplog-report site -history <path>` reads a
`history.json` snapshot: the site's own numbers for the days before the
publishing floor, which the collector's cache does not reach back to.
`xdplog-report history` generates that file from a saved copy of the homepage
(`-html`) or from what the site published (`-index` + `-totals`), and refuses
to write one whose rows do not sum to the page's own all-time total — a
parsing slip must not freeze a wrong baseline into the site's history. The
A day the live site can produce is **not** frozen: it is analyzed from the log,
published with a real detail page, and the snapshot's row for it is dropped, so
the overlapping days are not counted twice (they would read `7,002,040` instead
of `3,501,020`). The snapshot's rows are the fallback for the days the
collector's cache no longer reaches; those carry `"history": true` in
`index.json` plus a `history` chip on the homepage, and a frozen day has no
detail page — the snapshot carries the day's summary, not its events — so its
date renders as plain text. The pages the site published for those days earlier
are left in place, unlinked (unlinked is not unpublished). `totals.blocked`
must equal the sum of the snapshot's own days, so the hero total stays the sum
of every row of `index.json`.

The all-time source and region totals are the **union over every published
day**, the snapshot's days included: each day's own set of attackers and of
regions is unioned with the others', so an address seen on ten days — or in
the snapshot's period and in the live one — is counted once. The snapshot's own
`source_ips` and `regions` are therefore **not** added on top of that union:
two unions can only be merged when both sets are present, and adding their
sizes instead counts an address (or a region) seen in both periods twice,
because the sum of two set sizes is at least their union, never at most it.
The snapshot is used only for its own days whose per-day records are gone —
the days the live site cannot produce at all — because nothing else carries
those days' attackers, and the two figures use it differently. The part of its
`source_ips` those days alone can have contributed is **added** (an upper
bound: an address seen in both periods counts twice). Its `regions` is
**never applied at all**: regions are a closed set of ~250 that both periods
share almost entirely, so adding counts most of them twice (a 130-region
snapshot once pushed the site to 162) and can push the total past the number
of regions there are, while the larger of the two can only ever be a lower
bound that misses a region seen in one period alone. **The published region
total is the union over the published days and nothing else**, so it is bounded
by the number of distinct region labels the geo source can produce — which is
why the deploy gate on it is 250, not 400. The generator records
`regions: 0` and the site ignores the field entirely (an old snapshot that
still carries one is read, warned about on stdout, and has no effect). The
homepage and `totalnumber.js` label each figure separately from one sentence
(`historyBaseline.boundNote`). The
publishing floor applies to the snapshot's days as well: a day below it is
neither in the index nor in the hero total, and the snapshot's `since` cannot
put the site below the floor either.

**A snapshot that lists days below the floor has no baseline at all.** The
snapshot's own counts are a union over *all* its days, so the part of them
that covers the unpublished days cannot be told apart from the part that
covers the published ones — a snapshot-level total cannot be split by day.
Subtracting the published days' facts would leave the unpublished days'
attackers in the remainder, and adding that would count days the site does
not publish. The baseline is therefore dropped, not trimmed: the published
figures are the union over the published days and nothing else, and a
published day whose records are gone then contributes nothing, so the two
figures are lower bounds. The homepage and `totalnumber.js` say which of the
two it is.
A `-history` path that cannot be read
fails the run — silently counting only the site's own days would shrink the
published totals by an unquantifiable amount — and the file's fingerprint
lives in `state.json`, so editing it rewrites the index. The snapshot is
private: `/home/ec2-user/xdpstats/history.json` beside the state, never in the
web root; `deploy-xdpstats` installs it from
`deploy/config-templates/xdpstats/history.json` and `xdpstats-collect.sh`
passes `-history` only when the file is readable.

**Template versioning.** `SiteDayState.Render` records the `siteRenderVersion`
that produced each day page, so bumping that constant in `site.go` re-renders
every published day on the next run instead of only the days whose raw log
happened to change that week. Days whose raw log the collector already pruned
are re-rendered from their published `d/<source>/<day>.json`
(`rerenderPageOnlyDay`) — the HTML is a pure function of it — but their numbers
are never recomputed. A markup change therefore needs neither `-force` nor a
hand-deleted `state.json`. A page-only day whose *record* is unreadable drops
out of the index (`errUnreadablePage`), because there is nothing left to
publish; one whose record reads fine but whose page cannot be **written** keeps
its row and its share of the total, and only the run fails — otherwise a
transient EACCES or ENOSPC on the web root would silently shrink
`NHP_TOTAL_ATTACK_BLOCKED` and put it back on the next good run.

**`totalnumber.js`** publishes three all-time figures as JavaScript constants
for another site to embed with
`<script src="https://stats.opennhp.org/totalnumber.js">`:
`NHP_TOTAL_ATTACK_BLOCKED` (exact packets, the same number the hero shows),
`NHP_TOTAL_ATTACK_SOURCE_IPS` and `NHP_TOTAL_ATTACK_REGIONS`. It is
generated into the web root beside `index.html` and served from its own nginx
location (short `Cache-Control`, no CORS header — a classic script needs
none, and the *importing* page's CSP governs it). All three are written even
on an empty site, as `0`, so an embedding page never gets a 404 and a dangling
reference. Only the packet total is a sibling of `index.json` in the sense
that index.json stays authoritative and the total stays reproducible by
summing `drop_pkts`.

The third constant counts **regions**: the ISO 3166-1 alpha-2 codes the
international standard assigns to every country and area it lists, which is
what the GeoIP database attributes an address to. The constant is named for
that set — `NHP_TOTAL_ATTACK_REGIONS`. It used to be called
`NHP_TOTAL_ATTACK_COUNTRIES`, and that name is gone: the standard's list
covers dependencies, disputed areas and special political areas as well as
states, so a published figure called a country count is a claim about those
codes that the standard does not support. A site that embeds this file has to
switch; the deploy pipeline's gate greps the new name.

**The other two are unions, not sums, and they are not reproducible from
`index.json`.** `unique_attack_ips` is a per-day *count*: an address that
scans the host daily is one attacker, and adding the days counts it once per
day. So each day's set of sources and regions is captured while its raw log
still exists and written to `facts/<source>/<day>.facts` beside `state.json`
(`facts.go`) — outside the web root on the relay, refused by `/facts/` in the
nginx vhost, and never published because a 64-bit hash of an IPv4 address is
reversible by brute force over 2^32. `unpublishDay` deletes a day's file with
its pages, so the -since floor cannot leave a removed day's attackers in the
total; a day whose facts are unreadable is named on stdout rather than
silently dropped, because a smaller published total is exactly the failure
this site is written against.

**GeoIP is part of the state's fingerprint.** `SiteDayState.Geo` records the
geo source a day was analyzed with, and a day analyzed without one is stale
the moment a database appears — so dropping GeoLite2-City on the relay
re-analyzes the days already published instead of leaving the region total
at whatever the days after the install saw. The reverse is deliberately not a
trigger: a day whose raw log has aged out can never get its attribution back,
so taking a database away must not wipe what a published day already has.
`deploy/scripts/xdpstats-collect.sh` passes `-geo-mmdb <path>` when a database
is readable (the `deploy-xdpstats` job downloads and installs it from the
private S3 bucket `s3://$TF_STATE_BUCKET/demo/GeoLite2-City_<builddate>.tar.gz`;
MaxMind's license means it is never committed to the repository and never
included in a build artifact) and says so in the collect log either way. The path is
`XDPSTATS_GEO_MMDB` when set, otherwise the newest readable
`/home/ec2-user/GeoLite2-City_*/GeoLite2-City.mmdb`, so unpacking a newer
build into its own dated directory keeps working. A `-force` rebuild without
a database (every deploy runs one) keeps each day's existing regions in its
facts file instead of erasing them.

**Data flow**

- **Server (writer)**: `nhp-serverd` keeps writing the daily log to
  `/home/ec2-user/nhp-server/logs/nhp_server_xdp-YYYY-MM-DD.log` as it always
  has. Same 0600 mode, same `[NHP-DROP]` / `[NHP-STAT]` / `[NHP-SCAN]` lines.
- **Server (exporter)**: `deploy/scripts/nhp-xdplog-export.sh` is the SSH
  *forced command* attached to a dedicated ed25519 public key in
  `/home/ec2-user/.ssh/authorized_keys` (the path sshd reads — not
  `~/nhp-server/.ssh/...`, which nothing looks at). It accepts only `list`
  (print date/size/mtime), `get <YYYY-MM-DD>` (stream one log to stdout), and
  `snapshot` (the fixed root-owned aggregate sampler; no arbitrary arguments);
  anything else (shell, scp, sftp, paths with `/`, dates that don't match
  `^\d{4}-\d{2}-\d{2}$`) is rejected at the script. The matching private key
  is `stats_collector_ssh_private_key` in `opennp/demo`; the public half is
  installed by `deploy-server` with
  `command=".../nhp-xdplog-export.sh",no-port-forwarding,no-X11-forwarding,
  no-agent-forwarding,no-pty`. The descriptive `#` marker sits on its OWN
  line above the entry, because sshd reads any line *starting* with `#` as a
  comment and would otherwise never authorize the key.
- **Relay (collector)**: a systemd timer (`deploy/scripts/xdpstats.timer`,
  `OnCalendar=*-*-* 00:20:00 UTC`, `Persistent=true`) runs
  `xdpstats-collect.sh`, which calls `ssh -i ~/.ssh/stats_collector_key -o
  IdentitiesOnly=yes ... list` then `... get <date>` per day, gzip-stores
  them under
  `/home/ec2-user/xdpstats/raw/server/nhp_server_xdp-<date>.log.gz`, then
  invokes `xdplog-report site`. Host-key checking is
  `StrictHostKeyChecking=yes` against a known_hosts seeded from
  `ssh_host_keys` by `deploy-xdpstats` — never TOFU, because the collector is
  a timer with nobody to answer a prompt.
- **Site**: `endpoints/xdplog-report` has a `site` subcommand that emits
  `index.html` + `index.json` plus one `<day>.html` / `<day>.json` per day
  under `/var/www/stats/`. nginx serves that directory at
  `https://stats.opennhp.org/` using the same Let's Encrypt cert lineage as
  `relay.*` / `agent.*` / `reg.*` / `demo.*` (SAN expanded by
  `bootstrap-tls.sh`).
- **A deploy republishes the site.** `deploy-demo-v2`'s `deploy-xdpstats`
  job runs the collector once with `XDPSTATS_SITE_FORCE=1` — the systemd
  manager's environment, so the run still happens inside the unit's sandbox
  (`ProtectSystem=full`, `ReadWritePaths`) rather than as a bare ssh
  command — which makes the collector pass `-force` to `xdplog-report
  site`: every cached day is re-analyzed and every page and the index are
  rewritten. The forced rebuild is what makes a deploy that changes the
  published figures, the hero or the markup reach the visitors at all:
  `xdplog-report site` only rewrites the index when an input moved (a day's
  log changed, a day was unpublished, the history snapshot's bytes
  changed), so without it the site would keep serving the previous build.
  The job then checks two things about the run it started, because the
  collector's exit code cannot answer either question: a run that lost the
  collector's lock exits zero without touching the site, and a run that
  could not list a source exits non-zero with the site perfectly rebuilt.
  The collect log lines *that run* wrote must contain the forced-rebuild
  line, and the published `index.html` must be newer than a marker created
  before the run — the flag reached the collector, and the file nginx serves
  was rewritten. A source that could not be listed is a warning, not a
  failure. The job also fails if the published region figure is
  implausible (there are only ~250 ISO 3166-1 alpha-2 codes), and a step
  after it guarantees the force flag did not outlive the deploy and that
  the daily timer is running. The daily timer run is not forced — the
  incremental path is the point there.

**Three directories, three permission stories.** `/home/ec2-user` is mode
0700 on AL2023 and nginx workers run as `nginx`, so the web root is
`/var/www/stats` (0755) and NOT under `$HOME`; `raw/` stays 0700 under
`$HOME` because it is the only place full, unmasked source IPs exist on the
relay; and `state.json` is written outside the web root via
`xdplog-report site -state`, because it records the absolute path of every
raw cache file. `deploy/nginx/stats.conf.template` also refuses
`location = /state.json` as a second line of defence, and repeats the
security headers inside every `location` — nginx only inherits `add_header`
from an enclosing block when the inner block declares none of its own.

**What's deliberately NOT changed**

- `xdp.toml`: not touched. The relay's addresses were already in the SSH
  whitelist when `server_open_all_ports = false` was the default; opening all
  ports added an internet-wide observation surface but did not relax that
  list. Collector SSH rides in on the same path the deploy job uses.
- The XDP filter, capability grants, `aws_security_group.server`, and the
  `aws_instance.server` lifecycle are all untouched. The collector is read-only.
- `deploy-demo-v2` job order. `deploy-xdpstats` chains AFTER `deploy-demoapp`
  so certbot's `deploy-relay → deploy-jsagent → deploy-demoapp → deploy-xdpstats`
  serialisation keeps the relay host's exclusive certbot lock sequential.
  `deploy-server` appends the stats collector public key to
  `authorized_keys` BEFORE `deploy-xdpstats` runs (first collector SSH would
  otherwise hit an unknown public-key fallback).

**Deploy order: `infra-demo apply` first.** The `stats.opennhp.org` A record
is `cloudflare_record.stats` in `terraform/demo/dns.tf`, and `deploy-demo-v2`
never applies Terraform (`configure` only reads the state) — so the release
that introduces the site has to be `infra-demo action=apply` →
`deploy-demo-v2 confirm=deploy`. `deploy-xdpstats`'s first step is a preflight
that requires `stats.opennhp.org` to resolve to exactly one A record equal to
`aws_eip.relay.public_ip`, so a forgotten apply is a red run before the relay
is touched rather than a red curl after the vhost, collector and timer are
installed. DNS-01 cert issuance cannot be relied on to catch it: it writes a
TXT record through the Cloudflare API and never looks up the A record.

**Default public behaviour**

- Source IPs are masked: IPv4 truncated to `a.b.c.x`, IPv6 to the first 48 bits.
  `site` mode of `xdplog-report` defaults `-mask-ip` to `true` (different from
  the single-file CLI, which defaults `false`). The raw log cache on the relay
  keeps full IPs for `-force` rebuilds and post-classifier retroanalysis; it is
  not under the nginx vhost.
- No login, no rate limit, no geo-restriction. The site is a deliberately
  public read-only summary of attack telemetry.
- Detail pages add a `← Back to index` link; the homepage lists every day with
  partial / budget / restart / unknown flags inline.
- `tcp/22` scans never reach the host's NIC and are not in the totals; the
  filter being detached across deploys/reboots is shown as missing minutes, not
  as zero attacks (a missing minute is not the same as "no attack in that
  minute").

**The AC as a second source.** `sources.conf` has an `ac` line next to `server`.
The collector derives the log prefix from the source name (`nhp_<name>_xdp`),
`deploy-ac` installs `deploy/scripts/nhp-ac-xdplog-export.sh` and the same
collector public key (forced command, `from=` the relay) on the AC host, and
`deploy-xdpstats` waits for `deploy-ac` and renders `AC_PRIVATE_IP`. The site
reads `raw/ac/nhp_ac_xdp-*.log[.gz]` and labels it `nhp-ac`; a file whose prefix
disagrees with its directory is ignored. This depends on nhp-acd writing
`nhp_ac_xdp-YYYY-MM-DD.log` in the server's `[NHP-DROP]` line shape.

**Live packet total.** Two cadences feed the site. The log chain
(`xdpstats.timer`, hourly at :20 UTC) publishes day pages, `index.json`, source
IPs and regions. `xdpstats-live.timer` (every 30 s) runs `xdplog-report live`,
which reads the exact XDP drop-counter snapshots `nhp-packet-counter-relay`
now also writes under `~/xdpstats/counter/<source>/<instance>/<generation>.json`
(S3 upload is optional; the sampler is installed whether or not
`PACKET_STATS_BUCKET` is set) and patches **only** `NHP_TOTAL_ATTACK_BLOCKED` in
`totalnumber.js` and the hero span in `index.html`. `index.json` is never
written by it, which is why the deploy's "site was rewritten" gate checks
`index.json`. Formula: index `drop_pkts` for days before today, plus counter
increments of completed days the index does not carry yet, plus today's counter
increments, summed over **server and ac**. Increments are bucketed per counter
generation (a restart is a new generation) with the day's first observed count
as baseline; a generation first seen mid-life is adopted at its current count,
so a missing `counter-state.json` undercounts today and heals when the log
takes over. No usable counter data falls back to the sum of every index row. The
counter counts every `XDP_DROP`, the log only recorded attack drops, so the
total can step down slightly at takeover; it is not clamped. `totalnumber.js`
uses `var` (not `const`) so the homepage can re-inject it. The live run is a
shadow run unless `/etc/nhp-xdpstats-live` has `XDPSTATS_LIVE_PUBLISH=1`
(`deploy-demo-v2` input `live_publish`); `xdplog-report live -check -logs raw`
compares counter increments with the logs.

**Manual backfill.** If `xdpstats.timer` missed a window longer than the
daemon's 14-day retention, the missing days are unrecoverable; the next
deploy should add a one-shot run of `xdplogs-collect.sh -v` after the gap is
known. RUNBOOK.md § "XDP attack stats site" has the full recovery flow
including key rotation via `opennhp/demo` and a forced rebuild via
`xdplog-report site -force`.

#### XDP dataset publisher (OpenNHP/nhp-dataset)

The site's homepage says the raw logs are archived in `OpenNHP/nhp-dataset`;
this is what makes that true. A second unit on the relay —
`xdpstats-publish.service` / `.timer` (`OnCalendar=*-*-* 01:10:00 UTC`,
`Persistent=true`, i.e. after the collector's 00:20 tick) — takes every
**completed UTC day** in the raw cache (`~/xdpstats/raw/server/*.log.gz`),
sanitizes it and commits it to `data/opennhp/YYYY/MM/` as
`YYYY-MM-DD.jsonl.gz` + `YYYY-MM-DD.manifest.json`. It is a separate unit on
purpose: a publishing failure must not stop the site from being rebuilt.

**`<day>.jsonl.gz` is JSON Lines — one JSON object per line, every value a
string** (`{"time":"00:00:01","component":"nhp-server","event":"DROP",
"REASON":"TCP_SYN_SCAN","SRC":"198.51.100.77","LEN":"60",…}`; `time`,
`component` and `event` are the line's first three fields, every other key is
one whitelisted `KEY=VALUE` token in the order the daemon wrote it, and the
budget line's positional marker becomes `marker`). The name is fixed by
nhp-dataset's v1.0 manifest schema (`files[0].name` must match
`^\d{4}-\d{2}-\d{2}\.jsonl\.gz$`), so the content is what has to be JSON:
an earlier build wrote plain space-separated log lines into a file called
`.jsonl.gz`, which every consumer would read as JSON Lines and fail on. The
encoder and the strict decoder are `encodeRecord` / `decodeRecord`
(`export_record.go`); the decoder refuses a plain log line, a duplicate key, a
non-string value, anything after the object, a missing field, an unknown tag
and a `marker` anywhere but on a STAT budget record, and it is what both the
independent second pass and the re-export path read a published file through.
`record_unit` stays `log_line`, which is the schema's const and what its
validator counts (non-blank lines). This is `sanitization v3`.

**Full source addresses are published, and that needs a recorded decision.**
This reverses the repository's default — the site masks addresses, `raw/` is
0700 because it is the only place full addresses exist, and `facts/` is kept
out of the web root because a hash of an IPv4 address is reversible — so
`deploy-xdpstats` refuses to enable the timer for the first time unless the
`dataset_privacy_signoff` input carries a reference (URL or issue/PR
reference) to the maintainers' recorded decision to publish them; the
reference is written to `~/xdpstats/publisher.privacy-approved` on the relay
and to the run summary. A refusal leaves **both** switches off — the publish
switch is written as `0` before the first gate and only turned on together
with the timer (see *The switch is only ever on where the timer is enabled*
below). A relay whose timer was enabled before the gate
existed gets a `::warning::` instead — the deploy cannot retroactively gate
it. The user-facing statement of what is published, the limits on reading an
address (shared, reassigned, spoofed, not an attacker identity), and how to
ask for removal is
[nhp-dataset's PRIVACY.md](https://github.com/OpenNHP/nhp-dataset/blob/main/PRIVACY.md);
retention is nhp-server 14 days / 256 MiB, the relay's raw cache 90 days, and
a published day for as long as that repository exists, with removal affecting
`HEAD` and future exports only (a history purge is a maintainer's manual
`git filter-repo`). A masked or keyed-hash form was considered and not adopted:
the dataset's own `PRIVACY.md` and `METHODOLOGY.md` state that cross-day
correlation and attribution need the full address, and a masked value is not an
address the exporter's value rules accept.

**Why it is time-critical.** The raw cache is the only copy of the full source
IPs anywhere, and `xdpstats-collect.sh` prunes it at 90 days while nhp-server
itself keeps 14 days / 256 MiB. A day that is not published is a day that
becomes unrecoverable.

**A day is published only once its cached copy is known to be the whole day,
not merely a day in the past.** The collector pulls hourly
(`OnCalendar=*-*-* *:20:00`), so yesterday's cache file is normally the copy
taken at 23:20 and only becomes final after the 00:20 run; when that run does
not land — the server is mid-deploy, the SSH pull fails, the collector lost its
lock — the 01:10 publisher run (or any hour, since the timer is
`Persistent=true` and fires immediately on a catch-up or a first enable) would
export a day missing its last ~40 minutes with a manifest that says
`"coverage": "complete"`, because nothing in the log text shows a missing
tail: `dayFlags` only sets `partial` for a restart or an exhausted budget. The
dataset's history would keep that truncated version for ever, mislabelled,
with the full day committed on top of it by a later run.

- The collector therefore stamps every sidecar
  (`raw/<source>/<prefix>-<day>.log.gz.meta`) with a third field, `verified_at`
  — the UTC epoch second at which the cache was last **confirmed** to equal the
  server's file: after a pull, and after a past day is found unchanged
  (`write_meta` in `xdpstats-collect.sh`). The cache file's own mtime cannot
  carry this: it is pinned to the remote log's last write, which is always
  inside the day. **A pull's stamp is taken before that source's `list` call,
  not when the transfer finishes**: it answers "what is the earliest moment
  these bytes could have been read", so a pull of today's log that starts at
  23:59:3x and is written at 00:00:0x is stamped with the day it started in
  and cannot pass the finished-day gate. Stamping at completion was the bug —
  the next hourly run usually repairs it (the remote is larger, so it
  re-pulls), but when that run does not land the 01:10 publisher run commits a
  truncated day as `complete`, permanently. The "cached, skip" path stamps the
  moment of the confirmation and only ever applies to a day already in the
  past.
- `day_finality` (`xdpstats-publish.sh`) publishes a day from the raw cache
  only when `verified_at` is at or after `<day+1>T00:00:00Z`; a past day's log
  cannot grow any more, so that confirmation means the cache is the finished
  day. A day without one — no sidecar, a sidecar from an older collector, a
  verification from inside the day — is **skipped, not refused**: the reason
  goes to `publish.log`, nothing is written to `publish.failed`, the run exits
  0, and the next collector tick (or the deploy, which runs the collector once)
  confirms it.
- `--re-export <day>` from the raw cache passes the same gate (a per-day
  refusal naming the reason). The fallback that re-sanitizes the *published*
  file makes no claim about the cache and is not gated.
- `--allow-unfinal` publishes such a day anyway, labelled `partial` through
  the exporter's new `-incomplete` flag (`dayFlags`). It is a flag and not an
  environment setting so it can never be inherited from
  `/etc/nhp-xdpstats-dataset`. No new manifest flag value is introduced: the
  schema is closed, so the vocabulary stays `partial` / `restart`.
- A day published as `partial` by `--allow-unfinal` is upgraded to `complete`
  by an ordinary run once the cache is confirmed, even though the bytes are
  unchanged: the "already published" skip now compares the manifest's
  `coverage` as well as the uncompressed sha256, so identical data cannot pin
  a stale label.
- `--stage-only` is not gated (it publishes nothing), but a staged day whose
  cache is not known to be final is staged, and printed, as `partial`.
- A cached day **older than the server's 14-day retention** can never be
  confirmed again; it stays unpublished until `--allow-unfinal` is passed.

**All sanitization is in Go, none in the shell script.**
`xdplog-report export` (new subcommand, `endpoints/xdplog-report/export*.go`,
standard library only) applies:

- the component id (the host's own hostname, on every line) is replaced
  unconditionally with the constant `nhp-server`;
- the `DST=` token is removed from every event line — it is always this host's
  own address;
- a line whose `SRC` is one of **our own** addresses is dropped whole and
  counted; same for an address on the **removals** list;
- **every `[NHP-PASS]` event is dropped whole**, decided on the tag alone
  before any other field is read, so no PASS reason can be added back by a
  future build. The filter writes a PASS line for every knock-shaped datagram
  on the knock port (`REASON=NHP_DEFAULT`, `NHP_RELAY` for a relayed one),
  which includes the knocks of people who legitimately use the demo: they are
  third parties, so neither deny list can tell them from anybody else, and
  publishing their addresses and the times they knocked as attack telemetry —
  in a repository whose git history keeps them after a removal — is not
  something the dataset may do. `[NHP-STAT]` PASS aggregates carry counts only
  and are still exported; a day published by an earlier build is redone with
  `--re-export <day>`;
- a budget line keeps only `EVENT_LOG_BUDGET_EXHAUSTED BYTES=<n>` — the free
  text after it is not something the exporter has read;
- a line with an unknown tag, an unknown key or a malformed value is counted,
  and by default (`-strict`) **refuses the whole day**: an unrecognised field
  in a future build may carry something nobody has looked at;
- source addresses are otherwise kept **verbatim** (compressed and expanded
  IPv6, IPv4-mapped, all of it).

Then an **independent** second pass (`validateExported`) re-reads the file on
disk with only the deny lists in hand: every line must be a JSON record this
exporter could have written (`decodeRecord`), parse, carry the constant
component id, hold no `DST`, hold no PASS event, hold only whitelisted keys
with well-formed values, hold no own or removed address in any position, and
match no `host:` / `re:` / address text rule — the text rules running over the
*decoded* fields, so a hostname written as a JSON escape is still scanned. Any violation deletes the output,
exits **3** and prints only the line number and the rule name — never the
content. An empty deny list is refused outright.

**The deny list** is `deploy/config-templates/xdpstats/deny.txt`, rendered by
`deploy-xdpstats` with the six current host addresses plus the VPC subnet,
`169.254.0.0/16`, `host:.opennhp.org`, an EC2 instance-id regex and an
`ip-10-…ec2.internal` regex, and installed at `~/xdpstats/deny.txt`. The
deploy gate refuses a render that is missing any current address or still has
an unrendered variable. Historical addresses of replaced instances must be
added by hand — the cache goes back 90 days.

**Idempotency is the repository's HEAD, not a local state file.** A day is
skipped when the sha256 of the *uncompressed* staged file equals that of the
published one and its manifest exists, so a different gzip implementation
cannot turn an identical day into a new commit. Pushes race the dataset's
`aggregate-data` bot by design, so a rejected push is retried with
`git pull --rebase` (3 attempts).

**Removals are private to the relay, and never read out of the dataset
repository.** The list is `XDPSTATS_DATASET_REMOVALS` (default
`~/xdpstats/removals.txt`, 0600, outside the clone; one IP or CIDR per line, `#`
comments). It used to default to `removals.txt` **inside `nhp-dataset`**, which
published the requester's own address, permanently, in a repository whose
history is never purged, labelled as someone who asked to be removed — more
than the telemetry it was removing. The publisher now **refuses** a removals
path inside the clone, and refuses to run at all while the clone's own
`removals.txt` still carries entries (ignoring it would silently stop applying
requests somebody made); a comment-only in-repo file is merely logged and
ignored. **A list that exists but cannot be read stops the whole run** (and the
`--staged-day` gate): passing the day to the exporter without `-removals`
because the file is root-owned would publish the requester's address with
neither the sanitizer nor the post-copy `-check` pass ever seeing the list, and
every other privacy control here fails closed; a path that does not exist at
all is still fine. That also takes the list out of the reach of anyone who can push to
`nhp-dataset`'s unprotected `main`, where a `re:` rule or `0.0.0.0/0` would
have been trusted input. A request is honoured for new exports immediately, and
for a published day with `xdpstats-publish.sh --re-export <day>` — from the raw
cache when it still has the day, otherwise from the published,
already-sanitized JSON records (the sanitizer is idempotent, which is what
makes that safe). **This is a HEAD-level removal**: git history keeps the old blob,
exactly as `nhp-dataset`'s `PRIVACY.md` says, and a thorough purge is a
maintainer's manual `git filter-repo`.

**A routine deploy does not touch publishing.** `XDPSTATS_DATASET_PUBLISH` in
`/etc/nhp-xdpstats-dataset` gates the run and the timer is a second switch, but
the workflow's `dataset_publish` input now has three values: **`keep` (the
default) leaves the relay's switch and timer exactly as they are**, `yes`
installs and makes sure publishing is on, and **`disable` is the one way to
stop it** (switch 0, timer disabled, review marker removed, relay's deploy key
left untouched so a key check can never block the one way to stop publishing). Turning publishing
off used to be the *default* behaviour of every deploy — both inputs defaulted
to `no` and the job ran `systemctl disable --now` — with nothing to report it
(`OnFailure` is deliberately unset), and turning it back on cost two more
deploys because the first daily run had already wiped `export/`.
`dataset_publish_enable` now only decides the **first** enable. `--stage-only`
is the one mode that runs with publishing off: it sanitizes the most recent
finished day, prints the manifest and the record count and commits nothing.

**The switch is only ever on where the timer is enabled.** A
`dataset_publish=yes` run does **not** write `XDPSTATS_DATASET_PUBLISH=1`
during the install. On a relay with no reviewed first day it writes `0` and
disables the timer *before the first gate*, and it writes `1` only in the two
branches that enable the timer — the already-reviewed branch and the final
enable after the key, sign-off and `--staged-day` gates — in the same remote
command that runs `systemctl enable --now`, rolling the switch back to `0` if
enabling fails. So a run that fails the sign-off check, and the ordinary
stage-for-review run, both leave the relay with **both** switches off. The
install used to write `1` as soon as `dataset_publish=yes`, before any gate,
which left every one of those runs with only the disabled timer between it and
publishing up to 90 days of full third-party source addresses on a manual
`systemctl start xdpstats-publish.service`; a relay left in that state by such
a run is repaired by the next `dataset_publish=yes` deploy. `--staged-day`
answers before the script reads the switch, so Gate 3 works with the switch at
`0`.

**Staging a day never enables the timer, and the first-day review happens
once.** A stage-for-review run leaves the publish switch at `0` as well as the
timer disabled. The timer is `Persistent=true`, so on a host where it has never run it
fires the moment it is enabled and publishes every completed day still in the
raw cache (up to 90) — not only the day that was reviewed. So a deploy with
`dataset_publish=yes` and `dataset_publish_enable=no` stages the most recent
finished day into `~/xdpstats/export/<day>/`, prints **no sanitized line** (each
carries a full third-party source address, and a workflow log is not a review
channel) and leaves the timer disabled; a later deploy with
`dataset_publish_enable=yes` refuses unless `xdpstats-publish.sh --staged-day`
succeeds, which it does only when a previous run staged a day on this host and
that file still validates against the current deny and removal lists. A normal
publish run wipes `export/`, which retires the staged day — so the gate is real
and an operator who has not looked at a staged day cannot enable the timer by
accident. Once a day *has* been reviewed, `deploy-xdpstats` writes
`~/xdpstats/publisher.reviewed`, and from then on `dataset_publish=yes` simply
leaves the timer enabled: the gate is a one-time review, not a tax on every
deploy. A relay found with the switch on and the timer enabled but no marker
(a host enabled before the marker existed) is adopted rather than sent back
through staging.

**A refusal is per day.** When the exporter refuses one day, that day is not
published, the refusal is named in `~/xdpstats/publish.failed`, and the run
carries on with the days after it, exiting non-zero at the end: an old day with
one unparseable line must not hold every newer, valid day hostage while they
age towards the 90-day prune. Only an infrastructure failure (git, a missing
binary or deny list) aborts the whole run.

**Credentials.** A dedicated ed25519 deploy key
(`nhp_dataset_deploy_private_key/_public_key` in `opennhp/demo`), write access
to `nhp-dataset` and nothing else, 0600 on the relay, with GitHub's host keys
pinned in `deploy/config-templates/xdpstats/github_known_hosts`
(`StrictHostKeyChecking=yes`, never TOFU). It cannot produce a Verified
commit signature, which `nhp-dataset`'s `CONTRIBUTING.md` asks for; the repo
has no ruleset and `main` is unprotected.

**The deploy key is checked against GitHub for write access on every install
that has the switch on, and it is not part of `--regenerate`.** A dry-run push
to a ref that does not exist runs for `dataset_publish=keep` too, and a key
GitHub does not accept for writing **fails the job** (`git ls-remote` is not
enough: `nhp-dataset` is public, so a deploy key registered without "Allow
write" passes it and then fails every nightly push): a rotated key whose public half was never registered used to leave a
green deploy and a relay that could not push, with `OnFailure` unset and the
days ageing towards the 90-day prune. A keep run with the switch on also emits
a `::warning::` when the last publish run failed
(`~/xdpstats/publish.failed` or a failed `xdpstats-publish.service`).
`regenerate_keys=yes` rotates the NHP, demoapp and stats-collector keys and
leaves this one alone.

**A rotation never replaces the key in use in the run that asks for it.**
`rotate_dataset_key=yes` (`generate-nhp-keys.sh --rotate-dataset-key`) writes
the new pair to `nhp_dataset_deploy_private_key_pending` /
`nhp_dataset_deploy_public_key_pending` in `opennhp/demo` and leaves the
active pair alone. The relay's `~/.ssh/nhp_dataset_key` is the last copy of a
key GitHub accepts, and the rotation run used to overwrite the secret and then
— in the same run — the relay, before anybody could register the new public
half, so the old key no longer existed anywhere. `deploy-xdpstats` promotes the
pending pair (into the active fields, removing the pending ones) **only after
a dry-run push from the runner succeeds with it** (write access), and installs
it then; a pending key that is not registered, or is registered without "Allow
write", is a `::warning::` and nothing is promoted or installed. As a second
guard, the install refuses to overwrite the relay's key when the relay already
holds a *different* one and a dry-run push with the new one fails: the step goes red with the relay's key untouched and still working.

**No manifest is signed.** `xdplog-report export` has `-sign-key` and
nhp-dataset can verify a detached ed25519 signature, but nothing passes a
signing key, none is installed on the relay and none is registered in
nhp-dataset's `vendors/opennhp/signing-key.pub`, so every manifest is
published with `"signature": null` (which the dataset accepts).
`generate-nhp-keys.sh` no longer generates `nhp_dataset_signing_private_key`;
an old value in `opennhp/demo` is left untouched, unused, and safe to delete.

**Known limits, by design.** `[NHP-STAT]` aggregates still contain the packet
counts of removed addresses (they cannot be subtracted from a total); the
`partial` / `restart` flags come from the sanitized file, so a day is
described by what is actually published; and a day's missing minutes (the
filter is detached across every deploy, crash and reboot) are listed in
`data/opennhp/COVERAGE.md`, which the publisher regenerates because the
manifest schema is closed and cannot carry a missing-day list.

### `opennhp/demo` schema

The secret is JSON; fields are added idempotently by scripts and workflows.
Missing fields are auto-generated on the next `scripts/generate-nhp-keys.sh`
run (triggered by the `deploy-demo-v2` workflow).

| Field | Populated by | Used by |
| --- | --- | --- |
| `nhp_server_private_key` / `_public_key` | `scripts/generate-nhp-keys.sh` | server `config.toml`; peer tables on ac/relay |
| `nhp_ac_private_key` / `_public_key` | same | ac `config.toml`; peer table on server |
| `nhp_relay_private_key` / `_public_key` | same | relay `config.toml`; peer table on server |
| `nhp_agent_private_key` / `_public_key` | same | native nhp-agent clients; `agent.toml` on server |
| `nhp_jsagent_private_key` / `_public_key` | same | cluster 1 `endpoints/js-agent/` demo identity (rendered into `config.json` `clusters[0]` at deploy time); trusted by server cluster 1 only |
| `nhp_jsagent_sm2_public_key` | same (derived via `--both`) | SM2 peer entry in `server/agent.toml`; lets cluster 1 js-agent knock in gmsm mode |
| `demoapp_key_envelope_key` | `scripts/generate-nhp-keys.sh` (idempotent; generated via `openssl rand -base64 32` on first run) | demoapp `config.toml` `KeyEnvelopeKey`; AES-256 master that wraps each user's NHP private key at rest |
| `demoapp_session_key` | same | demoapp `config.toml` `SessionKey`; signs the session cookie |
| `cloudflare_api_token` | manually provisioned once | Terraform + certbot DNS-01 (`Zone:DNS:Edit` + `Zone:Zone:Read`) |
| `cloudflare_zone_id` | same | Terraform DNS records for `opennhp.org` |
| `stealth_ca_cert` | `infra-demo action=apply sync_stealth_ca=true` (authorized provisioning/rotation from `STEALTH_CA_CERT`) | `tls_locally_signed_cert.demo_nhp` |
| `stealth_ca_key` | `infra-demo action=apply sync_stealth_ca=true` (authorized provisioning/rotation from `STEALTH_CA_KEY`) | `tls_locally_signed_cert.demo_nhp` |
| `ssh_deploy_private_key` | manually bootstrapped (see `terraform/demo/RUNBOOK.md`); never enters Terraform state | CI SSH into EC2 hosts |
| `ssh_deploy_public_key` | derived in CI via `ssh-keygen -y` and passed as `TF_VAR_deploy_public_key` | `aws_key_pair.deploy` → `ec2-user` authorized keys |
| `ssh_host_keys` | `infra-demo` workflow on `apply` | CI `known_hosts` for strict host key checking |
| `stats_collector_ssh_private_key` | `scripts/generate-nhp-keys.sh` (idempotent; ed25519 via `ssh-keygen -t ed25519 -N ""`) | relay host's `~/.ssh/stats_collector_key` (installed by `deploy-xdpstats`); used by `xdpstats-collect.sh` to pull from nhp-server |
| `stats_collector_ssh_public_key` | same | nhp-server's `~ec2-user/.ssh/authorized_keys` (appended by `deploy-server` with `command=…/nhp-xdplog-export.sh`,no-*); verified to match the private half before install |
| `nhp_dataset_deploy_private_key` | `scripts/generate-nhp-keys.sh` (idempotent; ed25519 via `ssh-keygen -t ed25519 -N ""`; **not** rotated by `--regenerate`, and `--rotate-dataset-key` does not overwrite it — it writes the `_pending` pair below) | relay host's `~/.ssh/nhp_dataset_key` (installed by `deploy-xdpstats`); pushes sanitized XDP logs to `OpenNHP/nhp-dataset` |
| `nhp_dataset_deploy_public_key` | same | registered **by hand** on `OpenNHP/nhp-dataset` as a deploy key with write access (see `terraform/demo/RUNBOOK.md`); verified to match the private half before install, and verified against GitHub for **write access** (a dry-run push, not `git ls-remote`) on every install that has publishing on |
| `nhp_dataset_deploy_private_key_pending` / `nhp_dataset_deploy_public_key_pending` | `scripts/generate-nhp-keys.sh --rotate-dataset-key` (the new pair; never touches the active fields) | **not** installed. `deploy-xdpstats` runs a dry-run push with it from the runner and, only if GitHub accepts it for writing, promotes it into the active fields and removes both pending fields; otherwise a `::warning::` and nothing changes |

> Cluster 2 has been decommissioned. The corresponding fields
> (`nhp_jsagent2_*`, `nhp_server2_*`, `nhp_ac2_*`) used to be listed here
> alongside `nhp_jsagent_sm2_public_key`. Legacy values may still be
> present in `opennhp/demo` for backwards compatibility but the
> deploy pipeline no longer reads or writes these keys, no Terraform
> resources reference them, and no config templates render them. Safe to
> delete from `opennhp/demo` if desired (does not affect any running
> cluster 1 host); the deploy script tolerates the field being absent.

### Key-generation flow

`scripts/generate-nhp-keys.sh`:

1. Reads existing values from `opennhp/demo`.
2. Uses each daemon's `keygen --curve --json` to fill any missing pair.
3. Writes the merged object back to `opennhp/demo` (preserving unrelated fields).
4. Renders `deploy/config-templates/` via `envsubst` into `deploy/configs/` for
   scp to the hosts.

Pass `--regenerate` to the script (or `regenerate_keys=yes` on the workflow) to
force a full rotation. This breaks every registered agent/ac/relay until their
peer tables are redeployed in lockstep, so use sparingly.

### Release process (release-please) and the version files

The repository carries two version axes, and they must not drift apart:

- **`.release-please-manifest.json`** — the released version, bumped by
  release-please on every release.
- **`nhp/version/VERSION`** — the build version, read by the `Makefile`
  (`VERSION = $(shell cat nhp/version/VERSION).$(TIMESTAMP)`), by
  `endpoints/js-agent/vite.config.ts` (the SDK's `__SDK_VERSION__` define) and
  by `docker/Dockerfile.demoapp`. **The public pages render this one**: the
  `SDK v…` badge on agent.opennhp.org, the version line on reg.opennhp.org and
  the footer on demo.opennhp.org.

`release-please-config.json` keeps them together: the release's
`version-file` is `nhp/version/VERSION` (rewritten wholesale with the new
version) and `extra-files` carries `endpoints/js-agent/package.json` and
`package-lock.json`. The release type is `simple` rather than `go` because the
`go` strategy's `version-file` support rewrites a `const Version = "…"` line in
a Go source file, not a plain version file.

**The `release-please` workflow must not pass a `release-type` input to the
action.** The action only reads `release-please-config.json` when that input is
absent; with it set, the action runs in "simple" mode, ignores the config file
entirely, and the version files silently stop being updated.

`scripts/check-version-sync.sh` (run in CI as `Check version sync`, and locally
as `make check-version-sync`) is the guard: it asserts that
`nhp/version/VERSION` and `endpoints/js-agent/package.json` both equal the
released version, and that `release-please-config.json` is valid and still
points at `nhp/version/VERSION`.

## Protocol Flow

1. Agent sends encrypted knock (`NHP_KNK`) to Server
2. Server validates, sends operation request (`NHP_AOP`) to AC
3. AC opens firewall, responds (`NHP_ART`) to Server
4. Server sends acknowledgment (`NHP_ACK`) with access info to Agent
5. Agent can now access the protected resource through AC

CVE-2026-98432 containment is mirrored in all three demo userdata scripts and
the matching `deploy-demo-v2` jobs. All three instances ignore `user_data` drift;
keep each existing-host deploy step in sync with its new-host bootstrap.
