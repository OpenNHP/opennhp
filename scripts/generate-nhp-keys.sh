#!/bin/bash
# generate-nhp-keys.sh
#
# Generates NHP key pairs for all components and renders config templates.
# Reads existing keys from AWS Secrets Manager if available, or generates new ones.
#
# Usage:
#   ./scripts/generate-nhp-keys.sh \
#     --binary-dir ./release \
#     --template-dir ./deploy/config-templates \
#     --output-dir ./deploy/configs \
#     --server-private-ip 10.0.1.10 \
#     --ac-private-ip 10.0.1.20 \
#     --domain opennhp.org \
#     [--regenerate] \
#     [--rotate-dataset-key]
#
# --regenerate rotates the NHP, demoapp and stats-collector keys. It does NOT
# rotate the nhp-dataset publisher deploy key: that key's public half has to be
# registered on OpenNHP/nhp-dataset by hand, and a relay that is already
# publishing would stop being able to push the moment a new private half landed
# on it. --rotate-dataset-key is the separate, explicit opt-in for that.
#
# --rotate-dataset-key does NOT replace the key in use. The new pair is written
# to nhp_dataset_deploy_private_key_pending / nhp_dataset_deploy_public_key_pending
# and the active pair is left exactly as it is, because the relay's copy of the
# active private half is the last copy of a key GitHub accepts and this script
# must not be able to destroy it: the operator needs a window to register the
# new public half, and a rotation run used to overwrite both the secret and (in
# the same run) the relay before anyone could. deploy-xdpstats promotes the
# pending pair into the active fields only after a dry-run push against
# nhp-dataset succeeds with it (which proves write access, not just that the
# key is registered).
#
# Requires: jq, aws cli, built nhp-serverd/nhp-acd/nhp-relayd binaries

set -euo pipefail

# --- Parse arguments ---
BINARY_DIR=""
TEMPLATE_DIR=""
OUTPUT_DIR=""
SERVER_PRIVATE_IP=""
AC_PRIVATE_IP=""
DOMAIN="opennhp.org"
REGENERATE=false
ROTATE_DATASET_KEY=false
AWS_SECRET_ID="opennhp/demo"

while [[ $# -gt 0 ]]; do
  case $1 in
    --binary-dir)     BINARY_DIR="$2"; shift 2 ;;
    --template-dir)   TEMPLATE_DIR="$2"; shift 2 ;;
    --output-dir)     OUTPUT_DIR="$2"; shift 2 ;;
    --server-private-ip) SERVER_PRIVATE_IP="$2"; shift 2 ;;
    --ac-private-ip)  AC_PRIVATE_IP="$2"; shift 2 ;;
    --domain)         DOMAIN="$2"; shift 2 ;;
    --regenerate)     REGENERATE=true; shift ;;
    --rotate-dataset-key) ROTATE_DATASET_KEY=true; shift ;;
    *) echo "Unknown option: $1"; exit 1 ;;
  esac
done

# Validate required args
for var in BINARY_DIR TEMPLATE_DIR OUTPUT_DIR SERVER_PRIVATE_IP AC_PRIVATE_IP; do
  if [[ -z "${!var}" ]]; then
    echo "ERROR: --$(echo $var | tr '[:upper:]' '[:lower:]' | tr '_' '-') is required"
    exit 1
  fi
done

echo "=== NHP Key Generation & Config Rendering ==="
echo "  Binary dir:     $BINARY_DIR"
echo "  Template dir:   $TEMPLATE_DIR"
echo "  Output dir:     $OUTPUT_DIR"
echo "  Server IP:      $SERVER_PRIVATE_IP"
echo "  AC IP:          $AC_PRIVATE_IP"
echo "  Domain:         $DOMAIN"
echo "  Regenerate:     $REGENERATE"
echo "  Rotate dataset key: $ROTATE_DATASET_KEY"
echo ""

# --- Validate NHP knock port BEFORE any AWS / file work ---
#
# The configure job in .github/workflows/deploy-demo-v2.yml reads the port from
# `terraform output -raw nhp_listen_port` and exports it as NHP_SERVER_PORT,
# so a missing value here is always an error: a default would silently render
# configs that disagree with the security group already applied by `infra-demo`.
# This check has to happen before the put-secret-value below — otherwise a
# manual run without NHP_SERVER_PORT would rotate the keys in opennhp/demo
# (the lockstep failure CLAUDE.md warns about under --regenerate) and then
# exit before writing deploy/configs/, leaving peers out of sync.
if [ -z "${NHP_SERVER_PORT:-}" ]; then
  echo "  ERROR: NHP_SERVER_PORT 未设置。configure job 应当从" >&2
  echo "         'terraform output -raw nhp_listen_port' 读取并 export；手动跑" >&2
  echo "         请显式赋值（例如 NHP_SERVER_PORT=443 ./scripts/generate-nhp-keys.sh ...）。" >&2
  exit 1
fi
case "$NHP_SERVER_PORT" in
  ''|*[!0-9]*) echo "  ERROR: NHP_SERVER_PORT='$NHP_SERVER_PORT' 不是整数" >&2; exit 1 ;;
esac
if [ "$NHP_SERVER_PORT" -lt 1 ] || [ "$NHP_SERVER_PORT" -gt 65535 ]; then
  echo "  ERROR: NHP_SERVER_PORT=$NHP_SERVER_PORT 超出 1-65535" >&2; exit 1
fi

# --- Create output directories ---
mkdir -p "$OUTPUT_DIR/server"
mkdir -p "$OUTPUT_DIR/ac"
mkdir -p "$OUTPUT_DIR/relay"
mkdir -p "$OUTPUT_DIR/demoapp"

# --- Fetch existing keys from AWS Secrets Manager ---
echo "Fetching secrets from AWS Secrets Manager..."
SECRETS_JSON=$(aws secretsmanager get-secret-value \
  --secret-id "$AWS_SECRET_ID" \
  --region us-east-2 \
  --query 'SecretString' \
  --output text 2>/dev/null || echo "{}")

# Extract existing keys (empty string if not present)
EXISTING_SERVER_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_server_private_key // empty')
EXISTING_SERVER_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_server_public_key // empty')
EXISTING_AC_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_ac_private_key // empty')
EXISTING_AC_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_ac_public_key // empty')
EXISTING_RELAY_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_relay_private_key // empty')
EXISTING_RELAY_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_relay_public_key // empty')
EXISTING_AGENT_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_agent_private_key // empty')
EXISTING_AGENT_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_agent_public_key // empty')
EXISTING_JSAGENT_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_jsagent_private_key // empty')
EXISTING_JSAGENT_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_jsagent_public_key // empty')
EXISTING_JSAGENT_SM2_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_jsagent_sm2_public_key // empty')
# SM2 public keys derived from server private keys (one private key → two public keys).
# These are populated from existing data when reusing keys, or derived after keygen --both.
EXISTING_SERVER_SM2_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_server_sm2_public_key // empty')
# demoapp master keys. KeyEnvelopeKey is the AES-256 master that wraps
# every user's NHP private key at rest; SessionKey signs the session
# cookie. Sourced from AWS SM (review #4) so they live alongside the
# data they protect in a single secret and survive host replacement
# (the auto-generated sidecar lived next to data/demo.db, so anything
# with DB read access trivially had the wrapping key, and a host
# replacement silently bricked every account with "credential unseal
# failed"). Generate with openssl on first run; reuse on subsequent.
EXISTING_DEMOAPP_KEY_ENVELOPE_KEY=$(echo "$SECRETS_JSON" | jq -r '.demoapp_key_envelope_key // empty')
EXISTING_DEMOAPP_SESSION_KEY=$(echo "$SECRETS_JSON" | jq -r '.demoapp_session_key // empty')
# stats.opennhp.org collector SSH keypair. The relay uses this private key
# to pull nhp_server_xdp-YYYY-MM-DD.log files from nhp-server's
# nhp-xdplog-export.sh forced-command script. Server-side, the matching
# public key is appended to /home/ec2-user/.ssh/authorized_keys by the
# deploy-server job with command=".../nhp-xdplog-export.sh",no-agent/...,
# so the private key is read-only on a single read path: list or get <date>.
# Ed25519 is preferred over RSA for the small line and fast verification.
EXISTING_STATS_COLLECTOR_PRIV=$(echo "$SECRETS_JSON" | jq -r '.stats_collector_ssh_private_key // empty')
EXISTING_STATS_COLLECTOR_PUB=$(echo "$SECRETS_JSON" | jq -r '.stats_collector_ssh_public_key // empty')
# nhp-dataset publisher SSH keypair. The relay uses this private key to push
# sanitized nhp-server XDP logs to OpenNHP/nhp-dataset. It is a *deploy key*
# scoped to that one repository (write access there and nowhere else), and its
# public half has to be registered on nhp-dataset by a maintainer before the
# publisher can push — see terraform/demo/RUNBOOK.md. Passphrase-less, 0600 on
# the relay at ~/.ssh/nhp_dataset_key. It is deliberately NOT part of
# --regenerate: rotating it without registering the new public half on
# nhp-dataset first leaves the relay holding a key GitHub does not accept, and
# every publish run after that fails. --rotate-dataset-key is the separate
# opt-in, and the deploy checks the key against GitHub on every install that
# has publishing on.
#
# A rotation is written to the *_pending fields and never to the active ones:
# deploy-xdpstats promotes the pending pair only after a dry-run push against
# nhp-dataset succeeds with it, so the key in use (in this secret and on the
# relay) survives until a replacement is known to work.
EXISTING_NHP_DATASET_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_dataset_deploy_private_key // empty')
EXISTING_NHP_DATASET_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_dataset_deploy_public_key // empty')
EXISTING_NHP_DATASET_PEND_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_dataset_deploy_private_key_pending // empty')
EXISTING_NHP_DATASET_PEND_PUB=$(echo "$SECRETS_JSON" | jq -r '.nhp_dataset_deploy_public_key_pending // empty')
# nhp_dataset_signing_private_key is NOT generated and NOT written. The
# exporter can sign a manifest (-sign-key) and nhp-dataset can verify one, but
# nothing in the pipeline passes a signing key and no key is registered in
# nhp-dataset's vendors/opennhp/signing-key.pub, so every manifest is
# published unsigned ("signature": null, which the dataset accepts). A value
# left in the secret by an earlier version of this script is read only to say
# so; it is never overwritten and never used.
EXISTING_NHP_DATASET_SIGN_PRIV=$(echo "$SECRETS_JSON" | jq -r '.nhp_dataset_signing_private_key // empty')

# --- Generate or reuse keys ---
generate_keys() {
  local binary="$1"
  local name="$2"
  local existing_priv="$3"
  local existing_pub="$4"

  if [[ "$REGENERATE" == "false" && -n "$existing_priv" && -n "$existing_pub" ]]; then
    echo "  Reusing existing $name keys from AWS SM" >&2
    echo "$existing_priv|$existing_pub"
    return
  fi

  echo "  Generating new $name keys..." >&2
  # Some binaries (e.g. nhp-acd) have init() side-effects that write log
  # lines to stdout before the JSON output. Extract the JSON line only.
  local raw_output keys_json
  raw_output=$("$binary" keygen --curve --json)
  keys_json=$(echo "$raw_output" | grep -E '^\{.*"privateKey".*\}$' | tail -1)
  if [ -z "$keys_json" ]; then
    echo "  ERROR: no JSON output from $name keygen; raw output was:" >&2
    echo "$raw_output" >&2
    return 1
  fi
  local priv pub
  priv=$(echo "$keys_json" | jq -r '.privateKey')
  pub=$(echo "$keys_json" | jq -r '.publicKey')
  echo "$priv|$pub"
}

# generate_server_keys: uses --both to derive SM2 and Curve25519 public keys
# from a single SM2 private key. Returns priv|curve25519_pub|sm2_pub.
#
# Legacy secrets (created before dual-cipher support) store the private key
# and one public key but NOT the SM2 public key. The private key is
# scheme-agnostic — the same 32 bytes yield both an SM2 and a Curve25519
# public key — so when only the SM2 public key is missing we DERIVE it from
# the existing private key with `pubkey --both` rather than regenerating.
# Regenerating would mint a brand-new private key and silently rotate the
# server identity (breaking every pinned peer), which must only happen on an
# explicit --regenerate.
generate_server_keys() {
  local binary="$1"
  local name="$2"
  local existing_priv="$3"
  local existing_curve_pub="$4"
  local existing_sm2_pub="$5"

  if [[ "$REGENERATE" == "false" && -n "$existing_priv" && -n "$existing_curve_pub" && -n "$existing_sm2_pub" ]]; then
    echo "  Reusing existing $name keys from AWS SM" >&2
    echo "$existing_priv|$existing_curve_pub|$existing_sm2_pub"
    return
  fi

  # Backfill path: private key present but SM2 (and/or Curve25519) public key
  # missing. Derive the public keys from the STABLE existing private key.
  if [[ "$REGENERATE" == "false" && -n "$existing_priv" ]]; then
    echo "  Backfilling $name public keys from existing private key (no rotation)..." >&2
    local pub_raw pub_json curve_pub sm2_pub
    pub_raw=$("$binary" pubkey --both --json "$existing_priv")
    pub_json=$(echo "$pub_raw" | grep -E '^\{.*"sm2PublicKey".*\}$' | tail -1)
    if [ -n "$pub_json" ]; then
      curve_pub=$(echo "$pub_json" | jq -r '.curve25519PublicKey')
      sm2_pub=$(echo "$pub_json" | jq -r '.sm2PublicKey')
      if [[ -n "$curve_pub" && "$curve_pub" != "null" && -n "$sm2_pub" && "$sm2_pub" != "null" ]]; then
        echo "$existing_priv|$curve_pub|$sm2_pub"
        return
      fi
    fi
    echo "  WARNING: could not derive $name public keys from existing private key; raw output was:" >&2
    echo "$pub_raw" >&2
    echo "  Falling back to key generation (this ROTATES the $name private key)." >&2
  fi

  echo "  Generating new $name keys (--both)..." >&2
  local raw_output keys_json
  raw_output=$("$binary" keygen --both --json)
  keys_json=$(echo "$raw_output" | grep -E '^\{.*"privateKey".*\}$' | tail -1)
  if [ -z "$keys_json" ]; then
    echo "  ERROR: no JSON output from $name keygen --both; raw output was:" >&2
    echo "$raw_output" >&2
    return 1
  fi
  local priv curve_pub sm2_pub
  priv=$(echo "$keys_json" | jq -r '.privateKey')
  curve_pub=$(echo "$keys_json" | jq -r '.curve25519PublicKey')
  sm2_pub=$(echo "$keys_json" | jq -r '.sm2PublicKey')
  echo "$priv|$curve_pub|$sm2_pub"
}

echo "--- Generating/loading keys ---"

# Server keys: one SM2 private key → Curve25519 public key + SM2 public key
SERVER_KEYS=$(generate_server_keys "$BINARY_DIR/nhp-server/nhp-serverd" "server" "$EXISTING_SERVER_PRIV" "$EXISTING_SERVER_PUB" "$EXISTING_SERVER_SM2_PUB")
NHP_SERVER_PRIVATE_KEY=$(echo "$SERVER_KEYS" | cut -d'|' -f1)
NHP_SERVER_PUBLIC_KEY=$(echo "$SERVER_KEYS" | cut -d'|' -f2)
NHP_SERVER_SM2_PUBLIC_KEY=$(echo "$SERVER_KEYS" | cut -d'|' -f3)

# AC keys
AC_KEYS=$(generate_keys "$BINARY_DIR/nhp-ac/nhp-acd" "ac" "$EXISTING_AC_PRIV" "$EXISTING_AC_PUB")
NHP_AC_PRIVATE_KEY=$(echo "$AC_KEYS" | cut -d'|' -f1)
NHP_AC_PUBLIC_KEY=$(echo "$AC_KEYS" | cut -d'|' -f2)

# Relay keys
RELAY_KEYS=$(generate_keys "$BINARY_DIR/nhp-relay/nhp-relayd" "relay" "$EXISTING_RELAY_PRIV" "$EXISTING_RELAY_PUB")
NHP_RELAY_PRIVATE_KEY=$(echo "$RELAY_KEYS" | cut -d'|' -f1)
NHP_RELAY_PUBLIC_KEY=$(echo "$RELAY_KEYS" | cut -d'|' -f2)

# Agent keys (generated using serverd binary since agent binary is not built here)
AGENT_KEYS=$(generate_keys "$BINARY_DIR/nhp-server/nhp-serverd" "agent" "$EXISTING_AGENT_PRIV" "$EXISTING_AGENT_PUB")
NHP_AGENT_PRIVATE_KEY=$(echo "$AGENT_KEYS" | cut -d'|' -f1)
NHP_AGENT_PUBLIC_KEY=$(echo "$AGENT_KEYS" | cut -d'|' -f2)

# js-agent keys (browser-side client; private key consumed from AWS SM by the js-agent repo)
# Uses --both so both Curve25519 and SM2 public keys are derived from the same private key.
# Both public keys are registered in server/agent.toml so the agent can knock in either cipher scheme.
JSAGENT_KEYS=$(generate_server_keys "$BINARY_DIR/nhp-server/nhp-serverd" "js-agent" "$EXISTING_JSAGENT_PRIV" "$EXISTING_JSAGENT_PUB" "$EXISTING_JSAGENT_SM2_PUB")
NHP_JSAGENT_PRIVATE_KEY=$(echo "$JSAGENT_KEYS" | cut -d'|' -f1)
NHP_JSAGENT_PUBLIC_KEY=$(echo "$JSAGENT_KEYS" | cut -d'|' -f2)
NHP_JSAGENT_SM2_PUBLIC_KEY=$(echo "$JSAGENT_KEYS" | cut -d'|' -f3)

# demoapp master keys. Idempotent: reuse from AWS SM when present,
# otherwise generate. Regeneration only happens on --regenerate. Use
# openssl rand -base64 so the values match the demoapp's expected
# format (base64 std alphabet, 32 raw bytes for KeyEnvelopeKey, 32 raw
# bytes for SessionKey).
if [[ "$REGENERATE" == "true" || -z "$EXISTING_DEMOAPP_KEY_ENVELOPE_KEY" ]]; then
  echo "  Generating new demoapp KeyEnvelopeKey..." >&2
  DEMOAPP_KEY_ENVELOPE_KEY=$(openssl rand -base64 32)
else
  echo "  Reusing existing demoapp KeyEnvelopeKey from AWS SM" >&2
  DEMOAPP_KEY_ENVELOPE_KEY="$EXISTING_DEMOAPP_KEY_ENVELOPE_KEY"
fi
if [[ "$REGENERATE" == "true" || -z "$EXISTING_DEMOAPP_SESSION_KEY" ]]; then
  echo "  Generating new demoapp SessionKey..." >&2
  DEMOAPP_SESSION_KEY=$(openssl rand -base64 32)
else
  echo "  Reusing existing demoapp SessionKey from AWS SM" >&2
  DEMOAPP_SESSION_KEY="$EXISTING_DEMOAPP_SESSION_KEY"
fi
# Mask both values at their source. The repo is public and Actions logs
# are world-readable for 90 days; GitHub can't auto-mask these because
# they're generated (or fetched) inside the script rather than passed
# in via ${{ secrets.* }}. Registering the mask here defends against a
# future `set -x` or accidental echo elsewhere in this run.
echo "::add-mask::$DEMOAPP_KEY_ENVELOPE_KEY"
echo "::add-mask::$DEMOAPP_SESSION_KEY"

# stats collector SSH keypair (ed25519). Idempotent: reuse the existing pair
# from AWS SM if both halves are present, otherwise generate a fresh one.
# Passphrase-less key — the relay host is the only consumer and the file
# lives at 0600 /home/ec2-user/.ssh/stats_collector_key. Force-rotate only
# on explicit --regenerate.
#
# The key comment is the tag deploy-server greps for when it replaces the
# managed authorized_keys line, so it must stay hyphenated and space-free:
# a tag containing a space would have to survive a round trip through a
# remote shell command.
#
# ssh-keygen REFUSES to write over an existing file and prompts
# "Overwrite (y/n)?" instead. On an Actions runner stdin is not a TTY, so the
# prompt reads EOF and ssh-keygen exits non-zero, which under `set -e` would
# take down `configure` and with it every deploy job. Hence mktemp -d (a
# directory that is guaranteed empty) rather than mktemp (a file that already
# exists). Cleanup is explicit instead of a trap: this script has no EXIT trap
# today, and adding one here would silently replace any trap a later edit
# installs.
STATS_COLLECTOR_KEYGEN_DIR=$(mktemp -d -t stats_collector_keygen.XXXXXX)
STATS_COLLECTOR_KEYGEN_OUT="$STATS_COLLECTOR_KEYGEN_DIR/collector_key"
if [[ "$REGENERATE" == "true" || -z "$EXISTING_STATS_COLLECTOR_PRIV" || -z "$EXISTING_STATS_COLLECTOR_PUB" ]]; then
  echo "  Generating new stats collector ed25519 keypair..." >&2
  ssh-keygen -t ed25519 -N "" -C "stats.opennhp.org-collector" -f "$STATS_COLLECTOR_KEYGEN_OUT" >/dev/null
  STATS_COLLECTOR_SSH_PRIVATE_KEY=$(cat "$STATS_COLLECTOR_KEYGEN_OUT")
  STATS_COLLECTOR_SSH_PUBLIC_KEY=$(cat "$STATS_COLLECTOR_KEYGEN_OUT.pub")
else
  echo "  Reusing existing stats collector SSH keypair from AWS SM" >&2
  STATS_COLLECTOR_SSH_PRIVATE_KEY="$EXISTING_STATS_COLLECTOR_PRIV"
  STATS_COLLECTOR_SSH_PUBLIC_KEY="$EXISTING_STATS_COLLECTOR_PUB"
fi
rm -rf "$STATS_COLLECTOR_KEYGEN_DIR"
# Mask the private key line-by-line at its source. ::add-mask:: only
# applies to a single line, and an OpenSSH ed25519 key spans four or more
# base64 body lines plus a trailing comment; masking the whole key as
# one string redacts only the BEGIN line and prints the body lines raw
# into the public Actions log. Mirror the line-by-line pattern used by
# deploy-demo-v2.yml for STEALTH_CA_KEY / demo_nhp_key.
while IFS= read -r line; do
  [ -n "$line" ] && printf '::add-mask::%s\n' "$line"
done <<< "$STATS_COLLECTOR_SSH_PRIVATE_KEY"

# --- nhp-dataset publisher deploy key ---------------------------------------
# Same idempotent shape as the collector keypair above, including the mktemp -d
# (ssh-keygen refuses to write over an existing file and would prompt on a
# non-TTY runner).
NHP_DATASET_KEYGEN_DIR=$(mktemp -d -t nhp_dataset_keygen.XXXXXX)
NHP_DATASET_KEYGEN_OUT="$NHP_DATASET_KEYGEN_DIR/dataset_key"
# The active pair is only ever *read* here; the pending pair is the only thing
# this script may write. Both are empty when there is nothing to write, and the
# jq merge below adds a field only when its value is non-empty, so an untouched
# field is left exactly as it is in opennhp/demo.
NHP_DATASET_DEPLOY_PRIVATE_KEY=""
NHP_DATASET_DEPLOY_PUBLIC_KEY=""
NHP_DATASET_PENDING_PRIVATE_KEY=""
NHP_DATASET_PENDING_PUBLIC_KEY=""
# A pending pair with only one half is a secret nobody can promote and nobody
# can rotate cleanly: refuse rather than quietly mint a key on top of it.
if [[ -n "$EXISTING_NHP_DATASET_PEND_PRIV" && -z "$EXISTING_NHP_DATASET_PEND_PUB" ]] ||
   [[ -z "$EXISTING_NHP_DATASET_PEND_PRIV" && -n "$EXISTING_NHP_DATASET_PEND_PUB" ]]; then
  echo "  ERROR: opennhp/demo carries only one half of the pending nhp-dataset" >&2
  echo "         deploy keypair (nhp_dataset_deploy_private_key_pending /" >&2
  echo "         nhp_dataset_deploy_public_key_pending). Restore the missing half" >&2
  echo "         or delete both fields, then re-run." >&2
  exit 1
fi
if [[ "$ROTATE_DATASET_KEY" == "true" ]]; then
  echo "  Generating new nhp-dataset deploy keypair (pending)..." >&2
  if [[ -n "$EXISTING_NHP_DATASET_PEND_PRIV" || -n "$EXISTING_NHP_DATASET_PEND_PUB" ]]; then
    echo "  note: a pending pair from an earlier rotation is still in AWS SM and was" >&2
    echo "        never promoted; this rotation replaces it. If its public half is" >&2
    echo "        already registered on nhp-dataset, remove that deploy key." >&2
  fi
  ssh-keygen -t ed25519 -N "" -C "nhp-dataset-publisher" -f "$NHP_DATASET_KEYGEN_OUT" >/dev/null
  NHP_DATASET_PENDING_PRIVATE_KEY=$(cat "$NHP_DATASET_KEYGEN_OUT")
  NHP_DATASET_PENDING_PUBLIC_KEY=$(cat "$NHP_DATASET_KEYGEN_OUT.pub")
  echo "  !! Register this public key on OpenNHP/nhp-dataset (Settings -> Deploy keys," >&2
  echo "     Allow write). Nothing is installed by this run: the pair is written to" >&2
  echo "     nhp_dataset_deploy_*_pending in opennhp/demo, the active pair and the" >&2
  echo "     relay's key are left alone, and a LATER deploy promotes the pending pair" >&2
  echo "     only after a dry-run push against nhp-dataset succeeds with it" >&2
  echo "     (i.e. it is registered with write access)." >&2
  echo "     $NHP_DATASET_PENDING_PUBLIC_KEY" >&2
elif [[ -n "$EXISTING_NHP_DATASET_PRIV" && -n "$EXISTING_NHP_DATASET_PUB" ]]; then
  echo "  Reusing existing nhp-dataset deploy keypair from AWS SM" >&2
  if [[ "$REGENERATE" == "true" ]]; then
    echo "  (--regenerate does not rotate it; pass --rotate-dataset-key for that)" >&2
  fi
  NHP_DATASET_DEPLOY_PRIVATE_KEY="$EXISTING_NHP_DATASET_PRIV"
  NHP_DATASET_DEPLOY_PUBLIC_KEY="$EXISTING_NHP_DATASET_PUB"
  if [[ -n "$EXISTING_NHP_DATASET_PEND_PRIV" || -n "$EXISTING_NHP_DATASET_PEND_PUB" ]]; then
    echo "  note: a pending nhp-dataset keypair is waiting in AWS SM. It is not" >&2
    echo "        promoted here: deploy-xdpstats promotes it (and only then installs" >&2
    echo "        it on the relay) once a dry-run push succeeds with it." >&2
    echo "     $EXISTING_NHP_DATASET_PEND_PUB" >&2
  fi
elif [[ -n "$EXISTING_NHP_DATASET_PEND_PRIV" && -n "$EXISTING_NHP_DATASET_PEND_PUB" ]]; then
  # No active pair but a pending one: do not mint a second key on top of it.
  # deploy-xdpstats promotes the pending pair after its dry-run push check, which
  # is the only thing that may create an active pair from nothing.
  echo "  No active nhp-dataset deploy keypair in AWS SM, but a pending one is" >&2
  echo "  waiting: leaving both as they are. deploy-xdpstats promotes the pending" >&2
  echo "  pair once a dry-run push succeeds with it." >&2
  echo "     $EXISTING_NHP_DATASET_PEND_PUB" >&2
else
  # First key ever: there is no working key to protect, so it is written
  # straight to the active fields. It still has to be registered on
  # nhp-dataset before anything can push.
  echo "  Generating new nhp-dataset deploy keypair..." >&2
  ssh-keygen -t ed25519 -N "" -C "nhp-dataset-publisher" -f "$NHP_DATASET_KEYGEN_OUT" >/dev/null
  NHP_DATASET_DEPLOY_PRIVATE_KEY=$(cat "$NHP_DATASET_KEYGEN_OUT")
  NHP_DATASET_DEPLOY_PUBLIC_KEY=$(cat "$NHP_DATASET_KEYGEN_OUT.pub")
  echo "  !! Register this public key on OpenNHP/nhp-dataset (Settings -> Deploy keys," >&2
  echo "     Allow write) before the publisher can push. The deploy job refuses to" >&2
  echo "     replace a key the relay already holds with one GitHub does not accept." >&2
  echo "     $NHP_DATASET_DEPLOY_PUBLIC_KEY" >&2
fi
rm -rf "$NHP_DATASET_KEYGEN_DIR"
for key_material in "$NHP_DATASET_DEPLOY_PRIVATE_KEY" "$NHP_DATASET_PENDING_PRIVATE_KEY"; do
  while IFS= read -r line; do
    [ -n "$line" ] && printf '::add-mask::%s\n' "$line"
  done <<< "$key_material"
done

# Manifest signing: nothing is generated and nothing is written. The field is
# left exactly as it is in opennhp/demo (the jq merge below does not mention
# it), so an old value is neither rotated nor deleted behind the operator's
# back — it is simply unused.
if [[ -n "$EXISTING_NHP_DATASET_SIGN_PRIV" ]]; then
  echo "  note: nhp_dataset_signing_private_key is present in AWS SM but nothing uses it" >&2
  echo "        (no manifest is signed; the dataset accepts signature: null). It is left" >&2
  echo "        untouched and is safe to delete from the secret." >&2
else
  echo "  Manifest signing is not configured: no signing key is generated (manifests are published unsigned)" >&2
fi

echo ""
echo "--- Key summary ---"
echo "  Server public key (Curve25519): ${NHP_SERVER_PUBLIC_KEY:0:20}..."
echo "  Server public key (SM2):        ${NHP_SERVER_SM2_PUBLIC_KEY:0:20}..."
echo "  AC public key:     ${NHP_AC_PUBLIC_KEY:0:20}..."
echo "  Relay public key:  ${NHP_RELAY_PUBLIC_KEY:0:20}..."
echo "  Agent public key:    ${NHP_AGENT_PUBLIC_KEY:0:20}..."
echo "  js-agent public key (Curve25519):  ${NHP_JSAGENT_PUBLIC_KEY:0:20}..."
echo "  js-agent public key (SM2):         ${NHP_JSAGENT_SM2_PUBLIC_KEY:0:20}..."
# Demoapp KeyEnvelopeKey / SessionKey are secret material (AES-256
# wrapping master + session cookie signer), not public keys — the
# generation/reuse status is already logged above, so we drop the
# prefix echo from this public-key summary. Values are ::add-mask::'d
# at assignment so any future echo is redacted.
echo ""

# --- Save keys to AWS Secrets Manager ---
echo "--- Saving keys to AWS Secrets Manager ---"

# Merge new keys into existing secrets (preserving cloudflare tokens etc.)
UPDATED_SECRETS=$(echo "$SECRETS_JSON" | jq \
  --arg sk "$NHP_SERVER_PRIVATE_KEY" \
  --arg sp "$NHP_SERVER_PUBLIC_KEY" \
  --arg ssp "$NHP_SERVER_SM2_PUBLIC_KEY" \
  --arg ak "$NHP_AC_PRIVATE_KEY" \
  --arg ap "$NHP_AC_PUBLIC_KEY" \
  --arg rk "$NHP_RELAY_PRIVATE_KEY" \
  --arg rp "$NHP_RELAY_PUBLIC_KEY" \
  --arg agk "$NHP_AGENT_PRIVATE_KEY" \
  --arg agp "$NHP_AGENT_PUBLIC_KEY" \
  --arg jk "$NHP_JSAGENT_PRIVATE_KEY" \
  --arg jp "$NHP_JSAGENT_PUBLIC_KEY" \
  --arg jsp "$NHP_JSAGENT_SM2_PUBLIC_KEY" \
  --arg dek "$DEMOAPP_KEY_ENVELOPE_KEY" \
  --arg dsk "$DEMOAPP_SESSION_KEY" \
  --arg scp "$STATS_COLLECTOR_SSH_PRIVATE_KEY" \
  --arg scq "$STATS_COLLECTOR_SSH_PUBLIC_KEY" \
  --arg ndp "$NHP_DATASET_DEPLOY_PRIVATE_KEY" \
  --arg ndq "$NHP_DATASET_DEPLOY_PUBLIC_KEY" \
  --arg ndpn "$NHP_DATASET_PENDING_PRIVATE_KEY" \
  --arg ndqn "$NHP_DATASET_PENDING_PUBLIC_KEY" \
  '. + (if $ndp != "" then {
    nhp_dataset_deploy_private_key: $ndp,
    nhp_dataset_deploy_public_key: $ndq
  } else {} end)
  + (if $ndpn != "" then {
    nhp_dataset_deploy_private_key_pending: $ndpn,
    nhp_dataset_deploy_public_key_pending: $ndqn
  } else {} end)
  + {
    nhp_server_private_key: $sk,
    nhp_server_public_key: $sp,
    nhp_server_sm2_public_key: $ssp,
    nhp_ac_private_key: $ak,
    nhp_ac_public_key: $ap,
    nhp_relay_private_key: $rk,
    nhp_relay_public_key: $rp,
    nhp_agent_private_key: $agk,
    nhp_agent_public_key: $agp,
    nhp_jsagent_private_key: $jk,
    nhp_jsagent_public_key: $jp,
    nhp_jsagent_sm2_public_key: $jsp,
    demoapp_key_envelope_key: $dek,
    demoapp_session_key: $dsk,
    stats_collector_ssh_private_key: $scp,
    stats_collector_ssh_public_key: $scq
  }')

aws secretsmanager put-secret-value \
  --secret-id "$AWS_SECRET_ID" \
  --region us-east-2 \
  --secret-string "$UPDATED_SECRETS"

echo "  Keys saved to AWS Secrets Manager"
echo ""

# --- Render config templates ---
echo "--- Rendering config templates ---"

export NHP_SERVER_PRIVATE_KEY NHP_SERVER_PUBLIC_KEY NHP_SERVER_SM2_PUBLIC_KEY
export NHP_AC_PRIVATE_KEY NHP_AC_PUBLIC_KEY
export NHP_RELAY_PRIVATE_KEY NHP_RELAY_PUBLIC_KEY
export NHP_AGENT_PRIVATE_KEY NHP_AGENT_PUBLIC_KEY
export NHP_JSAGENT_PRIVATE_KEY NHP_JSAGENT_PUBLIC_KEY NHP_JSAGENT_SM2_PUBLIC_KEY
# DEMOAPP_KEY_ENVELOPE_KEY and DEMOAPP_SESSION_KEY are NOT exported here:
# the demoapp config template carries them as literal __DEMOAPP_*__
# markers, and the deploy-demoapp job substitutes the real values
# from opennhp/demo AFTER the nhp-demo-configs artifact boundary
# (review #7). Exporting them would let envsubst render the real
# values into the public-readable artifact, defeating the marker
# pattern.
export SERVER_PRIVATE_IP="$SERVER_PRIVATE_IP"
export AC_PRIVATE_IP="$AC_PRIVATE_IP"
export DOMAIN="$DOMAIN"

# nhp-server eBPF/XDP ingress policy (server/xdp.toml). RELAY_IPS is the
# whitelist that decides who may reach tcp/22 on the server host, so an empty
# render is a lockout: the deploy pipeline resolves the relay's addresses and
# fails the run before reaching this script if it cannot. Warn here too,
# because this script is also run by hand.
#
# RELAY_IPS is accepted as a comma / space separated list (the pipeline passes
# the relay's VPC private address, which is what SSH into the server actually
# arrives from, its public address, and the VPC subnet as a prefix so that a
# replaced relay with a new private address is still admitted) and rendered
# into the template as a TOML array via RELAY_IPS_TOML. Quoting here rather
# than in the template keeps the template a plain
# `RelayIPs = [${RELAY_IPS_TOML}]` for any number of entries, and gives one
# place to reject malformed input.
export XDP_ENABLED="${XDP_ENABLED:-true}"
# Keep in sync with the nhp_min_udp_len default in
# nhp/ebpf/xdp/nhp_server_xdp.c. The daemon writes this value into the object's
# .rodata at startup, so it is applied rather than merely recorded.
export XDP_NHP_MIN_FRAME_BYTES="${XDP_NHP_MIN_FRAME_BYTES:-240}"
# [NHP-SCAN] window (seconds) and Top-N; keep in sync with
# DefaultScanReportIntervalSeconds / DefaultScanReportTopN in
# endpoints/server/config.go. Read once at startup.
export XDP_SCAN_REPORT_SECONDS="${XDP_SCAN_REPORT_SECONDS:-300}"
export XDP_SCAN_TOP_N="${XDP_SCAN_TOP_N:-20}"
export XDP_EVENT_LOG_ENABLED="${XDP_EVENT_LOG_ENABLED:-true}"
# NHP knock 端口。单一真源是 terraform/demo 的 var.nhp_listen_port，由 configure
# job 从 `terraform output -raw nhp_listen_port` 读出后传进来；这个脚本在没有
# `var.nhp_listen_port` 输出的状态上不会跑 configure，所以「未设置」一定意味着
# 错误——不允许退回任何默认值（包括历史端口 62206），因为那会让一份与 SG 不
# 一致的安全组悄悄上线。手动跑也请显式 `NHP_SERVER_PORT=...`。
#
# Validation (empty / non-integer / out-of-range) lives at the top of this
# script, BEFORE the AWS SM put-secret-value call, so a missing port fails
# before any secret rotation. The render/export happens here, near the
# other envsubst inputs.
export NHP_SERVER_PORT
echo "  NHP knock port: $NHP_SERVER_PORT"
export RELAY_IPS="${RELAY_IPS:-}"

RELAY_IPS_TOML=""
for relay_ip in $(printf '%s' "$RELAY_IPS" | tr ',;' '  '); do
  # Host addresses and CIDR prefixes both; the daemon parses either
  # (ParseRelayPrefix in nhp/utils/ebpf) and matches by longest prefix.
  if ! printf '%s' "$relay_ip" | grep -qE '^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(/[0-9]{1,2})?$'; then
    echo "  ERROR: RELAY_IPS contains '$relay_ip', which is not an IPv4 address" >&2
    echo "         or prefix. nhp-server's whitelist is IPv4-only; refusing to" >&2
    echo "         render a whitelist the kernel would silently drop that entry" >&2
    echo "         from." >&2
    exit 1
  fi
  # Dedupe so passing the same address twice (e.g. a host whose public and
  # private addresses coincide) does not render a duplicated array.
  case "$RELAY_IPS_TOML" in
    *"\"$relay_ip\""*) continue ;;
  esac
  if [ -n "$RELAY_IPS_TOML" ]; then
    RELAY_IPS_TOML="$RELAY_IPS_TOML, \"$relay_ip\""
  else
    RELAY_IPS_TOML="\"$relay_ip\""
  fi
done
export RELAY_IPS_TOML

if [ -z "$RELAY_IPS_TOML" ]; then
  echo "  WARNING: RELAY_IPS is empty — server/xdp.toml will render an empty" >&2
  echo "           SSH whitelist. Deploying it would close tcp/22 on the" >&2
  echo "           nhp-server host with no way back in short of rebuilding it." >&2
else
  echo "  server/xdp.toml SSH whitelist: $RELAY_IPS_TOML"
fi

# GitHub OAuth (application-side login). These come from GitHub Actions
# Variables / Secrets set on the deploy-demo-v2 workflow, not from the
# AWS Secrets Manager secret. Default GH_OAUTH_ENABLED to false so an
# unconfigured render still produces a valid (disabled) [[OAuth]] block;
# empty client fields are ignored by the demoapp when Enabled is false.
#
# Normalize the enabled flag: an Actions Variable of True/TRUE/1/yes
# would otherwise render `Enabled = True`, which is invalid TOML (bools
# must be lowercase) and makes LoadConfig fail — demoapp.service never
# starts. Map any truthy spelling to lowercase `true`, else `false`.
case "${GH_OAUTH_ENABLED:-}" in
  [Tt][Rr][Uu][Ee]|1|[Yy][Ee][Ss]|[Oo][Nn]) GH_OAUTH_ENABLED=true ;;
  *)                                            GH_OAUTH_ENABLED=false ;;
esac
export GH_OAUTH_ENABLED

# TOML basic-string-escape the client fields. The template renders them
# inside double quotes (ClientID = "${GH_OAUTH_CLIENT_ID}"); a value
# containing " or \ would break the TOML otherwise. Backslash must be
# escaped first so we do not double-escape the ones we add.
#
# ClientSecret is intentionally NOT exported here: the template carries
# a literal __GH_OAUTH_CLIENT_SECRET__ marker that envsubst leaves
# untouched, so the rendered config in the nhp-demo-configs artifact
# never contains the secret. The deploy-demoapp job substitutes the
# marker from GitHub Actions secrets after the artifact boundary.
toml_escape() {
  local s=${1-}
  s=${s//\\/\\\\}
  s=${s//\"/\\\"}
  printf '%s' "$s"
}
export GH_OAUTH_CLIENT_ID="$(toml_escape "${GH_OAUTH_CLIENT_ID:-}")"
export GH_OAUTH_REDIRECT_URL="$(toml_escape "${GH_OAUTH_REDIRECT_URL:-}")"

# Render all templates. The relay config references the cluster 1
# nhp-server; demoapp reuses the cluster 1 server public key — it owns
# no private key, only per-user keys generated at registration time.
for component in server ac relay demoapp; do
  echo "  Rendering $component configs..."
  for template in "$TEMPLATE_DIR/$component"/*.toml; do
    filename=$(basename "$template")
    envsubst < "$template" > "$OUTPUT_DIR/$component/$filename"
    echo "    $filename"
  done
done

echo ""
echo "=== Done ==="
echo "Configs written to: $OUTPUT_DIR"
