# Experimental one-packet knock

This is a test fixture for direct NHP_KNK requests. It has no daemon entry
point, production suite ID, negotiation, grant or response. Never send this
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

The command contains a lab version, operation and two reserved bytes,
a four-byte Unix expiry in seconds, a random 16-byte operation ID and a
16-byte reference to the exact request. Integers use network byte order.

The agent and the server each know the user, device, organization, service
and resource names. The server checks the reference against a local policy
entry for the authenticated agent. A reference conveys no authority. It
cannot replace policy checks. The fixture models a single candidate request
per identity. A real index must reject ambiguous entries and apply current
revocations. There is no new credential for an agent and server pair.

Only fixed requests fit this model. Reject other message types and all
dynamic evidence or user data, including explicitly supplied empty maps.
Never remove these fields to make an existing knock fit. The current
base64 relay and arbitrary JSON knocks are outside the experiment.
