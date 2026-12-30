# Demo Terraform Runbook

## Isolated Server or AC rehearsal

Use **Demo Infrastructure** for one candidate at a time. Reserve the window
through cleanup. The public subnet assigns a temporary address. The candidate
uses the existing deploy public key and startup template. Its separate security
group permits outbound TCP 443 and has no inbound rules. It has no instance
role, service address, or DNS record. Live hosts have wider outbound access.
If a package download fails, check the mirror protocol before you diagnose a
kernel fault. Keep the outbound restriction in place. Do not direct customer traffic to it.

**Emergency port rollback during a rehearsal.** If a live filter detaches,
keep the candidate. Revoke any temporary candidate SSH rule first. Select
`keep-server` for a Server candidate or `keep-ac` for an AC candidate, regardless
of which live filter failed. If a failed launch left only the candidate group,
verify that no candidate instance exists in state or EC2. Use
`keep-group-server` or `keep-group-ac` for that group instead. Untick the affected live port option or both
options. Keep the other settings unchanged. Retain, review and apply the exact
plan in one cycle. Require removal of only the four broad rules per affected
group. Check the live rules immediately. All existing candidate resources must stay
unchanged. Do not wait for candidate cleanup to close live ports.

1. Select `plan`, `retain_plan` and `rehearsal=server` or `ac`. Set both port
   inputs to the current live values. Keep CA sync and Relay operations off.
2. Review the private binary and JSON as for any retained plan. Require only
   one new rehearsal group and one new rehearsal instance. Check the owned
   image, startup controls, encrypted root and group binding. Check all live
   resources and outputs for changes. Stop if any change.
3. Use `apply` with the same commit, role and port settings, the exact
   `reviewed_plan` reference and confirmation. Record the instance, volume,
   group and interface IDs. The live SSH trust record must stay unchanged.
4. Verify host keys independently before SSH. Use only separately authorized
   temporary SSH access on the candidate group. Check cloud-init, the running
   and default kernel, owning RPM, boot files, containment and MPTCP policy.
   A boot does not prove service recovery. Do not copy live credentials or
   start a duplicate service identity on a networked host.
5. Remove temporary access and verify zero ingress. Repeat the retained plan,
   full review and exact apply with `remove-server` or `remove-ac`. Require
   deletion of only the recorded instance and group, or only the group if
   launch failed before instance creation. Verify removal of the instance,
   root volume, network interface and group. Check live hosts and addresses.

If a step fails, reconcile actual resources and state before continuing.
Never use a default apply or a stack destroy for cleanup. The workflow rejects
ordinary plans that could remove an active candidate. This includes automatic
push plans and stack destroy. Regenerate retained plans from earlier commits before use.
Update the rehearsal image and rendered startup
hashes in the plan check when you review an image or startup change.

## Server and AC recovery archive check

Run this read-only check on the trusted operator workstation with Python
3.11 or later and GnuPG. Use the encrypted backup for **one** role and the
ciphertext SHA-256 from the independent backup receipt. Keep the backup and
build manifest private. Verify the GitHub build archive digest and exact
deployment commit before preparing the manifest. Do not derive expected
binary hashes from the recovery backup.

Keep the encrypted archive at or below 256 MiB. For a live Server in WAL
mode, use the SQLite backup API to capture all committed writes. Close the
destination and reopen **only the snapshot**. Run `PRAGMA journal_mode=DELETE`
on that copy and require the result `delete`. Check database integrity and
close the snapshot before archiving it. Never copy a live main file alone,
patch its header or change the live journal mode. For AC, any legacy
`etc/nhp_ebpf_xdp.o` must match the current AC XDP object.

Use a JSON object with a `hashes` field indexed by role. For `server`, include
the SHA-256 of `nhp-serverd` and `etc/nhp_server_xdp.o`. For `ac`, include
`nhp-acd`, `etc/nhp_ac_xdp.o` and `etc/tc_egress.o`. Each key is the path
relative to the role directory in the native build. Use lowercase hex values.

From the repository root, run the following command.

```sh
python3 deploy/scripts/check_demo_recovery.py "$role" "$encrypted_backup" "$receipt_sha256" "$build_manifest"
```

The check decrypts in memory. It compares the daemon and packet filters
and checks for required startup files. For Server, it also restores the SQLite
database in memory and checks integrity, any defined foreign keys and the
required columns in both identity tables. Keep enough free memory for the
archive, decrypted data and two database copies. It does not write service files, verify
live database consistency, verify all credentials, or permit a replacement.
Do not send backups or keys to CI or to an isolated boot candidate.
Before a protected restore, quiesce the original service and capture a
consistent final backup. Require the original identity, address and SSH
trust checks. Keep service traffic blocked until the correct XDP program
is attached to the receiving interface. Keep kernel containment active.
Do not use the Relay replacement operation for Server or AC.

## Stealth CA Security Model

The demo infrastructure includes a "stealth CA" for signing certificates for
internal hostnames (e.g., `demo.nhp`) that are not publicly resolvable. This
section documents the security implications.

### Trust Model

**Important:** The stealth CA private key is stored in Terraform state.

When `tls_locally_signed_cert.demo_nhp` signs a certificate using
`ca_private_key_pem = local.secrets["stealth_ca_key"]`, Terraform persists this
value (and all resource inputs) to the state file. Although the state bucket is
KMS-encrypted, anyone with `s3:GetObject` on the bucket or access to
`terraform show -json` can extract the CA root private key.

**Risk:** This CA can sign certificates for **any hostname**, not just
`demo.nhp`. If an attacker obtains the CA key and a victim trusts the stealth
CA, the attacker can perform MitM attacks against any HTTPS connection from
that victim.

### Mitigations

1. **Limit who trusts the stealth CA.** Only install the CA certificate on
   machines specifically intended for demo testing. Never install it on
   production systems or personal devices used for sensitive work.

2. **Restrict state bucket access.** Ensure only the minimum required IAM
   principals have `s3:GetObject` on the state bucket. Review access regularly.

3. **Use short-lived certificates.** The `demo.nhp` certificate validity is
   set to 2 years and Terraform is configured to rotate it 60 days before
   expiry during `terraform apply`. The 60-day window gives the monthly
   renewal workflow two scheduled chances to renew before expiry. This limits
   blast radius if state ever leaks, but the renewed certificate still must
   be redeployed to the EC2 host.

4. **Rotate the CA if state is compromised.** If you suspect the state bucket
   was accessed by unauthorized parties, generate a new CA keypair and update
   all clients that trust it.

### Alternative: Out-of-band signing

For higher security, consider signing certificates outside of Terraform:

```bash
# One-shot signing that never writes the CA key to state
openssl x509 -req -in demo_nhp.csr \
  -CA /path/to/ca.crt -CAkey /path/to/ca.key \
  -CAcreateserial -out demo_nhp.crt -days 730
```

Then import the signed certificate into Secrets Manager manually rather than
using `tls_locally_signed_cert`. This keeps the CA key entirely out of
Terraform state at the cost of manual certificate management.

### Renewal and deployment path

The `demo.nhp` certificate is not renewed by certbot on the EC2 host. Renewal
only happens when Terraform reevaluates `tls_locally_signed_cert.demo_nhp`
during `terraform apply`, after which the PEM files must be copied to
`/etc/nginx/certs/` on the AC instance.

The repository includes a scheduled GitHub Actions workflow,
`Renew demo.nhp Certificate`, that runs monthly to:

1. Execute a targeted Terraform plan/apply for the `demo.nhp` certificate resources
2. Read the refreshed `demo_nhp_cert` / `demo_nhp_key` outputs when the stealth CA is enabled
3. Deploy them to the AC instance and reload nginx, or remove stale `demo.nhp` nginx/cert files if the stealth CA has been disabled

If that workflow is disabled or fails repeatedly, re-run it manually before the
certificate reaches expiry.

### Stealth CA upload paths

The canonical path for syncing `stealth_ca_cert` and `stealth_ca_key` into AWS
Secrets Manager is the `infra-demo` workflow with `action=apply` and an
explicit `sync_stealth_ca=true` selection for authorized provisioning or rotation.

Use `scripts/upload-stealth-ca.sh` only for the initial bootstrap or an
emergency/manual re-sync when the GitHub workflow path is unavailable.

### opennhp/demo secret schema (stealth CA fields)

| Field | Populated by | Used by |
|-------|--------------|---------|
| `stealth_ca_cert` | `infra-demo` workflow (from GitHub Secrets) | `tls_locally_signed_cert.demo_nhp` |
| `stealth_ca_key` | `infra-demo` workflow (from GitHub Secrets) | `tls_locally_signed_cert.demo_nhp` |

---

## Review and apply an exact private saved plan

**Both full files contain the entire `opennhp/demo` secret**, including CA,
SSH, NHP, application and Cloudflare credentials, plus sensitive input variables.
Reviewers require authorization to read all those secrets; state-bucket access
alone is not review authorization. No new reader grants are added.

Before retention, an authorized bucket operator must merge the rule in
`reviewed-plan-lifecycle.json` into the bucket's existing lifecycle configuration
without changing other rules. Read back and review the full lifecycle config:
only `demo/reviewed-plans/` must be added; never expire Terraform state. The
helper refuses retention and restore unless the exact prefix has enabled
one-day current expiration and one-day noncurrent expiration, with no retained
noncurrent-version count. S3 schedules deletion after those periods; it is not
an immediate deletion guarantee. The current bucket has no lifecycle config, so
this is a separately reviewed operator prerequisite, not an automatic mutation.

For changes that require full saved-plan review, dispatch `infra-demo` with
`action=plan`, `retain_plan=true`, `sync_stealth_ca=false` and the intended port
inputs. This writes the full sensitive binary and JSON into
`demo/reviewed-plans/<run>/<attempt>/` in `TF_STATE_BUCKET`. It requires all four
S3 public-access blocks, a non-public bucket policy, versioning and default KMS
encryption. The workflow logs only a reference containing run, attempt, manifest
object version and manifest SHA256. There are no public GitHub plan artifacts.
The AWS role needs existing state-bucket read/write, version-read, lifecycle-read
and KMS access.

An authorized state-bucket reader must download that exact `manifest.json`
version, verify its SHA256, then download **both** `tfplan` and `tfplan.json` at
the versions in the manifest and verify both hashes. Use a private directory
(`umask 077`); never copy file contents into GitHub, chat or public logs. Review
all full JSON changes, source, Terraform version, provider-lock hash, state hash,
secret VersionId read by the plan itself and port inputs. A secret change
between planning and retention refuses publication; a change before restore
also refuses apply. Keep the full files available for review until
the apply receipt is complete; remove these run-specific S3 object versions and
local copies when the release no longer needs them. Do not delete state objects.

Require the DNS adoption report to be clean. If it reports missing/adoptable
records, fix that through a separate reviewed normal workflow and then create a
new retained plan. A failed new-host/port gate deliberately retains no plan.
Provider lock hashing binds what init resolved on the plan runner; the lock file
is not committed here. A newer provider resolution fails closed and requires a
fresh plan/review.

After approval, dispatch `action=apply`, `confirm=confirm`, `reviewed_plan` set to
the **exact logged reference JSON**, the same source ref and port inputs, and
`sync_stealth_ca=false`. This restores only the reviewed object versions, checks
all hashes and custody against the current runner, and verifies that the binary
and full JSON agree. It skips both re-planning and DNS adoption. The existing
new-host and live-XDP gates still run; Terraform also refuses stale saved state.
A mismatch requires a new retained plan and review. Normal apply post-steps
still run, including SSH host-key collection; this path is not a runtime or
identity deployment approval.

## One-time migration: SSH deploy key out of Terraform state

Until this migration runs, the SSH deploy private key is stored in plaintext
inside Terraform state (`tls_private_key.deploy.private_key_openssh`). Anyone
with read access to the state bucket can recover it.

After this migration:
- Terraform only holds the **public** key (passed in via
  `TF_VAR_deploy_public_key`).
- The **private** key lives only in AWS Secrets Manager
  (`opennhp/demo` → `ssh_deploy_private_key`).
- Future `terraform apply` runs never read or write the private key.

The migration **does not rotate** the keypair — it only relocates ownership.
The same public key stays registered with EC2; SSH access is uninterrupted.

If you suspect the existing private key is compromised (it has been in state
for a while; assume any historical state-bucket reader has a copy), rotate
**after** this migration completes — see "Rotation" below.

### Prerequisites

- AWS CLI configured against the demo account, with
  `secretsmanager:GetSecretValue` and `secretsmanager:PutSecretValue` on
  `opennhp/demo`.
- `terraform` ≥ 1.10, `jq`, `ssh-keygen`, `gh` (GitHub CLI) on PATH.
- `cd terraform/demo`
- `terraform init -backend-config="bucket=$TF_STATE_BUCKET" -backend-config="region=us-east-2"`

### Step 1 — Derive the public key from the existing private key

```bash
PRIV=$(mktemp) && chmod 600 "$PRIV"
trap 'shred -u "$PRIV" 2>/dev/null || rm -f "$PRIV"' EXIT

aws secretsmanager get-secret-value \
  --secret-id opennhp/demo --region us-east-2 \
  --query SecretString --output text \
  | jq -r '.ssh_deploy_private_key' > "$PRIV"

PUB=$(ssh-keygen -y -f "$PRIV")
echo "$PUB"
```

Sanity-check: this string should match the `public_key` field on the existing
`opennhp-demo` keypair in EC2:

```bash
aws ec2 describe-key-pairs --key-names opennhp-demo --include-public-key \
  --region us-east-2 --query 'KeyPairs[0].PublicKey' --output text
```

If they don't match, **stop** — Secrets Manager and EC2 are out of sync, and
the migration would lock you out. Investigate before continuing.

### Step 2 — Drop the old resources from state

These are state-only operations; they don't touch AWS.

```bash
terraform state rm tls_private_key.deploy
terraform state rm aws_secretsmanager_secret_version.ssh_key_writeback
terraform state rm aws_key_pair.deploy
```

### Step 3 — Re-import the existing keypair under the new resource definition

```bash
export TF_VAR_deploy_public_key="$PUB"
# Plus the variables Terraform expects for any apply:
export TF_VAR_cloudflare_api_token="$(aws secretsmanager get-secret-value \
  --secret-id opennhp/demo --region us-east-2 --query SecretString --output text \
  | jq -r '.cloudflare_api_token')"
export TF_VAR_cloudflare_zone_id="$(aws secretsmanager get-secret-value \
  --secret-id opennhp/demo --region us-east-2 --query SecretString --output text \
  | jq -r '.cloudflare_zone_id')"

terraform import aws_key_pair.deploy opennhp-demo
```

### Step 4 — Verify drift is zero

```bash
terraform plan
```

Expected: **No changes**. If Terraform wants to recreate `aws_key_pair.deploy`
or any `aws_instance`, **stop** and reconcile — replacing the keypair forces
EC2 instance replacement, which takes the demo offline. Recreating an instance
also blanks any state your demo has accumulated (logs, generated keys on disk,
etc).

### Step 5 — Commit and push

The repo's `infra-demo` workflow now reads the private key from Secrets
Manager, derives the public key with `ssh-keygen -y`, and passes it via
`TF_VAR_deploy_public_key`. After Step 4 shows zero drift, future CI applies
should be no-ops on the keypair.

---

## Rotation (separate, optional, manual)

Run this only when you're sure you want to invalidate the existing private key
(e.g., after the migration above, to clear the historical exposure window).
**Do not automate this** — a mistake locks you out of every demo host.

### Step R1 — Generate a fresh keypair locally

```bash
NEW_PRIV=$(mktemp) && chmod 600 "$NEW_PRIV"
trap 'shred -u "$NEW_PRIV" "${NEW_PRIV}.pub" 2>/dev/null || rm -f "$NEW_PRIV" "${NEW_PRIV}.pub"' EXIT

ssh-keygen -t ed25519 -f "$NEW_PRIV" -N "" -C "opennhp-demo-deploy-$(date -u +%Y%m%d)"
NEW_PUB=$(cat "${NEW_PRIV}.pub")
```

### Step R2 — Append the new public key to authorized_keys on every host

Use the **current** key (still valid) to add the new one. Do **not** remove
the old one yet.

```bash
OLD_PRIV=$(mktemp) && chmod 600 "$OLD_PRIV"
aws secretsmanager get-secret-value \
  --secret-id opennhp/demo --region us-east-2 \
  --query SecretString --output text \
  | jq -r '.ssh_deploy_private_key' > "$OLD_PRIV"

# Repeat for SERVER, AC, RELAY public IPs (use Terraform outputs)
for HOST in $SERVER_IP $AC_IP $RELAY_IP; do
  ssh -i "$OLD_PRIV" ec2-user@"$HOST" \
    "echo '$NEW_PUB' >> ~/.ssh/authorized_keys"
done
```

### Step R3 — Verify the new key works

```bash
for HOST in $SERVER_IP $AC_IP $RELAY_IP; do
  ssh -i "$NEW_PRIV" -o StrictHostKeyChecking=yes ec2-user@"$HOST" \
    'echo OK from $(hostname)'
done
```

If any host fails, **stop**. Re-run Step R2 for that host. Do not proceed
until every host responds with `OK`.

### Step R4 — Swap the keypair in EC2 / Terraform

```bash
# Drop and re-import with the new public key.
terraform state rm aws_key_pair.deploy
aws ec2 delete-key-pair --key-name opennhp-demo --region us-east-2
aws ec2 import-key-pair --key-name opennhp-demo \
  --public-key-material "fileb://${NEW_PRIV}.pub" --region us-east-2

export TF_VAR_deploy_public_key="$NEW_PUB"
terraform import aws_key_pair.deploy opennhp-demo
terraform plan   # expect: no changes
```

### Step R5 — Rotate the secret in Secrets Manager

```bash
SECRETS=$(aws secretsmanager get-secret-value \
  --secret-id opennhp/demo --region us-east-2 \
  --query SecretString --output text)
NEW_PRIV_PEM=$(cat "$NEW_PRIV")
UPDATED=$(echo "$SECRETS" | jq --arg k "$NEW_PRIV_PEM" '. + {ssh_deploy_private_key: $k}')
aws secretsmanager put-secret-value \
  --secret-id opennhp/demo --region us-east-2 \
  --secret-string "$UPDATED"
```

### Step R6 — Remove the old key from authorized_keys on every host

Use the **new** key now.

```bash
OLD_PUB=$(ssh-keygen -y -f "$OLD_PRIV")
for HOST in $SERVER_IP $AC_IP $RELAY_IP; do
  ssh -i "$NEW_PRIV" ec2-user@"$HOST" \
    "grep -vF '$OLD_PUB' ~/.ssh/authorized_keys > ~/.ssh/authorized_keys.new \
     && mv ~/.ssh/authorized_keys.new ~/.ssh/authorized_keys"
done
```

Verify CI still works by running the `deploy-demo-v2` workflow.

## nhp-ac in eBPF/XDP mode

`deploy/config-templates/ac/config.toml` ships `FilterMode = 1`, so the demo AC
enforces its per-knock whitelist with XDP ingress + TC egress instead of
iptables+ipset. Several operational consequences.

### The demo AC is not the AC the byte-order bug applies to

`deploy/config-templates/ac/config.toml` also ships `IpPassMode = 0`
(`PASS_KNOCK_IP`), which is the default. Only `IpPassMode = 1`
(`PASS_KNOCKIP_WITH_RANGE`) writes the two whitelist shapes that
GHSA-j2qp-fw3h-rpfh was about — `src_port` (peer + port) and `port_list`
(peer + a wildcard port range) — and only under `FilterMode = 1`. The demo
writes neither, so its behaviour is unchanged by that fix and by the
`Changed` entry that comes with it: a knock here opens a port for the peer
that knocked, through the `spp` key, and that key was never affected.

Do not read the demo's health as evidence about an AC that runs with
`IpPassMode = 1`: the two modes do not write the same keys, and only the
second one was affected.

### The host's own traffic

Everything the AC's own processes send still has to be answered: the answer
comes back in, and the ingress program has to admit it. UDP and TCP are
covered twice — by the `conn_track`, where `tc_egress.c` records every flow
the host opens, and by the kernel's socket table as a backstop for a socket
bound to a fixed port below the ephemeral range. ICMP has neither a port to
key a connection on nor a handshake to bind one to, so it is tracked
separately:

* `tc_egress.c` records every echo request the host sends in the `icmp_echo`
  map, keyed by the peer's address and the identifier on the wire, with a
  30-second expiry (`NHP_ICMP_ECHO_TTL_NS`).
* The ingress program admits an echo reply only if that record exists and has
  not expired, and counts it as `PASS_HOST_ECHO`. A reply with another
  identifier, or from another peer, is still dropped.

The practical effect is that `ping` on the AC still works, which is also how
the AC's own reachability is checked. Two consequences are worth knowing:

* The record lives for 30 seconds, so a ping answered later than that is
  dropped. The kernel's own 10-second reply timeout is well inside it.
* **ICMPv6 echo is not admitted at all.** The IPv6 tree passes ND, MLD and
  PTB only — the same as the server's — so a v6 ping from the host is dropped
  even though the v4 one is answered.

Without the `icmp_echo` map an echo reply would have to be passed
unconditionally, which with the security group open is a standing bypass into
the host from anywhere; admitting it on the whitelist entry alone would
instead break the host's own diagnostics.

### Kernel prerequisite: >= 6.6

`endpoints/ac/ebpf/ebpfegine.go` attaches the egress program with
`link.AttachTCX`, i.e. the kernel TCX / `bpf_mprog` API added in Linux 6.6, and
there is no fallback. AL2023 AMIs still boot 6.1 by default.

Both paths onto a new enough kernel are automated; **no manual step is needed
for the cutover**:

* **Fresh instances** — `terraform/demo/userdata/ac.sh` installs `kernel6.12`,
  points the default boot entry at it with `grubby --set-default` and reboots
  at the end of first boot.
* **The long-lived AC** — userdata runs once per instance, and
  `aws_instance.ac` is pinned twice over so an edit to `userdata/ac.sh` cannot
  disturb the running host: it leaves `user_data_replace_on_change` at its
  default `false` (replacing that host would drop its EIP association and
  deployed state) **and** carries `lifecycle { ignore_changes = [user_data] }`.
  Both are load-bearing — without the `ignore_changes`, the AWS provider
  applies a `user_data` change in place, which stops and starts the instance
  for no benefit (cloud-init still will not re-run the script). With them,
  `terraform apply` neither re-runs userdata nor bounces the AC. The
  `deploy-ac` job therefore does the upgrade itself: it reads `uname -r` before
  touching the host, and if the kernel is older than 6.6 it runs
  `dnf install -y kernel6.12` and pins it with `grubby --set-default` — both
  *before* anything else on the host is touched, so a failed install aborts the
  deploy with the host exactly as it was. The
  reboot follows later, once the fail-closed backstop is installed and
  `tcp/443` is closed; the job then waits up to 10 minutes for the host to come
  back **on a >= 6.6 kernel**, and `nhp-ac-backstop-boot.service` (below)
  re-closes the port before the network comes up on the other side.

Installing 6.12 is not enough on its own — it has to stay the **default boot
entry**, or the host keeps running fine until the next reboot (maintenance, an
EC2 retirement event, a crash) and then comes up on 6.1 with the TCX attach
failing and the backstop holding `tcp/443` shut, with no deploy running to
explain it. Two things keep that from happening:

* Every eBPF-mode deploy checks `grubby --default-kernel`, not just
  `uname -r`, and re-pins 6.12 if something moved it. A default that cannot be
  repaired fails the deploy.
* Once the host is running 6.12, the job removes the 6.1 `kernel` package
  (best-effort), because `/etc/sysconfig/kernel` ships `UPDATEDEFAULT=yes`: a
  routine `dnf upgrade` that pulls a newer 6.1 build would otherwise hand it
  the default again. `dnf` refuses to remove the running kernel, so this can
  only ever take the unused one.

If `kernel6.12` cannot be installed or pinned, or the host does not come back
on a new enough kernel, the job aborts with `tcp/443` closed and nothing cut
over. To recover by hand:

```bash
ssh nhp-ac   # via the relay jump host
sudo dnf install -y kernel6.12
sudo grubby --set-default "/boot/vmlinuz-$(rpm -q --qf '%{version}-%{release}.%{arch}\n' kernel6.12 | sort -V | tail -1)"
sudo grubby --default-kernel   # confirm it points at 6.12 before rebooting
sudo reboot
uname -r     # confirm the running kernel afterwards
```

Then re-run `deploy-demo-v2`. The alternative is to roll back: set
`FilterMode = 0` in `deploy/config-templates/ac/config.toml` and re-run.

### Fail-closed backstop

The XDP and TCX links are held in the daemon's memory only (package variables
in `ebpfegine.go`); only the *programs* are pinned under `/sys/fs/bpf`, which
keeps the objects alive but attaches nothing. Enforcement therefore ends the
moment nhp-acd exits, and `tcp/443` is open to the world in the AC security
group. `deploy/scripts/nhp-ac-backstop.sh` covers that gap with a small
netfilter chain, wired into the unit by the deploy job as
`/etc/systemd/system/nhp-acd.service.d/10-ebpf-backstop.conf`:

| hook | action |
| --- | --- |
| `ExecStartPre` | `up` — close tcp/443 before the daemon starts |
| `ExecStartPre` | `bpffs-prep` — `chgrp ec2-user` + `chmod 0770 /sys/fs/bpf` so the unprivileged daemon can pin (see below) |
| `ExecStartPost` | `wait-attach` — lift it only once the XDP program is attached; fail the unit otherwise |
| `ExecStopPost` | `up` — close it again when the daemon exits (stop, crash, restart backoff) |

So a stopped or crashed nhp-acd means the protected port is *closed*, not open.

The drop-in also sets `StartLimitIntervalSec=600` / `StartLimitBurst=10`. A
`wait-attach` failure fails the unit, and each retry (30s timeout + 5s
`RestartSec`) outlasts systemd's default 10s start-limit window, so without
this the daemon would retry a hopeless attach forever. The burst is
deliberately generous: a unit that hits its start limit stays `failed` — with
443 closed — until someone runs `systemctl reset-failed` or another deploy, so
a tight limit would turn a handful of transient crashes on an internet-facing
daemon into a standing outage. Ten attempts still burns the hot loop's budget
in about six minutes. If you do find the unit stuck there:

```bash
ssh nhp-ac
sudo systemctl reset-failed nhp-acd && sudo systemctl start nhp-acd
```

Netfilter rules do not survive a reboot, though, and the drop-in only runs when
the unit does — between the network coming up and nhp-acd's `ExecStartPre`,
nothing would hold the port. nginx (what actually listens on 443) starts in
parallel with nhp-acd and can win that race, and the kernel upgrade above
reboots the host from inside the deploy. The same job therefore also installs
`/etc/systemd/system/nhp-ac-backstop-boot.service`, a `oneshot` that runs
`nhp-ac-backstop.sh up` with `DefaultDependencies=no` and
`Before=network-pre.target`, i.e. before any interface is configured. It is
enabled in FilterMode 1 and **disabled and removed in FilterMode 0**: iptables
mode never calls `down`, so its unconditional DROP would sit in front of the
per-knock ACCEPTs and keep 443 dark after the next reboot.

```bash
systemctl status nhp-ac-backstop-boot.service   # "active (exited)" is the healthy state
```

Inspect or drive the backstop by hand on the host:

```bash
sudo /usr/local/sbin/nhp-ac-backstop.sh status
sudo /usr/local/sbin/nhp-ac-backstop.sh up               # close now
sudo /usr/local/sbin/nhp-ac-backstop.sh down             # lift the IPv4 chain
sudo /usr/local/sbin/nhp-ac-backstop.sh flush-guard-up   # park the raw-table DROP
sudo /usr/local/sbin/nhp-ac-backstop.sh flush-guard-down # remove it
```

The IPv6 chain installed by `up` is deliberately permanent: the XDP program
returns `XDP_PASS` for every IPv6 frame, so it does not filter IPv6 at all.

`up` re-reads the rules afterwards and exits non-zero if they are not actually
in the kernel (missing `iptables` binary, a lost `/run/xtables.lock` race), so
an `ExecStartPre` failure aborts the start instead of letting the daemon come
up behind a backstop that was never installed. Never read "backstop active"
from anything but a zero exit status.

### Capabilities: no CAP_DAC_OVERRIDE

In eBPF mode the unit runs with `CAP_BPF CAP_NET_ADMIN CAP_PERFMON` and nothing
else — no `CAP_SYS_ADMIN` and no `CAP_DAC_OVERRIDE`. Both are root-equivalent
as *ambient* capabilities on an internet-facing daemon and `NoNewPrivileges=`
does not mitigate either: `CAP_DAC_OVERRIDE` bypasses every file permission
check, so a compromised nhp-acd could write `/etc/cron.d/*`,
`~root/.ssh/authorized_keys` or the unit file itself. Its only job was pinning
into `/sys/fs/bpf` (systemd mounts it `0700 root:root`), which the drop-in's
second `ExecStartPre` — `nhp-ac-backstop.sh bpffs-prep` — now handles by
group-owning that one directory (falling back to a `mount -o remount` if the
kernel refuses `chgrp`/`chmod` on bpffs, and verifying the result either way).
If pins stop appearing under `/sys/fs/bpf` after a manual unit edit, check that
hook first:

```bash
stat -c '%A %U:%G' /sys/fs/bpf                            # want drwxrwx--- root:ec2-user
sudo NHP_BPFFS_GROUP=ec2-user /usr/local/sbin/nhp-ac-backstop.sh bpffs-prep
```

### Where nhp-acd logs

**Not journald.** `endpoints/ac/udpac.go` installs a file logger
(`log.NewLogger("NHP-AC", ..., <exe dir>/logs, "ac")`) as the global logger
before anything interesting happens, and `nhp/log/logger.go` only writes to
stdout when both the directory and the name are empty. So `journalctl -u
nhp-acd` shows systemd messages, one init line and Go panics — nothing else.
The real log is on the host:

```bash
ls -lt /home/ec2-user/nhp-ac/logs/          # ac-<date>.log, plus nhp_accept / nhp_deny
tail -f /home/ec2-user/nhp-ac/logs/ac-$(date -u +%F).log
```

The `deploy-ac` job reads that file (not the journal) to confirm the perf ring
buffer opened, and dumps both it and `journalctl` on every abort.

### The AC's per-packet logs, and what bounds them

The AC writes two per-packet logs besides its own, and both are bounded — a
bound matters here because, with the security group open to the whole
internet, every packet that reaches the filter is one somebody else chose to
send, and one sender is enough to fill the disk the daemon runs on.

| file | what it is | kernel bucket | daily budget | retention |
| --- | --- | --- | --- | --- |
| `nhp_ac_xdp-<date>.log` | the telemetry: `[NHP-DROP]` / `[NHP-STAT]` / `[NHP-SCAN]` | per class + a global cap, in the `nhp_event_rate` map | 64 MiB | 14 days, 256 MiB |
| `nhp_deny-<date>.log` | the older audit log: one line per dropped packet | per class + a global cap, in the same map's second bank of slots | 16 MiB | 14 days, 64 MiB for the audit family |
| `nhp_accept-<date>.log` | the older audit log: one line per admitted packet | as above | 16 MiB | as above |

The three points to remember:

- **A budget is a budget, and running out of it says so.** Each log gets one
  line saying so, of the shape `HH:MM:SS <id> [NHP-DENY] EVENT_LOG_BUDGET_EXHAUSTED
  BYTES=…` (the telemetry log's marker is `[NHP-STAT]`, which the published
  site's parser recognizes). After that the file stops growing for the rest of
  the day and starts again at the date rollover.
- **The totals stay exact.** The per-class counters in `[NHP-STAT]` count every
  packet the filter judged, budget or no, so a truncated log is a log with
  fewer lines, never with wrong numbers. The site's numbers come from those
  counters.
- **The audit logs are swept separately from the telemetry log, on purpose.**
  The collector pulls `nhp_ac_xdp-*.log` and the published site reads it, so
  the audit family has its own size cap and cannot evict the file the site
  depends on.

```bash
# is the AC's per-packet log over its budget today?
grep -h EVENT_LOG_BUDGET_EXHAUSTED /home/ec2-user/nhp-ac/logs/*.log
```

### The XDP object's name, and the rename transition

The AC's ingress object is `etc/nhp_ac_xdp.o`. It used to be
`etc/nhp_ebpf_xdp.o`; the source file was renamed with it
(`nhp/ebpf/xdp/nhp_ac_xdp.c`), and the program itself did not change.

Two things follow from a rename, and both are handled in the pipeline:

* **The daemon falls back.** A host upgraded in place still has
  `etc/nhp_ebpf_xdp.o` beside a binary that asks for the new name, so
  `acProgObjPath` (`endpoints/ac/ebpf/ebpfegine.go`) falls back to the legacy
  file and logs a `Warning` naming both paths. Without that fallback the AC
  would refuse to start and the fail-closed backstop would keep tcp/443 shut.
* **A config-only deploy ships the object under both names.** A deploy that
  does not replace the binary may be talking to a host that still runs a
  pre-rename `nhp-acd`, which knows the legacy name only. The deploy writes
  the verified object to `etc/nhp_ebpf_xdp.o` as well as to
  `etc/nhp_ac_xdp.o`, so whichever name the running binary asks for resolves
  to the object the verify gate accepted. The two are byte-identical, so
  there is no mixed pair (a new `tc_egress.o` beside a stale XDP object is
  what the loader refuses — see the next section). The next deploy that
  replaces the binary removes the legacy file again.

So `etc/nhp_ebpf_xdp.o` on the host is the transition copy, not a stale
artifact. To tell the two apart, look for the fallback warning in the
daemon's log: it names the legacy path only when the daemon actually loaded
it, which a host with both files never does (the new name wins).

### eBPF map pin mismatch at startup

`nhp-acd` loads two objects — `nhp_ac_xdp.o` and `tc_egress.o` — that share
pinned maps by name (`conn_track`, `nhp_config`, `knock_peers`, the
whitelists). The loader
validates map type, key size, value size and `max_entries` when the second
object reuses a pin, so a pin left over from a different build stops the AC
from starting with an error naming the map:

```
Failed to load and assign tc eBPF objects
... map "conn_track": ... incompatible with pinned map ...
```

Previously the map most likely to be named here was `spp`, because the TC
program wrote it; now that TC only reads the whitelists and writes
`conn_track`, the same class of failure shows up as a **`conn_track`** (or
`nhp_config`) error instead. It means the same thing and has the same fix —
the pins are stale:

```bash
ssh nhp-ac 'systemctl stop nhp-acd; ls -l /sys/fs/bpf/'
# nhp-acd calls CleanupBPFFiles() on start, which removes every pin it owns,
# so a plain restart normally clears it:
ssh nhp-ac 'sudo systemctl restart nhp-acd'
# if something else still holds them (an orphaned tc filter or xdp link):
ssh nhp-ac 'sudo tc qdisc del dev $(ip route | awk "/default/ {print \$5; exit}") clsact; \
            sudo ip link set dev $(ip route | awk "/default/ {print \$5; exit}") xdpgeneric off; \
            sudo rm -f /sys/fs/bpf/{conn_track,nhp_config,spp,src_port,sdwhitelist,port_list,protocol_port,icmpwhitelist,knock_peers,xdp_white_prog,tc_egress_prog}'
```

### What the knock window covers (and checking that it closes)

The knock's `OpenTime` governs **new flows**. A TCP session that was opened
while the knock was valid keeps running until it goes idle — a large download,
a WebSocket, a long-poll is not cut mid-stream when the window closes. That is
deliberate, and it is what `FilterMode = 0` does as well: the iptables baseline
(`docker/iptables_defaults_*.sh`) accepts `-m state --state ESTABLISHED` ahead
of the per-knock ipset, so expiry there blocks new connections only.

**UDP is not treated that way, and the difference is deliberate** — see the
UDP bullet below.

In eBPF mode the rule is enforced by `conn_track` (`nhp/ebpf/xdp/`):

* An admitted flow gets an entry keyed on the **full 4-tuple, including the
  peer's source port**. A new connection uses a new source port, misses
  `conn_track`, and has to satisfy the whitelist maps — which only user space
  writes, from the knock.
* **A TCP entry tracks the connection, not just the tuple**, and gets a
  refreshed idle window (`NHP_CT_TCP_IDLE_TTL_NS`, 1h) that every packet pushes
  forward. The peer picks its own source port, so a refreshed window alone
  would let a peer that knocked once pin a 4-tuple open forever and keep
  opening connections on it. So: only a **pure SYN** admitted by a whitelist
  creates an entry; a pure SYN never matches an existing entry and always goes
  back through the whitelists (this is what netfilter does — a SYN on a
  closed/TIME_WAIT conntrack becomes NEW, which `--state ESTABLISHED` does not
  match); a **FIN or an inbound RST** cuts the entry down to
  `NHP_CT_CLOSE_TTL_NS` (60s). An inbound RST does *not* delete the entry —
  XDP cannot tell a genuine RST from a spoofed one (no sequence check, and the
  kernel's RFC 5961 check runs after XDP), and deleting would let any off-path
  host that guesses the 4-tuple cut the session.
* **The close cut is not permanent, for the same reason.** An inbound FIN is as
  unverifiable as an inbound RST, so neither may shorten a session's window for
  the rest of its life — otherwise one spoofed packet would drop an SSH,
  WebSocket or long-poll session from 1h (or 180s for an AC-initiated flow) to
  60s and kill it on the first idle gap after that. The next packet of a flow
  that is still running restores its full window
  (`nhp_ct_close_ttl_refresh()`). The cut becomes permanent only once FINs have
  been seen in **both** directions, and the AC's own half is recorded by the TC
  egress program (`CT_FLAG_FIN_LOCAL`), which a peer cannot fake — so a real
  close still dies in 60s rather than lingering for an hour.
* **A UDP (or other non-TCP) entry is capped at the knock's remaining
  lifetime** — `min(NHP_CT_OTHER_IDLE_TTL_NS (120s), time left on the knock)` —
  and is **never refreshed** by an inbound packet. There is no handshake to
  bind such an entry to a single exchange, so a refreshed window would let a
  peer that knocked once keep a 4-tuple admitted indefinitely by sending one
  datagram every 120s, "any"-protocol resources (every port) included. Instead
  the entry ages out and the flow falls back through the whitelist lookups: it
  keeps going while the knock is live and dies with it. A long UDP session is
  therefore cut when `OpenTime` runs out, unlike a TCP one and unlike
  `FilterMode = 0`, where nf_conntrack keeps it up.
* The TC egress program writes `conn_track` only for connections the **AC
  itself** opens (dnf, certbot, NTP, its UDP channel to the nhp-server), and
  four gates keep it off knock flows: a reverse lookup of the ingress
  direction, TCP pure-SYN only, a UDP source port that must be inside the
  host's `net.ipv4.ip_local_port_range` (read at load time into the
  `nhp_config` map, and logged at startup) or one of the well-known client
  ports listed in `is_wellknown_client_port()`, and a UDP check that the peer
  holds — or has ever held — a knock for the port we are sending from. It never
  writes the whitelist maps.
* **`knock_peers` is what makes that last gate hold after expiry.** The gate
  cannot rely on the whitelist maps alone: XDP *deletes* a whitelist entry the
  moment a packet finds it expired, so by the time the AC answers a peer whose
  knock ran out there is nothing left in `spp` / `src_port` / `sdwhitelist` to
  find. The XDP program therefore records every non-TCP packet a whitelist
  admits in `knock_peers`, keyed on **peer address + the port on the AC +
  protocol**, and that record is never deleted (it is an LRU, and `nhp-acd`
  drops the pin at startup). It grants nothing — no packet is ever admitted
  because of it. It also covers the two knock shapes the whitelist lookups
  cannot be asked about (`port_list`, whose key wildcards the port range, and
  `protocol_port`, whose key has no peer address at all).
* **A record is never written for a port the AC owns as a client**, and that
  matters because the record never lapses: one written for, say, the source port
  of the AC's channel to the nhp-server would shut the egress gate on that
  channel for the life of the daemon. The TC program marks each entry it creates
  for a flow the AC opened with **`CT_FLAG_AC_CLIENT`** (`0x20`) when nothing at
  that moment said the peer was knock-gated on the port being sent from — for
  TCP the pure-SYN gate is proof by itself, for UDP it takes all five whitelist
  shapes and `knock_peers` coming up empty. XDP serves such a flow from the
  reverse lookup even while the peer's address holds a live knock, never
  deletes it on a `knock_peers` record, and records nothing when a whitelist
  admits a packet on that 4-tuple. So the two claims on a (peer, port,
  protocol) triple — the knock's and the AC's — are mutually exclusive, and
  whichever side got there first keeps it.
* An **egress** entry (`NHP_CT_EGRESS_IDLE_TTL_NS`, 180s) is refreshed by the
  AC's **own outgoing packets** only. For UDP, XDP deliberately does not
  refresh it from an inbound packet, so a peer cannot slide the window forward
  by itself — tighter than netfilter, which refreshes on either direction. An
  AC-initiated UDP flow therefore lives 180s past the moment the AC last spoke
  on it, which is what keeps the long-lived AC↔nhp-server channel up (see the
  next case). XDP also refuses to serve the reverse (egress) lookup at all to a
  peer that holds a **live `sdwhitelist` entry** or — for non-TCP — a
  **`knock_peers` record for the port**, so an egress entry that the gates
  missed can never become a second way in. In the `knock_peers` case the entry
  is **deleted** rather than just skipped: that record never lapses, so the
  entry could never serve anything again, and the AC's own sending would
  otherwise keep resurrecting it (the TC refresh path does not test expiry) as a
  permanent passenger in the `conn_track` dump. Both of those step aside for an
  entry carrying `CT_FLAG_AC_CLIENT` — that one *does* pre-date the knock by
  construction, so it is the AC's own flow and is served and kept. An expired
  claimed entry admits nothing but is still kept, because it is the only record
  that the port is the AC's; the AC's next outgoing packet revives it.

So "the door is shut" means *a fresh connection is refused*. Test it that way.

#### TCP

Knock, then wait out `OpenTime` (+ the deploy's compensation) and open a
**fresh** connection. `curl` reuses a live connection, so force a new one:

```bash
# during the window — succeeds
curl -sS --max-time 5 https://<resource> -o /dev/null && echo open

sleep $((OpenTime + 10))

# after the window — must fail to connect (not 4xx/5xx: no TCP handshake)
curl -sS --max-time 5 --no-keepalive https://<resource> -o /dev/null \
  || echo "closed (expected)"
```

An existing connection staying alive across the boundary is **not** a
regression — verify with a long transfer started inside the window, which
should complete. To see the difference, keep a connection open (`nc <ac> 443`)
and start a second one after expiry: the first keeps flowing, the second hangs.

#### UDP

A knock-protected UDP service needs its own case, because UDP has no SYN for
the TC egress program to gate on. Unlike TCP, **a UDP flow is cut when the
knock expires** even if it never went idle — its `conn_track` entry is capped
at the time left on the knock — so the test is simply that traffic stops:

```bash
# knock for a UDP resource, then during the window:
nc -u <ac> <udp-port>     # datagrams get through

sleep $((OpenTime + 10))

# after the window, with datagrams still flowing in both directions, the
# peer's datagrams must be dropped. Watch the AC's deny log while sending.
ssh nhp-ac 'tail -f /home/ec2-user/nhp-ac/logs/nhp_deny-*.log'
```

The failure mode this also guards against, and the reason the egress gates
matter: the knock expires, XDP drops the peer's next datagram, the service then
answers anyway (a retransmit, a keepalive, a queued reply) — and if that answer
created an egress entry, the peer's datagrams would be admitted through the
reverse lookup with no live knock at all.

##### The AC-answers-first case (run this against a service inside the ephemeral range)

This is the ordering that has to be exercised explicitly, because **the AC
sends first** and the peer's own packets are what would otherwise be dropped.
Use a UDP service on a port **inside** the ephemeral range — WireGuard 51820,
QUIC, a game server — behind an `any`-protocol resource (`Protocol` empty or
`"any"`, `Port = 0`, which is the default resource shape and the one that hits
every gate at once):

```bash
# 1. knock, and get datagrams flowing both ways — a WireGuard handshake, or
#    just `nc -u <ac> 51820` against a listener on the AC
sleep $((OpenTime + 10))

# 2. the peer goes quiet, but the AC's service keeps sending: a WireGuard
#    PersistentKeepalive (25s), a QUIC PTO, a reply to an already-queued
#    datagram. Do NOT send anything from the peer during this step.
ssh nhp-ac 'sudo tcpdump -ni any -c 5 "udp and port 51820 and src host <ac>"'

# 3. now the peer sends again. It must be dropped.
nc -u <ac> 51820           # no reply; the peer's address lands in the deny log
ssh nhp-ac 'tail -f /home/ec2-user/nhp-ac/logs/nhp_deny-*.log'
```

Step 2 is the regression: if the AC's outgoing keepalive is allowed to create
an egress `conn_track` entry, step 3 succeeds and each further reply refreshes
that entry, so the peer keeps the 4-tuple admitted indefinitely with no live
knock. Confirm no egress entry was created for that flow — the peer's address
must not appear on the `flags: 01` (CT_DIR_EGRESS) side:

```bash
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/conn_track | head -40'
sudo bpftool map dump pinned /sys/fs/bpf/spp   # knock entries only, and expired ones are gone

# and that the peer is on record as having knocked that port — this is the map
# the gate reads once the whitelist entry above has been deleted
sudo bpftool map dump pinned /sys/fs/bpf/knock_peers
```

If `spp` keeps gaining entries while nobody is knocking, something is writing
the whitelist from the data path again — that was the original bug. If
`knock_peers` is *empty* after a UDP knock has passed traffic, the gate has
nothing to read after expiry and this whole case is open again.

> `knock_peers` is per (peer, port, protocol) and is never expired, so if the
> AC also needs to talk to that peer **as a UDP client** from that same port
> number, its replies get no permit. A flow the AC had already opened when the
> knock arrived is exempt — it carries `CT_FLAG_AC_CLIENT` and no record is
> written for its port, see the case below. The collision that remains is the
> other order: the peer knocks first, and the AC then opens a client socket on
> exactly that port number. The port is not claimable while the knock is on
> file, so the socket gets no reply permit until the knock lapses — and if the
> peer's datagrams reach that port in the meantime, the record is written and
> the permit is withheld for good. In practice the AC's client sockets take a
> random ephemeral port, so this needs the peer to have knocked exactly that
> port; restarting `nhp-acd` clears the map.

#### The AC's own channel to the nhp-server (run this one every time)

The case that the two tests above miss, and the one that breaks knocks for
everybody rather than for one peer. `nhp-acd` reaches the server over a single
`net.DialUDP` socket held for the life of the process
(`endpoints/ac/udpac.go`), kept busy by `NHP_KPL` every 20s. Nothing in user
space whitelists the server, so the server's datagrams — `NHP_AOP` among them —
get back in **only** through the egress `conn_track` entry the TC program
writes. If that entry is ever allowed to hard-expire under the AC, every
inbound server packet is dropped until the next keepalive re-creates it, and
knocks fail intermittently for as long as the AC is up.

It only shows up after the AC has been running longer than
`NHP_CT_EGRESS_IDLE_TTL_NS` (180s), so **knock again once the AC has been up
more than 5 minutes** — a fresh deploy plus an immediate knock will not catch
it:

```bash
# how long has nhp-acd been up? needs to be > 5 min for this to prove anything
ssh nhp-ac 'systemctl show nhp-acd -p ActiveEnterTimestamp'

# knock, and expect the resource to open on the first attempt
# (a knock that needs a retry, or an AOP timeout in the server log, is the
#  symptom — the AC drops the AOP and the server gives up)
```

Then confirm the channel's egress entry is alive and being refreshed, rather
than being re-created from scratch each time. `nexthdr: 17`, `flags: 1`
(CT_DIR_EGRESS), the server's address, and a `tx_packets` that keeps climbing
across two dumps a minute apart:

```bash
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/conn_track' \
  | grep -A 14 '"nexthdr": 17'
# the AC logs to a file, not journald — see "Where nhp-acd logs" above
ssh nhp-ac 'grep -E "AOP|AOL" /home/ec2-user/nhp-ac/logs/ac-$(date -u +%F).log | tail'
```

A `tx_packets` that resets to 1 every few minutes means the entry is being
re-created, i.e. it expired — that is the regression. While you are there,
check the range the egress gate is using; it is logged once at load:

```bash
ssh nhp-ac 'grep ip_local_port_range /home/ec2-user/nhp-ac/logs/ac-$(date -u +%F).log'
# -> "eBPF egress tracking treats source ports >= 32768 as the AC's own"
ssh nhp-ac 'cat /proc/sys/net/ipv4/ip_local_port_range'   # must agree
```

If the two disagree, the AC's own UDP flows from below the logged bound get no
reply permit at all. The value is read from the host at load time and written
to the `nhp_config` map, so a mismatch means the sysctl was changed after
`nhp-acd` started — restart it.

##### A knock from the nhp-server's own address (run this after changing any egress gate)

The variant of the case above that a plain knock never reaches, and the one
that used to take the AC off the air **permanently**. It needs an agent whose
source address, as the AC sees it, is the **nhp-server's** — which happens
whenever the two sit behind one NAT, when a small office runs both, or simply
when someone tests `nhp-agentd` on the server host — plus an `any`-protocol
resource (`Protocol` empty or `"any"`, `Port = 0`, the default resource shape),
because that writes `sdwhitelist`, keyed on the address pair alone and so
matching every port including the AC's client socket.

On the demo stack the cheapest way to get that address is to knock from the
server host itself:

```bash
# 1. baseline: the channel's egress entry exists and is claimed.
#    flags: 32 (0x20 CT_FLAG_AC_CLIENT) on a "flags": 1 (CT_DIR_EGRESS) key
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/conn_track' \
  | grep -B 8 -A 14 '"nexthdr": 17'

# 2. knock from the nhp-server host for an any-protocol resource, and note the
#    AC's OpenTime for it (deploy/config-templates/ac/resource.toml). Any agent
#    running there will do — nhp-agentd knocks for whatever is in its
#    etc/resource.toml — the point is only that the AC sees the server's address
#    as the knocking peer.
ssh nhp-server 'cd /home/ec2-user/nhp-agent && ./nhp-agentd run'

# 3. the knock must NOT have given the AC's own channel an ingress entry, and
#    must NOT have put the channel's source port on record. The server's
#    address may appear in knock_peers only for the resource's port(s) — never
#    for the ephemeral port the AC dials from (step 1's "sport" on the
#    "flags": 1 key).
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/knock_peers'
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/conn_track' \
  | grep -B 8 -A 14 '"nexthdr": 17'

# 4. wait the knock out, then knock again — from anywhere — and expect it to
#    open on the first attempt
sleep $((OpenTime + 10))
```

Step 4 is the regression. If the channel was cut, the knock fails with an AOP
timeout on the server and nothing at all on the AC (the AOP never arrives), and
it stays that way for every later knock until `nhp-acd` is restarted:

```bash
ssh nhp-server 'grep -E "AOP|timeout" /home/ec2-user/nhp-server/logs/server-$(date -u +%F).log | tail'
ssh nhp-ac     'grep -E "AOP|AOL"     /home/ec2-user/nhp-ac/logs/ac-$(date -u +%F).log | tail'

# and the fingerprints of the failure, in this order:
#  - knock_peers holds a record whose dst_port is the AC's dial port
#  - the channel's egress entry is gone from conn_track, and the AC's
#    keepalives do not bring it back (tx_packets never reappears)
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/knock_peers'
ssh nhp-ac 'sudo bpftool map dump pinned /sys/fs/bpf/conn_track | grep -c "\"flags\": 1,"'
```

The same test applies to any other UDP host the AC talks to **as a client** —
an NTP server, a resolver — if an agent ever knocks from its address: knock
from it, wait out `OpenTime`, then check the AC still gets replies
(`chronyc sources`, `dig @<resolver>`). A flow the AC had already opened at the
time of the knock is claimed and survives; one it opens *while* the knock is
live is not, and comes back only once the knock lapses — see the note under the
`knock_peers` dump above.

#### Known limitation: fixed low UDP source ports

Gate 3 recognises the AC's own UDP client sockets by their source port being
inside the host's ephemeral range, plus the fixed well-known client ports
listed in `is_wellknown_client_port()` (`nhp/ebpf/xdp/tc_egress.c`): **123**
(NTP, which classic `ntpd` sends from — chrony's default random acquisition
port is covered by the range anyway), **500** and **4500** (IKE / IKE NAT-T).

Any *other* UDP socket the AC binds to a fixed port below the ephemeral range
gets **no reply permit**, and its replies are dropped by XDP unless a knock
whitelists the peer. In practice that means a daemon with an explicit low
`bind()`, or anything put in `net.ipv4.ip_local_reserved_ports`. One-way
senders (syslog to 514, SNMP traps) are unaffected because they expect no
reply.

**DNS is in this class as of the removal of the `sport == 53` pass** from
`nhp_ac_xdp.c` (that rule admitted any datagram sent from udp/53, from
anyone, ahead of every whitelist — it identified no resolver, only a sender
that typed 53). DNS answers are now admitted the way the AC's other client
traffic is, from the EGRESS `conn_track` entry the query left behind, so what
matters is the port the query went out **from**:

- a stub resolver — glibc's, `systemd-resolved` — takes a kernel-assigned
  ephemeral port and is covered, which is the demo AC's case (the VPC
  resolver is reached through the stub);
- a **recursive resolver running on the AC itself** that randomises its own
  outgoing port across 1024–65535 is not. BIND's `use-v4-udp-ports` defaults
  to `range 1024 65535` and Unbound can be configured the same way, so
  roughly half of its upstream answers land on a low source port with no
  entry to be admitted from. The symptom is intermittent SERVFAIL and
  resolution timeouts rather than a clean failure, which is why it is called
  out here: narrow its outgoing range to the ephemeral one (BIND
  `use-v4-udp-ports { range 32768 60999; };`), or apply fix 1 or 3 below.

Symptom: the AC's outbound UDP request is on the wire (`tcpdump -ni any udp`
shows it leaving) but the reply never reaches the process, and the peer's
address shows up in the deny log. Fixes, in order of preference:

1. let the daemon use an ephemeral source port (chrony rather than `ntpd`,
   drop the explicit `bind()`);
2. add the port to `is_wellknown_client_port()` and redeploy the eBPF objects
   (`make ebpf-objs`), if it is a port the AC does not also serve to knocking
   peers;
3. fall back to `FilterMode = 0`, where nf_conntrack tracks it regardless.

```bash
# which local UDP ports does the AC actually hold open, and from where?
ssh nhp-ac 'sudo ss -unap'
ssh nhp-ac 'cat /proc/sys/net/ipv4/ip_local_reserved_ports'
```

### Rolling back to iptables

Set `FilterMode = 0` in `deploy/config-templates/ac/config.toml` and re-run
`deploy-demo-v2`. The `deploy-ac` job reads the rendered value and derives
everything from it: it re-applies `iptables_default.sh -f` as the baseline,
restores the `CAP_NET_ADMIN CAP_NET_RAW CAP_DAC_OVERRIDE` capability set and
removes the backstop drop-in. No workflow edit and no manual host cleanup.

The rollback keeps tcp/443 closed across the whole window even though it
removes the drop-in: on an eBPF host the IPv4 INPUT policy is `ACCEPT` and XDP
is the only filter, so `systemctl stop nhp-acd` would otherwise leave the port
open to the world until the netfilter baseline returns several steps later.

That takes two rules, because the backstop chain alone does not survive the
baseline script. `iptables_default.sh -f` opens with `iptables -F; iptables -X`
— filter table — which deletes the `NHP_BACKSTOP` chain and its INPUT jump, and
the policy only goes back to `DROP` at the very end of the script, after the
ipset creates and the whole `NHP_DENY`/INPUT/FORWARD setup. Pre-setting
`-P INPUT DROP` is not an option: the same `-F` removes the `--dport 22` ACCEPT
and would cut the deploy's own SSH session. So the job parks a second DROP in
the **raw** table (`flush-guard-up`) — a table the script never touches, and
`raw/PREROUTING` runs before conntrack, so established flows are covered too —
runs the script, checks the baseline really left `INPUT` at policy `DROP`,
deletes the IPv6 chain by hand (the `-f` flush is IPv4 only) and only then
removes the raw guard (`flush-guard-down`). Any failure aborts with the port
still closed.

An aborted rollback can therefore leave a raw/PREROUTING DROP behind on
purpose. It is invisible to `iptables -S` (filter) and survives `flush-legacy`,
so the eBPF cutover path clears it before starting the daemon; by hand:

```bash
sudo /usr/local/sbin/nhp-ac-backstop.sh status            # reports the raw guard too
sudo /usr/local/sbin/nhp-ac-backstop.sh flush-guard-down
```

## Deploy binaries and the hosts' glibc

### The failure

A deploy that has already stopped the daemons, uploaded the new binaries and
started them again, and then fails on `systemctl is-active`, with this in the
journal:

```
nhp-serverd[226129]: /home/ec2-user/nhp-server/nhp-serverd: /lib64/libc.so.6: version `GLIBC_2.38' not found (required by /home/ec2-user/nhp-server/nhp-serverd)
systemd[1]: nhp-serverd.service: Main process exited, code=exited, status=1/FAILURE
```

On the AC the same exec failure takes the daemon down *and* leaves the
fail-closed backstop in place, since `nhp-acd` never gets far enough to attach
the XDP program:

```
nhp-acd[231148]: /home/ec2-user/nhp-ac/nhp-acd: /lib64/libc.so.6: version `GLIBC_2.38' not found
nhp-ac-backstop.sh[231149]: timed out after 30s waiting for the XDP program on ens5
nhp-ac-backstop.sh[231149]: keeping the backstop in place - the protected ports stay closed
```

Nothing is wrong with the configs, the keys or the eBPF objects. The binary
cannot be exec'd at all: it was linked against a newer glibc than the host has.

### Why it happens

The daemons are **cgo** builds, so they carry versioned references to glibc
symbols and run only where glibc is at least as new as the builder's. The demo
hosts are Amazon Linux 2023 (new hosts use the reviewed pin in `ami.tf`), glibc
**2.34**. The build used to run straight on `ubuntu-latest`, so the day that
image moved to a distribution with glibc 2.38 every demo host got a binary it
could not start — with no code change and nothing in the build log to show it.

cgo is not optional here: `nhp-serverd` loads its auth plugins with
`plugin.Open`, and Go's `plugin` package is a stub without cgo. A
`CGO_ENABLED=0` server starts, reports healthy, and fails every plugin load
with `plugin: not implemented` — no authentication. So the build has to move to
the target's glibc rather than away from cgo.

### What is in place now

- `deploy-demo-v2`'s build job compiles the daemons and the plugins inside
  `docker/Dockerfile.al2023-builder` (`amazonlinux:2023` + the `GO_VERSION`
  Go toolchain). The eBPF objects are BPF bytecode with no libc in them and
  are still built on the runner with its clang.
- `scripts/check-glibc-compat.sh` reads the version-needs section of every ELF
  the job ships — the three daemons, every plugin `.so`, the `demoapp` binary
  out of `Dockerfile.demoapp` — and fails the job if any needs more than
  `TARGET_GLIBC` (2.34). It is a check on the artifact, not on how it was
  produced, so it survives a change of runner, image or toolchain.
- The same step asserts `nhp-serverd` is still dynamically linked against
  libc, because `CGO_ENABLED=0` is the obvious way to make the glibc check
  pass and the one that quietly disables plugin loading.
- All of this runs **before** the upload, so the failure mode is a red `build`
  job with every host still running the binary it had.

### Recovery, if it happens again on a host

The hosts keep nothing but the single binary, so roll forward rather than back:
re-run `deploy-demo-v2` from a commit whose build job is green. If the demo
needs to come back before that, the previous binary is whatever is still in the
instance's `/home/ec2-user/nhp-{server,ac,relay}/` only if the deploy did not
overwrite it — it does, so there is no local rollback. The AC's ports stay
closed while it is down, which is the intended direction; the nhp-server host
stays reachable over SSH (it never attached its filter).

Checking a binary by hand, before or after a deploy:

```bash
# on the host: what glibc is actually here
ldd --version | head -1

# anywhere, against an artifact: what the binary demands
readelf --version-info ./nhp-serverd | grep -oE 'GLIBC_[0-9.]+' | sort -uV | tail -1

# or just run the gate
./scripts/check-glibc-compat.sh 2.34 ./nhp-serverd
```

## The kernel's verdict on a new eBPF object

Compiling an eBPF object proves nothing about it: the kernel's verifier decides
whether a program is loadable at all, and it can say no to a program that
compiled without a warning (an instruction or complexity limit, a helper the
program type does not allow, a stack frame the verifier will not accept).

On the AC a refused object is an outage — `nhp-acd` cannot start, the
fail-closed backstop keeps tcp/443 shut, and the demo is dark — and on the
server it is a silent loss of protection, because `nhp-serverd` falls open. So
two gates answer the question before a deploy can act on it:

1. **Every PR**: the `ebpf-verifier` job in `.github/workflows/ubuntu-build.yml`
   builds the three objects and loads them into the runner's kernel — once
   through `nhp-ebpf-verify`, which asks the kernel the way the daemon asks
   it and prints the verifier log, and once through the Go load tests in
   `nhp/utils/ebpf/acxdp_linux_test.go`, which run the programs against
   packets. The job runs as root, because a load without CAP_BPF is refused
   with EPERM and the tests used to *skip* in that case — which is exactly
   how a verifier rejection could reach a deploy unnoticed. They now fail
   instead of skipping when the process holds the privilege (`requireCaps` in
   `nhp/utils/ebpf/privileged_linux_test.go`).

2. **Every deploy**: `deploy-demo-v2` loads the new objects on the host with
   the same tool, on the AL2023 kernel the demo actually runs, *before* it
   stops the running daemon. The program is never attached, the load pins
   into a directory of its own and removes it again, so the running filter's
   maps are neither reused nor touched; a refusal aborts the deploy with the
   service still up.

The load goes through the loader the daemons use, not through `bpftool`:

- `bpftool`'s libbpf refuses these objects outright — *"program
  `xdp_white_prog` is static and not supported"* — because the programs are
  declared `static` in the C sources. A gate built on it never asked the
  kernel anything: it reported its own plumbing.
- `bpftool` sets no libbpf pin root, so a `LIBBPF_PIN_BY_NAME` map lands in
  `/sys/fs/bpf/<name>` — the very entries the running daemon pins into. The
  load would open the live `conn_track`, `spp` and `nhp_relay_ips` and bind
  the throwaway program to them, and a map that did not exist before would be
  pinned in the live directory and left there.

Checking it by hand, on a demo host, against an object you have just built:

```bash
# the script is the manual form of the deploy's gate: it loads the object the
# way the daemon loads it, never attaches it, and removes its pins again
./scripts/check-ebpf-verifier.sh --variant ac \
    --obj release/nhp-ac/etc/nhp_ac_xdp.o \
    --tc-obj release/nhp-ac/etc/tc_egress.o

./scripts/check-ebpf-verifier.sh --variant server \
    --obj release/nhp-server/etc/nhp_server_xdp.o --port 62206

# what it does, if you would rather run it by hand
make ebpf-verify                       # the tool: release/nhp-ebpf-verify/nhp-ebpf-verify
sudo release/nhp-ebpf-verify --variant ac \
    --obj ./nhp_ac_xdp.o --tc-obj ./tc_egress.o
```

It needs CAP_BPF, so it runs as root. The pins it makes live in
`/sys/fs/bpf/nhp-verify-<pid>/` and are removed again when it exits; the
running daemon's pins (`/sys/fs/bpf/conn_track` and friends) are not touched.

A refusal prints the verifier's log: the number of instructions the program
reached, the branch it could not follow, the helper it may not call. Read it
before changing anything else — the usual causes are a program that grew past
what the kernel accepts and a helper that XDP (or the TC egress hook) does
not allow.

## nhp-server ingress filter (XDP)

`nhp-serverd` attaches `nhp_server_xdp.o` at startup and drops everything at
the driver except UDP on the knock port, SSH from the addresses in
`etc/xdp.toml`, and the replies to connections the host itself opened. Unlike
the AC's filter there is no fail-closed backstop and no break-glass SSH path,
so the whitelist is the one config on these hosts that locks you out when it
is wrong — including out of the SSH session doing the change, since an inbound
SSH connection is admitted by the whitelist on every packet, not by any
connection state.

That third clause is not a convenience. The host is a client as well as a
server — it resolves names, submits OTP mail to SES, pulls packages, syncs
time — and the first version of this filter dropped every answer to those,
which showed up as `i/o timeout` on the *DNS lookup* of the SES endpoint and
OTP mail that never arrived. Where the AC needs a TC egress program and a
conn_track map to decide that question, the server asks the kernel's socket
table directly (`bpf_sk_lookup_{tcp,udp}` in `has_local_flow()`): an
established or connected socket admits the packet, a *listening* one never
does, so nothing unsolicited gets in and no state of our own can go stale.
`deploy-server` probes udp/53 and tcp/587 from the host after every restart so
a regression here fails the deploy instead of the next OTP request.

The list carries the relay's **private and public** addresses. CI (and any
operator following this runbook) reaches the server with
`ssh -J ec2-user@$RELAY_PUB ec2-user@$SERVER_PRIV`, so the packets stay inside
the VPC and the server sees the relay's *private* address as the source; the
public address covers the hairpin path through the internet gateway. The
`deploy-server` job refuses to upload a whitelist that omits the address the
host reports for its own SSH connection, which is the check that turns this
mistake into a red run instead of a lockout.

### Why each rule is there

The invariants are listed in `CLAUDE.md`; this is the reasoning, and in most
cases the incident, behind them.

**"Everything else" includes IPv6 and fragments**, and neither was true at
first. IPv6 was one `case ETH_P_IPV6: return XDP_PASS`, justified by the demo
hosts having no v6 service — but sshd binds `[::]:22` by default, so the day a
v6 CIDR reached the VPC every port would have been open over v6 with the
deploy's "filter attached" check still green. `handle_ipv6()` now runs the same
tree minus the whitelist (the LPM trie holds IPv4 prefixes, so no v6 source can
be recognised as the relay): ICMPv6 ND/MLD and "packet too big" pass so the
host stays on its subnet, DHCPv6 (547 → 546) and NTP pass for the same reasons
as their v4 spellings, replies to the host's own v6 flows pass via
`has_local_flow6()`, everything else is `V6_OTHER`. **SSH must therefore reach
the host over IPv4**; `warnOnGlobalIPv6` logs a `Warning` naming the address
when the filtered interface has a global v6 address, and `deploy-server`'s
`$SSH_CONNECTION` containment gate fails outright for a v6 peer address, since
no IPv4 entry can contain it.

Non-first IPv4 fragments have no L4 header, and the TCP/UDP branches used to
read one anyway at `ihl * 4`: every datagram over the path MTU lost its tail to
`UDP_OTHER` and died in reassembly, while a crafted fragment whose payload read
`67 → 68` took the DHCP exception. They are now split out before the protocol
dispatch and passed as `IPV4_FRAGMENT` — inert without the first fragment,
which carries the ports and takes the full tree. An IPv6 fragment header with a
non-zero offset gets the same answer (`IPV6_FRAGMENT`). The event record
(`struct nhp_event_t`) carries an address family and both address pairs so a v6
drop logs its real source; `serverEventByteSize` in the loader is `sizeof` that
struct and has to move with it.

**Attaching is opt-in because this is not a hardening tweak.** It drops every
inbound TCP flow the host did not initiate, SYNs to services this daemon
listens on included, and on a host reachable only through the whitelist one bad
list makes it unreachable for good. So a server with no `xdp.toml` keeps
exactly the exposure it had before the filter existed, even though `make ebpf`
puts the object in `release/nhp-server/etc/` and many operators run the daemon
as root. The refusal in front of a listener exists for the same reason:
attaching there would take that service off the air with nothing in user space
to say so (the shipped `endpoints/server/main/etc/http.toml` has
`EnableHttp = true` on 443). Loopback binds are not a conflict — the program is
on the default-route interface. `http.toml` is hot-reloaded, so
`updateHttpConfig` refuses the same conflict arriving from the other direction.

`NhpMinFrameBytes` and the knock port are *applied*, not documentation: the
loader rewrites `nhp_min_udp_len` and `nhp_listen_port` in the object's
`.rodata` before the verifier runs (`setServerConstants`). The port comes from
the daemon's own `ListenPort`, never from the TOML, so the filter and the
listener cannot disagree — a hard-coded 62206 would have dropped every knock on
any server configured elsewhere. An object too old to carry those constants is
refused rather than attached with its own defaults.

**DHCP is the exception that matters.** `has_local_flow()` only admits
*connected* sockets, and a DHCP client receives its lease on a raw `AF_PACKET`
socket or on one merely bound to udp/68 — so the renewal answer (udp/67 →
udp/68) was dropped. EC2 leases the primary private IPv4 for a finite time and
systemd-networkd renews it at half the lease; with the answer dropped the lease
expired, networkd removed the address, and roughly an hour after a deploy that
had verified perfectly the host went dark on **every** port at once — SSH, the
knock port, and with them every recovery path except a reboot. The knock port
staying open is what makes this look like "the filter closed the whole host"
rather than a filter bug. chronyd has the same shape one layer up (its poll
answer comes back to its own udp/123) and costs the clock instead of the
address, so it is passed too; nothing else is, because the alternative — admit
anything addressed to a bound port — throws away the "no unsolicited packet
gets in" property entirely. The AC's program has always had the DHCP
short-circuit (`DHCP_PORT_R || DHCP_PORT_O`); the server's fork dropped it.

`deploy-server`'s `Verify the host can still renew its DHCP lease` step is the
standing gate: it runs `networkctl renew` and fails unless a new
`REASON=DHCP_CLIENT` line shows the answer crossed the filter. No other probe
can see this, because everything works for as long as the lease lasts. The
second line of defence is the watchdog in
`endpoints/server/ebpf/serverengine.go`: if the filtered interface has no
routable IPv4 address for two minutes it logs `Critical` and detaches, so the
next DHCP exchange can restore the host instead of needing volume surgery. It
can only fire in a state where the host answers nothing anyway.

**The capabilities are given back after the attach.** systemd grants CAP_BPF,
CAP_NET_ADMIN and CAP_PERFMON ambiently; `dropLoaderPrivileges`
(`nhp/utils/ebpf/caps_linux.go`) subtracts exactly those three from the
ambient, permitted, effective and inheritable sets when `loadServerEngine`
returns, on every path out of it. Those three are this unit's whole grant, so
on this host the daemon is left holding nothing — but the code takes them away
rather than assigning an empty set, because nhp-serverd also runs as root in
`docker/Dockerfile.server`, where a blanket reset would quietly cost unrelated
capabilities (CAP_DAC_OVERRIDE, CAP_NET_BIND_SERVICE) on a deployment that
never opted into filtering. That
includes the ones that never reach the attach — a missing object file, a
verifier rejection, a map that will not pin — and those matter most, because
each of them is a daemon that then runs fail-open for days with three
capabilities it will never use again. On a failed load nothing is kept, CAP_BPF
included: the exemption below exists for the reload path, and a load with no
handle has none. Holding them for the life of the process would be far
more than the job needs: CAP_BPF with CAP_PERFMON loads kprobe and tracing
programs, i.e. `bpf_probe_read_kernel()` over arbitrary kernel memory —
other processes' credentials, this daemon's own Noise private key — and
CAP_NET_ADMIN detaches this filter and rewrites routes and netfilter rules. The
process parses untrusted UDP from the internet and `dlopen`s third-party auth
plugins into the same address space, so whatever it keeps, they inherit.

Nothing after the attach needs them: map updates go through an fd the process
already holds, the perf reader is opened before the drop, and detaching is
`close(2)`. The one exception is `kernel.unprivileged_bpf_disabled`, which
Amazon Linux 2023 ships non-zero: there bpf(2) is privileged wholesale, so
CAP_BPF is kept — giving it up would make every `xdp.toml` reload fail with
EPERM, and that reload is the only remote way to correct a whitelist. The drop
is process-wide rather than per-thread (libcap's psx; `syscall.AllThreadsSyscall`
returns ENOTSUP in any binary linking cgo, which this one does by way of
`plugin`), and `deploy-server`'s `Verify the XDP loader gave its capabilities
back` reads `/proc/<pid>/task/*/status` to keep it honest.

**The unit settings reach a running server only through the deploy job.**
`AmbientCapabilities=`, `CapabilityBoundingSet=`, `NoNewPrivileges=` and the
root `ExecStartPre` that prepares `/sys/fs/bpf` are written in
`terraform/demo/userdata/server.sh` *and* installed as a systemd drop-in by
`deploy-server` — keep the two in sync. `aws_instance.server` is pinned the
same way `aws_instance.ac` is (`lifecycle { ignore_changes = [user_data] }`,
`user_data_replace_on_change` left at `false`), so an edit to `server.sh`
reaches new instances only. Without that pin the AWS provider applies a
`user_data` change in place, which stops and starts the instance: an unplanned
nhp-server outage — the whole demo, since every knock goes through it — in
exchange for nothing, because cloud-init does not re-run userdata on an
existing instance. To roll a userdata change onto this host deliberately,
replace the instance (`-replace`) and be ready to re-associate the EIP,
re-deploy, and re-check that the whitelist admits the new host's SSH source.

**The event log is bounded on purpose.** Every line in it is a packet somebody
else chose to send, and `nhp/log` rotates by date without ever pruning: letting
it grow hands a scanner the ability to fill the root volume and kill the daemon
the filter protects. Four limits, because the first three bound a *rate* and
not a size:

- a per-action per-CPU token bucket (`NHP_EVENT_BURST`), so a flood of one
  class cannot starve out another's records;
- a global per-CPU bucket across all classes (`NHP_EVENT_GLOBAL_BURST`) —
  without it a sender picks the class, and about eleven reachable classes times
  the per-class budget times the CPU count is hundreds of lines a second;
- bulk classes counted but never written per packet (`TCP_ESTABLISHED`,
  `UDP_ESTABLISHED`, `V6_ESTABLISHED`, `ICMPV6_CONTROL`, and every `SSH_RELAY`
  packet after the SYN), whose rate is the host's throughput rather than its
  event rate;
- a daily byte budget in the writer (`serverLogDailyEventBytes`), which is the
  only one of the four that bounds the file the retention sweep must never
  delete — today's.

Throughout, the `[NHP-STAT]` summary (one line per active class per minute, fed
by `nhp_action_stats` counters that tick for *every* packet) keeps the totals
exact however much reporting was dropped. `pruneServerEventLogs` then caps
retention at 14 days / 256 MiB, oldest first, counting today's files against
the budget but never removing them.

**The whitelist entries, and why there may be a subnet prefix.** `etc/xdp.toml`
(`deploy/config-templates/server/xdp.toml`) is rendered from `$RELAY_IPS` and
hot-reloaded. CI renders the relay's private address (SSH arrives from there),
its public address (the hairpin path; whitelisting only this one closes tcp/22
the moment the daemon restarts), and — unless `var.relay_private_ip` pins the
relay's address — the VPC subnet. That prefix is what covers a *replaced*
relay: a new instance comes back on a different private address, the server's
live whitelist still names the old one, and `deploy-server` reaches the server
*through* the relay, so it could never push the correction. The dead-man
watchdog does not fire either — the host still has its address — which makes it
a root-volume-detach recovery. The cost is that the AC and the server share
that subnet and are covered too; pinning the address removes the prefix and
leaves the XDP layer saying exactly what `aws_security_group.server` says
(SSH from the relay's security group only).

**Where that prefix comes from, and what `'::error::...'` in the gate means.**
The `configure` job never applies, so it can only read: `terraform output -raw
subnet_cidr` first, and if that output is not in the state — it is forwarded
from `aws_subnet.public` and was added to `outputs.tf` after the last
`infra-demo` apply — `terraform show -json` for `aws_subnet.public.cidr_block`,
the same value from the same source of truth. The fallback prints a `note:` and
the right fix is still an `infra-demo` apply; the gate at the end of *Resolve
the relay addresses* refuses either way if neither produced an IPv4 prefix.
This is why every `hashicorp/setup-terraform` step in the pipeline — four of
them, across three workflows (`deploy-demo-v2` twice, `infra-demo`,
`renew-demo-nhp-cert`) — sets `terraform_wrapper: false`: the wrapper runs
terraform with `ignoreReturnCode` and, on a non-zero exit, writes
`::error::Terraform exited with code N.` to **stdout**, so a
`$(terraform output ... 2>/dev/null || true)` captures the annotation —
`2>/dev/null` does not hide it and `|| true` discards
the exit code that would have given it away. Every `[ -z ... ]` fallback behind
such a capture then silently stops working. Seeing
`subnet_cidr from Terraform is not an IPv4 prefix: '::error::Terraform exited
with code 1.'` therefore means *that terraform invocation failed*, not that the
subnet is misconfigured; re-read it without `2>/dev/null` to see why. The read
sites now also check the shape of what came back (an IPv4 prefix, a PEM header,
`true`/`false`) rather than merely that it is non-empty, so a future source of
stdout noise cannot slip past them either.


A shape check is enough only where the fallback answer is the *wide* one:
`relay_private_ip_pinned` falls back to `false`, which just keeps the subnet
prefix in the whitelist. For `stealth_ca_enabled` the fallback would be the
*destructive* one — `false` is what makes `deploy-demo-v2` and
`renew-demo-nhp-cert` delete `ac-demo-nhp.conf`, `demo.nhp.pem` and
`demo.nhp-key.pem` from the AC and reload nginx, so a transient terraform or
backend failure would take down a working demo.nhp TLS setup on a green run.
Those two sites therefore read `terraform output -json` once and split the three
cases it can distinguish: a non-zero exit is the invocation failing and is
fatal, a missing key is an output no apply has written yet and skips the
demo.nhp step while touching nothing (`deploy-demo-v2` passes it on as
`stealth_ca_enabled=unknown`), and only a literal `false` takes the cleanup
branch.


**The whitelist is installed before the program is attached**, as
`EngineLoadParams.RelayIPs`. Writing it afterwards — the first version — leaves
two holes no CI gate can see, because both are on the host rather than in the
pipeline: a window after every restart in which SSH from the relay is dropped,
and, if that one write fails (an LPM-trie `Update` error, ENOMEM), a filter left
attached enforcing an *empty* whitelist — tcp/22 closed to every source, with no
break-glass path, at the one moment user space has just proved it cannot write
the map it would need to fix. As a load parameter a bad whitelist is an ordinary
pre-attach error: nothing is attached, the pins are swept, the daemon runs
fail-open.

The same reasoning makes `ReplaceRelayIPs` all-or-nothing against the map and
not only against the file. It reads the live whitelist first, so it knows which
keys are its own; a failed `Update` rolls those back and skips the stale sweep,
leaving the map holding exactly the list it held before. Sweeping anyway is how
a reload that merely failed to add the relay's *new* address removes its *old*
one too, under a caller logging that it kept the active whitelist. "Usable" is
decided by `ParseRelayPrefixes` (`nhp/utils/ebpf/relayips.go`), not by counting
strings: `["relay.opennhp.org"]`, `[""]`, an IPv6-only list or a typo like
`["10.0.1.300"]` is a non-empty *list* naming not one address the trie can hold.
An IPv4-mapped IPv6 prefix (`::ffff:10.0.1.0/120`) is the spelling that gets
past a check written against `net`: `To4()` is non-nil for it while
`Mask.Size()` is 120, above the trie's `max_prefixlen` of 32, which the kernel
answers with `EINVAL` — validated as usable, and the map will not take it.

**If the host is already unreachable, reboot the instance before anything else**
(`aws ec2 reboot-instances`, no SSH needed): DHCP runs before `nhp-serverd`
starts, so the address comes back and tcp/22 is open for the window before the
daemon attaches the filter again. Use that window to either
`systemctl stop nhp-serverd` (filter detached, host stays reachable) or re-run
the deploy. Volume surgery is only needed when the *whitelist* is wrong, i.e.
when the filter is attached and the host does have its address.

### All-ports exposure mode

`var.server_open_all_ports` (opt-in, default `false`, `terraform/demo/variables.tf`; the `infra-demo` workflow input `open_all_ports` sets it, and the workflow refuses `true` in a plan that creates or replaces `aws_instance.server`)
adds ingress rules to `aws_security_group.server` for `0.0.0.0/0`: tcp 0-21 and
23-65535, udp 0-65535 and icmp. **tcp/22 is deliberately excluded** (an SG rule
cannot express "all except 22", hence the split tcp ranges) and stays
restricted to the relay SG, so sshd never depends on a fail-open filter. Other
IP protocols are not opened. The udp/knock-port and tcp/22-from-relay rules
stay, so flipping the variable back is an in-place rule removal and nothing
else. Scans of tcp/22 do not reach the NIC in this mode and are not counted. The purpose is observation: scans, brute force and reflection probes now
reach the NIC, where the XDP program counts them (`[NHP-STAT]` per verdict
class, `[NHP-SCAN]` per port and per source). The decision tree is unchanged —
a non-whitelisted tcp/22 and every non-knock UDP port are still dropped. Read
the results with `scripts/xdp-attack-report.sh`.

- **What stays reachable with the filter attached is more than sshd and the
  knock port.** With the SG open, these XDP exemptions are reachable from any
  internet source, and they are accepted exposure: UDP 67→68 reaches the
  host's DHCP client (the source port is spoofable); UDP 123→123 reaches
  chronyd's bound socket; non-first IPv4 fragments are always passed; ICMP
  frag-needed is passed (anyone can lower a flow's PMTU). Narrowing options if
  this stops being acceptable: `DhcpServerIP` and `NtpServerIP` in `etc/xdp.toml`
  narrow the two port pairs to the addresses the host's own servers answer
  from (`169.254.169.0/24` covers both the VPC's DHCP server at
  169.254.169.253 and the Amazon Time Sync Service at 169.254.169.123); the
  same two settings exist on the AC (`etc/config.toml`). The peer addresses are
  a property of the VPC, not of this repository, so the demo leaves them unset
  — a wrong DHCP peer costs the host its lease, and with it its address. Read
  the real address out of the daemon's own log before setting it. An unusable
  value is logged at Critical and that pair keeps its default; the filter
  still attaches, because with the group open to every port it is the only
  inbound control on all of them (the AC is the other way round: its failure
  direction is closed, so an unusable value stops it). The other
  option for the NTP half alone is chrony `port 0`.
- **Order is the reverse of the knock port.** Run `deploy-demo-v2` first and
  confirm `Verify the XDP ingress filter attached` is green, then run
  `infra-demo apply`. Both workflows share `concurrency: demo-terraform`, so
  they cannot interleave. This is guidance, not a gate: an apply-time probe
  cannot exist for a host Terraform has not created yet, and tying `apply` to
  host health would make a flaky SSH hop an infrastructure failure.
- **The real new exposure is the fail-open window, and it recurs.** The XDP
  link is held by the process (the program is pinned, the link is not), so the
  filter is detached whenever `nhp-serverd` is not running or has not attached:
  every `deploy-demo-v2` run (`deploy-server` stops and restarts the daemon), a
  failed deploy (e.g. the glibc mismatch that left the daemon down), a
  fail-open load (an `xdp.toml` refusal, a verifier or kernel error after an AMI
  change — the `Verify the XDP ingress filter attached` gate turns the run red
  but does not close the SG), any reboot or stop/start (DHCP comes up before
  the filter), a crash, and `systemctl restart`. The address watchdog in
  `endpoints/server/ebpf/serverengine.go` also detaches after 2 minutes without
  a routable IPv4 address. In each window the host is reachable from the
  internet on every udp port, every tcp port except 22, and icmp: whatever
  listens there (chronyd, the NHP daemon's UDP port, SSM/cloud-init agents).
  tcp/22 is not in that set, because it is not opened at the SG layer. There is
  deliberately no nftables/iptables backstop: that would contradict "eBPF is
  the only control". Nothing in `deploy-demo-v2` narrows the SG before stopping
  the daemon; if that residual exposure stops being acceptable, either narrow
  the SG around deploys or pin the XDP link (which contradicts the
  "detach on error" invariant and needs its own decision).
- During a rehearsal, use the emergency port rollback in **Isolated Server or AC rehearsal** above.
- **Rollback** is `server_open_all_ports = false` and `infra-demo apply`. The
  security group returns exactly to udp/knock-port + tcp/22 from the relay SG.
  Nothing on the host changes; the telemetry stays and just counts less.
- **Recovery of an unfiltered host** is unchanged: `aws ec2 reboot-instances`,
  then re-run the deploy.
- **Plan check before apply.** The plan must show only `~ aws_security_group.server`
  (plus harmless lifecycle changes). Any `must be replaced` means AMI drift or a
  changed `description`: stop. The `description` is ForceNew and must not be
  edited.
- **CPU.** XDP runs in generic mode, so a packet costs an skb allocation before
  it is dropped. A large scan burns t3 CPU credits; watch CloudWatch
  `CPUCreditBalance`.
- **Per-packet log budget.** The 64 MiB/day budget fills in roughly half a day
  under constant scanning, which is expected. `[NHP-STAT]` and `[NHP-SCAN]`
  emit a bounded number of lines per window and are unaffected. `LRU=1` on the
  `KIND=TOTAL` line means a window overflowed the aggregation tables and the
  Top-N is approximate; class totals always come from `[NHP-STAT]`.
- **IPv6** only feeds the port table (the source key is 32-bit). The VPC has no
  IPv6, so this gap is academic; `V6_OTHER` in `[NHP-STAT]` is exact.

### All-ports exposure mode on the AC

`var.ac_open_all_ports` (`terraform/demo/variables.tf`; the `infra-demo`
workflow input `open_ac_all_ports` sets it, and the workflow refuses `true` in a
plan that creates or replaces `aws_instance.ac`) opens `aws_security_group.ac`
the same way: `0.0.0.0/0` on tcp 0-21 and 23-65535, udp 0-65535 and icmp, with
**tcp/22 still restricted to the relay SG**. The AC's XDP filter
(`nhp/ebpf/xdp/nhp_ac_xdp.c`, attached by `nhp-acd` in `FilterMode = 1`) is
then the only inbound control on everything but tcp/22.

The reason is the same as on the server, and the symptom is more visible: **a
packet the security group drops never reaches the NIC, so the filter never sees
it and never counts it.** In the narrow posture the AC only had tcp/443 and the
knock port reachable, so almost every scan was gone before the filter could see
it — and the AC's column on https://stats.opennhp.org read as "the AC is not
being attacked" rather than "the group ate the packets". The per-packet
`[NHP-DROP]` lines and the `[NHP-STAT]` counters fill only with what actually
reaches the NIC, and so does the `[NHP-SCAN]` port/source table once the AC's
scan-report knobs are set.

- **The pipeline does not open it by default.** `open_all_ports` and
  `open_ac_all_ports` are both *unticked* by default in the `infra-demo`
  workflow, and the Terraform variables keep `default = false`, so a
  push-triggered plan and a hand-run `terraform apply` both leave the groups
  narrow. Ticking a box is what opens a group, and it is a deliberate act:
  the filters are fail-open, so the window around every deploy is unfiltered
  either way, and the narrow posture is the one that fails safe.
- **Order is the same as on the server: `deploy-demo-v2` first.** Confirm
  `Verify the AC's XDP ingress filter attached` is green, then run
  `infra-demo apply`. The workflow also refuses to widen a group whose host has
  no XDP program attached (`Require an attached XDP filter before opening all
  ports`).
- **The deploy pipeline reports the posture.** `deploy-demo-v2`'s `deploy-ac`
  job ends with `Check the AC's security group is open to the internet`, which
  reads the group's rules through the AWS API and warns when they are still
  narrow — the symptom (an AC column with almost nothing in it) otherwise
  looks like a broken collector.
- **What the AC has that the server does not:** the fail-closed netfilter
  backstop (`deploy/scripts/nhp-ac-backstop.sh`, `BACKSTOP_PORTS="443"`). It
  keeps the protected resource shut while the XDP link is detached, i.e. it
  covers the fail-open windows the link has whenever `nhp-acd` is restarting.
  The backstop is lifted only once the XDP program is attached.
  **It covers tcp/443 and nothing else.** During every deploy, restart and
  crash of `nhp-acd` every other port on the AC is unfiltered, exactly as on
  the server: the backstop is a second line of defence for the protected
  resource, not a replacement for the filter.
- **What the filter lets through is the server's list.** With the group open,
  the AC's XDP filter is the only inbound control, so its rules are the
  server's: UDP only by the 67→68 (DHCP) and 123→123 (NTP) port pairs and by
  the answers to the host's own queries, IPv6 filtered rather than passed but
  carrying the same two port pairs in their v6 spellings (547→546 and
  123→123), a non-first IPv4 fragment passed as inert, and an ICMP echo reply
  admitted on one of two grounds — the peer's ICMP whitelist entry (a peer
  that knocked for ICMP access), or the record of an echo request the host
  itself sent (see *The host's own traffic* below).
  `nhp/utils/ebpf/xdpfilter_test.go`
  pins each of those, so a rule cannot quietly come back.
- **The AC's per-packet logs are bounded.** With the group open, every packet
  that reaches the filter is chosen by whoever sent it, so a log that grows per
  packet is a way to fill the disk the daemon runs on — a denial of service
  delivered through the defense. Both of the AC's per-packet channels are
  bounded now (see *The AC's per-packet logs, and what bounds them* below): the
  telemetry log by a token bucket in the kernel, a daily byte budget and a
  retention sweep, and the older audit log by the same three, with a budget of
  its own so a flood of deny lines cannot spend the allowance of the accept
  log. The exact per-class totals stay in the `[NHP-STAT]` lines and are never
  approximated: a line that was not written is a packet that was still
  counted.
- During a rehearsal, use the emergency port rollback in **Isolated Server or AC rehearsal** above.
- **Rollback** is unticking `open_ac_all_ports` and running `infra-demo apply`.
  The group returns exactly to tcp/443 + the knock port + tcp/22 from the relay
  SG. Nothing on the host changes; the telemetry stays and just counts less.

### Replacing an AMI / rebuilding an instance

`data.aws_ami.amazon_linux_2023` selects the reviewed image ID and version in
`ami.tf`, including deprecated images so deprecation does not block security
rollback plans. The pin names the encrypted private copy owned by the demo account
of AWS image `ami-0bdaca0026bed499d`. Keep its backing snapshot
and private launch permissions for supported rollback. The expected boot is
`6.12.115-140.210.amzn2023.x86_64` with the matching `kernel6.12` RPM;
two isolated authenticated boots on 2026-11-28 verified this pair, the default
kernel and the sole boot file, with distinct boot IDs. The temporary instances,
root volumes, security groups and one-use keys were removed. App, customer,
identity and supported rollback gates still apply. The encrypted snapshot uses
the demo account's enabled AWS-managed KMS key; no customer-managed key policy
or grant was added. Keep the image and backing snapshot retained.
The former source comment incorrectly predicted `6.12.113` for the same AWS
source image. The copied image actually boots `6.12.115`; the helper retains the
previous fixed `6.12.113` pair for hosts that run it. AWS advisory
[ALAS2023-2026-3335](https://alas.aws.amazon.com/AL2023/ALAS2023-2026-3335.html)
fixes this CVE in `6.12.113`; the later
[20261112 release](https://docs.aws.amazon.com/linux/al2023/release-notes/relnotes-2023.12.20261112.html)
includes `kernel6.12-6.12.115-140.210.amzn2023`. A boot-entry screenshot is not
running-kernel or owning-package proof.
`aws_instance.ami` is ForceNew. Without a lifecycle guard, a
later reviewed image pin would replace all three hosts on the next `apply`. The relay's private address is not pinned
by default, so a replaced relay comes back on a new address that the server's
live XDP whitelist does not contain — and the deploy that would fix the list
has to SSH through that relay. With the security group wide open, the window
between boot and the filter attaching is also an all-ports exposure.

`aws_instance.server`, `.ac` and `.relay` therefore carry
`lifecycle { ignore_changes = [user_data, ami] }`. Mirror persistent host
configuration in each `deploy-demo-v2` host job as well as user data; edits to
user data do not reach existing hosts.
A first-time `apply` uses the reviewed image pin. Confirm its actual running
kernel and owning RPM match the preparation helper before a fresh-host release.
Changing the AMI is now an explicit act, one host at a time:

1. Set the repository variable `DEMO_RELAY_PRIVATE_IP` to the existing Relay
   private IPv4 address. Confirm it in EC2 before setting the variable. The
   collector keys on Server and AC allow only that source address. Keep the
   variable set during future infrastructure runs.
   To review a Relay replacement, dispatch the infrastructure workflow with
   `replace_relay` and `retain_plan`, using the current server and AC port inputs.
   Review the full saved binary and JSON. The only managed changes permitted
   are replacement of the Relay and its EIP association. Retained plans contain
   deployment secrets. Use the existing private plan storage. The separate
   destroy action is outside this guard. Keep it on hold while live data
   requires this recovery proof.
2. Before replacement, save an encrypted backup and verify a restore of the
   Relay's `~/xdpstats` (including raw data, facts, state and counter snapshots),
   `/var/www/stats` and the Let's Encrypt lineage. Check that published history
   and totals survive. Keep the current private IP or verify the live server
   `RelayIPs` admits the new address. Verify the new Relay's SSH fingerprint
   before trusting it. Restore state before starting the collector or running
   `deploy-demo-v2`. Confirm the whitelist and XDP attachment checks pass.
3. During the approved outage, dispatch apply with `relay_maintenance`, the
   exact `reviewed_plan` reference, the same port policy and `confirm`. This
   replaces the Relay in place in Terraform state. The workflow skips SSH host
   key publication for this apply. Verify the replacement key through a trusted
   AWS channel before updating the stored SSH trust. Verify Relay, Server and
   AC SSH, the collector's restricted SSH access, Relay service and HTTPS,
   statistics publication, and the running kernel and CVE controls.
   Before another infrastructure apply or deploy, update the Relay key as
   follows. Pause other writers to the demo secret during this update.

   1. Get the replacement instance ID and confirm that it owns the Relay EIP.
      Read the ED25519 host-key fingerprint from EC2 console output for that
      instance. If the console has no fingerprint, use an authenticated EC2
      management channel. Stop if neither channel can verify the key.
   2. Run `ssh-keyscan -t ed25519 "$RELAY_IP" > "$verified_key"` and compare
      `ssh-keygen -lf "$verified_key"` with the trusted fingerprint. Stop on
      mismatch. Use a private directory for these files.
   3. From the demo AWS account, run the following with `RELAY_IP` set to
      the verified EIP and `verified_key` set to the verified key file. It
      changes only the Relay entry and preserves the existing server and AC keys.

      ```bash
      (
        set -euo pipefail
        umask 077
        work=$(mktemp -d)
        trap 'rm -rf "$work"' EXIT
        aws secretsmanager get-secret-value --region us-east-2 \
          --secret-id opennhp/demo --query SecretString --output text > "$work/current.json"
        jq --arg ip "$RELAY_IP" --rawfile key "$verified_key" '
          ($key | rtrimstr("\n")) as $relay
          | if ($relay | split(" ") | .[0]) != $ip then error("Wrong Relay address")
            else .ssh_host_keys |= (split("\n") | map(select(length > 0 and
              (split(" ") | .[0]) != $ip)) + [$relay] | join("\n")) end
        ' "$work/current.json" > "$work/updated.json"
        aws secretsmanager put-secret-value --region us-east-2 \
          --secret-id opennhp/demo --secret-string "file://$work/updated.json" >/dev/null
      )
      ```

4. For this AMI rollout, keep the AC and server replacements on hold
   until Relay recovery and SSH access pass. After that, replace and re-deploy
   the AC, then the server. Re-associate the server EIP and check the whitelist
   admits the SSH source before the filter attaches.

If the AMI had already drifted when the guard was added, the pending replace
disappears from the plan instead of executing.

### Knock 端口怎么改

`var.nhp_listen_port`（`terraform/demo/variables.tf`）是 NHP knock 端口的**唯
一**真源。`aws_security_group.server` 的 "NHP UDP" 入站规则、
`aws_security_group.ac` 的对端 UDP 规则、`server/config.toml` 的
`ListenPort`、`ac/server.toml` 和 `relay/config.toml` 里 server peer 的
`Port`，四份全部从此变量派生。三份 TOML 在 `deploy-demo-v2` 的
`configure` job 里被 `scripts/generate-nhp-keys.sh` 用 `${NHP_SERVER_PORT}`
渲染（来源是 `terraform output -raw nhp_listen_port`），所以**渲染出的端口
总是等于已 apply 的状态**，配置永远不会先于安全组切换。

**灰度顺序（缺一步就要预演一次再下）**：

1. 编辑 `terraform/demo/variables.tf`，把 `var.nhp_listen_port.default`
   改成目标端口（demo 当前为 `443`）。这一步**只改源码**，不立即生效。
2. 跑 `infra-demo` workflow 的 `apply`。这一步把 SG 规则切到新端口——**此时
   server 上的 daemon 还在听旧端口**（配置没改），中间会有数十秒到数分钟
   的 knock 中断，demo 性质下可接受。
3. 跑 `deploy-demo-v2` workflow。`configure` job 读到的就是新端口，
   三份 TOML 渲染出新端口 → server SG 已经在新端口上 → drop-in 调整
   `ip_unprivileged_port_start`（见下）→ daemon 重启监听新端口 → 敲
   门恢复。

**回滚**：把 `var.nhp_listen_port.default` 改回旧端口（demo 之前为
`62206`）→ 跑 `infra-demo apply` → 跑 `deploy-demo-v2`。两步顺序对了就不
会出现「配置与 SG 不一致」的中间态。

**为什么不用 `CAP_NET_BIND_SERVICE`**：demo 上 `nhp-serverd` 以
`User=ec2-user` 运行，unit 的 `CapabilityBoundingSet` 只有 `CAP_BPF
CAP_NET_ADMIN CAP_PERFMON`。直接授予 `CAP_NET_BIND_SERVICE` 会让
`CapAmb` 不为 0，`deploy-server` 的 `Verify the XDP loader gave its
capabilities back`（要求 `v & ~BPF == 0`）会失败，而且 `nhp-serverd` 同时
跑在 `docker/Dockerfile.server` 的 root 上下文中，没了收紧就静默拿走
`CAP_DAC_OVERRIDE` 和 `CAP_NET_BIND_SERVICE`（CLAUDE.md 的 capability 不
变量）。改用 `net.ipv4.ip_unprivileged_port_start=$NHP_LISTEN_PORT`（且仅当
端口 < 1024）：drop-in 视情况加
`ExecStartPre=+/sbin/sysctl -q -w net.ipv4.ip_unprivileged_port_start=$NHP_LISTEN_PORT`，
端口 < 1024 时也写 `/etc/sysctl.d/99-nhp-server.conf` 持久化；
`terraform/demo/userdata/server.sh` 同步同样一行（新机路径）。两处必须一
致——存量机只看 drop-in，新机只看 userdata，缺一就出意外。**放宽这个 floor
只是放宽本机任意非特权进程可绑定的端口范围**，并不直接改变入站暴露面；真正
约束主机入站的是安全组（`aws_security_group.server` / `.ac`，只放 UDP/
${NHP_LISTEN_PORT} + 仅来自 relay 安全组的 22）和「这台主机只跑一个服务」
的事实，XDP 过滤器是 fail-open 设计，**不能**当成这个约束来读。回滚时如
果新端口 ≥ 1024，`deploy-demo-v2` 会主动 `rm` 掉 `99-nhp-server.conf` 并把
内核 floor 恢复到 1024，避免旧的「任何非特权用户可绑 443-1023」的状态留
在主机上。

**如果新端口 daemon 起不来且 SSH 也被 XDP 挡住**：走上面
"If the host is already unreachable, reboot the instance" 同一条路径：
`aws ec2 reboot-instances`（无需 SSH），DHCP 先于 `nhp-serverd` 起来，主
机地址回来、tcp/22 在 XDP 重新挂上之前有一个窗口可用。

Hands-on verification — a netns rehearsal that exercises every branch of the
decision tree, the baseline to capture before the first deploy (including the
check that the whitelisted address is the one the host actually sees SSH
arrive from), the same commands to re-run afterwards, and the recovery paths
if it does go wrong — is in **[VERIFY-server-xdp.zh-cn.md](VERIFY-server-xdp.zh-cn.md)** (Chinese).

## Analysing the XDP event log (attack report)

`nhp-serverd` writes `logs/nhp_server_xdp-YYYY-MM-DD.log`. Copy the files off the
host over the existing SSH channel (through the relay jump host), then run the
offline report tool on your workstation:

```bash
cd endpoints
go run ./xdplog-report -in ./xdp-logs/ -top 10 -format md -out report.md
# optional region section from your own CIDR->region CSV (cidr,region[,city]):
go run ./xdplog-report -in ./xdp-logs/ -geo-csv ip2region.csv
# share externally with source addresses truncated:
go run ./xdplog-report -in ./xdp-logs/ -mask-ip -format json
```

Reading the report: attack = `[NHP-DROP]`. Packet totals are exact (summed from the
per-minute `[NHP-STAT]` lines); source IP, port and region rankings come from the
rate-limited per-packet lines and are samples. A budget-exhausted warning means
rankings after that point are incomplete. The tool never touches the network.

## XDP attack stats site (stats.opennhp.org)

`https://stats.opennhp.org/` is a public, read-only site built nightly from
the same `nhp_server_xdp-YYYY-MM-DD.log` files the daemon writes on
nhp-server. Days the collector could not pull are skipped silently; today is
marked `partial`. Source IPs on the public pages are masked (`a.b.c.x` /
IPv6 /48). Raw logs (unmasked) live on the relay host at
`/home/ec2-user/xdpstats/raw/` for retroactive re-runs after a classifier
update.

### Daily flow at a glance

```
nhp-serverd
   └─ writes logs/nhp_server_xdp-YYYY-MM-DD.log  (0600, ec2-user)

[relay cron] xdpstats.timer  (OnCalendar=*-*-* 00:20:00 UTC, Persistent=true)
   └─ xdpstats-collect.sh
        ├─ ssh ec2-user@nhp-server list    (forced: deploy/scripts/nhp-xdplog-export.sh)
        ├─ ssh ec2-user@nhp-server get <date>  (same forced command)
        ├─ gzip -> /home/ec2-user/xdpstats/raw/server/*.log.gz  (0700, 90-day retention)
        └─ xdplog-report site
             ├─ /var/www/stats/{index.html,index.json,countup.js,totalnumber.js,d/server/<day>.{html,json}}
             ├─ state -> /home/ec2-user/xdpstats/state.json  (kept OUTSIDE the web root)
             ├─ facts -> /home/ec2-user/xdpstats/facts/server/<day>.facts  (same reason)
             └─ history -> /home/ec2-user/xdpstats/history.json  (baseline for the pre-floor days)
                                                │
                          nginx vhost (stats.conf) ─────────────► https://stats.opennhp.org/
```

The collector's SSH keypair (`stats_collector_ssh_*` in `opennhp/demo`) only
runs the export script on the server side; shell, scp, sftp, and any other
command are refused by `authorized_keys`. The optional live counter adds only `snapshot`, a fixed root-owned sampler
with no caller-supplied arguments; it returns count and generation metadata,
not packet records. Rotate the same collector key if either reader is
compromised; deleting its managed authorized_keys entry disables both readers.
The forced-command script itself further restricts `get` to a strict `^\d{4}-\d{2}-\d{2}$` date with no path
separators. The relay reaches nhp-server through the existing
relay→server SSH path (already in the XDP whitelist and security group);
no firewall, capability, or `xdp.toml` change.

**A deploy republishes the site.** `xdplog-report site` only rewrites the
index when an input moved — a day's log changed, a day was unpublished, the
history snapshot's bytes changed. A deploy that changes what the site
publishes (the figures, the hero, the markup) would therefore leave the
previous build published until some log happened to change. So the
`deploy-xdpstats` job runs the collector once with `XDPSTATS_SITE_FORCE=1`,
which makes it pass `-force` to `xdplog-report site`: every cached day is
re-analyzed and every page and the index are rewritten. The flag travels in
the systemd manager's environment (`systemctl set-environment`), so the run
still happens inside the unit's sandbox rather than as a bare ssh command,
and it is cleared again right after, so the daily timer run stays
incremental.

The job does not take the collector's exit code as the answer, because it
cannot be one. A run that lost the collector's lock exits zero without
touching the site; a run that could not list a source exits non-zero with
the site perfectly rebuilt. So the job checks two things about the run it
started: the collect log lines **that run** wrote must contain the
forced-rebuild line, and the published `index.html` must be newer than a
marker file created before the run. The first says the flag reached the
collector; the second says the file nginx serves was rewritten. A source that
could not be listed is reported as a warning rather than a failure — the
site was rebuilt, but the published days may be stale, and the collector's
unit still records the failure. The published region figure is bounded at
250 — there are only ~250 ISO 3166-1 alpha-2 codes, and a total above that
is the double count the region rule exists to prevent.

A step after the first run guarantees two things whatever the run did: the
force flag does not outlive the deploy (a leaked `XDPSTATS_SITE_FORCE` would
force every daily run to rebuild the whole site, and nobody would notice),
and the daily timer is running (the first run stops it for the forced
rebuild; a timer that will not start is a failed deploy, not a warning).

**Publishing floor.** `xdplog-report site` publishes nothing before `-since`
(default `2026-10-16`): no detail page, no index row, and no share of the
all-time total. The XDP filter was attached after those logs were written, so
that record is partial and counting it would understate the totals by an
amount nobody can audit. The collector passes no `-since`, so the deploy picks
up the default automatically; to move the floor, change `defaultSiteSince` in
`endpoints/xdplog-report/site.go` (a rebuild) rather than editing the relay.
A `-since` that would exclude every discovered day is **refused** rather than
published, so a typo fails the timer loudly instead of blanking the public
site. The refusal happens before anything is deleted, so that same typo cannot
turn the site into a list of dead links either.

**Unpublishing is real.** The site was already serving pre-floor days before
the floor existed, so the first run with the floor **deletes** their
`/var/www/stats/d/server/<day>.{html,json}` and drops their `state.json`
entries (`unpublishDay` in `site.go`). Nothing links to them any more, but a
file left in the web root is still reachable at its old URL and in search
caches — unlinked is not unpublished. Removing them also marks the index dirty,
so the row leaves `index.json` and the hero total in the same run. If a file
cannot be removed the run still writes the index and state and then fails, so
the leftover shows up in the timer journal instead of quietly. Raw logs and the
collector's raw cache are never touched.

**Template changes reach old pages.** Each day page records the
`siteRenderVersion` that rendered it in `state.json`, so bumping that constant
in `site.go` re-renders every published day on the next run — no `-force`, no
deleting state.json. Days whose raw log the collector already pruned are
re-rendered from their published `<day>.json` without recomputing any numbers.
Expect one full page rewrite in the first run after a template change.

`totalnumber.js` in the web root carries three all-time figures as JavaScript
constants, for other sites to embed via
`<script src="https://stats.opennhp.org/totalnumber.js">`:
`NHP_TOTAL_ATTACK_BLOCKED` (exact attack packets — the same number the hero
shows), `NHP_TOTAL_ATTACK_SOURCE_IPS` (distinct source addresses since the
floor) and `NHP_TOTAL_ATTACK_REGIONS` (distinct regions (ISO 3166-1 alpha-2
codes) those addresses were attributed to). The constant is named for what it
counts: it used to be called `NHP_TOTAL_ATTACK_COUNTRIES`, and that name is
gone, because the ISO 3166-1 list covers dependencies, disputed areas and
special political areas as well as states. A site that embeds this file has to
switch; the deploy pipeline's gate greps the new name. It has its own nginx
location with a short `Cache-Control`; no CORS header, because a classic
script does not need one and the importing page's own CSP governs it.

**Rolling back across the region rename.** The per-day JSON writes `region`
(`schema: 2`) and `history.json` writes `totals.regions`. This release still
reads the old `country` / `countries` keys, and rewrites a published day whose
raw log is gone in the new format. A binary from before the rename does not
know the new keys: it re-renders those page-only days with an empty region
column (their numbers are unaffected). Redeploying the current release
restores the column; nothing has to be deleted by hand.

**GeoIP.** The collector passes `-geo-mmdb <path>` to `xdplog-report site`
when a database is readable, and logs which way it went (`GeoIP enabled from …`
/ `no readable GeoLite2-City database under …`). The database is installed by
`deploy-xdpstats`: its `Install the GeoLite2-City database from S3` step
downloads `s3://$TF_STATE_BUCKET/demo/GeoLite2-City_<builddate>.tar.gz` (the
object key is the workflow's top-level `env` `GEOIP_S3_KEY`; the bucket name is
the `TF_STATE_BUCKET` repository variable, never hard-coded), validates the
archive's manifest, and installs it on
the relay as
`/home/ec2-user/GeoLite2-City_<builddate>/GeoLite2-City.mmdb` (directory `0700`,
file `0600`, owner `ec2-user`, replaced atomically via a temporary file and
`mv -f`). MaxMind's licence means the database is never committed to the
repository, never included in a build artifact and never placed in a public
bucket: it only travels private bucket → the runner's temporary disk → the
relay. The
collector takes `XDPSTATS_GEO_MMDB` when it is set, and otherwise the newest
readable `/home/ec2-user/GeoLite2-City_*/GeoLite2-City.mmdb` (the dated
directories sort in build order), so unpacking a newer build into its own
directory keeps working. Every published day then gains a region table and the
region total starts filling in. Installing it re-analyzes the days already
published — each day records the geo source it was built with, and their raw
logs have not changed, so nothing else would mark them stale. Expect one full
day rewrite in the first run after the database appears. A day whose raw log
has already aged out of `xdpstats/raw` cannot be re-analyzed and keeps the
attribution it was published with; removing the database later never triggers
a rebuild for the same reason, and a `-force` rebuild (which every deploy
runs) without a database now keeps each day's existing regions instead of
erasing them. After replacing the file with a newer GeoLite2 build, the next
collector run picks it up and re-derives attribution; to force it immediately,
run `sudo -u ec2-user /usr/local/bin/xdplog-report site -logs
/home/ec2-user/xdpstats/raw -out /var/www/stats -state
/home/ec2-user/xdpstats/state.json -geo-mmdb <new path> -force`.

*Moving to a newer GeoLite2 build.* Upload the new tarball to the same bucket
under the same `demo/` prefix, change the single `GEOIP_S3_KEY` line in
`.github/workflows/deploy-demo-v2.yml`, and run the deploy: the step installs
it into its own dated directory, and the collector picks the newest readable
dated directory (lexicographic order is build order for the dated directories
MaxMind ships) without any further change. A new build changes the recorded
geo source, which marks every published day stale, so the next run
re-analyzes and rewrites every page and the index — that full rewrite is
expected. A day whose raw log has already been pruned from `xdpstats/raw`
(older than 90 days) cannot be re-attributed and keeps the facts it was
published with. Older `GeoLite2-City_*` directories are deliberately **not**
removed by the deploy, so disk usage grows by one database per build; pruning
them is a later improvement.

*What a failure looks like.* The database is now pipeline-managed, so a
missing one fails the deploy instead of silently publishing an empty region
table. `Install the GeoLite2-City database from S3` fails — and the deploy goes
red, before the forced rebuild, so the site is not rebuilt — when the S3
object is missing, when the deploy role cannot read it, when the archive's
manifest is rejected (an absolute path, a `..` member, or anything other than
exactly one `GeoLite2-City.mmdb`), or when the installed file fails the remote
check: not readable, smaller than 1 MiB, or without the metadata start marker
the reader looks for — the bytes `0xAB 0xCD 0xEF` followed by `MaxMind.com`,
searched as hex in the file's last 1 MiB. That last check prints the file's
size, its first 32 bytes and `file`'s verdict when it fires. It is worth
knowing what that marker is: the first deploy after this step was added failed
on a perfectly good 63 MB GeoLite2-City database, because the check searched
for the string `MaxMind.com MMDB metadata`, which no MaxMind database
contains. `oschwald/maxminddb` — the reader behind `xdplog-report` — looks for
`\xAB\xCD\xEFMaxMind.com` and nothing more. The `First run` step fails the
deploy as well when the collector did
not adopt **the database this deploy installed**. The install step exports the
exact path it installed (`/home/ec2-user/GeoLite2-City_<builddate>/GeoLite2-City.mmdb`,
step output `installed_path`), and the check takes the path out of the last
`GeoIP enabled from <path>` line the run wrote and fails unless the two are
identical. It therefore catches both cases the collector's own selection can
produce: `XDPSTATS_GEO_MMDB` pinned at a different readable file, and a newer
dated directory shadowing the installed one — which is also what a rollback of
`GEOIP_S3_KEY` to an older build looks like, since older directories are never
pruned, so the lexicographically newer one keeps winning. The error prints both
paths; recover by pointing `XDPSTATS_GEO_MMDB` at the installed path, removing
the shadowing directory, or setting `GEOIP_S3_KEY` to the build the collector is
meant to use. (Looking only for the `GeoIP enabled from` line is *not* enough:
the collector writes it for any readable database, so a run using a different
one would pass.) A run with no such line at all — no readable database — fails
the same way. Re-upload the object (the state bucket is versioned)
and re-run the deploy to recover.

**Where the all-time source and region counts come from.** Not from
`index.json`: `unique_attack_ips` is a per-day count, and an address that
scans the host every day is one attacker, so summing the days over-counts it
once per day. Each day's set of sources and regions is therefore captured
while its raw log still exists and stored beside `state.json` at
`/home/ec2-user/xdpstats/facts/server/<day>.facts` (0700 dir, 0600 files —
hashed addresses, and a 64-bit hash of an IPv4 is reversible, so this must
never be published; the nginx vhost refuses `/facts/` for the case where
`-state` is ever pointed inside the web root). `unpublishDay` removes a day's
file with its pages, so moving the `-since` floor forward cannot leave a
removed day's attackers in the total. A day whose facts file is missing
contributes nothing and is named in `xdpstats/collect.log` as
`site: N day(s) contribute no source/region data (...)` — the run still
publishes, because the packet total is unaffected.

### History baseline (`history.json`)

The site publishes nothing before `-since` (default `2026-10-16`) and the
collector's cache does not reach back past the daemon's 14-day retention, so
the totals for the days before that floor lived nowhere. A copy of the
homepage saved while it was still current was the only carrier of them, and
`xdplog-report history` freezes that copy into the file the site reads:

```bash
cd endpoints
go run ./xdplog-report history \
  -html  xdplog-report/testdata/history-page-2026-10-26.html \
  -out   ../deploy/config-templates/xdpstats/history.json
```

- **Where it lives.** `/home/ec2-user/xdpstats/history.json` on the relay,
  installed by `deploy-xdpstats` from
  `deploy/config-templates/xdpstats/history.json` (0640, beside `state.json`
  in the 0750 directory). It is **not** in the web root and the nginx vhost
  needs no change for it.
- **What the collector does.** `xdpstats-collect.sh` passes
  `-history $XDPSTATS_DIR/history.json` when the file is readable and logs
  `history snapshot in use: …`; when it is missing it logs
  `no history snapshot at …; the site counts from its own data only`. The
  site itself refuses to run with a `-history` path it cannot read, so a
  snapshot that is installed but unreadable fails the timer loudly instead
  of shrinking the published totals.
- **A frozen day wins.** The days the snapshot lists are published from the
  snapshot; the collector's copy of the same day is not analyzed, not
  published and not counted. Without that, the overlapping days would be
  counted twice and the hero total would read `7,002,040` instead of
  `3,501,020`. The frozen rows carry `"history": true` in `index.json` and
  a `history` chip on the homepage, and **their date is not a link**: the
  snapshot has the day's summary, not its DROP events, so there is no
  detail page to open. The pages the site published for those days before
  the snapshot was installed are **not deleted** — unlinked is not
  unpublished — they simply stop being linked.
- **The packet total stays reproducible.** The snapshot's
  `totals.blocked` must equal the sum of its own days' `drop_pkts`, and the
  site refuses to load a snapshot where it does not. So the hero total is
  still the sum of every row of `index.json`.
- **The source count adds the snapshot's remainder; the region count never
  uses it.** Both figures are unions over every published day. For sources,
  the part of `source_ips` the snapshot's days whose per-day records are gone
  alone can have contributed is added to the union: a source active in both
  periods is counted once in each, so that figure is an **upper bound**. For
  regions, the snapshot's own count is **never applied at all**: the
  published figure is the union over the published days and nothing else.
  Regions are a closed set the two periods share almost entirely, so adding
  would count most of them twice and could exceed the number of regions
  there are, and the larger of the two sets could only ever be a **lower
  bound** that misses a region seen in one period alone. The homepage,
  `totalnumber.js` and the README all say which bound each figure is.
- **Expect the region figure to drop.** The deployed snapshot used to record
  130 regions, and the site published that baseline *plus* its live union
  (162 on 2026-11-12) — more regions than there are. The snapshot now
  records `regions: 0` and the site ignores the field, so the published
  figure is the live union alone (about 32 on 2026-11-12) and can never
  exceed the ~250 ISO 3166-1 alpha-2 codes. That is the fix, not a
  regression: the old number counted regions seen in both periods twice.
  The source count does not drop — it still carries the snapshot's
  remainder.
- **Rolling it back** is removing the day from `history.json` (or the whole
  file): the next run rewrites the homepage, the day becomes a live row
  again and the day page is linked once more. The fingerprint of the file
  lives in `state.json`, so any edit rewrites the index even when no log
  changed.

### Deploy order: `infra-demo apply` comes first

The `stats.opennhp.org` A record is `cloudflare_record.stats` in
`terraform/demo/dns.tf`. `deploy-demo-v2` never applies Terraform — the
`configure` job only reads the state — so on a state where that record has
never been applied the hostname is NXDOMAIN for the whole run. Cert issuance
does **not** notice: certbot's DNS-01 challenge writes a TXT record through
the Cloudflare API and never looks up the A record, so the vhost, the
collector and the timer would all install cleanly and the run would only go
red at the final `curl https://stats.opennhp.org/`.

So `deploy-xdpstats` refuses before it touches the relay: the first step is a
preflight that resolves `stats.opennhp.org` against `1.1.1.1` and requires
exactly one A record equal to `aws_eip.relay.public_ip`. Missing, absent, or
pointing somewhere else ⇒ red run with the relay untouched and the message
naming `infra-demo` with `action=apply`. It retries for up to a minute so a
deploy started right after an apply is not defeated by resolver caching.

Correct order for a release that includes the stats site:

```
infra-demo (action=apply)   →   deploy-demo-v2 (confirm=deploy)
```

After the first apply, subsequent deploys need no Terraform run — the record
is in the state and DNS outlives it.

### Retired hostnames (DNS)

`demologin.opennhp.org` and `auth-plugin.opennhp.org` no longer resolve. Both
were names of the cluster 1 nhp-server: `demologin` was the legacy alias of the
retired demo login page, and `auth-plugin` was the host's original name.
`auth-plugin` appears in certificate transparency logs from before the
wildcard certificate replaced the per-host ones, and CT cannot be withdrawn,
so a name that still resolves keeps handing the nhp-server's public IP to
anyone who reads those logs. `server.opennhp.org` is the only public name of
that host now; it never appeared in a per-host certificate, because it was a
CNAME alias and CT records SANs.

**Retiring a hostname means moving the address off it first.** `server` was a
CNAME to `auth-plugin`, so deleting the `auth-plugin` A record alone would
have left `server.opennhp.org` a dangling CNAME — NXDOMAIN — and taken the
native agent flow with it: `UdpPeer.ResolveHost` (`nhp/core/peer.go`) resolves
the peer's `Hostname` over DNS and has no static-IP fallback. The A record
moved to `server` in the same change that dropped `auth-plugin`, so the live
name resolves exactly as before and the retired one resolves to nothing.

**A record's type cannot be changed in place.** Moving a name from one record
type to another (a CNAME to an A record) is not an update the Cloudflare
provider can make: it has to delete the record and create it again, and it
refuses to create a record whose name is already taken — *"expected DNS
record to not already be present but already exists"*. So a type change takes
**two applies**: the first drops the old record, the second creates the new
one, and the name does not resolve in between. The `auth-plugin` retirement
was made in one apply instead: the provider created the A record on
`server.opennhp.org`, refused to go on with it, and the apply failed with
the address live in Cloudflare and nothing in the state to describe it.

**An apply that dies in that window is repaired by the next one.**
`scripts/adopt-dns-records.sh` adopts such records back into the state: for
every `cloudflare_record` the configuration declares, a live record the state
cannot describe — the record is missing from the state, or the state's type
differs from the live one, or the state names another id than the one the
zone holds — is imported into the state, and the plan is then run again against
the state it adopted. Where the state and Cloudflare agree on the type *and*
the id, nothing is touched, so a record whose content was changed out of band
is still corrected by the plan. The adoption is a repair, not a drift detector,
and it says what it adopted in the run's log. After an apply that failed this
way, re-run `infra-demo` with `action=apply` and `confirm=confirm`: the
adoption puts the record back into the state and the apply then has nothing
left to change for it.

**A record's id matters as much as its type.** A state that holds the right
type under an id the zone does not hold describes nothing that is live: the
record was deleted and created again in the dashboard, or an apply destroyed it
and created it again before it died. The plan then refreshes the id, gets a
404, drops the entry and plans a create — which fails with *"expected DNS
record to not already be present but already exists"*, the very failure this
script exists to repair. The adoption compares the ids as well as the types,
and replaces the stale entry the same way it replaces one of another type
(`terraform state rm`, then `terraform import` of the live record).

**Only a confirmed apply adopts.** A plan run reads the state and the zone and
prints what an apply would adopt; it changes nothing, because a plan run is
unattended (it runs on every push to `main`), needs no confirmation, and has
to stay read-only. The adoption — `terraform state rm` and `terraform import` —
is therefore an apply-only step, and it is the only step in the workflow that
changes the state outside of the apply itself.

**The Cloudflare token never reaches a command line.** The token is passed to
the script in its environment and reaches curl through its configuration on
stdin (`curl --config -`), not as an argument: the arguments of a process are
readable by every other process on the machine (`ps`, `/proc/<pid>/cmdline`),
and the script runs unattended on the runner on every push.

**The adoption is covered by tests.**
`tests/scripts/test_adopt_dns_records.sh` runs the script against a stubbed
Terraform and a stubbed Cloudflare API: a plan run changes nothing, an apply
adopts the live record and plans again, a record of another type is refused, a
record the state names by another id is replaced, the token never appears
among curl's arguments, a state that cannot be read stops the run, and a failed
import puts the state back. It runs in the `ubuntu-build` workflow, so a change
to the script cannot reach the demo pipeline unexercised.

**Three things stop the adoption instead of guessing.** Each one leaves the
state exactly as it was and fails the run, because each of them is a decision
for a human:

- **A live record whose type the configuration does not declare.** Adopting it
  would leave the plan with a record type to change, which the provider cannot
  make in place — it would delete the record and create it again, which is the
  window in which the name does not resolve. Delete the live record in
  Cloudflare first, or change the configuration to declare the type that is
  live.
- **More than one live record of the declared type on the same name.** Which
  one the configuration means is not a question the pipeline may answer.
- **A state that cannot be read.** A failed state read is not a state without
  the record: it is a state the run does not understand, and treating it as
  "the record is absent" is how a record gets removed from the state by
  accident.

**The adoption is recoverable.** Before it removes anything from the state it
takes a backup (`terraform state pull`), and a failed import puts that backup
back (`terraform state push -force`), so a failed adoption cannot leave a
record in Cloudflare and out of the state — the orphan this step exists to
repair.

**Order.** Edit `terraform/demo/dns.tf`, then run `infra-demo` with
`action=apply` and `confirm=confirm`; the commit itself cannot change DNS.
`deploy-demo-v2` never applies Terraform — its `configure` job only reads the
state. A retirement that only drops a DNS record needs no `deploy-demo-v2`
run (the demologin retirement did, because the nginx vhost had to be torn
down on the long-lived host).

### Manual recovery / debugging

- **Pull didn't happen today / status is "failed":**
  ```bash
  ssh relay-jump
  sudo journalctl -u xdpstats -n 100 --no-pager
  sudo systemctl start xdpstats.service   # one-shot, idempotent
  tail -200 /home/ec2-user/xdpstats/collect.log
  ```
  Most failures are an expired `opennhp/demo` entry (`stats_collector_ssh_*`),
  the server host being down, or a recent deploy that left an older
  `nhp-xdplog-export.sh`. The unit logs the SSH banner verbatim.

- **Backfill a missing day** (must be inside the daemon's
  `serverLogRetentionDays = 14`, nhp/utils/ebpf/engine_linux.go:1126):
  ```bash
  ssh relay-jump
  /home/ec2-user/xdpstats/xdpstats-collect.sh -v
  ```
  The script's `list` + per-day `get` loop fetches whatever is newer than the
  local cache.

- **Force a full rebuild** after editing `endpoints/xdplog-report/classify.go`
  (so a new DROP reason or category applies retroactively). A deploy already
  rebuilds the site (see "A deploy republishes the site" above); this recipe
  is for a change that is not going through a deploy, and for rebuilding
  without re-pulling the logs:
  ```bash
  ssh relay-jump
  cd endpoints && go build -o /tmp/xdplog-report ./xdplog-report && \
    sudo install -m 0755 /tmp/xdplog-report /usr/local/bin/xdplog-report
  sudo -u ec2-user /usr/local/bin/xdplog-report site \
    -logs  /home/ec2-user/xdpstats/raw \
    -out   /var/www/stats \
    -state /home/ec2-user/xdpstats/state.json \
    -force
  ```

  The same rebuild through the collector, which also re-pulls the logs:
  ```bash
  ssh relay-jump
  /home/ec2-user/xdpstats/xdpstats-collect.sh -v -f
  ```

- **Rotate the collector keypair** (e.g. compromised relay host):
  ```bash
  # 1. Re-generate the pair in opennhp/demo; the script is idempotent so a
  #    second invocation just rotates the missing half:
  ./scripts/generate-nhp-keys.sh --binary-dir ./release \
    --template-dir ./deploy/config-templates \
    --output-dir ./deploy/configs \
    --server-private-ip "$SERVER_PRIVATE_IP" \
    --ac-private-ip   "$AC_PRIVATE_IP" \
    --domain opennhp.org
  # 2. Re-run deploy-demo-v2 with confirm=deploy. deploy-server REPLACES
  #    the managed line in /home/ec2-user/.ssh/authorized_keys: it greps out
  #    every line carrying the key comment `stats.opennhp.org-collector`
  #    (the tag is stable across rotations, the key material is not) and
  #    appends the current one, so a rotation cannot leave the old key
  #    behind. Deploy public-key rows are never touched.
  #    deploy-xdpstats installs the new private key at
  #    /home/ec2-user/.ssh/stats_collector_key.
  # 3. Verify exactly one collector line remains:
  #      ssh nhp-server 'grep -c stats.opennhp.org-collector ~/.ssh/authorized_keys'
  ```

- **Add a new source** (AC, etc. — currently only `server` is wired):
  1. Extend `endpoints/xdplog-report/parse.go` (or split into a separate
     sub-package) to understand the new log's line shape.
  2. Provision a new SSH keypair the same way as `stats_collector_ssh_*` and
     wire it into the new host's `authorized_keys` via `deploy-ac` (or a new
     sibling job).
  3. Add a `<name> <ssh_user> <host> <log_dir>` line to
     `deploy/config-templates/xdpstats/sources.conf` and re-run
     `deploy-demo-v2`.

### Things the site deliberately does NOT do

- No login / no auth wall / no geo-restriction: the data is mask-anonymized
  attack telemetry by design (see CLAUDE.md "XDP attack stats site").
- No exposure of the server's private IP: detail pages only show the
  `Hostname` from the daemon's `config.toml`.
- No GeoIP enabled by default. `xdplog-report site -geo-mmdb /path/to/GeoLite2-City.mmdb`
  turns it on locally for debugging only; the systemd unit does not enable it
  unless a file is mounted at the documented location.


## CVE-2026-98432 containment

The Linux IPv4 TCP flaw is described in the [AWS security bulletin](https://aws.amazon.com/security/security-bulletins/2026-160-aws/) and [Amazon Linux CVE record](https://explore.alas.aws.amazon.com/CVE-2026-98432.html). Container rebuilds do not patch the host kernel.

New-host user data and each server, AC, and relay deploy job run `scripts/mitigate-cve-2026-98432.sh`. It installs `layerv-kernel-mitigation.service`, matching the unit already installed on the live hosts. Reapplying it is safe. Verify the unit is active and enabled, `sysctl net.mptcp.enabled` is zero, and both raw PREROUTING and OUTPUT contain the comment-tagged DROP rule.

Each path first runs `scripts/prepare-kernel-containment.sh`. It disables
MPTCP and verifies the value before it checks for firewall tools. It writes
`net.mptcp.enabled = 0` to `/etc/sysctl.d/90-layerv-mptcp.conf` for future
boots. Keep this host policy separate from the temporary CVE override.

Existing hosts ignore user data changes. The next `deploy-demo-v2` run
installs this file over SSH on each selected demo host. The preparation
step requires the MPTCP setting on these kernels. A missing setting, a
failed write or a value other than zero must stop the deploy. Keep the
policy line without a leading minus sign. After a reboot, check the file,
the running value and `systemctl status systemd-sysctl.service`. If the
unit fails after a kernel or AMI change, check that the new kernel
supports MPTCP before you put the host into service.

If firewall tools are missing, the script permits a download only on the
exact qualified running kernel
and owning RPM. The AMI lookup is pinned to the November 20 kernel-6.12 image;
review and qualify the image and admitted kernel/RPM pair together before a
later image change. A refused bootstrap is not a healthy replacement.
Keep the existing app artifacts and identities during qualification. Do not
replace a live host or run a broad demo deployment to qualify this source edit.
Use the normal reviewed plan and attended release path, with binary deployment
and key regeneration off. Fresh-host, customer and supported fixed rollback
qualification remain open until there is actual evidence. Keep all CVE controls.
A vulnerable host with missing firewall tools stops before download and still
has no IP-options DROP rules; MPTCP alone does not contain the flaw. Do not
bring it into service. Restore it from a protected fixed image or use an
attended offline package/containment recovery. A refused deploy is not recovery.

The rule deliberately drops **all IPv4 packets with IP options**, including UDP and ICMP. It does not match TCP options, ordinary IPv4 headers, or IPv6. Disabling MPTCP alone is incomplete containment.

Keep containment until the actual running kernel is vendor-fixed after reboot,
and every applicable replacement and supported rollback path stays protected.
Native services and the required customer path must also pass. Keep startup
containment wherever a vulnerable image or retained kernel can still be used.
Deliver removal through reviewed source, a Sandbox canary and a bounded normal
production release. Only after those gates pass, remove this mitigation:

```bash
sudo systemctl disable --now layerv-kernel-mitigation.service
for chain in PREROUTING OUTPUT; do
  sudo iptables -w 30 -t raw -D "$chain" -m u32 --u32 '0>>24&0x0f=6:15' -m comment --comment CVE-2026-98432 -j DROP
done
sudo rm /etc/sysctl.d/99-layerv-cve-2026-98432.conf
sudo rm /etc/systemd/system/layerv-kernel-mitigation.service /usr/local/sbin/layerv-kernel-mitigation
sudo systemctl daemon-reload
```

Restore MPTCP according to the host's normal policy. Do not flush any firewall table or ipset. Removing containment before the running kernel is fixed restores exposure.

### CA custody during infrastructure changes

Demo Infrastructure checks the GitHub and AWS CA values during both plan and
apply. A mismatch fails before Terraform or any secret write by default. Select
`sync_stealth_ca` only for separately authorized CA provisioning or rotation; it permits a
write only during apply. A plan remains read-only even when that option is set.
Keep it false for packet telemetry or image work. The workflow never prints CA
material. An equality receipt proves only that comparison at that run; retain
current secret-version and operator custody until apply and verification finish.

A plan with CA sync selected still reads the existing AWS CA; it does not show
the pending CA change. Review the fresh apply plan after an authorized CA sync.
After an authorized emergency upload, verify the approved AWS CA and reconcile
GitHub Secrets to that approved pair before ordinary plans resume. Do not select
CA sync merely to make a mismatch check pass.

## XDP dataset publisher (OpenNHP/nhp-dataset)

The relay publishes the finished UTC days of the nhp-server XDP log — full
source addresses, minus our own infrastructure identifiers — to
`OpenNHP/nhp-dataset`. This is what the stats site's "archived in the
nhp-dataset repository" claim is backed by, and it is time-critical: the raw
cache on the relay is pruned at 90 days and nhp-server keeps 14, so a day that
is not published is a day that is gone.

### Register the deploy key (once, before the first enable)

The publisher authenticates with a dedicated ed25519 key, not a token:

```bash
# 1. create the pair in opennhp/demo (idempotent; the configure job does this too)
scripts/generate-nhp-keys.sh --binary-dir ./release \
  --template-dir ./deploy/config-templates --output-dir ./deploy/configs \
  --server-private-ip <ip> --ac-private-ip <ip>

# 2. print the public half
aws secretsmanager get-secret-value --secret-id opennhp/demo \
  --query SecretString --output text | jq -r .nhp_dataset_deploy_public_key
```

Add that public key on `OpenNHP/nhp-dataset` under **Settings → Deploy keys**
with **Allow write** checked. It must be scoped to that repository only.

The deploy job checks the key against GitHub for **write access** on **every**
install that has the publishing switch on — `dataset_publish=keep` included —
and fails the job when GitHub does not accept it. A key that was rotated or
deleted without registering its public half therefore turns the next deploy
red instead of leaving a relay that silently cannot push. See *Key rotation*.

The check is a **dry-run push**, not `git ls-remote`. `ls-remote` proves only
that the key is registered and may *read*, and `nhp-dataset` is public, so a
deploy key registered **without** "Allow write" passes it exactly like a
writable one — which is precisely the key that makes every nightly push fail
while every gate keeps reporting it as accepted. The job instead pushes
`--dry-run` a throwaway commit from a temporary repository to a ref that does
not exist (`refs/heads/_probe-<run id>-<pid>`): GitHub checks the permission
when the receive-pack connection opens, refuses a read-only key ("The key you
are authenticating with has been marked as read only"), and a dry run never
creates the ref, so nothing is written to `nhp-dataset`. The same probe gates
promoting a pending key and replacing a different key the relay already holds.

### First enable, with a human reviewing the first day

Staging a day for review and enabling the timer are two different runs, on
purpose. The timer is `Persistent=true`, so on a host where it has never run
it fires the moment it is enabled and publishes **every completed day still in
the raw cache** (up to 90) — not only the day that was reviewed. A deploy that
stages a day therefore never enables the timer.

1. Deploy with `dataset_publish=yes` and `dataset_publish_enable=no` (the
   default). The job installs the publisher, checks that a dry-run push
   succeeds with the deploy key (proving it is registered **with write
   access**), runs `--stage-only`
   and leaves **both switches off** — `XDPSTATS_DATASET_PUBLISH=0` and the
   timer disabled. It does **not** need the privacy sign-off
   yet: nothing is published and both switches are off. `--stage-only` prints the manifest and the
   record count and **no sanitized line** — every line carries a full
   third-party source address, and a workflow log is not a review channel. It
   commits nothing and leaves the staged day in
   `/home/ec2-user/xdpstats/export/<day>/`, which a normal publish run wipes.
2. Read the staged day on the relay:

   The file is JSON Lines — one JSON object per line, every value a string —
   so `jq` reads it directly:

   ```bash
   # no own address, hostname, instance id or DST key anywhere
   zcat /home/ec2-user/xdpstats/export/<day>/<day>.jsonl.gz \
     | grep -nE '203\.0\.113|opennhp\.org|i-[0-9a-f]{17}|"DST"' || echo "clean"
   # no PASS event anywhere: the knocks of people who legitimately use the
   # demo are never published
   zcat /home/ec2-user/xdpstats/export/<day>/<day>.jsonl.gz | grep -c '"event":"PASS"'
   # every line is one JSON object (the .jsonl.gz name promises JSON Lines)
   zcat /home/ec2-user/xdpstats/export/<day>/<day>.jsonl.gz | jq -c . | head -5
   # third-party source addresses survived verbatim
   zcat /home/ec2-user/xdpstats/export/<day>/<day>.jsonl.gz | jq -r 'select(.SRC) | .SRC' | head -5
   ```

3. **Record the decision to publish full source addresses.** The publisher
   pushes full third-party source addresses with per-second timestamps and
   ports into a public repository — the opposite of this repository's default
   (the stats site masks addresses, and `raw/` and `facts/` are kept out of the
   web root because a full address is personal data in some jurisdictions). The
   maintainers' decision to do that has to be on record (on the PR that
   introduced the publisher, or with whoever owns privacy and legal) **before
   the timer is enabled anywhere**. `nhp-dataset`'s
   [PRIVACY.md](https://github.com/OpenNHP/nhp-dataset/blob/main/PRIVACY.md)
   is the user-facing statement: what is published, the limits on reading an
   address, and how to ask for removal.

4. Deploy with `dataset_publish=yes`, `dataset_publish_enable=yes` **and**
   `dataset_privacy_signoff=<reference to that decision>` (a URL or an
   issue/PR reference). The job refuses an empty value, writes the reference
   to `/home/ec2-user/xdpstats/publisher.privacy-approved` on the relay and to
   the run summary, and refuses unless `xdpstats-publish.sh --staged-day`
   succeeds, which it does only when a *previous* run staged a day on this host
   and that file still validates against the current deny and removal lists. A replaced
   relay, an `export/` directory wiped by a daily run, or a list edited since
   staging all stop here with nothing enabled. Only then does the job write
   `XDPSTATS_DATASET_PUBLISH=1` **in the same remote command** that enables
   `xdpstats-publish.timer` (rolling the switch back to 0 if enabling fails),
   and write `/home/ec2-user/xdpstats/publisher.reviewed`.

   **The switch is never on without the timer.** A `dataset_publish=yes` run
   does not turn the switch on during the install. On a relay with no reviewed
   first day it writes `XDPSTATS_DATASET_PUBLISH=0` and disables the timer
   *before* the first gate, so a run that fails the key check, the sign-off
   check or the staged-day check — and the ordinary stage-for-review run — all
   leave the relay with both switches off. An earlier version wrote `1` during
   the install, which left every one of those runs with only the disabled timer
   between it and publishing the whole raw cache on a manual
   `systemctl start xdpstats-publish.service`. A relay left in that state by
   such a run is repaired by the next `dataset_publish=yes` deploy.

The first timer run fires immediately and pushes the whole cache; after that
the daily 01:10 UTC run publishes one day at a time.

**The review happens once.** From the deploy that writes
`publisher.reviewed` onwards, `dataset_publish=yes` simply leaves the timer
enabled and does not stage or ask for a staged day again — the first daily run
wipes `export/`, so asking for a staged day on every deploy would mean
re-staging and re-reviewing forever. A relay found with the switch on and the
timer enabled but no marker (enabled before the marker existed) is adopted the
same way. `dataset_publish=keep`, the **default**, goes further and changes
nothing at all: a config change or a binary deploy must not turn publishing
off. Two things it *does* do when the switch is on, both read-only: it runs a
dry-run push with the relay's deploy key and **fails the job** when GitHub
does not accept it for writing (a rotated or deleted key used to leave a green
deploy and a relay that could not push), and it emits a `::warning::` when the last
publish run failed (`~/xdpstats/publish.failed` or a failed
`xdpstats-publish.service`), because `OnFailure` is deliberately unset and
nothing else watches the unit. A relay that has the timer enabled but no
`publisher.privacy-approved` (enabled before the sign-off gate existed) gets a
warning saying so; the deploy cannot retroactively gate it.

### Backfill the cache

```bash
/home/ec2-user/xdpstats/xdpstats-publish.sh --backfill
```

Every completed day still in the raw cache **whose cached copy is known to be
the whole day** (see the next section), one commit per day, one push per
month. Afterwards read `data/opennhp/COVERAGE.md` in the dataset: it lists
the days between the first published day and yesterday that have no published
file, each with the reason —

- **not in the relay's raw cache** — the raw log aged out of the relay's
  90-day cache before publishing was enabled, or the collector never pulled
  it. Nothing can be published for it now.
- **cached, not confirmed as the whole day** — the relay still has the day's
  raw log, but nothing confirms the cached copy is the whole day: a copy
  pulled at 23:20 looks exactly like one pulled after the day ended. Wait for
  a collector run that confirms it, or publish it now with `--allow-unfinal`,
  labelled `partial`.
- **cached and confirmed, not published** — the relay has the whole day, but
  a run refused it or failed before publishing it (`publish.log` on the relay
  says why). A later run publishes it.

A day in the second class is *not* lost: it is skipped, not refused, and the
next run that can confirm it publishes it. A day in the first class is.

### A day that is not published yet: the cache is not known to be final

A day is published only once its cached copy is known to be the **whole** day,
not merely a day in the past. The collector pulls hourly, so yesterday's
cache file is normally the copy taken at 23:20 and only becomes final after
the 00:20 run; when that run does not land (the server is mid-deploy, the SSH
pull failed, the collector lost its lock) the 01:10 publisher run would
otherwise export a day missing its last minutes with a manifest that says
`"coverage": "complete"` — nothing in the log text shows a missing tail — and
the dataset's history would keep that truncated version for ever, mislabelled,
with the full day committed on top of it later.

So the publisher reads the third field of the collector's sidecar
(`~/xdpstats/raw/server/nhp_server_xdp-<day>.log.gz.meta`:
`<remote size> <remote mtime> <verified_at>`), the UTC epoch second at which
the cache was last confirmed to equal the server's file — by a pull, or by a
later run finding the remote's `(size, mtime)` unchanged. A pull's stamp is
the moment that source's `list` call started, **not** the moment the transfer
finished: a pull of today's log that starts at 23:59:3x and completes at
00:00:0x must not be stamped with the next day, or a truncated day passes the
gate when the 00:20 run does not land. A past day's log
cannot grow any more, so a `verified_at` at or after `<day+1>T00:00:00Z` means
the cache is the finished day. A day without one is **skipped, not refused**:
`publish.log` says why, nothing is written to `publish.failed`, the run exits
0, and the next collector tick (or the next deploy, which runs the collector
once) confirms it and the following publisher run publishes it.

Consequences worth knowing:

- A sidecar written by an older collector has only two fields (the remote
  size and mtime) and no `verified_at`. Every day the server still lists is
  stamped by the first run of the new collector, so the 14-day window is fine
  after the next deploy. A cached day **older than the server's retention**
  can never be confirmed by a collector run again — the server keeps 14 days,
  the relay's cache keeps 90 — so for those the publisher falls back to the
  cache file's own **ctime**, the moment the inode last changed. The
  collector's pull is what changes it (gzip into a temporary file, `touch -d`
  to pin the mtime, rename into place — all at pull time) and nothing after
  the pull touches the `.gz`, so ctime is the time of the pull that produced
  exactly those bytes. A pull at or after `<day+1>T00:00:00Z` proves what a
  `verified_at` at or after that instant proves, and `publish.log` records
  every day judged this way. The fallback is deliberately narrow:

  - the sidecar must exist and have exactly two numeric fields, and its
    recorded remote mtime must equal the mtime pinned on the `.gz` (so it
    describes *this* cache file). A cache file with no sidecar at all, or one
    whose sidecar does not match it, is still skipped;
  - a ctime before the end of the day is still skipped: that is the 23:20
    copy, and it may be missing the day's last minutes.

  What ctime cannot do is distinguish a pull from a later change to the
  inode: a `chmod`, a rename or a restore from a backup with `cp -p` moves it
  forward (the last one keeps the mtime and sets ctime to the restore time).
  The relay's raw cache is only written by the collector, so this is a
  property to know when repairing a cache by hand — restore a day's `.gz` and
  its sidecar together, or leave the day for `--allow-unfinal`.
- Days whose two-field sidecar cannot be confirmed either way are the
  `cached, not confirmed as the whole day` rows of `COVERAGE.md`; they age
  towards the 90-day prune like any unpublished day.
- `--re-export <day>` from the raw cache is held to the same gate (the
  refusal is per day and names the reason). Re-exporting the *published*
  file, which the publisher falls back to once the raw cache has aged out,
  makes no claim about the cache and is not gated.
- `xdpstats-publish.sh --allow-unfinal` publishes such days anyway, labelled
  `partial` (the exporter's `-incomplete`). It is a flag, never an
  environment setting, so it cannot be inherited from
  `/etc/nhp-xdpstats-dataset`. Once a day has been confirmed, an ordinary run
  upgrades the label to `complete` even though the bytes are unchanged.
- `--stage-only` is not gated — it publishes nothing — but a staged day whose
  cache is not known to be final is staged, and printed, as `partial`.

### A removal request

The removal list is **private to the relay**:
`/home/ec2-user/xdpstats/removals.txt` (0600; one IP or CIDR per line, `#`
comments; the path can be moved with `XDPSTATS_DATASET_REMOVALS`):

```bash
ssh ec2-user@<relay>
umask 077
cat >>/home/ec2-user/xdpstats/removals.txt <<'EOF'
192.0.2.7
198.51.100.128/25
EOF
```

Retention, in one place: nhp-server keeps its own per-packet log for 14 days
(256 MiB), the relay's raw cache (`~/xdpstats/raw/`, 0700, the only place full
unmasked source addresses exist outside the dataset) is pruned at 90 days, and
a published day stays in `nhp-dataset` for as long as that repository exists.
A removal request changes what is in `HEAD` and what future exports contain;
it does not rewrite history.

New exports honour it immediately. For a day already published:

```bash
/home/ec2-user/xdpstats/xdpstats-publish.sh --re-export 2026-11-03
```

It redoes the day from the raw cache when the cache still has it, otherwise
from the published file (the sanitizer is idempotent), and commits the
replacement. **Tell the requester the truth**: this removes the address from
HEAD only — git history keeps the old blob, and `nhp-dataset`'s `PRIVACY.md`
says so. A full purge is a maintainer's manual `git filter-repo` + force push,
never something this pipeline does. `[NHP-STAT]` aggregate lines still contain
the removed address's packet counts and cannot be subtracted.

**Never record a removal request in `nhp-dataset` itself.** The publisher
refuses a removals path inside the clone, and refuses to run at all while the
clone's own `removals.txt` still carries entries: that file used to be the
default, which committed the requester's address to a public repository whose
history is never purged, labelled as someone who asked to be removed — more
than the telemetry it removed. Move any entry that is already in there to the
private file and delete the in-repo file (a comment-only one is ignored with a
warning). The list is now trusted input only from the relay, which also keeps
it out of reach of anyone who can push to `nhp-dataset`'s unprotected `main`.

**A removal list that exists but cannot be read stops the whole run.** If
`removals.txt` is present but `ec2-user` cannot read it — root-owned after a
`sudo` edit, or restored from a backup with the wrong owner — the publisher
refuses to export anything (`removal list … exists but is not readable …`) and
leaves `publish.failed`, instead of quietly dropping `-removals` and publishing
the day with the requester's address in it: neither the sanitizer nor the
post-copy `-check` pass would ever see the list, and the dataset's history is
never rewritten. The `--staged-day` gate refuses for the same reason. Repair
the ownership (`sudo chown ec2-user:ec2-user … && chmod 0600 …`) and re-run; a
path that does not exist at all is still fine, exactly as before.

### Key rotation

The dataset deploy key is **not** part of `--regenerate`: `regenerate_keys=yes`
rotates the NHP, demoapp and stats-collector keys and leaves this one alone, so
a key rotation cannot stop publishing as a side effect. Rotating it is its own
opt-in, `rotate_dataset_key=yes` on the workflow (`--rotate-dataset-key` on
`scripts/generate-nhp-keys.sh`).

**A rotation never replaces the key in use in the run that asks for it.** The
new pair is written to `nhp_dataset_deploy_private_key_pending` /
`nhp_dataset_deploy_public_key_pending` in `opennhp/demo`; the active pair and
the relay's `~/.ssh/nhp_dataset_key` are left exactly as they are. The relay's
copy is the last copy of a key GitHub accepts, and an earlier version of this
pipeline overwrote the secret and then — in the same run — the relay, before
anybody could register the new public half, leaving no working key anywhere and
no way back. The pending pair is promoted only by a later deploy, and only
after a dry-run push against nhp-dataset succeeds with it (which proves it is
registered **with write access**, not merely registered).

1. Deploy with `rotate_dataset_key=yes` (any `dataset_publish` value; `keep` is
   enough). The `configure` job writes the new pair to the `*_pending` fields
   and prints the public half in the job log. `deploy-xdpstats` then checks
   that pending pair against GitHub; it is not registered yet, so the run logs
   a `::warning::`, promotes nothing and installs nothing new — a relay that is
   publishing keeps publishing with the current key.
2. Add that public key on `OpenNHP/nhp-dataset` under Settings → Deploy keys
   with **Allow write**. There is no deadline: until it is registered, every
   deploy simply keeps the current key.
3. Deploy again. `deploy-xdpstats` runs a dry-run push with the pending key
   from the runner; when it succeeds it promotes the pair (the `*_pending`
   fields become the active ones and are removed from the secret) and installs
   the new private half on the relay. If the dry-run push still fails — the key
   is not registered, or it was registered **without** "Allow write", which a
   `git ls-remote` check would have accepted — nothing is promoted and nothing
   is installed. On a relay that has already been
   reviewed, publishing is left running; on a relay that has **not** been
   reviewed yet it stages a day and leaves both switches off (deploy again with
   `dataset_publish_enable=yes` and the sign-off after reviewing it).
4. Delete the old deploy key on nhp-dataset once that deploy is green.

Two more guards, both because the relay's key must not be destroyed by a key
GitHub does not accept:

- The install **refuses to overwrite** `~/.ssh/nhp_dataset_key` when the relay
  already holds a *different* key and a dry-run push with the new one fails.
  The step goes red with the relay's key untouched and still working.
- A pending pair is never promoted on a failed dry-run push, so a rotation
  cannot reach the relay at all before it is registered with write access.

**Recovering from a rotation the old pipeline already applied** (the secret's
active pair is a key GitHub rejects, the relay still holds the working one):
either register the public half from `nhp_dataset_deploy_public_key`, or put
the previous pair back into `nhp_dataset_deploy_private_key` /
`nhp_dataset_deploy_public_key` in `opennhp/demo`, and deploy again. Until
then the deploy job refuses to replace the relay's key and publishing carries
on with it.

### Manifest signing (not configured)

Nothing signs the manifests. `xdplog-report export` has `-sign-key` and
nhp-dataset can verify a detached ed25519 signature, but no signing key is
generated (`scripts/generate-nhp-keys.sh` no longer creates
`nhp_dataset_signing_private_key`), none is installed on the relay and none is
registered in nhp-dataset's `vendors/opennhp/signing-key.pub`, so every
manifest is published with `"signature": null`, which the dataset accepts.
An old `nhp_dataset_signing_private_key` left in `opennhp/demo` is untouched
and unused; it is safe to delete. Do not turn signing on by hand until a key
is registered in nhp-dataset — an unverifiable signature makes the dataset's
own validator reject the day.

### When a run fails

The unit goes red, `~/xdpstats/publish.log` says why, and
`~/xdpstats/publish.failed` carries the last error. Nothing was committed for
a refused day: the exporter deletes its own output on any refusal. The usual
causes:

- **`no day is staged for review on this host`** (from `--staged-day`, in the
  first-enable deploy with `dataset_publish_enable=yes`) — nothing has been
  staged since the last publish run wiped `export/`. The timer is untouched:
  run the deploy with `dataset_publish_enable=no` to stage a day, review it,
  then enable. Once `publisher.reviewed` exists this gate is not asked again.
- **`raw cache for <day> is not known to be the finished day`** — see *A day
  that is not published yet*. A per-day refusal from `--re-export`; the daily
  run skips such a day instead of refusing it. Run the collector
  (`sudo systemctl start xdpstats.service`) or pass `--allow-unfinal`.
- **`refused day(s): <day> …`** — one or more days were refused. **This is per
  day**: the days around them were still published and pushed, and the run
  exits non-zero so the unit goes red. An old day with one unparseable line
  does not stop newer days from being published while they age towards the
  90-day prune. Repair the raw cache (or accept the gap) and re-run; the run
  is idempotent.
- **`export of <day> refused`** — the log has a line the exporter does not
  recognise (an unknown tag, key or a malformed value), or a validation rule
  tripped. The refusal names the rule; a new field in a newer daemon build
  needs the exporter's key whitelist extended, and the
  `sanitization vN` string in `exportCollectorVersion` bumped.
- **`refusing to read the removal list from inside the dataset clone` /
  `<clone>/removals.txt carries removal requests …`** — see *A removal
  request*. Nothing is published until the entries are moved to the private
  list and the in-repo file is deleted.
- **push rejected three times** — the dataset's aggregate bot won every race.
  The next run is idempotent; re-run the unit.
- **the dry-run push fails in the deploy** — the deploy key is not registered
  on nhp-dataset (most often a key whose public half was never added), or it is
  registered **without** "Allow write", or GitHub rotated a host key (refresh
  `deploy/config-templates/xdpstats/github_known_hosts` from
  `https://api.github.com/meta`). The deploy job fails on this for every
  install that has the publishing switch on, including `dataset_publish=keep`,
  and it refuses to replace a different key the relay already holds; a rotated
  key that is merely waiting to be registered is a `::warning::`, not a
  failure. See *Key rotation*.
- **compressed size exceeds 50 MiB** — the per-packet budget on the server was
  raised or the day was pathological. Do not raise `-max-bytes` blindly: a
  GitHub release asset or LFS is the fallback, and that is a dataset-side
  decision.

### Stop publishing

Deploy with **`dataset_publish=disable`** — the one explicit way to stop it:
the job writes `XDPSTATS_DATASET_PUBLISH=0`, disables the timer and removes
`publisher.reviewed`. It does **not** touch the relay's deploy key (and does not
depend on one: with no key in `opennhp/demo` a separate step does the same
thing), so turning publishing off can never be blocked by a key check.
`dataset_publish=keep` (the default) deliberately does
**not** stop publishing: a deploy that does not mention publishing must not
change it, because nothing would report the change and re-enabling used to cost
two more deploys. `dataset_publish_enable=no` no longer stops anything either;
it only holds the *first* enable for review. On the relay:

```bash
sudo systemctl disable --now xdpstats-publish.timer
```
