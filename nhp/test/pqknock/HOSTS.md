# Test one private read across hosts

Use a disposable private network with MTU 1,280. Use only systems you
control. This exercise shares receiver keys between replicas. Do not
copy production keys, expose etcd or publish the private application.

| Host | IPv4 | IPv6 | Processes |
| --- | --- | --- | --- |
| 1 | 10.78.0.1 | fd78::1 | Gateway A and etcd member 1 |
| 2 | 10.78.0.2 | fd78::2 | Gateway B, controller A, private service and member 2 |
| 3 | 10.78.0.3 | fd78::3 | Controller B, private service and member 3 |
| 4 | 10.78.0.4 | fd78::4 | Agent |

Use [the tagged build](README.md#optional-mike-and-udp-test) for each host.
Build the private service with `go build -o pq-service testdata/service.go`.
Install both binaries on the appropriate hosts. The commands below assume
`pqknock` and `pq-service` are on PATH. Use a fresh working directory per host.
Run each private service and its controller as the same dedicated user.
Only trusted programs may run as that user. A local process with the
same privileges can use the Unix socket directly.
Synchronize the guest clocks. Start a fresh three-member etcd cluster on
hosts 1 to 3. Each member exposes its client port only on loopback. Only
the isolated peer network may carry replication traffic.

## Provisioning

1. On hosts 1 to 3 set `export PQKNOCK_ETCD=127.0.0.1:2379`. Use the
   [replica instructions](README.md#run-the-gateway-and-ac-as-replicas)
   to generate `replica-server` in `site` and `issuer` in `issuer` on host 1.
   Generate `replica-ac` in `ac` on host 2.
2. Use a trusted provisioning channel. Share the complete site and
   issuer directories only with the other gateway on host 2. Share the
   complete ac directory only with the other controller on host 3.
   Keep directories at mode 0700 and private files at 0600.
   Give both controllers the issuer public file as `pin` and give both
   gateways the AC public file as `acpin`. On host 4 save the site and
   AC public files as `site` and `ac`.
3. On host 4 run `pqknock keygen agent device`. Repeat for `other` and
   `unknown`. Give hosts 1 to 3 only the public files of device and
   other, saved as `device` and `other`. Create `policy` on each with
   two lines, `device demo` and `other demo`. Both devices may request
   their own grant. A device must never consume another device's grant.

## Services

Start the service below on hosts 2 and 3. Each one must have its own
private directory. Keep the service running while you test both families.
Use a separate terminal in the original working directory for each AC
and gateway. Keep the same environment.

```sh
mkdir -m 700 private
(cd private && exec pq-service) >hits
```

Run the matching controller command on each host. Start the gateways
after the controllers report ready.

```sh
# Host 2
pqknock resource ac pin policy '10.78.0.2:39500' demo "$PWD/private/service.sock"
# Host 3
pqknock resource ac pin policy '10.78.0.3:39500' demo "$PWD/private/service.sock"
# Host 1
pqknock gateway site policy '10.78.0.1:39600' issuer acpin '10.78.0.2:39500'
# Host 2
pqknock gateway site policy '10.78.0.2:39600' issuer acpin '10.78.0.3:39500'
```

On host 4 copy `testdata/check-hosts.sh` into the working directory.
Run the first command. Then stop just the gateways and controllers,
replace each IPv4 address with its bracketed IPv6 equivalent and restart
them. Keep the single quotes, for example `'[fd78::2]:39500'`. Run the second command. Keep the original keys, policies and cluster.

```sh
sh check-hosts.sh 10.78.0.1:39600 10.78.0.2:39600 10.78.0.2:39500 10.78.0.3:39500
sh check-hosts.sh '[fd78::1]:39600' '[fd78::2]:39600' '[fd78::2]:39500' '[fd78::3]:39500'
```

## Acceptance criteria

Each run must confirm two reads. Check `wc -l hits` on each controller.
Require one new backend call per controller per address family. Capture
on the isolated link to check wire silence independently of CLI timeouts.
For each gateway and family expect three single 1,200-byte knocks. Only
the permitted knock may trigger a grant submission and a 68-byte ACK.
The other device must get no reply. The correct device must receive one
encrypted 1,094-byte result from the other controller. A second attempt
at the issuing controller must get no reply. Check IPv4 DF and IPv6
fragment headers. Neighbor discovery is normal.

For quorum testing on a disposable cluster, pause member 1 and wait
for the remaining two to report healthy. Complete one new read through
gateway B and controller A. Pause member 3. A fresh request through
gateway B must time out and both backend counts must stay unchanged.
Resume the members, check quorum, then require one new successful read
without restarting either service. Destroy the test hosts and credentials.

## Observed boundary

Four Linux ARM64 VMs on one physical host used independent kernels,
network stacks and RAM-backed storage. The dual-stack test produced
four private reads and no extra backend calls. The gateway stayed silent
during quorum loss and recovered. This tests process and guest isolation.
It does not measure physical host failures, durable disk recovery,
Internet paths, traffic-analysis resistance or production capacity.

## Check grants after a store restart

Use a fresh, disposable deployment with persistent storage. Use the
same three member data directories before and after restart. Keep the
services running and start with empty hit logs. Run the first command
on the agent in a fresh private working directory with the public files
and device key from the provisioning step. Copy `testdata/check-restart.sh`
into that directory first.

```sh
sh check-restart.sh before 10.78.0.1:39600 10.78.0.2:39500
```

Check that the total hit count is one. Stop the test gateways, controllers
and all three test store processes. Restart the store with the original
member data. Check quorum and restart the listeners with the same keys,
policies and sockets. Run this command in the same agent directory
before the original 60-second grant expires.

```sh
sh check-restart.sh after 10.78.0.2:39600 10.78.0.3:39500
```

A fresh request must work before the replay check. The used grant must
time out. The older unused grant must still work. This order checks
readiness and rules out expiry as the reason for the timeout. If you
miss the window, the pending read fails. Repeat with fresh state.
Require exactly three backend calls in total.
Use a link capture to check for unwanted replies. Keep the state
directory private and discard it with the test deployment.

A separate Linux ARM64 run stopped all three etcd 3.6.8 processes,
two gateways and two controllers with SIGKILL. They restarted on the
same host with the same Docker volume. The agent switched from the
first pair to the second pair on loopback after restart. The test passed with three
backend calls. This measures process recovery. It does not test
power loss, independent disks or recovery from a stale snapshot.
