# Aggregate packet export

The new `blocked_pkts` map counts every final XDP_DROP once. The existing
classified attack statistics and daily report stay unchanged. This broader
metric is labelled “Packets blocked” on the consuming website.

Before deployment, configure PACKET_STATS_BUCKET in the repository, apply the
reviewed optional relay instance profile, and deploy the consuming bucket's
aggregate-only grant. Then run the normal deploy workflow. It installs a
root-owned sampler on server and AC. The existing restricted stats key gains
only `snapshot`, which invokes a fixed sampler command through a fixed sudoers
entry. Shell, forwarding and arbitrary arguments remain unavailable.

The relay samples both hosts every ten seconds and uploads only a cumulative
count, observation time, program load time and generation identity. It needs
no access to the destination bucket's contents. The server and AC need no AWS
credentials. Existing daily reporting continues independently. The shared
sampler contract is also tested in layervai/nhp/scripts/test_packet_counter_export.py;
keep the two exporter copies in sync when that wire contract changes.

Qualification must check both ingress verdicts in-kernel, all existing filter
rules, fixed-command rejection tests, IAM scope, distinct host/map generations,
ten-second cadence and failed-upload service recovery. The consumer rejects
OpenNHP program generations older than its frozen historical cutoff, so later
daily totals must never be added to that historical baseline. Historical gaps
and counts since a crashed map's last successful upload are omitted, never extrapolated.

Rollback by stopping nhp-packet-counter-relay and reverting the optional role
and filter changes through the normal workflow. Keep the consumer's durable
watermarks so replay cannot add an old generation again.
