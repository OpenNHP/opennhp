# Aggregate packet export

The new `blocked_pkts` map counts every final XDP_DROP once. Existing classified
attack statistics and daily reports stay unchanged. A receiving service must
call the broader metric “Packets blocked”, not attribute these packets to AI.

Export is opt-in. `PACKET_STATS_BUCKET` selects the private receiving bucket;
`PACKET_STATS_REGION` selects its region (the workflow defaults to the demo
region). The initial consumer is LayerV's combined public counter, operated by
LayerV. It exposes only a total and observation time. Instance IDs, boot IDs
and program load times stay in the consumer's private ingestion storage. This
repository has no runtime dependency on a private consumer repository.

Apply `infra-demo` before `deploy-demo-v2`: the optional relay instance profile
must exist, and relay metadata access must require IMDSv2 with hop limit one.
The role can only PutObject under `packet-input/opennhp/*` in the selected
bucket. It has no read, delete or public-counter write permission. As with any
EC2 role, every process on the relay can obtain its credentials; IMDSv2 is not
process isolation. Host compromise can forge telemetry or consume storage in
this prefix. These statistics must never authorize application access.

When export is enabled, a separate step after collector-key installation installs a root-owned sampler on server and AC, plus a sudoers entry
validated in a temporary file before installation. Bootstrap and existing-host
deploy both install bpftool. The existing from-address restricted stats key gains
only `snapshot`, invoking the sampler with fixed arguments. Shell, forwarding
and arbitrary arguments remain unavailable. The sampler reads only the active
filter's aggregate map, requires IMDSv2 for its instance ID, and has no AWS upload
function. Server and AC gain no AWS credentials. Key rotation revokes both the
existing log reader and the fixed snapshot reader; update all forced-command
entries and the relay's private key through the normal deploy workflow.

The relay checks identities, count bounds, timezone-aware timestamps and size
before uploading. One bad source or malformed configuration line does not stop
the others. It retries on the next ten-second cycle and logs the failure with
bounded diagnostics. Five one-second bpftool calls and two one-second metadata
requests fit inside the twelve-second SSH deadline, including connection setup.
The payload schema is `schemaVersion: 1`, `count`, `observedAt`, `startedAt`;
instance and boot/map generation form its private object key. The receiving
service must validate this contract independently, including its own size limit.

Qualification must check both filters in-kernel, fixed-command rejection, the
atomic sudoers installation, IAM scope, both host/map generations, ten-second
cadence and failed-upload recovery. Freeze historical data before accepting new
instrumented generations; never add later daily totals again. History gaps and
counts since a crashed map's last successful upload are omitted, not estimated.

Rollback by stopping nhp-packet-counter-relay and reverting the optional profile
and filter changes through the normal workflow. Keep consumer watermarks so
replay cannot add an old generation again.

Each source receives 8,640 SSH and fixed sudo snapshot calls per day at the
ten-second cadence. Keep the existing journal and secure-log rotation enabled
and check disk use during rollout. Current demo hosts use ens5; a host with a
different ingress interface needs the sampler default and fixed sudo command
updated together before rollout.
