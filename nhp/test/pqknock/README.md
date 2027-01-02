# Experimental one-packet knock

This isolated experiment handles fixed, direct NHP_KNK requests. It has
no production suite ID, negotiation or firewall effect. See the
[server instructions](#experimental-server) to run both processes. Never send this
format to a v1 listener. It makes no claim of NIST compliance.

From `nhp/` run `go test -race ./test/pqknock`.

## What can fit?

Budget for a single 1,200-byte UDP payload, excluding IP and UDP headers.

| Field | Bytes |
| --- | ---: |
| ML-KEM-768 ciphertext for the recipient | 1,088 |
| Outer AES-GCM nonce and tag | 28 |
| Encrypted agent key locator | 16 |
| Inner AES-GCM nonce and tag | 28 |
| Protected command | 40 |

The command contains a lab version, operation, reserved byte and mode byte,
a four-byte Unix expiry in seconds, a random 16-byte operation ID and a
16-byte reference to the exact request. Integers use network byte order.
The expiry range ends in 2106. The inner tag authenticates both the expiry
and operation ID. The command check verifies the header, expiry window and
policy reference. The receiver checks the operation ID for replay.

The agent and the server each know the user, device, organization, service
and resource names. The server checks the reference against a local policy
entry for the authenticated agent. A reference conveys no authority. It
cannot replace policy checks. The index rejects duplicate permissions and ambiguous
locators. There is no new credential for an agent and server pair.

Only fixed requests fit this model. Reject other message types and all
dynamic evidence or user data, including explicitly supplied empty maps.
Never remove these fields to make an existing knock fit. The current
base64 relay and arbitrary JSON knocks are outside the experiment.

## Packet checks

The default envelope tests inject a random static secret to isolate the envelope from
the choice of non-interactive key exchange (NIKE). ML-KEM-768 protects the
locator. Anyone with the recipient's public key can produce this layer.
Only the inner tag depends on the sender and recipient's static secret.
The inner context binds the ordered public keys, the recipient KEM key and
the fresh ciphertext. Each layer uses HKDF-SHA-384 with a separate purpose
and AES-256-GCM with a random nonce.

The receiver checks the policy and expiry before reserving the authenticated
operation ID. A newly encrypted retry has the same ID. A process-local test set
admits at most 64 operations per pinned agent. There is no eviction,
restart protection, shared storage or failover. A real grant requires durable
replay protection, revocation and authenticated access redemption. The
sender's address alone proves no identity.

The early returns take different amounts of time. Measure leakage and bound
the cost of unauthenticated work before considering a network service.
Clearing local copies in Go does not guarantee erasure of keys in memory.

## Replay across processes

The packet verifier returns an agent locator, operation ID and expiry.
Verification by itself cannot authorize a second effect. The in-memory
test still checks simultaneous retries. A separate single-writer journal
covers process restarts on macOS and Linux.

Use one trusted local directory per server. The journal must exist and
match the server public key. An exclusive file lock prevents concurrent
writers. The version 2 journal stores the operation ID, device locator,
acceptance time and authenticated expiry. Start with a new server
directory and redistribute its public file if upgrading from version 1.
Existing agent keys still work. Never reset a journal to reuse a key.

Up to 512 live operations per device and 65,536 total are admitted. A
full budget silently rejects new operations until capacity returns. The
server expires records by second. A backward clock step stalls admission
until the clock catches up to the last persisted acceptance time. After 131,072 records
the next admission rewrites only live entries, including that operation.
The writer locks and syncs the new file, atomically renames it and syncs
the directory. A crash may leave an unused `journal.next.*` file. The
listener remains single-writer. A sync per accepted packet and occasional
compaction limit throughput. The limits are capacity bounds, not measured
rates.

Checksums detect partial records and accidental corruption. They cannot
detect an older, intact snapshot or protect against local modification.
Cloning the directory, restoring backups or sharing a key across replicas
is unsafe with local journals. Use fresh receiver keys and the
[shared store](#shared-replay-store) for the replica experiment.

## Optional MIKE and UDP test

The `pqmike` build tag enables the command and cgo bridge. Normal Go tests need
no MIKE checkout. The bridge is outside a `_test.go` file because cgo
requires that. No daemon imports this package.

Use a disposable development environment with macOS or Linux, Go 1.26,
a C compiler, CMake, Git, race detector support and both loopback families.
Review the [pinned research source](https://github.com/tensor-MIKE/mike_c/tree/6057473e460165cc8721c05dc3fbbb73a009d147)
before building. From the repository root run

```sh
work=$(mktemp -d)
git clone https://github.com/tensor-MIKE/mike_c.git "$work/mike"
git -C "$work/mike" checkout --detach 6057473e460165cc8721c05dc3fbbb73a009d147
sh nhp/test/pqknock/test-mike.sh "$work/mike" "$work/bin"
```

Omit the output directory to run only the tests. The script exports the pinned commit into a temporary directory, builds
the conservative p566_77 reference code and runs the upstream self-test,
Go vet and race tests. It removes the temporary build. The clone remains
in `$work`. The Go race detector does not cover internal C operations.

Look for four passing `TestMIKEKnock` cases. One agent uses a single
public directory entry across two independent recipients on IPv4 and IPv6.
Each positive case sets and reads back the no-fragment option, sends one
datagram and compares the received bytes. Negative decisions run in memory.

Loopback cannot establish the path MTU or silence of an Internet endpoint.
The baseline test has no ACK or access controller. No secret pool,
TLS or QUIC is required. MIKE remains experimental. A recipient can create
the shared proof for its own pair. Compromise of both recipient private keys
can expose past commands. This composition needs independent review.

## Experimental agent

The command links the MIKE reference library into the executable. It
supports macOS and Linux. Keep the binary and research keys in a private
lab. Use fresh directories outside the repository.

```sh
lab="$work/bin/pqknock"
"$lab" keygen agent "$work/agent"
"$lab" keygen server "$work/server"
```

Generate the keys on their respective machines for a two-host test.
Exchange **only** the public files over a trusted channel. Verify their
origin before use. A checksum detects accidental damage and incorrect
roles. It cannot authenticate a replacement file. The private files are
unencrypted and must have owner-only permissions. Keep the server's
journal with its private file.

Once the lab receiver is running, use the pinned server public file
and a numeric private or loopback address. For a local receiver use

```sh
"$lab" knock "$work/agent" "$work/server/public" 127.0.0.1:39471 demo
```

Each invocation creates a new operation. One successful write only
confirms local submission. There is no retry, address lookup or fallback.
A different destination requires its own server public file. The agent
continues to use the same private directory. Both sides use the agent
locator as the device ID, fixed lab user and service names, and the exact
resource argument. The command cannot represent arbitrary identity data.

## Experimental server

Use an isolated network. Start the listener with the server directory,
the trusted agent public file, a specific local address and one allowed
resource. The command listens on one address family at a time. Use the
variables from the [agent instructions](#experimental-agent).

```sh
"$lab" serve "$work/server" "$work/agent/public" 127.0.0.1:39471 demo
```

After the readiness line, run the matching `knock` in a second terminal
with the same paths. Expect one `accepted` line on server stdout. A
different resource should produce no new line. The agent cannot tell
which request succeeded. For IPv6, replace both addresses with
`'[::1]:39471'`. Use an unused port separate from v1.

* The server derives one static secret per pinned device on startup.
  Only this process holds that cached result. It reads no public key from
  a packet. Each packet still costs one decapsulation if its length fits.
* In the default modes there is no UDP response, including after success. The server checks
  the fixed policy and expiry, syncs the journal, then reports a local
  event. These modes have no ACK or grant. An event says nothing about source IP ownership.
* On a journal write or sync error the listener stays bound and discards
  packets. Check stderr locally. A torn record requires fresh server keys. A socket read error ends
  the process. An exit or restart can expose a closed port through ICMP.
  Use network controls to suppress unwanted replies throughout the host
  lifecycle. Check this separately on each network.
* To revoke the agent, stop the lab process and restart with a replacement
  agent public file. Retain the server directory and journal. For server
  rotation, use a new server directory and distribute the new public file
  over the trusted channel. The command has no automatic key discovery,
  downgrade or v1 fallback.

### Multiple devices

Use a trusted local file with one public file name and one resource per
line, separated by whitespace. Paths are relative to the policy file.
Only list resources each device may use. Blank lines are ignored.
Each public file is the same one the device uses with other servers.

```sh
"$lab" keygen agent "$work/second"
printf '%s\n' 'agent/public demo' 'agent/public files' 'second/public files' > "$work/policy"
"$lab" serve-policy "$work/server" "$work/policy" 127.0.0.1:39471
```

Stop the single-device listener first. This policy lets both devices
request files. Only the first can request demo. Each knock uses one
lookup by device and one by request. The process loads up to 65,536
lines at startup. Key agreement cost grows with the number of distinct
devices. Edit the trusted file and restart to revoke or add devices.
An invalid policy aborts startup. Protect the policy and its directory
against replacement, including symbolic links.

### Optional encrypted receipt

Use an isolated address for the receipt listener. Both commands must
select this mode. Start the service, then run the agent separately.

```sh
"$lab" serve-ack "$work/server" "$work/policy" 127.0.0.1:39472
"$lab" knock-ack "$work/agent" "$work/server/public" 127.0.0.1:39472 demo
```

Mode 1 requests a confirmation of durable local admission only. Mode 0
remains silent. A mode mismatch is rejected before reserving an operation.
Both use a single 1,200-byte request. A valid, fresh and authorized request
in mode 1 can receive one 68-byte UDP response. No errors or retries are
sent. The agent waits up to two seconds on a connected socket. A timeout
leaves the outcome unknown.

The receipt echoes the exact 40-byte command under AES-256-GCM. A distinct
HKDF purpose uses the fixed 32-byte static secret followed by the 32-byte
fresh KEM secret. The context covers both identities, recipient KEM key
and entire request packet. Check expiry and the exact command after
decryption. A previous reply cannot confirm a newly encrypted request.
This experimental construction is outside the original symbolic model.

Silence applies to rejected requests. A valid first delivery can elicit
a reply even if its source address has been spoofed. Never use return
address alone for access. Keep the receipt service private.

### Experimental access controller

Use separate directories for the controller (AC) and its trusted grant
issuer. Transfer only public files over a trusted channel. Keep an
independent device policy on the AC. The example uses local paths.

```sh
"$lab" keygen ac "$work/ac"
"$lab" keygen issuer "$work/issuer"
printf '%s\n' 'agent/public demo' > "$work/ac-policy"
"$lab" controller "$work/ac" "$work/issuer/public" "$work/ac-policy" 127.0.0.1:39473
```

Only the pinned issuer may submit a grant (mode 3). Each grant contains
a digest of the device locator, random operation ID and exact request
reference, plus that reference and the original expiry. The AC checks
that the reference is in the union of its device policies. It verifies
the individual device binding at use. It records the grant in the
journal before confirmation. The AC has one trusted issuer. A separate
counter for each device allows up to 512 live grants across all of that
device's resources. Uses count separately. Grants and uses share the
65,536-entry limit. At that limit, even valid uses must wait for capacity.
A confirmation does not reserve capacity for a later use.

The AC can still consume unexpired grants from the earlier single
issuer budget. Keep its journal. Do not downgrade an active AC because
the older build cannot recognize the new grant records.

For a separate protected operation, use `use AGENT_DIR AC_PUBLIC IP:PORT
RESOURCE OPERATION` (mode 4). Supply the 32 hexadecimal digits of the
original operation ID. This ID alone gives no access. The AC verifies
the device key and resource again, reconstructs the grant ID and checks
its expiry. It persists a separate device entry through grant expiry to
prevent reuse. A successful use generates a local admission event and
an encrypted confirmation. Neither step opens a firewall or proxies
traffic. Use synchronized clocks. Restart with updated policy to revoke
access. Keep the journal. Removing and re-adding a permission within the
validity window can re-enable an unused grant.

### Gateway and confirmed grant

After starting the controller above, start this gateway in a second
terminal. Give each listener its own key directory, journal and port.
The issuer private file stays on the gateway. The gateway pins the AC.

```sh
"$lab" gateway "$work/server" "$work/policy" 127.0.0.1:39474 \
  "$work/issuer" "$work/ac/public" 127.0.0.1:39473
```

After both readiness messages, run the agent in another terminal.

```sh
op=$("$lab" request "$work/agent" "$work/server/public" 127.0.0.1:39474 demo) &&
  "$lab" use "$work/agent" "$work/ac/public" 127.0.0.1:39473 demo "$op"
```

1. The agent sends one 1,200-byte knock (mode 2). The gateway checks
   device policy and persists the request before contacting the AC.
2. The gateway sends a separate 1,200-byte grant to the AC. It keeps
   the original expiry (60 seconds from agent creation of the request).
   The AC checks issuer, policy and replay state, persists the grant
   and sends an encrypted 68-byte ACK.
3. Only after verifying the AC reply does the gateway send its own
   68-byte ACK. The agent then prints the operation ID. The agent
   trusts the gateway to report the AC decision.
4. The separate `use` command requests one protected action directly
   from the AC. It requires the original agent key and its own packet.
   The controller prints `accepted` once for the grant and once for use.

Each receiver requires the expected mode. A local receipt cannot
confirm a grant. The gateway permits up to 16 concurrent AC requests
across all devices and at most four per device. It
drops excess traffic silently and waits up to 750 ms per AC reply.
A denied or lost AC reply leaves the original request reserved. A
timeout at either hop can leave an unused grant until expiry. Even if
only the agent times out, it has no confirmed operation ID. There
are no automatic retries. The [symbolic study](https://github.com/OpenNHP/opennhp/pull/2015)
checks ACK and AC correspondences under idealized assumptions. It does
not cover the implementation or replace independent review.

### Measured boundary for silent mode

Two isolated Linux Docker bridges on one ARM64 host each used an MTU of
1,280. One agent process per request used the same key directory across
two independent server containers. For each server and each IP family,
send one unknown agent request, one authorized agent request for a denied
resource, then one allowed request. Capture on the receiver interface
before sending. Keep the socket bound until capture stops.

Across the four cases the captures showed 12 incoming UDP packets.
Each had one 1,200-byte payload. IPv4 packets were 1,228 bytes with DF set.
IPv6 packets were 1,248 bytes without a fragment header. There were four
local acceptances, no UDP replies and no ICMP errors in the capture windows.
IPv6 neighbor discovery remained visible. These measurements cover the
running lab service. They do not establish Internet path behavior,
resistance to traffic analysis or silence of other infrastructure.

### Throughput on loopback

Run `PQKNOCK_BENCH=1 sh test-mike.sh /path/to/mike_c`. This runs the
race tests first and then these benchmarks without instrumentation.

```sh
go test -tags=pqmike -run '^$' -bench BenchmarkUDP -benchtime=256x -count=3 .
go test -tags=pqmike -run '^$' -bench BenchmarkOpenLink -benchtime=32x -count=3 .
```

Each run has a fresh directory. Keep the fixed count at most 512 even with multiple workers.
Automatic calibration can exceed the limit and skip the run. Each worker waits for completion before sending another request.
Each worker uses its own agent key for both peers. The receipt run times one knock through
its verified ACK. The grant-and-use run includes a knock, AC submission
and a separate authenticated use, including three journal syncs and all
ACKs. Each iteration makes new sockets and fresh ciphertext. An error
fails the benchmark. Report elapsed throughput and individual flow latency.
Link setup and key generation are outside the UDP timer. OpenLink measures
file reads, validation and static agreement separately.

Median completed flows per second in three short ARM64 runs with the
local journal on one Apple M5 Max host follow. Docker shares the host.

| Platform | Receipt, one worker | Receipt, four | Grant and use, one | Grant and use, four |
| --- | ---: | ---: | ---: | ---: |
| macOS | 241 | 251 | 83 | 84 |
| Linux Docker | 2,042 | 1,078 | 588 | 867 |

Opening one link averaged about 17–18 ms. A fresh CLI invocation pays
this cost for each peer. Docker storage varied widely. For example, its
four-worker grant runs ranged from 367 to 1,018 flows/s. Do not use these
short runs to predict sustained capacity, network latency or real disk
durability. The replay limits still apply across the full expiry window.

### Shared replay store

The experimental etcd store coordinates receivers that share a fresh
receiver key. Each receiver key has its own namespace. Each of 16 shards stores
the last accepted or collected time and the live count. The operation
index stores deadlines under owner and operation ID. A second index
orders the same records by expiry. No private keys or commands go to
etcd. Treat the identifiers, times and access patterns as sensitive.

A claim reads its shard root, expired entries, operation, device count and
optional grant in one snapshot. It writes the new record, expiry index
and root only if the root revision is unchanged. Every change advances
that revision. Concurrent writers reread on a conflict. Grant use checks
the issuing record and reserves the use through its original deadline.
An uncertain write may consume a request without confirming it.

Collection runs before a new reservation and removes at most 32 expired
records per transaction. The clock floor prevents admission after a
rollback past a committed update. A large expiry burst can take several
requests to drain. Each shard permits 4,096 records and 512 per owner.
The aggregate ceiling is 65,536. A busy shard can fill while others
have space. All operations for one authenticated device, including
its issuer grants and uses, select the same shard by the low four bits
of the device locator's first byte. Selection is independent of the
operation ID and the requested resource. Only trusted devices enter
the policy. Deliberately concentrated keys can still cause contention.
The 500 ms budget covers all reads, writes, conflicts and collection for
one request. Writers for other shards no longer invalidate the snapshot.
The v2 store requires fresh receiver keys. Never mix versions or reuse
a v1 namespace. Publish the new receiver public files on a trusted path.
Agent keys stay unchanged. A missing shard blocks startup.

Use `-bench BenchmarkContention -benchtime=512x -count=3 -run '^$'`
with the tagged tests and a disposable cluster. Eight concurrent clients
write 64 records each. The synthetic device IDs select distinct shards.
On three etcd 3.6.8 members on one Linux ARM64 host, median throughput
rose from 634 to 2,366 commits/s and median p95 fell from 33.4 to 5.3 ms.
The baseline at 250aaa27 used the same harness with the original claim
method. This measures store commits alone. It excludes packet processing,
cross-host latency and contention within a single shard.

Use only a disposable cluster and trusted loopback endpoints. Set
`PQKNOCK_TEST_ETCD` to a comma-separated list of numeric IP:port pairs
with distinct first and last members. Run
`go test -race -tags=pqmike -run TestSharedClaims -count=1 .`
with the provider library. This test uses a random namespace. It races
two clients for one grant and one use, checks expiry, capacity and
clock rollback, and removes the test namespace.

Trust the cluster and its administrators. No other writer may modify
this namespace. Configure etcd compaction and monitor its disk quota.
Use synchronized clocks. An old snapshot, a cloned cluster, key reuse
after store loss or malicious local edits can invalidate replay safety.
Retire affected receiver keys after loss or rollback of cluster state.
Use only isolated test networks. This lab does not configure secure
member-to-member transport or authenticate a local etcd service.

### Run the gateway and AC as replicas

Use a disposable, trusted etcd cluster. Each process uses one or more
loopback member addresses on its host. Use the same cluster for all
replicas. Keep the endpoints private. Do not publish a plaintext port.
The example assumes three local members on distinct ports. Generate new
receiver keys once. Reuse the agent and issuer from the preceding example.

```sh
export PQKNOCK_ETCD=127.0.0.1:12379,127.0.0.1:22379,127.0.0.1:32379
"$lab" keygen replica-server "$work/site-r"
"$lab" keygen replica-ac "$work/ac-r"
```

Run each command below in a separate terminal with that same environment.
Start the controllers first.

```sh
"$lab" controller "$work/ac-r" "$work/issuer/public" "$work/ac-policy" 127.0.0.1:39501
"$lab" controller "$work/ac-r" "$work/issuer/public" "$work/ac-policy" 127.0.0.1:39502
"$lab" gateway "$work/site-r" "$work/policy" 127.0.0.1:39601 "$work/issuer" "$work/ac-r/public" 127.0.0.1:39501
"$lab" gateway "$work/site-r" "$work/policy" 127.0.0.1:39602 "$work/issuer" "$work/ac-r/public" 127.0.0.1:39502
```

Submit to gateway 1 and use the grant on controller 2. A second use
on either controller must time out.

```sh
op=$("$lab" request "$work/agent" "$work/site-r/public" 127.0.0.1:39601 demo) &&
  "$lab" use "$work/agent" "$work/ac-r/public" 127.0.0.1:39502 demo "$op"
```

The same receiver public file works on all its replicas. Protect each
receiver private key and keep all policy snapshots consistent. Use fresh
keys for the replica deployment. The `replica-private-v2` file has a distinct
checksum. Missing configuration cannot silently open a local journal.
Unset `PQKNOCK_ETCD` to run the original local mode with local keys.

The listener checks the namespace before binding. A startup failure
can leave the port closed. Keep the host network controls in place.
After startup, loss of quorum or an uncertain outcome yields no reply.
A later request can succeed after recovery. The listener reports store
errors locally at most once per minute. Each authenticated replay still
requires a store read. A slow store can stall this receiver for up to
500 ms per decision. A replica rereads its local clock after each snapshot.
If it still trails the last persisted second, it rejects the request.
Even small clock offsets can cause drops near a second boundary.
An already accepted operation
can still finish. The protocol makes no exactly-once delivery guarantee.
Local overload limits apply separately to each process.

For integration tests, unset `PQKNOCK_ETCD` and set `PQKNOCK_TEST_ETCD`
to the member list. The test and benchmark use fresh keys and leave
temporary namespaces in the disposable cluster. Run with the provider
library as above.

```sh
go test -race -tags=pqmike -count=1 -run 'TestReplicaAdmission|TestSharedClaims' .
go test -tags=pqmike -run '^$' -bench BenchmarkReplicas -benchtime=256x -count=3 .
```

In the three-member Linux ARM64 lab on one host, the median one-worker
rate was 433 receipts/s and 155 complete grant-and-use flows/s. Four
workers reached 477 and 180 respectively. The median four-worker p95
for grant and use was 33 ms. These short runs use one active gateway
and one active AC. They exclude initial static key agreement and do
not measure geographic replication.

### Enforce a private resource read

Use the [four-host exercise](HOSTS.md) for provisioning and checks.

Use the `resource` listener instead of `controller` to protect a real
service. It supports one read-only HTTP GET on a Unix socket per grant.
The service must listen only on that socket. Use a private parent directory owned by the
controller account with mode 0700. Protect its ancestors against changes. Never expose an alternate
TCP listener. Anyone with direct socket access can bypass the controller.

Use a dedicated AC key and issuer for the private services. Use identical
service bindings and policy on all AC replicas. In single-resource mode
every AC rule must name that resource. The first knock stays the same.

Start the private service first. Give the controller the absolute socket
path. For example, in the replica setup above use this command on AC 2
and repeat on AC 1 with its own port.

```sh
"$lab" resource "$work/ac-r" "$work/issuer/public" "$work/ac-policy" \
  127.0.0.1:39502 demo "$work/service.sock"
```

Run the two operations on the agent. The first gets a confirmed grant.
The second proves possession of the same device key to the AC.

```sh
op=$("$lab" request "$work/agent" "$work/site-r/public" 127.0.0.1:39601 demo) &&
  "$lab" fetch "$work/agent" "$work/ac-r/public" 127.0.0.1:39502 demo "$op" >result
```

Check the exit status before using the output. The AC verifies the
mode-5 request, device policy and exact grant. It durably reserves the
use before any backend call. The caller cannot choose an HTTP host,
method, header, socket or path. The single-resource AC sends `GET /` with Host
`resource.local`. It accepts only an unencoded 200 response up to 1,024
bytes and never follows redirects. There are eight pending read slots.
The deadline is the earlier of grant expiry and 500 ms after dispatch.
The agent waits up to two seconds. The controller reports backend errors
locally at most once per minute without printing the body or device ID.

A successful read returns one encrypted 1,094-byte UDP payload containing
the exact command, two-byte length, body and padding. It uses a separate
response key purpose bound to the fetch packet. An ACK cannot substitute
for a response. Denials and backend failures remain silent. Once reserved,
a failed or lost read consumes the grant. There is no automatic retry.
This is a limited application gateway. It does not change host firewall
rules or support arbitrary TCP sessions. The formal model does not yet
cover the protected response body.

### Read several private services through one controller

Use the same agent and gateway commands. Give each operation a stable
resource name and a fixed path. For example, both devices can read the
summary. Only the first device can read status. Use these permissions
on the gateway and the AC. Paths to device public files are relative to
each policy file.

```text
device/public summary
device/public status
other/public summary
```

Start both services in private directories first. In place of the
single-resource command, give the AC one group of three arguments per
resource. Each group contains the resource name, absolute Unix socket
path and literal HTTP GET path.

```sh
"$lab" resources "$work/ac-r" "$work/issuer/public" "$work/ac-policy" 127.0.0.1:39502 \
  summary "$work/a/service.sock" /v1/summary \
  status "$work/b/service.sock" /health
```

The GET path must be a clean absolute path of at most 1,024 bytes.
Use ASCII letters, digits, slash, dash, dot, underscore and tilde.
Queries, escapes, repeated slashes and dot segments are invalid.
Each resource in the AC policy must have exactly one route. Unused
routes stop startup. The controller selects the route from the verified
device and resource reference. A grant for one route cannot authorize
a different one. All routes share the same eight pending read slots,
time limit, fixed Host and response size limit.

The grant covers the resource name. It does not contain the local socket
or path. Assign a new resource name when the operation changes. Never
reassign a live name to a different operation. Treat all processes with
the controller's user ID as trusted. They can access its sockets directly.

### Private port records

The experimental controller proof reserves modes 6 and 7 for TCP and UDP.
These modes do not change the initial 1,200-byte knock. A new proof uses
the existing 1,200-byte envelope and a 68-byte ACK. Each proof derives
three keys from its existing secrets and transcript. The ACK, agent
records and controller records use separate HKDF labels.

Each record carries an encrypted kind, a two-byte length and up to 1,024
bytes with padding. The total UDP payload is 1,055 bytes. A poll carries
no data. A payload can carry a zero-length datagram. A finish record
closes one direction. The expected step number is authenticated with
the record. Each direction may use steps 0 through 65,535 once, in order.
The application must advance the step only after authentication, close
on timeout and never retry an uncertain write. The record codec alone
does not grant access or open any sockets. It has no formal proof.

### Port controller

`ServePort` uses a dedicated controller key, one policy resource and
one fixed TCP or UDP service on numeric loopback. Use a private host
or network namespace. Only trusted processes may share this loopback
interface. They can connect to the backend directly. A different service
must have a different resource name. Do not change a live binding.

After a device proves ownership of the grant, the controller consumes
it before sending its ACK. The proof and records must reach the same
controller from the same UDP endpoint. The controller opens the local
connection only after the first authenticated record. A repeated
proof cannot open a second session. An invalid or repeated record gets
no reply. The receiver allows eight simultaneous sessions. The original
grant deadline remains in force. A two-second wait for the next record
ends the session. Losing a record ends the exchange without retry.
Active sessions use local memory and do not migrate on failover.
An existing session may continue until its deadline during store loss.

### Connect a local client to a private TCP or UDP service

Use dedicated, trusted network namespaces at both ends. The first local
client to connect or send a datagram gets the session. Other processes on
the agent host could take that slot. Processes on the service host can
connect directly to the loopback service. Do not use shared hosts or
publish either local port. Keep application authentication enabled.

For this example, use a private TCP service on 127.0.0.1:8080. Use a
new AC key, issuer and a policy containing only permissions for `demo`.
Start the AC and then the gateway as in the replica example. On the AC
replace the controller command with the following command.

```sh
"$lab" port "$work/ac-r" "$work/issuer/public" "$work/ac-policy" \
  127.0.0.1:39501 demo tcp 127.0.0.1:8080
```

On the agent, request a grant. Use it for one local TCP client.

```sh
op=$("$lab" request "$work/agent" "$work/site-r/public" 127.0.0.1:39601 demo) &&
  "$lab" forward "$work/agent" "$work/ac-r/public" 127.0.0.1:39501 \
  demo "$op" tcp 127.0.0.1:18080
```

Connect the client to 127.0.0.1:18080 within 30 seconds. The agent reads
the connection and exchanges encrypted records through the AC's existing
UDP port. The first knock still contains one 1,200-byte UDP payload. The
proof and application traffic are separate. On different hosts replace
the gateway and AC listener addresses with private IPs. Keep the target
and the agent bind on loopback.

For UDP, configure a separate resource for the UDP service. Use `udp` on
both ends. The first local datagram pins its source address and port.
UDP messages can contain 0 through 1,024 bytes. An oversized datagram
ends the session. Two seconds of application inactivity closes UDP.

This is a short-lived lab transport. A TCP stream can span many records
and supports a half-close. Each step exchanges one record per direction.
The agent polls when idle, so even a quiet session generates traffic.
Loss or a timeout can interrupt the stream. No automatic retransmission,
migration, long-lived tunnel or delivery guarantee is provided. The
original grant deadline and the 65,536-step limit both apply.
