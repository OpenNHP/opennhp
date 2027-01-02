# What can a recipient conclude from a knock?

**Scope.** This is a symbolic analysis of the two envelopes in the
OpenNHP direct UDP experiment. Each honest server pins the agent public key.
A recipient must verify both envelopes, apply current policy and reserve the
operation ID before recording acceptance. Only the first step is modeled.

## Reproduce the checks

Run [ProVerif](https://bblanche.gitlabpages.inria.fr/proverif/) 2.05 in
this directory with `proverif knock.pv`. The first two results should be true.

* **Origin.** Every verification at either honest recipient corresponds
  to a send with the same agent public key, recipient NIKE and KEM public
  keys, encapsulation and command. This is a non-injective correspondence.
  The same packet can verify more than once.
* **Confidentiality.** An active network observer cannot derive the
  symbolic private payload sent to those two recipients. A third recipient
  has both of its own private keys and receives other messages from the
  same agent. The model gives the network all of that recipient's secrets.
  A separate process also lets the network select arbitrary symbolic
  recipient key pairs for requests containing only a public value.
  This checks cross-recipient separation. It does not model parsing an
  invalid native key or authorizing a new agent.

The third query checks that verification can actually happen.
The result `not event(verified(...)) is false` is expected. ProVerif
finds a trace reaching verification. All three results were reproduced
with 2.05. The reachability check guards against a model that rejects
every honest message.

## Relationship to the code

The symbolic public key type is shared by both algorithms. The processes
generate separate private keys for each purpose and pass them in order.
The code uses different encodings for the two public key types. Whenever
the envelope, role binding, directory assumptions or key schedule change,
compare this table with the Go implementation and rerun all three queries.
The model is maintained separately. It does not parse Go source.

| Model | Implementation and assumption |
| --- | --- |
| `static` | Independent agent and server keys. NIKE agreement is symmetric and ideal. A recipient knows its pairwise secret and can make a proof for that pair. No third-party attribution follows. |
| `encap`, `shared`, `decap` | Anyone can encapsulate. Only the recipient and encapsulator learn the fresh secret. The model combines implicit rejection and failed outer authentication into a failed decryption. |
| `outer` and `inner` | Separate purposes and ordered inputs model the context hashes, HKDF and associated data. The inner key includes both static public keys and the exact recipient key and ciphertext. |
| `seal` and `openSeal` | Ideal authenticated encryption with fresh randomness. No ambiguous encodings or collisions. The locator is public information given the agent public key. |
| `verified` | After opening the inner envelope. Policy, expiration, restart behavior, concurrency and delivery are separate implementation checks. |

**Why both layers matter.** A sender can choose its own encapsulation
coins and a known public locator. Therefore the outer layer alone gives
no sender identity. For an honest recipient the inner key also requires
the static secret for this ordered pair. A proof made for another
recipient or encapsulation has a different context. The ordinary Go tests
also check this binding using a valid replacement outer envelope.

## Limits and remaining decisions

The model assumes ideal primitives and distinct agent and server roles.
Never reuse an agent key as a server key. It does not prove the mathematical
assumptions behind MIKE, quantum security, constant-time execution or a
specific security category. [MIKE section 5](https://mike.isogeni.es/mike.pdf)
relies on a new assumption. Independent implementation and protocol review
remain necessary. [NIST SP 800-227](https://csrc.nist.gov/pubs/sp/800/227/final)
covers KEM use. This nested construction has no NIST approval claim.

* The two honest servers have independent private keys. The third has
  an honestly generated pair that is fully disclosed. Arbitrary hostile
  enrollment, directory substitution, compromised honest endpoints and
  key rotation are outside these results. Use isolated lab credentials.
* Static key compromise can expose past requests. A single agent key
  requires revocation across every trusting server. A private lookup
  handle inside the packet does not hide the IP endpoints or timing.
* A recorded valid knock can arrive first at another ingress. Bind actual
  access to an authenticated device at redemption. Never grant access
  on the basis of a source address or a symbolic verification event.
* Check network silence with real packet captures, including ICMP.
  A model without a response process cannot establish network silence.
  Test resource limits and overload separately. Per-peer state in a
  local replay store is distinct from a provisioned per-server credential.

## Encrypted confirmations and grant redemption

Run `sh check.sh` in this directory with ProVerif 2.05 on PATH to check
both models. Use `proverif flow.pv` to see the traces. This model follows
two honest devices with one long-term key pair each, a gateway, its issuer
key and one access controller (AC). Both devices can request the same
resource. The network is public. Peers and their roles are pinned. There
are unbounded sessions. A device can also submit a use request for a
network-selected operation ID before it receives any confirmation.

Expect six true results in this order.

| Query | Meaning under these assumptions |
| --- | --- |
| confirmed ⇒ accepted | A caller that accepts an encrypted ACK has a matching receiver decision for the exact request packet and command. This covers all four reply modes. |
| committed ⇒ authorized | Each AC grant has a matching gateway instruction for the grant ID and reference. |
| notified ⇒ committed | Confirmation of an access request implies the AC committed the corresponding grant. A local receipt alone cannot establish this. |
| used ⇒ presented, committed and request | A successful use requires a matching device presentation, grant and access request for the same device, operation and reference. |
| finished ⇒ used | A device that accepts the final use ACK has a corresponding AC use decision. |
| Reference secrecy | The public network cannot derive the private request reference from these flows. This assumes it does not already know the resource name. |

The last two queries ask if receipt confirmation and a complete access
flow are unreachable. Both negations must be **false**. These positive
traces help detect a model that cannot complete the protocol.

The model uses the original envelope abstractions. `ackKey` separates
the response purpose and binds the static and encapsulated secrets, the
ordered public keys and the entire request. The version, expiry and
serialization are abstracted out. The fixed allowed reference represents
local policy. Controller commit and notification events represent
successful writes and verification in the Go implementation.

These are non-injective correspondences. A table records grant existence
and does not remove entries. The model intentionally permits replay. It
cannot prove single consumption, expiration, storage durability, quorum
behavior, traffic invisibility, or correctness of the C and Go code.
Test these separately. It assumes honest services, no key compromise
and ideal primitives. It does not establish NIST compliance.
