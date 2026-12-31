# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

### ⚠ BREAKING CHANGES

* **server:** direct and relay-forwarded access use the existing cookie challenge before it opens access. Upgrade native Go agents and applications that use the nhpdevice library before upgrading the server. Older native builds can drop a fast ACK after the cookie challenge. The exchange adds a round trip. Re-knocks are limited to 20 per second per source IP, with a burst of 40. Server replicas behind one endpoint must share a private `CookieSigningKeyBase64` key. DHP evidence keeps its overload-only challenge policy. The js-agent browser SDK is affected too — a bundle older than the fix below fails the re-knock with `HMAC validation failed on server side. msgType=NHP-RKN, sumCookie=true`.

* **demo:** the stats site's exported region figure is renamed.
  `totalnumber.js` no longer exports `NHP_TOTAL_ATTACK_COUNTRIES`; the figure is published as `NHP_TOTAL_ATTACK_REGIONS`, and the per-day JSON reports their region columns under `region` instead of `country` (report `schema: 2`), and `history.json` records the figure under `totals.regions` instead of `totals.countries`.
  The ISO 3166-1 alpha-2 codes the figure counts belong to dependencies, disputed areas and special political areas as well as to states, so a published constant called a country count is a claim about those codes that the standard does not support.
  A site that embeds `totalnumber.js` with `<script src>` has to switch to the new constant; a reader of the published per-day JSON has to switch to the new key. The reader still accepts the old spelling, so a snapshot or an archived report written before the rename loads unchanged, and a published day whose raw log is gone has its JSON rewritten in the new format on the next run, so the public `d/` tree never mixes the two.
  Rollback: a binary from before this release re-renders the days whose raw log is gone from their JSON, does not know the `region` key and shows those days with an empty region column; their numbers are unaffected, and deploying this release again restores the column.
* **ac:** the nhp-ac's XDP ingress filter now judges IPv6 traffic, so a v6 listener the filter does not know about is unreachable after the upgrade.
  tcp/22 is the exception and is passed on both address families — the security group is the layer that restricts SSH, not the filter — so an operator who manages the AC over IPv6 is not locked out.
  `DisableIPv6Filter = true` in the AC's `etc/config.toml` turns the whole IPv6 tree off and restores the pre-upgrade behaviour of passing every v6 packet.
* **ac:** the nhp-ac's legacy audit logs (`nhp_deny-*.log`, `nhp_accept-*.log`) gained a retention sweep and a daily write cap.
  Both are **off by default** — `AuditLogRetentionDays`, `AuditLogRetentionBytes` and `AuditLogDailyEventBytes` all default to `0` (= unbounded) — so a deployment that reads those files as a compliance or audit trail keeps what it had.
  The demo asks for the bounds (14 days / 64 MiB / 16 MiB per day) in its own `config.toml`.

### Changed

* **ac:** the four shipped local AC configurations now set `FailCloseOnServerLoss = true`. In iptables mode, an AC that loses every configured NHP server keeps its firewall rules instead of opening IPv4 INPUT and FORWARD; existing grants remain until their normal expiry. The application default when this field is absent remains fail-open, and XDP mode is unaffected. These local configs select fail-closed; if you replace your `config.toml` during an upgrade and want the old behavior, set `FailCloseOnServerLoss = false` and restart the AC. Etcd-backed ACs must set the option in their remote `[BaseConfig]` separately.

* **ac:** with `IpPassMode = 1` (`PASS_KNOCKIP_WITH_RANGE`) and the eBPF/XDP filter, a knock for a port of the addresses around the peer now opens **that** port, and a knock for any port now opens any port.
  The two shapes that mode relies on (`src_port` and `port_list`) were installed under keys the kernel could never find — see the `Fixed` entry below — so neither of them granted anything, while the `ipset` mode (`FilterMode = 0`) was never affected and already behaved this way.
  The grant is scoped to the resource's protocol, as the `ipset` mode's grant is: a knock for `tcp/443` opens tcp/443 to those addresses and not udp/443, and a resource that names no protocol covers TCP and UDP — the two entries the `ipset` mode writes for the same resource.
  The two modes are **not** identical everywhere, and the difference is not in the port-scoped shapes: for the address that knocked *itself*, the eBPF mode expresses a resource that names no protocol as a grant for that address pair (`sdwhitelist`), which covers every port and every protocol, while the `ipset` mode grants the named port for TCP and UDP. A deployment that wants the narrower of the two names the protocol and the port of every resource.
* **ac:** the nhp-ac's XDP ingress filter is narrowed to the nhp-server's rules: UDP is admitted only by the 67→68 (DHCP) and 123→123 (NTP) port pairs and by the answers to the host's own queries, a non-first IPv4 fragment is not judged by bytes that are not a header, and an ICMP echo reply needs the same whitelist entry the echo request does.
* **ac:** the nhp-ac's audit ring now spends two separate global allowances — one for the deny channel, one for the accept channel — so that a flood of drops cannot exhaust the log that records what was *admitted*.
* **ac:** a peer whose knock window has closed is classified as a legitimate peer for a further 60 seconds (`NHP_KNOCK_EXPIRED_GRACE_SEC`) instead of for one packet.
  The retransmitted last segment of a session, a late FIN and a keepalive sent after the AC stopped listening are the tail of an authorised session, not a scan; counting them as scans put an authorised peer's address, and the region it is in, into the published attacker totals.
  The grace applies to the whitelist entries that are scoped to the peer *and* to the port (`spp`, `src_port`, `port_list`); the two that are not — `sdwhitelist`, which has no port in its key, and `protocol_port`, which has no peer in its — keep their previous behaviour.
* **ac:** the nhp-ac's XDP ingress filter can narrow the two client-protocol port pairs to a source address or prefix: `DhcpServerIP` and `NtpServerIP` in the AC's `etc/config.toml`.
  Both default to empty, which narrows nothing — the pair is admitted from any source, exactly as before the settings existed — so a deployment that says nothing keeps the behaviour it had.
  A value that cannot be parsed stops the AC from starting rather than being quietly ignored.
* **server:** an NHP-DB claiming a legacy data object over `NHP_DRG` must be online and acknowledged with the same key and `dbId`; otherwise the claim is rejected as unauthorized.
* **server:** NHP-DB `DbId` values with leading or trailing whitespace, or no value, are rejected during online registration and object registration.
  This is an upgrade change: deployments with missing or malformed `DbId` values stop coming online, and existing objects with those values must be repaired manually in `etc/ztdo/data-<doId>.json`.
* **server:** the nhp-server's XDP ingress filter can narrow the two client-protocol port pairs to a source address or prefix: `DhcpServerIP` and `NtpServerIP` in `etc/xdp.toml`.
  Both default to empty, which narrows nothing — the pair is admitted from any source, exactly as before the settings existed — so a deployment that says nothing keeps the behaviour it had.
  A value that cannot be parsed is logged at Critical and that pair keeps its default; the filter still attaches, because the server's reasons to refuse attaching stay limited to the ones that protect SSH reachability and these two settings are defence in depth.
  The AC has the same two settings in its `etc/config.toml`, where an unusable value stops the AC from starting — its failure direction is closed.

### Fixed

* **ac:** the eBPF whitelist keys are written with the port in network byte order, so a knock opens the port it asked for.
  The kernel looks a whitelist key up with the port as it appears in the packet (`ct_key.dport = tcp->dest`, a `__be16` field), but user space wrote two of the five keys host order: the entry installed for tcp/443 was the entry for 47873, so the peer was admitted to a port nobody asked for and locked out of the one that was asked for (GHSA-j2qp-fw3h-rpfh).
  The `port_list` key is written the same way now, and it carries the wildcard range the programs actually look up (`0-65535`, the `MIN_PORT`/`MAX_PORT` sentinel) instead of `1-65535`, which no lookup could ever find; any other range is refused rather than installed as an entry that grants nothing.
  The `spp` and `protocol_port` keys were already correct and are unchanged — the bytes on the wire are the same as before.
  The two affected keys now carry the IP protocol as well, so a grant is for one protocol: the programs look them up with the protocol of the packet they are judging, and an entry written for TCP is not found by a UDP packet. A knock for `tcp/443` opens tcp/443 and not udp/443, and a resource that names no protocol is written once for TCP and once for UDP — the two entries the `ipset` mode writes for it. Before this, one entry covered every protocol, which made the eBPF mode wider than the `ipset` mode for the same resource.
  Only the `IpPassMode = 1` (`PASS_KNOCKIP_WITH_RANGE`) mode writes the two affected shapes, and only under `FilterMode = 1` (eBPF/XDP); the default configuration, the `ipset` mode and the demo deployment are unaffected.
* **ci:** the eBPF tests no longer write into the map of a running access controller.
  The rule writers opened the AC's whitelist maps by a hard-coded `/sys/fs/bpf/<name>` path, so a test that called one installed a real grant — for a real peer, on a real port — into the filter of an `nhp-acd` running on the same host, and never removed it.
  The pin directory is now recorded by the loader and read back by the rule writers, so a test points them at a directory of its own and the grants land there; the path the daemon uses is unchanged.
* **ci,deploy:** a new eBPF object is now loaded into a real kernel before anything acts on it.
  Compiling an object proves nothing about it — the kernel's verifier decides whether a program is loadable, and on the AC a refused object is an outage (`nhp-acd` cannot start and the fail-closed backstop keeps tcp/443 shut), while on the server it is a silent loss of protection (`nhp-serverd` falls open).
  Two gates answer the question: every PR runs the `ebpf-verifier` job, which loads the three objects into the runner's kernel and runs the programs against packets, and every demo deploy loads the new objects on the AL2023 host before it stops the running daemon — a refusal aborts the deploy with the service still up.
  Both go through the loader the daemons use (`nhp-ebpf-verify`), with the constants the daemon writes into the object, and pin into a directory of their own: `bpftool` cannot load these objects at all (its libbpf refuses a `static` program) and pins a map by name into `/sys/fs/bpf/<name>`, which is where the running daemon's maps live.
  The Go load tests no longer skip when a load fails while the process holds CAP_BPF: a verifier rejection is a failure, not a skip.
* **ac:** the expired-knock grace no longer decides the verdict.
  A peer whose own port-scoped knock had just lapsed was locked out for the whole 60-second grace (`NHP_KNOCK_EXPIRED_GRACE_SEC`) of a port that a live `protocol_port` entry opens to everyone, and of a resource an `sdwhitelist` entry still covers: the grace ended in a drop of its own, before the other whitelists were consulted.
  The grace is a classification, not a verdict — the packet now goes on to the other whitelists, and only a packet that nothing admits is dropped as the expired knock it is.
* **demo:** the stats site's deploy no longer depends on the AC's deploy succeeding.
  The collector already tolerates a source it cannot list, so a failed AC deploy now leaves the server's own data published instead of blocking the whole site.
* **js-agent:** the browser SDK's re-knock now carries the server's cookie the way the server computes it.
  The server answers an access knock with a cookie challenge and admits the follow-up re-knock only when its HMAC proves the client holds that cookie: the challenge is the `common.ServerCookieMsg` JSON object the Go server sends, and the value that enters the re-knock's HMAC is the base64-decoded 32 bytes it carries, hashed after the header prefix.
  The SDK stored the whole JSON body as the cookie and hashed it before the header prefix, so the server could never reproduce the HMAC and every browser-side knock failed with `HMAC validation failed on server side. msgType=NHP-RKN, sumCookie=true` — the failure the cookie challenge above turned from dormant into deterministic.
  The SDK now decodes the challenge and hashes the cookie last, in both the Curve25519 and the GMSM path, and a challenge that is not a well-formed `ServerCookieMsg` is rejected instead of being stored and used.
* **ci:** the js-agent SDK's unit tests run on every pull request.
  `npm run test:run` only ran in the deploy pipeline, so a browser-side protocol break — the re-knock cookie exchange above — could reach the demo with a green pipeline.

## [1.2.0](https://github.com/OpenNHP/opennhp/compare/v1.1.0...v1.2.0) (2026-12-31)


### Features

* **ac:** enable fail-closed in shipped configurations ([2c169a2](https://github.com/OpenNHP/opennhp/commit/2c169a2619674c204172653efcc0a0cf0c3edcf9))
* **ac:** enable fail-closed in shipped configurations ([4e4c955](https://github.com/OpenNHP/opennhp/commit/4e4c955c2eff2dcdebcca85aa59c6a838e6ef080))
* **agent:** add in-memory config source for SDK and embedded agents ([40ebe96](https://github.com/OpenNHP/opennhp/commit/40ebe96f079cca6ebcb0ac0897dd3c0117239c91))
* **agent:** start the SDK agent with a stored key and register it by OTP ([93b27ae](https://github.com/OpenNHP/opennhp/commit/93b27ae5a7f32aa79448b1a9cf4ad1544ecfcb5f))
* **ci:** add S3 GeoLite2 IP database download to demo deploy pipeline ([0987fc5](https://github.com/OpenNHP/opennhp/commit/0987fc5607b989fea1eb9c0cb1d9fffbf9e49a54))
* **ci:** download GeoLite2 IP database from S3 in demo deploy ([78fa35a](https://github.com/OpenNHP/opennhp/commit/78fa35a0e70c536cad105f8a46b56d3766e955c5))
* **dataset:** automate publishing sanitized XDP logs with full source IPs ([9ba8234](https://github.com/OpenNHP/opennhp/commit/9ba8234f6c8dd6012109dcdc8cd02e76c0586087))
* **ebpf:** export cumulative blocked-packet snapshots ([080fce9](https://github.com/OpenNHP/opennhp/commit/080fce93bcd357dca76ccd4774ff576d101ff387))
* **stats:** publish a live packet total from the XDP counter and refresh logs hourly ([9f80874](https://github.com/OpenNHP/opennhp/commit/9f808744763cb39795ffebc860368a03c0515415))
* **xdplog-report:** link OpenNHP and the nhp-dataset archive in the stats subtitle ([59e9dba](https://github.com/OpenNHP/opennhp/commit/59e9dbace4ad2201b5f61e6f4ef9497967abf85e))
* **xdplog-report:** link OpenNHP and the nhp-dataset archive in the stats subtitle ([d30bf83](https://github.com/OpenNHP/opennhp/commit/d30bf831ac1b5bce42cd772218f917878b3d299b))
* **xdplog-report:** publish sanitized XDP logs to nhp-dataset ([c891133](https://github.com/OpenNHP/opennhp/commit/c8911331fcaaa0fa3cccff5caa1c3d38cbf953ea))


### Bug Fixes

* accept reordered Terraform dependency references in reviewed plans ([f3957a7](https://github.com/OpenNHP/opennhp/commit/f3957a731b9a8fc43b2e2e3971b1f7d996d6be75))
* **ac:** clean up XDP and HTTPS when Start fails ([4fa2d45](https://github.com/OpenNHP/opennhp/commit/4fa2d45c496015e4d39d7f9dd7a6b5d985cd0530))
* **ac:** fall back to legacy XDP object name on upgrade ([3148335](https://github.com/OpenNHP/opennhp/commit/31483357c4ea16d165eaf20aa0e7e475cf0e15a0))
* **ac:** rebuild the tracked XDP object from the current source ([76fc54a](https://github.com/OpenNHP/opennhp/commit/76fc54a6ed41f81c452a33fd9d36910e10077852))
* **ac:** refuse to start when the initial etcd config has no valid server peers ([2311a7b](https://github.com/OpenNHP/opennhp/commit/2311a7b931774ee116bfbfde1ab049890931be19))
* **ac:** refuse to start when the initial etcd config has no valid server peers ([2a252ab](https://github.com/OpenNHP/opennhp/commit/2a252aba2f133f734925f2729c3af0dbcb6f4f3a))
* **agent:** harden SDK registration against races, hangs and OTP logging ([f41c2c6](https://github.com/OpenNHP/opennhp/commit/f41c2c6cf4dcea41f8908e4b09190ff6fe53e6a3))
* **agent:** keep SDK registration in scope and tighten its results ([dc4df33](https://github.com/OpenNHP/opennhp/commit/dc4df331fc41a79ee7560fdc8d8c84d2dc38c116))
* **build:** create release etc dirs before copying configs in acd/agentd ([479698e](https://github.com/OpenNHP/opennhp/commit/479698e3219a3ab4289a09bc2a6372dc02e4cc1e))
* **build:** create release etc dirs before copying configs in acd/agentd ([6cd6702](https://github.com/OpenNHP/opennhp/commit/6cd6702cee8bfab0f6b0e18fa43566368535a5a5))
* **ci:** align the CA guard shell with its test ([1ccefdd](https://github.com/OpenNHP/opennhp/commit/1ccefdd86262fcb5b5136f7fb193b399ef4c4d06))
* **ci:** bind retained custody to the plan's secret version ([86f3c8e](https://github.com/OpenNHP/opennhp/commit/86f3c8ecd2d0ebff6b3b24ad8d61691b00f7d643))
* **ci:** check the MaxMind DB metadata start marker the reader looks for ([b6cf6b5](https://github.com/OpenNHP/opennhp/commit/b6cf6b5faac521d3d786fdb0ed2f848aefe1675e))
* **ci:** expire sensitive retained plans automatically ([299606b](https://github.com/OpenNHP/opennhp/commit/299606bdb75b9349c5f4ecf59e5a03f866f9da8d))
* **ci:** gate the dataset publisher on a working key and a sign-off ([98b50f4](https://github.com/OpenNHP/opennhp/commit/98b50f40bf84c927d07524ab4fad152b869eb099))
* **ci:** gate the nhp-dataset deploy key on write access ([b48c273](https://github.com/OpenNHP/opennhp/commit/b48c2736669934cbaf4fa0c1626b7f667fed8400))
* **ci:** keep the dataset publisher safe across rotation and failed gates ([2ec8eee](https://github.com/OpenNHP/opennhp/commit/2ec8eeebb872c7dd249f0206edbd5fb4c8c77908))
* **ci:** make the dataset publisher's first-day review a real gate ([2826443](https://github.com/OpenNHP/opennhp/commit/28264436b7a748a19044b593c45e9a67b759007b))
* **ci:** move dataset publisher expressions into step env ([2f42c7f](https://github.com/OpenNHP/opennhp/commit/2f42c7f24afdf6a0f66792878877a0e0c276a0c1))
* **ci:** normalize a gzip-compressed GeoLite2 mmdb before installing it ([88df6b1](https://github.com/OpenNHP/opennhp/commit/88df6b13892029ccffb5f63ead0e79967d29c244))
* **ci:** quote the command in the ebpf-verify error message ([526cc86](https://github.com/OpenNHP/opennhp/commit/526cc8630646b9f2a8e45b2ff85f45b53061ea34))
* **ci:** read secret custody from refreshed plan state ([fcef5ed](https://github.com/OpenNHP/opennhp/commit/fcef5ed53dfd6620432be39db70112e69a428d7f))
* **ci:** require the collector to use the installed GeoLite2 database ([60c4cd6](https://github.com/OpenNHP/opennhp/commit/60c4cd6180adc56a7f1f180734cdc6d42852b5d5))
* **ci:** retain and apply reviewed demo plans privately ([fe90a5f](https://github.com/OpenNHP/opennhp/commit/fe90a5ffc691c3e851c4ca392a7b81ba326937b3))
* **ci:** stage the dataset publisher in /tmp before installing it ([d20f1a5](https://github.com/OpenNHP/opennhp/commit/d20f1a58560a8579d1f3b47fe5abb7c06c987ec5))
* **ci:** turn the publish switch off when disabling without a deploy key ([bdb6d0d](https://github.com/OpenNHP/opennhp/commit/bdb6d0dd93e03404807f321317988f20f49e9091))
* compare Terraform dependency references without order ([10f69ad](https://github.com/OpenNHP/opennhp/commit/10f69ad3cde4d71c630a50da4428f8e620c9dc1c))
* **core:** keep other senders from changing a connection's replay state ([7558b03](https://github.com/OpenNHP/opennhp/commit/7558b03cb90af7a47254eae9fa4113be21557b90))
* **core:** keep other senders from changing a connection's replay state ([5f992da](https://github.com/OpenNHP/opennhp/commit/5f992da373d702dadfc8682a0f70b17022bad67b))
* **core:** synchronize device queue close against concurrent sends ([3d90d64](https://github.com/OpenNHP/opennhp/commit/3d90d64c169903813482b76365134fbae89e1866))
* **core:** track the first packet of an agent accepted by the fallback ([0893a7a](https://github.com/OpenNHP/opennhp/commit/0893a7a162143559d682a97b4b9829d4a696b9db))
* **demo:** admit exact newer fixed vendor kernel pair ([89de62a](https://github.com/OpenNHP/opennhp/commit/89de62a6c0699e66f5f36798ff1df8ce8c808796))
* **demo:** adopt DNS records left out of the Terraform state ([a6a872d](https://github.com/OpenNHP/opennhp/commit/a6a872d07fb079018e0f3788a77aeb4161072e41))
* **demo:** harden the DNS record adoption in infra-demo ([6bf53dc](https://github.com/OpenNHP/opennhp/commit/6bf53dccb38976ef2ee3ce4818a2242c90cfd07c))
* **demo:** keep the DNS token off the command line and compare ids ([0cc1b8a](https://github.com/OpenNHP/opennhp/commit/0cc1b8a4d8686790c59e66527a571da23c86af45))
* **demo:** persist and verify the MPTCP host policy ([dcf9ced](https://github.com/OpenNHP/opennhp/commit/dcf9cede5f3e7521ee4102e51d69edf32f37bb2a))
* **demo:** persist the MPTCP host policy before firewall preparation ([1b47ce2](https://github.com/OpenNHP/opennhp/commit/1b47ce22dad81e14af630674350c00bc79819ea1))
* **demo:** read the DNS state and the import ids the way Terraform wants ([3786ded](https://github.com/OpenNHP/opennhp/commit/3786dedf401e14424b33133468428dd150fad137))
* **demo:** replace the policy atomically and check its saved value ([49231b8](https://github.com/OpenNHP/opennhp/commit/49231b8fbf7e94c0b1d7012a16a26d93856ad84d))
* **demo:** require explicit CA rotation during infrastructure apply ([30f1fd7](https://github.com/OpenNHP/opennhp/commit/30f1fd7eb82fc919b4707947774a25464d2c5ba4))
* **demo:** require explicit CA rotation during infrastructure apply ([4fba325](https://github.com/OpenNHP/opennhp/commit/4fba3253c59d14ad0529c38e84d838197ac1e5c6))
* **demo:** retire the auth-plugin.opennhp.org DNS record ([5c9aa6f](https://github.com/OpenNHP/opennhp/commit/5c9aa6fe73ec83f185db84df45a08ac33242b042))
* **demo:** retire the auth-plugin.opennhp.org DNS record ([b4bbd36](https://github.com/OpenNHP/opennhp/commit/b4bbd36a4df6a5fc535d2e3ad435cc6e73ef155e))
* **demo:** use self custody and record native boot proof ([4cd1139](https://github.com/OpenNHP/opennhp/commit/4cd1139603896c92b791cedccb7b70d5b8eff841))
* **deploy:** gate packet sampler after collector key installation ([445111a](https://github.com/OpenNHP/opennhp/commit/445111aa7347756f1c63b784c193823274251df9))
* **deploy:** keep legacy XDP object until the new binary is installed ([eac2fd3](https://github.com/OpenNHP/opennhp/commit/eac2fd3922eda2063a2fe6f072082af8bed704d4))
* **deploy:** ship the AC XDP object under both names on config-only deploys ([67810c8](https://github.com/OpenNHP/opennhp/commit/67810c8e727560014224a57612033929ebd5ccfb))
* **infra:** bound native packet-writer IAM permissions ([797f797](https://github.com/OpenNHP/opennhp/commit/797f7970e99e98650ae17d7ac6deac0736daafa6))
* **infra:** import operator-created writer and refuse destructive plans ([2cc8e9f](https://github.com/OpenNHP/opennhp/commit/2cc8e9f52f20eb3f2962228676155ba4695a466b))
* **infra:** import the operator-owned packet upload policy ([b048134](https://github.com/OpenNHP/opennhp/commit/b048134667f319f4937c502e0f9bb31b057ff394))
* **infra:** prevent writer trust changes through recreation ([ae5e5c1](https://github.com/OpenNHP/opennhp/commit/ae5e5c119997441d437f410e7f37907ce88b0832))
* keep daemon private keys out of shared demo configs ([3fa06b0](https://github.com/OpenNHP/opennhp/commit/3fa06b0ebb2db574951bff6a264f3aff4db351cd))
* keep NHP private keys behind demo config artifact boundary ([aeb0117](https://github.com/OpenNHP/opennhp/commit/aeb01174836158f905be0c2409c7e89df409be3c))
* **log:** stop writing message contents and tokens to the logs ([5ea30f3](https://github.com/OpenNHP/opennhp/commit/5ea30f37911c23ed5cc5a722b4ca0f61996b571d))
* **log:** stop writing message contents and tokens to the logs ([3952f9d](https://github.com/OpenNHP/opennhp/commit/3952f9df7c724e4d47b2a601cf364c7efe8ef9d1))
* **release:** sync SDK version with releases and show it on demo.opennhp.org ([0e38ee0](https://github.com/OpenNHP/opennhp/commit/0e38ee08d17ea922c307263852180ec7309ff7f9))
* rename nhp_ebpf_xdp.o to nhp_ac_xdp.o for naming consistency ([625e84a](https://github.com/OpenNHP/opennhp/commit/625e84a632aa4db8e809a7cf2846bea581656c6b))
* **server:** keep one relay client from using up every slot ([e13e21a](https://github.com/OpenNHP/opennhp/commit/e13e21a88277bbe98a2d3d845af8011e24a92acf))
* **server:** keep one relay client from using up every slot ([ab1cfa8](https://github.com/OpenNHP/opennhp/commit/ab1cfa886a835821ec49fbc11627979469e84aa3))
* **stats:** prevent NHP_TOTAL_ATTACK_REGIONS from reporting 0 ([384a9cb](https://github.com/OpenNHP/opennhp/commit/384a9cb0c39b474c58006e0d4fa4777d888a87ab))
* **stats:** reuse err in readSnap to satisfy govet shadow ([47cf94f](https://github.com/OpenNHP/opennhp/commit/47cf94fb956cf20acf19d972083317fbbaf6e554))
* **stats:** validate exports and harden sampler deployment ([d3d4092](https://github.com/OpenNHP/opennhp/commit/d3d4092693423a2655401a09980ef8cfc2f04545))
* **ui:** auto-fetch SDK version and display v1.1.0 on both sites ([2f76b45](https://github.com/OpenNHP/opennhp/commit/2f76b45b6855bad79008415a153e8a3f1cce1a94))
* **xdplog-report:** keep published regions when a forced rebuild has no geo source ([0d6b9f5](https://github.com/OpenNHP/opennhp/commit/0d6b9f578a0d311726d9d2a6821b4fec73c8450e))
* **xdplog-report:** never export PASS events to the dataset ([3c63ad9](https://github.com/OpenNHP/opennhp/commit/3c63ad9d76011c08e58bd19a428b23cdf977b835))
* **xdplog-report:** publish real JSON Lines in the dataset files ([040c2e6](https://github.com/OpenNHP/opennhp/commit/040c2e6ba032f6eddd889c4377ee081ff7053ca4))
* **xdplog-report:** resolve golangci-lint findings in export ([996cf76](https://github.com/OpenNHP/opennhp/commit/996cf7614786b3851ca01e3a964387511752542b))
* **xdpstats-publish:** address publisher review findings ([95a2ec7](https://github.com/OpenNHP/opennhp/commit/95a2ec7255ed75b1e430a445fbe3e3567758a8bf))
* **xdpstats:** judge two-field sidecars by the cache file's pull time ([6d49a22](https://github.com/OpenNHP/opennhp/commit/6d49a22abed005b3b28d7892991d168cf7de70af))
* **xdpstats:** keep partial coverage on published-file re-export ([69fe31d](https://github.com/OpenNHP/opennhp/commit/69fe31d26683940d107295e8dc8ded28b2437d20))
* **xdpstats:** keep partial coverage on published-file re-export ([efa426f](https://github.com/OpenNHP/opennhp/commit/efa426f7d1a67e24c84414c007582dcb4697359e))
* **xdpstats:** publish a day only once its cache is known to be final ([a3e5848](https://github.com/OpenNHP/opennhp/commit/a3e58489d9a5b530ce53023411fbee875e2e8084))
* **xdpstats:** recover the publisher from a failed rebase ([31d1e3a](https://github.com/OpenNHP/opennhp/commit/31d1e3a06e5c23cf856fd125b645ea1f0a004f67))
* **xdpstats:** refuse to publish when the removal list is unreadable ([4f9e39f](https://github.com/OpenNHP/opennhp/commit/4f9e39fcd4c1913f571810146229b5757ac890a5))
* **xdpstats:** stamp a pull with the time its list call started ([85dda53](https://github.com/OpenNHP/opennhp/commit/85dda5352aebd210da4f52f040842e10073614f5))
* **xdpstats:** validate --re-export day before it becomes a path ([25cef3b](https://github.com/OpenNHP/opennhp/commit/25cef3b1a8e3b5db3404ae9cb9b7cf9decdab8f6))

## 1.1.0 (2026-11-19)


### ⚠ BREAKING CHANGES

* **agent:** DHP console clients must send a bearer token; trusted application registration requires an operator signature over "opennhp-dhp-ta-v1\0" || sha256(file); /api/v1/agent/restart is POST-only; the console listens on 127.0.0.1:443 by default.

### Features

* **ac:** enable ebpf and report interception stats ([3d85c00](https://github.com/OpenNHP/opennhp/commit/3d85c009d6d3d9c007ccefcf96b4a67cc072269d))
* **ac:** let a deployment choose fail-closed when every server is lost ([89d0373](https://github.com/OpenNHP/opennhp/commit/89d03737f1c92425f15b9044ec26a1c16ef457b7))
* **ac:** let a deployment choose fail-closed when every server is lost ([75bf35c](https://github.com/OpenNHP/opennhp/commit/75bf35c980c3ad3495b34f15d59b4bceb6d6339b))
* add daily XDP log analysis service and stats pages ([853221a](https://github.com/OpenNHP/opennhp/commit/853221a6cb7639c04452b30d3eb2ee699e032c83))
* **demo:** collect nhp-ac XDP logs into stats.opennhp.org ([b7cc553](https://github.com/OpenNHP/opennhp/commit/b7cc553634400edd3c6b49fbec85f10ab24b95f6))
* **demo:** open nhp-server SG to all ports and aggregate XDP drops by port and source ([6386653](https://github.com/OpenNHP/opennhp/commit/63866531551d8c63235f9848930ddd91f5e278ff))
* **demo:** open nhp-server SG to all ports and aggregate XDP drops by port and source ([e0118aa](https://github.com/OpenNHP/opennhp/commit/e0118aa68215e6fb72f07d9f79114cd6201f7584))
* **demo:** rebuild the stats site on every deploy ([6c7faa5](https://github.com/OpenNHP/opennhp/commit/6c7faa5acd2a8e9ae2940560170e457d9831b2dc))
* **ebpf:** report the AC's dropped packets in the server's log shape ([dc65077](https://github.com/OpenNHP/opennhp/commit/dc65077de8092987e21ea0bcf8fc5a75243b8c73))
* **ebpf:** wire the nhp-ac's XDP telemetry into the loader ([d57aa2f](https://github.com/OpenNHP/opennhp/commit/d57aa2fe0483430bd9f19ba80b468223d839cd1b))
* **etcd:** optional TLS for the remote configuration connection ([7f4f107](https://github.com/OpenNHP/opennhp/commit/7f4f1078fe34abd1b0ceeb1e2f66a6aae4051694))
* **etcd:** optional TLS for the remote configuration connection ([05efffe](https://github.com/OpenNHP/opennhp/commit/05efffe31c70dca6636785ed74c12709a66793c3))
* **server:** add EventLogEnabled to xdp.toml to turn off the per-packet XDP event log ([f5739a8](https://github.com/OpenNHP/opennhp/commit/f5739a86ecc07d4a3e8731ac51bd5d97b0694f55))
* **server:** bound per-IP UDP rate and threat state ([4859b33](https://github.com/OpenNHP/opennhp/commit/4859b33f5995db12ba2b2bcd3cd04cce57c80b1d))
* **server:** cap direct agent connections per IP ([6487f14](https://github.com/OpenNHP/opennhp/commit/6487f1485b71315bf0793598bd8420e1789be82a))
* **server:** filter nhp-server ingress traffic with eBPF/XDP ([3bdd9c1](https://github.com/OpenNHP/opennhp/commit/3bdd9c16b03d9ee1a777b5dc1f33819f52111874))
* **server:** filter nhp-server ingress traffic with eBPF/XDP ([5198df0](https://github.com/OpenNHP/opennhp/commit/5198df00a3466f98a554ffc3adec280c47b45858))
* **server:** harden UDP socket and host firewall ([290163d](https://github.com/OpenNHP/opennhp/commit/290163d371a014c30ed86ac1250e39b3004c0028))
* **stats:** restore history and baseline counters from history.json ([4084ed6](https://github.com/OpenNHP/opennhp/commit/4084ed6f386a0e082c5f83c34904544a3945be8a))
* **terraform:** open the nhp-ac security group so its XDP filter counts scans ([fc77379](https://github.com/OpenNHP/opennhp/commit/fc77379e8d4b1dd381296f4552a3dfdf18fce894))
* **xdplog-report:** add GeoIP mmdb and HTML output, fix newer log parsing ([fb1823e](https://github.com/OpenNHP/opennhp/commit/fb1823e9cd4da3eee3c3ca2d2204a532e5e695aa))
* **xdplog-report:** count distinct sources and countries site-wide ([a7ff471](https://github.com/OpenNHP/opennhp/commit/a7ff4711b2c4012da74f1aad5b5a9d9e316fbacb))
* **xdplog-report:** generate a history snapshot from a saved stats page ([de3d695](https://github.com/OpenNHP/opennhp/commit/de3d695d909f93b6bb3aa65af514f9b0db9aa5a1))
* **xdplog-report:** move "Since &lt;day&gt;" from the hero into the note ([2335ec8](https://github.com/OpenNHP/opennhp/commit/2335ec879b663cd4d00f1de7238ebb4b879eea59))
* **xdplog-report:** read a history snapshot into the site's counters ([9ff3d08](https://github.com/OpenNHP/opennhp/commit/9ff3d08654c78864bd831dc784e833d3f5807edf))
* **xdplog-report:** show source IPs and countries beside the stats hero total ([fa584bb](https://github.com/OpenNHP/opennhp/commit/fa584bb6634ee650d4acaea6661694dced17e050))
* **xdplog-report:** show source IPs and countries beside the stats hero total ([5017c57](https://github.com/OpenNHP/opennhp/commit/5017c57534d444f451fd7507b23cf3263a654397))
* **xdpstats:** ship the history snapshot to the stats collector ([a6bcf3e](https://github.com/OpenNHP/opennhp/commit/a6bcf3ed5052cdfeddc9b08a88823f9bb458345e))


### Bug Fixes

* **ac,server:** address the PR review on the XDP ingress filters ([0887ef0](https://github.com/OpenNHP/opennhp/commit/0887ef0629b3e64fe4f64053ec779c979cd62788))
* **ac,server:** make the Linux build green and keep the narrowings out of the refusal reasons ([cd22bb2](https://github.com/OpenNHP/opennhp/commit/cd22bb2830a1ea28ce81a97687de6e6fd94d0bff))
* **ac:** accept reordered AOP packets and preserve panic recovery ([8809b53](https://github.com/OpenNHP/opennhp/commit/8809b53661957f19ca21f23a7ee22c6b5d9839c2))
* **ac:** admit the v6 DHCP and NTP port pairs ([bce9111](https://github.com/OpenNHP/opennhp/commit/bce911165944a7c3325cb0d306d5fbb2d5f9985e))
* **ac:** answer the AC's own pings ([16c6ed9](https://github.com/OpenNHP/opennhp/commit/16c6ed95a966a65956752219f264927c45ea2301))
* **ac:** AOP replay cache review follow-ups ([720de7e](https://github.com/OpenNHP/opennhp/commit/720de7ed72d603227a4ebb26a57f7bbfcb4eb084))
* **ac:** bound the per-packet deny log ([5a857f2](https://github.com/OpenNHP/opennhp/commit/5a857f2433aa8336cbb7c9ee03ecb7a5c7d4d769))
* **ac:** do not renew a token on a refresh that is then refused ([3650f45](https://github.com/OpenNHP/opennhp/commit/3650f4579baba7b74ceff457a32a10c86e6bfaa7))
* **ac:** document the scan report defaults ([3cac9ef](https://github.com/OpenNHP/opennhp/commit/3cac9ef6cc881c46919a5111c4325e6682d6f08f))
* **ac:** expose replay drops and configure AOP clock tolerance ([e8ceb35](https://github.com/OpenNHP/opennhp/commit/e8ceb35e64bc5d69d98ea60d93c39585c0178f89))
* **ac:** harden AOP replay rejection across connections ([38b2281](https://github.com/OpenNHP/opennhp/commit/38b22818e32fa78c88b037a98743d6f9eabbf157))
* **ac:** keep the refresh source a parameter, refuse unknown addresses ([8ace70c](https://github.com/OpenNHP/opennhp/commit/8ace70cf9ef2c7f52fc85209a1337dabd17fab08))
* **ac:** make the fail-closed posture hold across an unclean exit ([d345afc](https://github.com/OpenNHP/opennhp/commit/d345afc33dfd257ecbc201109a40f8e35fe99467))
* **ac:** match the refresh source as an address, not as text ([16136b5](https://github.com/OpenNHP/opennhp/commit/16136b54057c394b7936a9112301387f587ced0c))
* **ac:** narrow the ingress filter to the server's rules ([f776942](https://github.com/OpenNHP/opennhp/commit/f776942c1c0bcf88fa5b41f245635607cd411e59))
* **ac:** put the FailCloseOnServerLoss block where uncommenting it works ([f37d163](https://github.com/OpenNHP/opennhp/commit/f37d163d92a94d8684e438b4398a907fcdb11be7))
* **ac:** refuse an expired access token before the sweep removes it ([b1d0ca2](https://github.com/OpenNHP/opennhp/commit/b1d0ca27550a5b2b78fe69e3d62d01e2c4538dde))
* **ac:** run the [NHP-SCAN] summary on the nhp-ac ([e89c7b2](https://github.com/OpenNHP/opennhp/commit/e89c7b260c5879cf879d2f402be12100b9d5739c))
* **ac:** scope the eBPF port-scoped grants to the resource's protocol ([a3fa3e0](https://github.com/OpenNHP/opennhp/commit/a3fa3e07a7847fb087a232301330b2b6d8184bd1))
* **ac:** stop admitting UDP on the sender's own source port ([3fd6db0](https://github.com/OpenNHP/opennhp/commit/3fd6db06f32e73d3b5b353ef1f6f97788c517bc3))
* **ac:** stop admitting UDP on the sender's own source port ([563aba4](https://github.com/OpenNHP/opennhp/commit/563aba42d9aa05c45eeffc4d759f7807ed12702b))
* **ac:** stop forward-dated AOPs outliving their replay-cache entry ([90388e1](https://github.com/OpenNHP/opennhp/commit/90388e1535f3aadf103bee67f89d20302778046d))
* **ac:** stop the refresh endpoint enrolling caller-supplied addresses ([2d3531e](https://github.com/OpenNHP/opennhp/commit/2d3531e10cb228c11bc45d0ecf87c7f883ed0cc7))
* **ac:** take the refresh source from the connection, and stop enrolling it ([c163156](https://github.com/OpenNHP/opennhp/commit/c16315622db50846baddceab031867344fff2dba))
* **ac:** the expired-knock grace must not decide the verdict ([d49f05a](https://github.com/OpenNHP/opennhp/commit/d49f05a7bbbeb5acecf2d3915b0c350fd4e2c798))
* **ac:** the source-narrowing error must not shadow the loader's ([5b0e0a9](https://github.com/OpenNHP/opennhp/commit/5b0e0a9c51d7979ce7fc1cd8b6172421c2cb92e3))
* **ac:** write eBPF whitelist keys in network byte order and scope them to the protocol ([bbb6894](https://github.com/OpenNHP/opennhp/commit/bbb68944657f10c3dfffa500a82b83989edb8b5c))
* **ac:** write eBPF whitelist map keys with the port in network byte order ([508e600](https://github.com/OpenNHP/opennhp/commit/508e600215f58454d8c5485c5de568df0f0b3c32))
* address DoId review findings and sync main ([a460521](https://github.com/OpenNHP/opennhp/commit/a46052198776239f2408f0eee8c8d1e84751d5ec))
* **agent:** assign the SDK agent only after Start succeeds ([9c4ff38](https://github.com/OpenNHP/opennhp/commit/9c4ff38834964294835ddcdc6c97ae76095843d0))
* **agent:** assign the SDK agent only after Start succeeds ([26a5188](https://github.com/OpenNHP/opennhp/commit/26a518857b69b1c939a4c38ddd20dcd569a09f83))
* **agent:** cap console request bodies and tighten TA file name checks ([6e88216](https://github.com/OpenNHP/opennhp/commit/6e882168ded35b38e4ab7b047bde838afb3a2941))
* **agent:** domain-separate TA signatures and serialize console restarts ([1c6b832](https://github.com/OpenNHP/opennhp/commit/1c6b8325adeaeb26acdfd6ed04c153f696130b8b))
* **agent:** exit when the DHP web console stops on its own ([5e36720](https://github.com/OpenNHP/opennhp/commit/5e3672017dfd19d41b7376bc77d2e3ca957ab0c9))
* **agent:** gate config-dependent console routes while the agent is stopped ([027d5f9](https://github.com/OpenNHP/opennhp/commit/027d5f92f2e10f5d8804cc47c5aff96453091be7))
* **agent:** guard the DHP data access caches against concurrent access ([680cacf](https://github.com/OpenNHP/opennhp/commit/680cacf719620e93776fea06dfb83d9746d25ba9))
* **agent:** guard the DHP data access caches against concurrent access ([7d68cba](https://github.com/OpenNHP/opennhp/commit/7d68cba017604aaadf9b1fb130bc71c0527dea04))
* **agent:** hold the lifecycle read lock across console key reads ([57bbf86](https://github.com/OpenNHP/opennhp/commit/57bbf8634898ae63afd67dc9584c0301454d2964))
* **agent:** make Stop idempotent and address console review follow-ups ([21e2337](https://github.com/OpenNHP/opennhp/commit/21e2337c3940057c319979e44cfe0c640a3e5652))
* **agent:** release config watchers on failed Start and skip POSIX token mode check on Windows ([015311a](https://github.com/OpenNHP/opennhp/commit/015311af857a035ae61a7036aba4df0f746dad63))
* **agent:** report DNS resolution failure distinctly from unparseable IP ([9379249](https://github.com/OpenNHP/opennhp/commit/9379249cd7bbb645e8afde862b5d2abf1099f913))
* **agent:** report DNS resolution failure distinctly from unparseable IP ([56dd072](https://github.com/OpenNHP/opennhp/commit/56dd07261d4d7a08255b08cd138e1d1bd10e190a)), closes [#1681](https://github.com/OpenNHP/opennhp/issues/1681)
* **agent:** report the stopped agent when a console restart fails ([ff8e005](https://github.com/OpenNHP/opennhp/commit/ff8e005b5ef53a87c606a3aed25790e3ffdf0a87))
* **agent:** serialize console server.toml writes and TA dedup registration ([6548bd3](https://github.com/OpenNHP/opennhp/commit/6548bd36f7c40d0b61162bf458c593ee16c6f416))
* **agent:** use US spelling to satisfy misspell linter ([494976e](https://github.com/OpenNHP/opennhp/commit/494976e8195b90a094a733c7ebd0a2bca0c2d138))
* **agent:** verify and store the same bytes when registering a TA ([b7621ea](https://github.com/OpenNHP/opennhp/commit/b7621ea382c5692648265b51024d487eafbda6a8))
* **authenticator:** bind QR sessions to their client, slide the global window ([5056a94](https://github.com/OpenNHP/opennhp/commit/5056a94f30750c3b2f0b37e574c7faae0652632e))
* **authenticator:** bound QR sessions and parse the peer address ([7b9c3be](https://github.com/OpenNHP/opennhp/commit/7b9c3be3e787acaa0705f44518966743dc37e6cd))
* **authenticator:** cap QR sessions per /48, knock for the generator ([0eb05d7](https://github.com/OpenNHP/opennhp/commit/0eb05d799debf2f87101726636b1fc3d09a476d8))
* **authenticator:** copy sessions out of the lock, warn on unset proxies ([a7d022b](https://github.com/OpenNHP/opennhp/commit/a7d022b83addde699ad2bae9b2b3019f4edb5cff))
* **authenticator:** fail closed on unknown OTP check errors ([66c0ea0](https://github.com/OpenNHP/opennhp/commit/66c0ea0e39dc5a20fa8f0259ebf7c33252ba9338))
* **authenticator:** force OTPAllowReuse while ShowOTPSecret is on ([11f5906](https://github.com/OpenNHP/opennhp/commit/11f5906823ee2cbe5eb3229d3f64d60e42c0075d))
* **authenticator:** knock for the authenticated address, cap IPv6 /48s ([4259115](https://github.com/OpenNHP/opennhp/commit/42591159f6536abbd1a5d77f1d87e9b472339c5a))
* **authenticator:** rate limit OTP guessing and close OTP bypasses ([5d9a378](https://github.com/OpenNHP/opennhp/commit/5d9a37855245fed05e0b256162c8a9cfbaebe4e1))
* **authenticator:** rate limit OTP guessing and close OTP bypasses ([fcb7459](https://github.com/OpenNHP/opennhp/commit/fcb74592568f528d821060d38c9a41f196bb7625))
* **authenticator:** refuse unknown client addresses, fix mapped proxies ([af876a0](https://github.com/OpenNHP/opennhp/commit/af876a0ffb311f332c3693584ce0b34c3fa7f5ac))
* **authenticator:** require the configured OTP on the QR flow ([64b2f0b](https://github.com/OpenNHP/opennhp/commit/64b2f0bc2c5e387ffe9e916675d3d888afe28c8e))
* **authenticator:** show QR login success only after the knock succeeds ([85cbbdd](https://github.com/OpenNHP/opennhp/commit/85cbbdd7c98498920497c58d152a747d6b054718))
* **ci,deploy:** ask the kernel through the loader the daemons use ([7f04253](https://github.com/OpenNHP/opennhp/commit/7f042532e4d46f1681f5c820ad2739c348ab353f))
* **ci,deploy:** make the kernel's verdict on an eBPF object a gate, not a hope ([4ccb648](https://github.com/OpenNHP/opennhp/commit/4ccb648ea7f8f95b3fc85eb4479df7a0b4a0f6ca))
* **ci,deploy:** name the stats region figure in the deploy pipeline ([bdf9ba9](https://github.com/OpenNHP/opennhp/commit/bdf9ba9953ade2cdbf0ce6e843b47c179fd3642f))
* **ci:** build the demo daemons on the hosts' glibc, not the runner's ([07b465e](https://github.com/OpenNHP/opennhp/commit/07b465e1c8235e092a53f12b28ec4d26a2b7e6e3))
* **ci:** close the regex-check branch in the subnet_cidr fallback ([0378b3a](https://github.com/OpenNHP/opennhp/commit/0378b3ade3e371c87a1d46e0bd38d358ebc76f4b))
* **ci:** never delete the demo.nhp cert on a failed stealth_ca_enabled read ([7c03190](https://github.com/OpenNHP/opennhp/commit/7c031903411b8e56c08072b04f182cd6b971f944))
* **ci:** resolve the relay whitelist address from DOMAIN_RELAY ([6bff2ad](https://github.com/OpenNHP/opennhp/commit/6bff2add5d81181f6d7fd6ace4154b5ee93c2be0))
* **ci:** stop the terraform wrapper's error annotation from posing as an output ([ba30a4c](https://github.com/OpenNHP/opennhp/commit/ba30a4cdf654578afcada8e8dcd2f1360921596c))
* **ci:** stop the terraform wrapper's error annotation from posing as an output ([ca67c13](https://github.com/OpenNHP/opennhp/commit/ca67c1363f507179f2da8bf4809ee6c00e78aaa3))
* **ci:** the verifier's own lint and the knock test it uncovered ([1251a76](https://github.com/OpenNHP/opennhp/commit/1251a76b0490c189698657b9b744945565e8840a))
* **ci:** whitelist the relay private address in the server XDP filter ([339aa02](https://github.com/OpenNHP/opennhp/commit/339aa0228c172d7824207390645afc7302debc6d))
* **config:** preserve relay.toml when nhp-server reloads config ([d46ab70](https://github.com/OpenNHP/opennhp/commit/d46ab707a9c0a5e88746240b145eed054e4ddf9b))
* **core,server:** answer DAV for policy-less objects and warn on role clashes ([a7f305e](https://github.com/OpenNHP/opennhp/commit/a7f305efe2ecdd08dffda516aa5e94613bbbba80))
* **core,server:** bind peers to their role and authorize DRG by owner ([bde673a](https://github.com/OpenNHP/opennhp/commit/bde673a9ad5e8bcf74937d97daed5576002390f7))
* **core,server:** bind peers to their role and authorize DRG by owner ([f56751a](https://github.com/OpenNHP/opennhp/commit/f56751a501ed600e5fbfc0bacc792f15552e8a38))
* **core:** keep direct knock flood protection active ([472d7d6](https://github.com/OpenNHP/opennhp/commit/472d7d679cecd87190e89a69926a5cdc3c8f895f))
* **core:** Prevent device queue panics during shutdown ([1d1eeac](https://github.com/OpenNHP/opennhp/commit/1d1eeac1e38af6b48469a7221acebe6639928d62))
* **core:** prevent panic on send to device queue closed during Stop() ([f0b3c54](https://github.com/OpenNHP/opennhp/commit/f0b3c54c5e49ab77a14143126e2f546c245eeb1d))
* **core:** qualify fast cookie replies and server upgrades ([3c1007e](https://github.com/OpenNHP/opennhp/commit/3c1007eb355b37e1213fa6a6ccd06a9c59fe0adf))
* **core:** randomize transaction counters and expose replay drops ([e7bca66](https://github.com/OpenNHP/opennhp/commit/e7bca66936ab780222752139ceb68da1129533a4))
* **core:** reject repeated direct re-knock timestamps ([b7e7c67](https://github.com/OpenNHP/opennhp/commit/b7e7c678c13b9dd3c9cb9aa25546a4ff299901e7))
* **db:** sign storage uploads for the nhp-server they are sent to ([0ff7b12](https://github.com/OpenNHP/opennhp/commit/0ff7b1297a8240ce1e62706d2b3621cc8ba4599f))
* **demo:** address review findings on knock-port rollout ([874e15a](https://github.com/OpenNHP/opennhp/commit/874e15ad40f6dc15162128164455de613e9d3299))
* **demoapp:** keep the app header on post-login pages ([39707ab](https://github.com/OpenNHP/opennhp/commit/39707abd5607b999de6aa11985b7fb3da70a4897))
* **demoapp:** keep the app header on post-login pages ([9fb36d8](https://github.com/OpenNHP/opennhp/commit/9fb36d868d7dfff6091ca5df1d47bbb3f098305b))
* **demo:** contain CVE-2026-98432 on new Linux hosts ([e44899e](https://github.com/OpenNHP/opennhp/commit/e44899e3efc3cfac3dcdfa7afbfd9aca959a77c9))
* **demo:** contain CVE-2026-98432 on new Linux hosts ([cbdd98d](https://github.com/OpenNHP/opennhp/commit/cbdd98dc7a819156108ab842016618411b6bd58d))
* **demo:** contain CVE-2026-98432 on new Linux hosts ([097670f](https://github.com/OpenNHP/opennhp/commit/097670f49c440b5504cdc9e8fcacaa25ef10b347))
* **demo:** count only real drops in XDP scan tables, default server SG to narrow, document accepted exposure ([739df26](https://github.com/OpenNHP/opennhp/commit/739df26e9eca12a6b69de3f27845a7f9689b50bb))
* **demo:** harden NHP knock port handling and rollback ([b9839a4](https://github.com/OpenNHP/opennhp/commit/b9839a4e192e7ed1690b97723292eee5919e421c))
* **demo:** keep tcp/22 out of the all-ports server SG rule and document the fail-open exposure windows ([b468b38](https://github.com/OpenNHP/opennhp/commit/b468b3899137b95288ad2a1cd72a160247a9b56f))
* **demo:** keep the all-ports security groups opt-in ([de9bb72](https://github.com/OpenNHP/opennhp/commit/de9bb72a45add0b2b8cb4e086d7941786b859e01))
* **demo:** prove the stats site was actually republished ([1f4ba39](https://github.com/OpenNHP/opennhp/commit/1f4ba3964ee253733d1212ccf9f6d1461c5f44a9))
* **demo:** stage privileged containment installer under run ([9e1c5ee](https://github.com/OpenNHP/opennhp/commit/9e1c5eec2b20954d08fd993c27e0b646ed42e0f1))
* **demo:** stage privileged containment installer under run ([5ad1cd5](https://github.com/OpenNHP/opennhp/commit/5ad1cd5ae309148c94a797ccb25510d70f90e8bf))
* **demo:** whitelist the VPC subnet so a replaced relay keeps SSH in ([dbf510b](https://github.com/OpenNHP/opennhp/commit/dbf510bd106cae858c058abe45a5c4d3d6932389))
* **deploy-xdpstats:** gate on stats.opennhp.org DNS before touching the relay ([c263d3a](https://github.com/OpenNHP/opennhp/commit/c263d3a25cd18ee3e91815fb6d2f7e1ede9613ba))
* **deploy-xdpstats:** terminate lines when writing secrets to files ([d8c61ee](https://github.com/OpenNHP/opennhp/commit/d8c61eef88901a7291de0d1bf8c78644456d5534))
* **dhp:** clean partial key writes and keep identifier errors together ([cf12404](https://github.com/OpenNHP/opennhp/commit/cf12404bdce967a358ca3f021b3749806a862054))
* **ebpf:** drop the loader's capabilities on the failed-load path too ([17e6d3d](https://github.com/OpenNHP/opennhp/commit/17e6d3da7f5801f3f87edb7aaed025c851882a72))
* **ebpf:** never leave a filter attached behind a failed load ([f914e38](https://github.com/OpenNHP/opennhp/commit/f914e386a97899eb2d10df4bd55675f76786cc92))
* **ebpf:** never weaken a working relay whitelist on a failed reload ([6995e88](https://github.com/OpenNHP/opennhp/commit/6995e889acf4873aeb4709ee075fb40b245fff7e))
* **ebpf:** satisfy golangci-lint misspell and unconvert checks ([00c2b81](https://github.com/OpenNHP/opennhp/commit/00c2b819e6723e03e42c6cd8d4c9be17e0583823))
* **ebpf:** satisfy golangci-lint shadow and misspell checks ([e836396](https://github.com/OpenNHP/opennhp/commit/e8363969130a844296396d49b9045382864d62ec))
* **ebpf:** satisfy golangci-lint shadow and misspell checks ([6151b58](https://github.com/OpenNHP/opennhp/commit/6151b580b33ba1253f3b94c404f697509828e478))
* **endpoints:** tidy go.mod after the eBPF loader move ([43ca636](https://github.com/OpenNHP/opennhp/commit/43ca6365763f0480a37ef010edee569cf8d7c2a2))
* **etcd:** assign instead of shadowing err in InitClient ([04fbd6f](https://github.com/OpenNHP/opennhp/commit/04fbd6f5a6deb1ea2e3a9f26046004c7df24a3c6))
* **etcd:** correct client lifetime and shutdown ([f97a970](https://github.com/OpenNHP/opennhp/commit/f97a970e03eaf7280b4f7f92e4375397b68f854e))
* **etcd:** correct client lifetime and shutdown ([a5d41c3](https://github.com/OpenNHP/opennhp/commit/a5d41c356dc4c87372247a868d378210e6c43715))
* **etcd:** refuse TLS settings the client would discard, resolve cert paths ([d5ea261](https://github.com/OpenNHP/opennhp/commit/d5ea261be68f14089a5b3ffb8189ff6fd9dba0d9))
* **firewall:** preserve host limits and replace rules atomically ([986e438](https://github.com/OpenNHP/opennhp/commit/986e4387b53ee8eff7420d0c198643c3f62ae7e3))
* **js-agent:** follow the server's re-knock cookie exchange ([c551a54](https://github.com/OpenNHP/opennhp/commit/c551a5477e2afe9b7012103873359f509701f41c))
* **kbs:** normalize catch-all resource paths before confined reads ([8cf3c16](https://github.com/OpenNHP/opennhp/commit/8cf3c1646e77f2f4e6d605b3eab988ead93b5e90))
* **kgc:** stop shipping a master private key ([23769ce](https://github.com/OpenNHP/opennhp/commit/23769ce9e897896cdb16e385f66d3a6cf16c8b16))
* **kgc:** stop shipping a master private key ([b8d7b2c](https://github.com/OpenNHP/opennhp/commit/b8d7b2c27d5bf31e416d3f8b2a97273b4f212379))
* **lint:** pass golangci-lint (goimports + misspell) ([815ee7f](https://github.com/OpenNHP/opennhp/commit/815ee7fd7ba87b5b5e3b3d94be4eee79983e095b))
* **lint:** spell "behavior" and "defense" the US way the misspell linter wants ([ce1be80](https://github.com/OpenNHP/opennhp/commit/ce1be801200a598bed88ee8f96cd0fa967afd401))
* prevent transaction sends from racing teardown ([6e61943](https://github.com/OpenNHP/opennhp/commit/6e619438242477dcb631d5a8ed6ab3b7af17c15e))
* **sdk:** fix lint, hide core panic details, document SDK limits ([d645773](https://github.com/OpenNHP/opennhp/commit/d64577335cc94f97dbff0b84ff1a01689a8a1b48))
* **sdk:** keep CRLF in nhpdevicedef.h and unify short-packet errors ([700acc7](https://github.com/OpenNHP/opennhp/commit/700acc707735825efee15fa3ac0daaea18997856))
* **sdk:** report a NULL SM4 key or nonce as a NULL buffer ([3c10e99](https://github.com/OpenNHP/opennhp/commit/3c10e99cbc89b6997e9904cdc0372ae743952c1a))
* **sdk:** stop malformed input from crashing the C SDK host process ([f023c73](https://github.com/OpenNHP/opennhp/commit/f023c73ebc063d53a686c9db7a58c845f9ad547d))
* **sdk:** stop malformed input from crashing the C SDK host process ([619ee84](https://github.com/OpenNHP/opennhp/commit/619ee843ce80f42daa1ccbef7382e54dcbfd34d6))
* **server, core:** read capacityEvictions under the lock; throttle stale-relay Critical log ([ceaada3](https://github.com/OpenNHP/opennhp/commit/ceaada3fee602bd197ad97e4e7aac5cc8a999a69))
* **server, core:** recover from clock-step-back via idle expiration; fix stale epoch/skew doc ([6c0c9ed](https://github.com/OpenNHP/opennhp/commit/6c0c9ed0ad60e637ec1e8deff9a3113f20ed9a4d))
* **server, responder:** address PR [#1778](https://github.com/OpenNHP/opennhp/issues/1778) review findings on relay RLY handling ([6764b12](https://github.com/OpenNHP/opennhp/commit/6764b1212ce69c4d213979a86538ea040477e117))
* **server, responder:** address PR [#1778](https://github.com/OpenNHP/opennhp/issues/1778) review findings on relay RLY… ([d076313](https://github.com/OpenNHP/opennhp/commit/d0763130b05c2a492840792ee0d43de3a1b910aa))
* **server, responder:** address PR [#1778](https://github.com/OpenNHP/opennhp/issues/1778) RLY replay follow-up review findings ([d43c02d](https://github.com/OpenNHP/opennhp/commit/d43c02d445fac201ba71dac159e8295e8a46e37f))
* **server, responder:** address PR [#1780](https://github.com/OpenNHP/opennhp/issues/1780) RLY replay follow-up review findings ([297267b](https://github.com/OpenNHP/opennhp/commit/297267bb54f3bef61c24bc1fd21d52e7e5293422))
* **server:** add an epoch floor so pre-restart captures cannot reopen the window ([d110385](https://github.com/OpenNHP/opennhp/commit/d1103850beb249eb40799f2551495223e0218be9))
* **server:** address storage review and the unconvert lint failure ([6b860db](https://github.com/OpenNHP/opennhp/commit/6b860dbe2e2a81dcd2f1e9b156e71f02fc7bb9e2))
* **server:** authenticate and bound the /storage upload API ([18c1bbd](https://github.com/OpenNHP/opennhp/commit/18c1bbda4ec1684afea92e71f890f498506cfe44))
* **server:** authenticate and bound the /storage upload API ([1bc97de](https://github.com/OpenNHP/opennhp/commit/1bc97de00aed75cbc776b02f5f87b12e76513586))
* **server:** authenticate rate exemptions and avoid spoofed source blocks ([0f85d81](https://github.com/OpenNHP/opennhp/commit/0f85d81cb60f96488264563ab7435bd635171ead))
* **server:** bound ART clock skew and report replay cache pressure ([5f8aeb4](https://github.com/OpenNHP/opennhp/commit/5f8aeb40ead16df104c4f38a91b86295fca66a2e))
* **server:** bound the XDP event log instead of writing a line per packet ([98cf27f](https://github.com/OpenNHP/opennhp/commit/98cf27f781da0d4861f667e94c9a13205db52bd5))
* **server:** budget IPv6 sources per /64 prefix ([7bd2864](https://github.com/OpenNHP/opennhp/commit/7bd286414e340a155e743ff45b896b75cf44b66c))
* **server:** cap relay-forward block map and fix return-value polarity ([709e86b](https://github.com/OpenNHP/opennhp/commit/709e86b4ca6dcc2b1aa20150a0ddfb8309f2f155))
* **server:** close the XDP filter's IPv6 and fragment holes ([c2ad64d](https://github.com/OpenNHP/opennhp/commit/c2ad64d133c52fed4ac573fdaad22d3f9a722989))
* **server:** diagnose HMAC validation failure on relayed knock ([95f4233](https://github.com/OpenNHP/opennhp/commit/95f42335187647d47aba75b94c06e62090555f29))
* **server:** do not reveal other nhp-dbs' objects in DAK errors ([a6ae172](https://github.com/OpenNHP/opennhp/commit/a6ae172f1b3b8c0fb08901a8bb243381dfb3cf80))
* **server:** drop the loader's capabilities when the filter is declined too ([071764c](https://github.com/OpenNHP/opennhp/commit/071764cc6d6ea39bfb58903731465cf65ee254b7))
* **server:** drop the XDP loader's capabilities and bound the event log ([eb54fd0](https://github.com/OpenNHP/opennhp/commit/eb54fd0c716e58068293da26038e82f3563cd98e))
* **server:** exempt multiplexed NHP_RLY envelopes from per-connection gates ([d846710](https://github.com/OpenNHP/opennhp/commit/d84671085bf3f14511df077c9277ec514d37fce4))
* **server:** exempt multiplexed NHP_RLY envelopes from per-connection… ([b3e34e6](https://github.com/OpenNHP/opennhp/commit/b3e34e639b725cf06636e9ee0b94e4503319138c))
* **server:** explain refused legacy claims, test the DRG holder wiring ([6da61d9](https://github.com/OpenNHP/opennhp/commit/6da61d9b71f59c6bcc52323ccd7719646b1aac6d))
* **server:** fix typo in config_test reload commentary ([4b0e1b1](https://github.com/OpenNHP/opennhp/commit/4b0e1b1de67bd695f2b753bd2d4ed963eb1f10bf))
* **server:** give back only the loader's three capabilities ([7e81e2d](https://github.com/OpenNHP/opennhp/commit/7e81e2d201444329cc433dc262f1f89c5c658e06))
* **server:** handle invalid DB IDs and losing connections ([f4eb81e](https://github.com/OpenNHP/opennhp/commit/f4eb81e3b92de8e57d27ea5df26c7aa4b135c05d))
* **server:** ignore forwarding headers unless http.toml names a proxy ([74c79a9](https://github.com/OpenNHP/opennhp/commit/74c79a99d6d72349d4f19d3d565436e0b08b2901))
* **server:** ignore forwarding headers unless http.toml names a trusted proxy ([6fe0d37](https://github.com/OpenNHP/opennhp/commit/6fe0d37302e25fb802a7c808d2023911c4858060))
* **server:** install the XDP relay whitelist before attaching the filter ([671ad77](https://github.com/OpenNHP/opennhp/commit/671ad7776bf6dede5be39ee04734238eca84a98a))
* **server:** keep relay peers loaded at startup ([b846f5d](https://github.com/OpenNHP/opennhp/commit/b846f5d31e430a095e692b28a00fe7a1810f5c04))
* **server:** let the XDP filter pass DHCP and NTP replies ([0320932](https://github.com/OpenNHP/opennhp/commit/032093285ce1b2c23242bad71e4f44f43c2af4aa))
* **server:** let the XDP filter pass replies to the host's own flows ([da4c040](https://github.com/OpenNHP/opennhp/commit/da4c0408f2e31a541ac10b74d6c9ec94f741151e))
* **server:** lock dbConnectionMap and bind each dbId to one nhp-db ([d25fae1](https://github.com/OpenNHP/opennhp/commit/d25fae1128359fa7e1516e4b74c949f9fe84ff01))
* **server:** lock dbConnectionMap and bind each dbId to one nhp-db ([716651f](https://github.com/OpenNHP/opennhp/commit/716651fea838cabef0b5dbdfeb08d7d36e0831a7))
* **server:** log legacy object claims and keep agent ZTDO errors uniform ([88cafe7](https://github.com/OpenNHP/opennhp/commit/88cafe725eb3ec14c223a29ada96c38a0d3774f5))
* **server:** log why an object's DWR has no route ([7ad9d19](https://github.com/OpenNHP/opennhp/commit/7ad9d1930022a5799cf380b7f478b7f1c332e795))
* **server:** make AttestationScheme reload and boot-time signal consistent ([dd19ad7](https://github.com/OpenNHP/opennhp/commit/dd19ad74895c51b5c8ebf22c095cd84c7f4875cb))
* **server:** make the httpConfig swap atomic and report a pending proxy list ([4e045fe](https://github.com/OpenNHP/opennhp/commit/4e045fe837651fbdb3e748f0b4c14d14ffd0247c))
* **server:** make the XDP ingress filter opt-in and configured ([f7ed21a](https://github.com/OpenNHP/opennhp/commit/f7ed21a71905c5ef97b4aaf23a6b23e3a8756edc))
* **server:** mark a TLS listener running so it can be stopped and reloaded ([c95e78d](https://github.com/OpenNHP/opennhp/commit/c95e78d14b9c425ddc21fcc3a5591444cf2a9d3c))
* **server:** narrow the sliding-window reset and fix the bitmap shift direction ([c2892de](https://github.com/OpenNHP/opennhp/commit/c2892de3fa03447e31697d55cc30e0842ae2dfdb))
* **server:** never let a bad XDP scan-report setting stop the ingress filter from attaching ([231644b](https://github.com/OpenNHP/opennhp/commit/231644ba419b454faaa77d300a635a66f3bb133d))
* **server:** never treat an unreadable data object as new ([0a8041e](https://github.com/OpenNHP/opennhp/commit/0a8041e68fcb673ec44b510b82d6c7a82fd0fb43))
* **server:** penalise the offending real client behind a relay ([e93c1f9](https://github.com/OpenNHP/opennhp/commit/e93c1f91baf3ada0337bf10e79f4023ec9b6225a))
* **server:** penalise the offending real client behind a relay ([de08094](https://github.com/OpenNHP/opennhp/commit/de08094ec168646259171b73a428792d73d06879))
* **server:** protect peer traffic and bound UDP buffer overrides ([7375249](https://github.com/OpenNHP/opennhp/commit/7375249973472aab6fa6a6669fd10862579551c0))
* **server:** publish complete DoId config updates atomically ([3eee0a8](https://github.com/OpenNHP/opennhp/commit/3eee0a8f26d941cff2f3f784ab1c9c5afe043e22))
* **server:** rate-limit the per-packet Critical log on the relay-forward block path ([b21f6e0](https://github.com/OpenNHP/opennhp/commit/b21f6e0e0660df46f35d1eb0fd51caa0c5d426d7))
* **server:** rebuild HttpConfig from zero values on every reload ([6c5eb22](https://github.com/OpenNHP/opennhp/commit/6c5eb223dc989fd94c525cc6bc4c6f24782e3860))
* **server:** refine storage reservations and nonce lifetime, add coverage ([4d51c21](https://github.com/OpenNHP/opennhp/commit/4d51c21f495bcf1f7247b6b9acb37942f336b104))
* **server:** refuse an XDP whitelist that reaches the kernel empty ([19a4c28](https://github.com/OpenNHP/opennhp/commit/19a4c286f85257bfc456aa7045c2edfb5fd949ab))
* **server:** refuse excess tuples and preserve timeout updates ([111a77c](https://github.com/OpenNHP/opennhp/commit/111a77ccc72d6c8466f1c4fe592bc6e05c2ed825))
* **server:** reject new RLY envelopes when replay cache is full instead of evicting live entries ([baa5428](https://github.com/OpenNHP/opennhp/commit/baa5428aef31798efe9bf761bce232f42a1be442))
* **server:** reject replayed ART responses ([bb69421](https://github.com/OpenNHP/opennhp/commit/bb69421844eedd9b5872c91c2623ef5565b5568e))
* **server:** remove invalid DB connection demotion ([7dc449b](https://github.com/OpenNHP/opennhp/commit/7dc449bd644ace7920617ed73e791403b7f6689c))
* **server:** remove the unused Key Broker Service ([f029422](https://github.com/OpenNHP/opennhp/commit/f02942242b1a6d755c011351f7abc9dd92aca34a))
* **server:** remove the unused Key Broker Service ([00c3642](https://github.com/OpenNHP/opennhp/commit/00c364228ae1b38414e8e35144e69bd32c7431db))
* **server:** replace RLY dedupe set with a per-relay sliding window ([01939ff](https://github.com/OpenNHP/opennhp/commit/01939ff819eb2d90b4b9104b53517902495c1f55))
* **server:** require source proof for access knocks ([367c954](https://github.com/OpenNHP/opennhp/commit/367c95443edf38417ec0590223b386ed36b582a2))
* **server:** require source proof for direct access knocks ([7b2a33b](https://github.com/OpenNHP/opennhp/commit/7b2a33b3dc2ff020cfb539029f7fccaae8c43c21))
* **server:** require source proof on relay-forwarded access ([d95edda](https://github.com/OpenNHP/opennhp/commit/d95edda8c340a986d65f2bdc7cd62b7cd8921a1e))
* **server:** retry a failed bind and compare proxy lists as prefix sets ([b6d03e3](https://github.com/OpenNHP/opennhp/commit/b6d03e384b65d017f439dac34872030cedb96b86))
* **server:** route the relay replay cache through the noEvict factory ([87a7902](https://github.com/OpenNHP/opennhp/commit/87a7902427963d448d05d4f9bfef0fd1b8325a4e))
* **server:** satisfy golangci-lint (govet shadow + misspell) ([2bcc5ac](https://github.com/OpenNHP/opennhp/commit/2bcc5ac6351d25b1ebb2a3ecff98656cd4d61522))
* **server:** stop keying HTTP sessions with a constant from the source ([20bcadc](https://github.com/OpenNHP/opennhp/commit/20bcadc417d96d2801604ebd0b86b60335d4cea1))
* **server:** stop keying HTTP sessions with a constant from the source ([00dde5b](https://github.com/OpenNHP/opennhp/commit/00dde5b5668af7507f57a7106c29f78358268c64))
* **server:** strict epoch check on bitmap-mutating branches ([fe079c4](https://github.com/OpenNHP/opennhp/commit/fe079c4d62165c1ec5c53ed73b4f08d0df15105d))
* **server:** strict epoch check on bitmap-mutating branches ([f3f50d4](https://github.com/OpenNHP/opennhp/commit/f3f50d4b6e5cd690876aed93e7d2f11e8927b83f))
* **server:** tighten NHP-DB identity and routing validation ([95f6426](https://github.com/OpenNHP/opennhp/commit/95f64264fb5b956bca1dd024c7db89e911f07bcb))
* **server:** validate DB IDs and clarify owner mismatch logs ([602329e](https://github.com/OpenNHP/opennhp/commit/602329ec50f145817c6906cc59c0600b847e80a0))
* **server:** validate DB IDs during registration ([1a218d2](https://github.com/OpenNHP/opennhp/commit/1a218d2f5e634462e46218b401fe5c2b85cdc727))
* **storage:** confine file reads and encode download filenames safely ([5afafdc](https://github.com/OpenNHP/opennhp/commit/5afafdc1db64eb0f4e95a778a548fe1967a79a24))
* **test:** widen the test sendTime gap so the epoch floor has slack to reject ([7533c92](https://github.com/OpenNHP/opennhp/commit/7533c92e86bc372e93ba41a4855fe956ad76ab8b))
* the history baseline must respect the publishing floor ([4db91c5](https://github.com/OpenNHP/opennhp/commit/4db91c58d366c8fdcee98b88f92275bae7cd063a))
* **utils:** bound downloads of peer-supplied policy and data URLs ([eb3cff3](https://github.com/OpenNHP/opennhp/commit/eb3cff3beb7521139914aa9b3d535d92993b6291))
* **utils:** bound downloads of peer-supplied policy and data URLs ([12852eb](https://github.com/OpenNHP/opennhp/commit/12852eb5cd0bcca294e9f26bafc7ddb99fa91638))
* **verifier:** harden csv path and cap decompressed evidence size ([021c73c](https://github.com/OpenNHP/opennhp/commit/021c73c8d019b4b30359d19f8f4333f1017b6784))
* **verifier:** make attestation scheme a server-side decision, not evidence-supplied ([b9a88d7](https://github.com/OpenNHP/opennhp/commit/b9a88d73af5270cf671d78472823ecdc9791625c))
* **verifier:** make attestation scheme a server-side decision, not evidence-supplied ([fd077ec](https://github.com/OpenNHP/opennhp/commit/fd077ec3b7e298b8af4e4e003772422d714baf80))
* **wasm:** clean failed policy downloads safely ([b5fab0e](https://github.com/OpenNHP/opennhp/commit/b5fab0e1c60a7b31a42d0dbd499d70b99066503f))
* **wasm:** retain safe runtime close semantics and clean agent downloads ([71b1b6c](https://github.com/OpenNHP/opennhp/commit/71b1b6c3b87e4b9603dc087962439d7a31d2eb05))
* **xdp-scan:** drain per-CPU scan maps with a flat value slice and gate all-ports SG on an attached XDP filter ([95203bb](https://github.com/OpenNHP/opennhp/commit/95203bb23079d84fd70368c6068bd5098f66b0f9))
* **xdp-scan:** drain scan maps with BatchLookupAndDelete to avoid double counting on LRU iterator restart ([620f908](https://github.com/OpenNHP/opennhp/commit/620f908f9931b3d5b4bc5f0c59e70d4beb7a0525))
* **xdplog-report:** call the detail-page column a region ([1056458](https://github.com/OpenNHP/opennhp/commit/10564580cc7c2f6f85e3deef96bd8ad0f5defa4b))
* **xdplog-report:** call the homepage hero figure regions ([4ab1110](https://github.com/OpenNHP/opennhp/commit/4ab1110f24d886358eb4787fb45749480c21c5af))
* **xdplog-report:** call the stats homepage figure regions ([c34dfd8](https://github.com/OpenNHP/opennhp/commit/c34dfd8ddf1b1bfa93d6b428dc17ba4b9529d7a3))
* **xdplog-report:** clamp bar width and justify gosec G203 suppression ([5f88407](https://github.com/OpenNHP/opennhp/commit/5f884077e80c947479af8967bde31a5a93c5ec52))
* **xdplog-report:** classify TCP_STEALTH_SCAN drops and update classifier docs ([802c562](https://github.com/OpenNHP/opennhp/commit/802c562776e2687930c1138fe0c071059865dda9))
* **xdplog-report:** floor the country total with the snapshot instead of adding it ([3c67add](https://github.com/OpenNHP/opennhp/commit/3c67add1298f36ccffe607f0059ac8f55f237616))
* **xdplog-report:** keep the published names when calling the figure regions ([e01ce61](https://github.com/OpenNHP/opennhp/commit/e01ce615c6a0ff8f5e514713c1efc1bc3e7ec891))
* **xdplog-report:** name the standard the region codes come from ([f30cc00](https://github.com/OpenNHP/opennhp/commit/f30cc00f01cdc407b08d55ce97baf765d0d7b88b))
* **xdplog-report:** publish the figure as regions everywhere ([6207845](https://github.com/OpenNHP/opennhp/commit/620784522a1d3754c2d6d6891a8c572b1aec8830))
* **xdplog-report:** publish the region figure under both names ([bc0720b](https://github.com/OpenNHP/opennhp/commit/bc0720b2cb378103b49d913acbc044242b274e86))
* **xdplog-report:** publish the source and country totals as a union ([b67df8e](https://github.com/OpenNHP/opennhp/commit/b67df8edb2a3b550b308d00fb73d2dff9e7e4169))
* **xdplog-report:** re-render published days for the region wording ([4ff26f6](https://github.com/OpenNHP/opennhp/commit/4ff26f6eafd96aa311cda083c791a844bb8c9a15))
* **xdplog-report:** read the history counts as ints ([99a93f4](https://github.com/OpenNHP/opennhp/commit/99a93f41f906129a2cf450ae164db984d8c5e8a7))
* **xdplog-report:** read the region figure under both hero ids ([a16f5d1](https://github.com/OpenNHP/opennhp/commit/a16f5d1eb94d81190e8159460e9c6eb68c4109b1))
* **xdplog-report:** rename the region figure's variable names ([8e82aa5](https://github.com/OpenNHP/opennhp/commit/8e82aa5ee70e9f031f505d73c90bebddc9c7aec8))
* **xdplog-report:** satisfy lint on err shadow and spelling ([b692580](https://github.com/OpenNHP/opennhp/commit/b692580e2fe3a104470e26c962d10f76342d443c))
* **xdplog-report:** satisfy lint on the stats site renderer ([93cc5a2](https://github.com/OpenNHP/opennhp/commit/93cc5a20b75e8cfd09be4205fadd6e372a43bcb0))
* **xdplog-report:** spell labeled the US way for misspell lint ([f3d1801](https://github.com/OpenNHP/opennhp/commit/f3d18014156cf0cbafdaff10c54a243ec1cad5b6))
* **xdplog-report:** stop adding the history snapshot's country count ([b1f54eb](https://github.com/OpenNHP/opennhp/commit/b1f54ebd84229794d881b0022cbc87df0b7134eb))
* **xdplog-report:** stop counting expired knocks as attacks ([4f602c4](https://github.com/OpenNHP/opennhp/commit/4f602c4f2a23528bac1d2012c15ac1d19dd8b3f4))
* **xdplog-report:** stop seeding the country total from the history snapshot ([5f6e080](https://github.com/OpenNHP/opennhp/commit/5f6e080ff9a99aaae7b30b6e3ebfa4b8fdf15faf))
* **xdpstats:** address 4 review findings on the stats collector ([e140d8d](https://github.com/OpenNHP/opennhp/commit/e140d8d163d9f72c5722f51896705b257ccc48db))
* **xdpstats:** keep the public index honest across prune and rebuild ([ad86762](https://github.com/OpenNHP/opennhp/commit/ad867629c00bf78f27452040d530195ea9ba76c6))
* **xdpstats:** make the stats collector and its deploy survive first run ([edc82df](https://github.com/OpenNHP/opennhp/commit/edc82df9f9bc57cf86793e94a69bdf9d2a14502f))
* **ztdo:** bound the parser by the input and drop its global state ([bf5fb85](https://github.com/OpenNHP/opennhp/commit/bf5fb858f721ef50a7e68c57e4169b8b547e2ce4))
* **ztdo:** bound the parser by the input and drop its global state ([1316018](https://github.com/OpenNHP/opennhp/commit/13160187d88b9e680c8434d4ce008bd7c64e6da4))
* **ztdo:** refuse files whose header says unsigned ([5b5359a](https://github.com/OpenNHP/opennhp/commit/5b5359aac47e70a7ff29a701a4fea828305206f8))
* **ztdo:** return the output close error, compare MACs in constant time ([84d4d58](https://github.com/OpenNHP/opennhp/commit/84d4d58594c62cd31e2f17f7e13e378453e5ef86))


### Miscellaneous Chores

* release 1.1.0 ([70ef202](https://github.com/OpenNHP/opennhp/commit/70ef2020d5359eb4ae1cda48776e52fe70e66db1))
* release 1.1.0 ([9712e03](https://github.com/OpenNHP/opennhp/commit/9712e03654226759d005fabd528d087ca794cb80))

## [1.0.2](https://github.com/OpenNHP/opennhp/compare/v1.0.1...v1.0.2) (2026-09-11)


### Bug Fixes

* **ac:** recover UDP handler panics ([4ef22b8](https://github.com/OpenNHP/opennhp/commit/4ef22b867c313de5beeb13251533155f528bfbe5))
* prevent connection sends from racing close ([6428e3a](https://github.com/OpenNHP/opennhp/commit/6428e3a2e17ea153207b5d7c66b2550fa0b8e1e9))
* **server:** enforce global UDP connection cap ([66a52e6](https://github.com/OpenNHP/opennhp/commit/66a52e68d37eba4b8835fc13220d48f366435bf7))


### Performance Improvements

* **core:** avoid packet hash result allocations ([ab1f7f7](https://github.com/OpenNHP/opennhp/commit/ab1f7f72da2dd3454d2f02a3f71c483688a3a8fb))
* **core:** avoid packet log string copies ([1f20950](https://github.com/OpenNHP/opennhp/commit/1f209508aeac386c80a5043db294786373ebf83b))
* **core:** reuse HMAC in multi-output KDF ([325d6e7](https://github.com/OpenNHP/opennhp/commit/325d6e7abe4d9baf9455c48357a1c97aae37a003))
* **core:** stop transaction timers on early exit ([5a555ce](https://github.com/OpenNHP/opennhp/commit/5a555ce9d286bed0d66c20624989ed75a5b2fa0f))
* **server:** cache UDP listen address string ([de7ff3b](https://github.com/OpenNHP/opennhp/commit/de7ff3bdd9540cac3b41bbf25dbf152a0e2107d8))

## 1.0.0 (2026-09-09)


### ⚠ BREAKING CHANGES

* **server,agent:** a server with this change rejects any agent that does not populate AgentKnockMsg.HeaderType. The agent half is included here; build and deploy agents from this change together with the server.
* **agent:** bind resources to clusters by name, drop ambiguous host fields
* **core,server:** stateless overload cookies for cluster verification
* **relay:** lift multi-instance restriction, pick by load balance scheme
* **core:** move recv-address stickiness from peer to ConnectionData

### Features

* **ac:** fan-out AOL/KPL to all server endpoints in a cluster ([77f1fa5](https://github.com/OpenNHP/opennhp/commit/77f1fa5a6628fcc9738866ce2a577027467d983d))
* **ac:** support multiple endpoints per nhp-server identity ([066bdf1](https://github.com/OpenNHP/opennhp/commit/066bdf11a22d73a4f0cce2e0f90f2457a7ca028f))
* agent registration with OTP/REG/RAK, SQLite keystore, SES SMTP ([7fc976e](https://github.com/OpenNHP/opennhp/commit/7fc976eb4caf9785188c9e0b6d610a42c43b8db7))
* **agent-register:** complete NHP agent registration flow via relay ([397812f](https://github.com/OpenNHP/opennhp/commit/397812f4d51ee74e229ddeeddee46a4bc8905c02))
* **agent:** add interactive CLI registration command (OTP → REG two-step flow) ([c5ec008](https://github.com/OpenNHP/opennhp/commit/c5ec0080253234f58414c945b38a9b1697a1e2cb))
* **agent:** bind resources to clusters by name, drop ambiguous host fields ([a947e1c](https://github.com/OpenNHP/opennhp/commit/a947e1c5c3deedcdd2a16c5d7b47550f19e98708))
* **agent:** match register CLI cipher-scheme labels to the reg page ([58fb601](https://github.com/OpenNHP/opennhp/commit/58fb60167d0d55938b9e736e25e8517c950a8b49))
* **agent:** multi-instance server clusters with sticky/non-sticky modes ([187d1b3](https://github.com/OpenNHP/opennhp/commit/187d1b3c638d507b3e3b0f5c3c179a6c2a1ca598))
* **agent:** show both derived public keys in register CLI regardless of scheme ([cd168aa](https://github.com/OpenNHP/opennhp/commit/cd168aa8bd7edccbd5fafe87e5c0b82f44dd6528))
* **core,server:** stateless overload cookies for cluster verification ([d46bda1](https://github.com/OpenNHP/opennhp/commit/d46bda15f66e3f1f945b4bb9b7f4cfc0b3fa54c9))
* **core:** move recv-address stickiness from peer to ConnectionData ([9e40d88](https://github.com/OpenNHP/opennhp/commit/9e40d8808b5abe56e82e14e4080b2af43ca94342))
* **demo:** add demo.nhp TLS proxy to AC nginx ([cc0647c](https://github.com/OpenNHP/opennhp/commit/cc0647c9ab689524291d1fa1e80e6d45f07dc060))
* **demo:** add demo.nhp TLS proxy to AC nginx ([738a996](https://github.com/OpenNHP/opennhp/commit/738a996f061c8df9ee1e9bc62b8fc9781e451d27))
* **demo:** add second independent nhp-server+nhp-ac cluster (cluster 2) ([8cc75f7](https://github.com/OpenNHP/opennhp/commit/8cc75f715f0a9dfa11646d5f1edd072e7d17221e))
* **demoapp:** add account deregistration (local delete + server TTL) ([a364539](https://github.com/OpenNHP/opennhp/commit/a3645392c2431563ca4d4366d9b887b5b02e9464))
* **demoapp:** add GitHub OAuth login flow ([6cdae66](https://github.com/OpenNHP/opennhp/commit/6cdae66155f58d8df2629cbc54371976f7614116))
* **demoapp:** add integrated NHP demo app + relay/server registration fixes ([76a60f2](https://github.com/OpenNHP/opennhp/commit/76a60f2852bcd4cfbc1961ed77f87d0e5938ce8c))
* **demoapp:** add Simplified Chinese (i18n) + green source button ([ce2a1fa](https://github.com/OpenNHP/opennhp/commit/ce2a1faa74e3ea58b91788d8c4f7e2180afeee41))
* **demoapp:** deploy integrated demo app to demo.opennhp.org ([181b2db](https://github.com/OpenNHP/opennhp/commit/181b2dbc541cead536912c663e38d45628425033))
* **demoapp:** deploy integrated demo app to demo.opennhp.org ([622a1f9](https://github.com/OpenNHP/opennhp/commit/622a1f9ed2bc24f13d5ea8cd28baef4189940037))
* **demoapp:** match agent.opennhp.org language-switcher dropdown ([86ec671](https://github.com/OpenNHP/opennhp/commit/86ec6716cff35a0325c92cdf506931efbb46dbb4))
* **demoapp:** move language switcher inside the centered container ([1ff4da3](https://github.com/OpenNHP/opennhp/commit/1ff4da31ddf664af058796fdb2744e806b4e42e3))
* **demoapp:** multi-server + per-scheme registration ([8726d1b](https://github.com/OpenNHP/opennhp/commit/8726d1b8249ff6b730c766308bdba11baa936d61))
* **demoapp:** NHP binding chooser + login architecture diagram ([e8c4cbc](https://github.com/OpenNHP/opennhp/commit/e8c4cbc790d2c47188993a5bea500405817e9a3e))
* **demoapp:** open protected resource in a new tab on knock ([6d8e9aa](https://github.com/OpenNHP/opennhp/commit/6d8e9aa91f69147037ea48edd5d6987aa57a72d5))
* **demoapp:** restructure login layout, add footer + source link ([ac141d9](https://github.com/OpenNHP/opennhp/commit/ac141d948d07f20fdf08cf4699e3c91647245707))
* **demoapp:** restructure login layout, add footer + source link ([9970bf1](https://github.com/OpenNHP/opennhp/commit/9970bf114bb49758d75ef82e469c9bb16269ea4b))
* **demoapp:** retitle to "OpenNHP Login Integration Demo App" ([4ba2e2d](https://github.com/OpenNHP/opennhp/commit/4ba2e2d5124893b0fc73efce7bf024894959dbbb))
* **demoapp:** retitle, add Simplified Chinese (i18n) + language switcher ([819e1b3](https://github.com/OpenNHP/opennhp/commit/819e1b31e8ad0f028fe1de41789d8bd6c5f1cd6d))
* **demoapp:** show cipher scheme + auth provider after login ([9c045b1](https://github.com/OpenNHP/opennhp/commit/9c045b12c6ddf240eabc4be76e7fd9fdd52775d2))
* **deploy:** support dual cipher schemes (Curve25519 + SM2) in demo ([fd34319](https://github.com/OpenNHP/opennhp/commit/fd34319a6ee8ee3ba28572b32aaeb31c17b9aee2))
* interactive agent registration CLI + dual-cipher (Curve25519 + SM2) demo support ([6acdb5d](https://github.com/OpenNHP/opennhp/commit/6acdb5d42481979e135ee5e29b593301e81907e8))
* **js-agent:** add CBOR token support for loading NHP-Agent parameters ([1fb9793](https://github.com/OpenNHP/opennhp/commit/1fb979382c69d2a289a4fa51b888e069da422cd9))
* **js-agent:** add CBOR token support for loading NHP-Agent parameters ([cc36a68](https://github.com/OpenNHP/opennhp/commit/cc36a684348b57bf348301bcf126f17d8a8c04e2))
* **js-agent:** email as primary ID + CBOR token + 24h key expiry hint ([155cd1a](https://github.com/OpenNHP/opennhp/commit/155cd1a31f152cf69787a59a392092a93d47c629))
* **plugin:** improve OTP verification email (code-in-subject, headers, injection-safe) ([4cc3f0b](https://github.com/OpenNHP/opennhp/commit/4cc3f0b67b77b89dc32fdfd18c5db25af35d2f30))
* **plugin:** include OTP code in email subject and add opennhp.org link ([c881e2b](https://github.com/OpenNHP/opennhp/commit/c881e2bccf5d833056bcf3b60e4c6c2f67e80ba3))
* **reg:** add NHP-OTP / NHP-REG protocol workflow diagram to reg page ([afee0f9](https://github.com/OpenNHP/opennhp/commit/afee0f9f40bbbbcd86a1f87595d94ee0f0d75353))
* **reg:** add page header "NHP-Agent Key Registration Workflow Demo" ([ed5c0aa](https://github.com/OpenNHP/opennhp/commit/ed5c0aa55611c9d5167b34b8aad0798243a0f23a))
* **registration:** add WebAuthn/FIDO2 hardware key support ([e114d55](https://github.com/OpenNHP/opennhp/commit/e114d55fba1aa5ec43dd8d2a4278d65600c6446b))
* **reg:** redesign registration page — 2-step flow, colorful protocol diagram, message spec ([2565d52](https://github.com/OpenNHP/opennhp/commit/2565d5208cfd5a94f015710b2219210c2f0a88cc))
* **reg:** replace message spec with tabbed API examples panel ([112ea9f](https://github.com/OpenNHP/opennhp/commit/112ea9f910e5ea06a341b3784918e7d0006e1aea))
* **reg:** replace message spec with tabbed API examples panel ([3e6345b](https://github.com/OpenNHP/opennhp/commit/3e6345b6614290821d9d54397c4fe16655c84b8e))
* **relay:** lift multi-instance restriction, pick by load balance scheme ([66c1730](https://github.com/OpenNHP/opennhp/commit/66c1730c159f5dcc093ebb01097cac5295b0d203))
* **relay:** support multiple nhp-server clusters via pubkey-derived id ([eef8b56](https://github.com/OpenNHP/opennhp/commit/eef8b56dedeb75e0302080b5a31c552df4d16f63))
* **server:** add AllowPrivateRelaySource flag for local-demo NAT ([fe50276](https://github.com/OpenNHP/opennhp/commit/fe50276c35d84d8f2ceb6d0e31c6daa456c6aff3))
* **server:** add ForceOverload debug flag to exercise the cookie path ([43d1b6a](https://github.com/OpenNHP/opennhp/commit/43d1b6a8d421718d45fb06838edcf5e3eadf7466))
* **server:** per-source-IP rate limit for RKN-under-overload cookie ECDH ([2a3ef64](https://github.com/OpenNHP/opennhp/commit/2a3ef642e4451eb9add39d756ff06e83b922f381))


### Bug Fixes

* **ac,core:** post-review cleanup — lock config.Servers, skip empty SrcIP, comment fixes ([3e56ffc](https://github.com/OpenNHP/opennhp/commit/3e56ffc7879e98565d7cdaa99bd3d89439ee2630))
* **ac:** fail-close on initial etcd peer-table load ([16b7180](https://github.com/OpenNHP/opennhp/commit/16b7180988759ff56503a76a62e40e8fab70d872))
* add OTP generation cooldown and reorder identity check before OTP ([f3d583b](https://github.com/OpenNHP/opennhp/commit/f3d583be481b96d9ecfdbb64609e8dfad9f81855))
* add per-userId and distinct-device OTP rate limits to prevent cooldown bypass ([f4ea94a](https://github.com/OpenNHP/opennhp/commit/f4ea94a624a7965daf2b2f6cb33e96c8b5830e49))
* address code review feedback for CBOR token modal ([c245470](https://github.com/OpenNHP/opennhp/commit/c245470358412b8650496aa58536d8ff4a916ade))
* address code review findings for agent registration ([310bcab](https://github.com/OpenNHP/opennhp/commit/310bcabd22e85872c86ae24ee751422e17d51398))
* address review — enforce OTP-key binding, wire WebAuthn verification, mask SMTP secret ([b5dd9d3](https://github.com/OpenNHP/opennhp/commit/b5dd9d3260672aba2a7e55b80297ea185234af92))
* address review — WebAuthn fail-closed, verifier hardening, handshake key binding ([0520613](https://github.com/OpenNHP/opennhp/commit/0520613ca062a2fc561a69af05d0530112936475))
* **agent,ac,relay:** make config-reload paths preserve cluster bindings and fail-close ([f545851](https://github.com/OpenNHP/opennhp/commit/f545851bf555ee4c72a7defd8b44c7f6894d0fc1))
* **agent,ac,server:** close nil-deref, sticky-pin wedge, and attestation bypass ([e9be6c7](https://github.com/OpenNHP/opennhp/commit/e9be6c7a90742303f4532107fbe640bcae5a0a90))
* **agent,ac:** repair SDK knock crash and AC endpoint-key collision ([c6f9c76](https://github.com/OpenNHP/opennhp/commit/c6f9c76921affc738ef7eb65d61aa9fd151890c8))
* **agent:** clear stale cookie on cluster swap; non-blocking SDK signals ([568cb53](https://github.com/OpenNHP/opennhp/commit/568cb53fb9227a0bb62bbcee8707fc07517327b9))
* **agent:** guard SDK request sends against post-Stop channel close ([af93143](https://github.com/OpenNHP/opennhp/commit/af9314327fc04b05597d0014af0034be740fb02c))
* **agent:** preserve extension response errors ([71a36b4](https://github.com/OpenNHP/opennhp/commit/71a36b4bdef62d68e6986236411fab6c9fa01d37))
* **agent:** preserve extension response errors ([bdaad29](https://github.com/OpenNHP/opennhp/commit/bdaad29a8f7a45d62dc984ec11d66e3b8f22414c))
* **agent:** prevent double-close and post-stop send panics in lifecycle ([8e983f1](https://github.com/OpenNHP/opennhp/commit/8e983f1d7be903c568d40349c987097a08c97243))
* **agent:** propagate specific cluster-lookup errors to SDK callers ([c318abd](https://github.com/OpenNHP/opennhp/commit/c318abd55b156ecbcc149525baea11fc57ac6b1f))
* **agent:** re-arm knock-stop Once per Start; guard ExitKnockRequest send ([bf3e5ef](https://github.com/OpenNHP/opennhp/commit/bf3e5efeb7e48880d6e39691685f529e406d738a))
* **agent:** scope missing-config tolerance to register; make run fail loudly ([ae05338](https://github.com/OpenNHP/opennhp/commit/ae05338caee146ada0208d1d84375fa9e20975d4))
* **agent:** send email in NHP-OTP UserData from register CLI ([d3eaf6b](https://github.com/OpenNHP/opennhp/commit/d3eaf6b2870b641b0e715b8e6da2f21892243622))
* **bootstrap-tls:** add verbose SAN diagnostic logging ([972258c](https://github.com/OpenNHP/opennhp/commit/972258c3ff0a5f29074e8c3e125e65fd3bd74a0a))
* **bootstrap-tls:** force certbot to use correct lineage when expanding SANs ([e351be3](https://github.com/OpenNHP/opennhp/commit/e351be3b9c5cff3842eb6c6fe46b3e75de2e2af2))
* **bootstrap-tls:** include all existing SANs when expanding cert with --expand ([4010c70](https://github.com/OpenNHP/opennhp/commit/4010c70263ce6ef0dfbffaf4ee7d72bacef5418d))
* bounds-check cborSkipValue and recover panics in message handlers ([94a5ff6](https://github.com/OpenNHP/opennhp/commit/94a5ff6736f4102ee357b1b56d93807589c8ec98))
* bump go-toml to v2.4.1 in plugin modules to match endpoints ([38459d9](https://github.com/OpenNHP/opennhp/commit/38459d999cabdf28c4b57c1f88dfdf420fd570ea))
* bump go-toml to v2.4.1 in plugin modules to match endpoints ([a3c3e8f](https://github.com/OpenNHP/opennhp/commit/a3c3e8f67e43b784c43c98b8cfab095493aa0c86))
* **ci:** add release-please manifest anchored at 1.0.0 ([b60abff](https://github.com/OpenNHP/opennhp/commit/b60abff19d22ba1738147d70be5c93dc0d5c2c39))
* **ci:** add release-please manifest anchored at 1.0.0 ([2f43208](https://github.com/OpenNHP/opennhp/commit/2f43208c5955ed2df8fb120a8a61f75e4b1aea3d))
* **ci:** allow fork contributors to trigger claude-pr-review ([133d527](https://github.com/OpenNHP/opennhp/commit/133d5272bb92c4446969378a142decbaef24af43))
* **ci:** fix claude-pr-review for fork PRs with gh token scrub bypass ([0705438](https://github.com/OpenNHP/opennhp/commit/07054388904d6b56c89d76c667db8d8405087080))
* **ci:** mask demoapp master keys at source; drop key summary prefix echo ([d849645](https://github.com/OpenNHP/opennhp/commit/d8496455b5bca07792f7ddbf5bd65a810c8b3cfc))
* **ci:** move CLAUDE_CODE_SUBPROCESS_ENV_SCRUB override to job level ([71a67a2](https://github.com/OpenNHP/opennhp/commit/71a67a288fe8d391a1ff898c31de446578a988a9))
* **ci:** serialize deploy-demoapp after deploy-jsagent to avoid certbot lock race ([16072f6](https://github.com/OpenNHP/opennhp/commit/16072f60c8535a76a0b6866dcd46f4d663ac92ef))
* **ci:** stop demoapp before binary scp to avoid ETXTBSY on redeploy ([a4b3172](https://github.com/OpenNHP/opennhp/commit/a4b317275e29f58532fa593eb26c111969d1c5ca))
* **core,server:** post-second-review correctness + comment hardening ([751529b](https://github.com/OpenNHP/opennhp/commit/751529bd4aaa320b8922360698cefee928720d45))
* **core:** copy cookie key out of StatelessCookieParams under the lock ([a4f7322](https://github.com/OpenNHP/opennhp/commit/a4f73223c3da93039bbd79a98dcc98dbed828c2a))
* **core:** isolate asynchronous packet ownership ([c27ac84](https://github.com/OpenNHP/opennhp/commit/c27ac842a3477c80d108c5bd148c70dc987b675c))
* **core:** isolate asynchronous packet ownership ([cda5f54](https://github.com/OpenNHP/opennhp/commit/cda5f54fff1d5c97002cbb154318a6401e63116b))
* **core:** key cookies on real client addr, not relay addr ([c828f75](https://github.com/OpenNHP/opennhp/commit/c828f75869192d98466e4fb7c6682996f2323209))
* **core:** remove cgo dependency from errors ([a7aa3e6](https://github.com/OpenNHP/opennhp/commit/a7aa3e63cbec97cefa3f0489ba48fa30ff2efffb))
* **core:** remove cgo dependency from errors ([6558da6](https://github.com/OpenNHP/opennhp/commit/6558da644bfe391ab9ac88c6375e15827c4b6f6d))
* correct SAN extraction in bootstrap-tls.sh ([635774f](https://github.com/OpenNHP/opennhp/commit/635774fc4a50daeddbaa04da87791388b3d2571b))
* default require_email_match to true in demo plugin ([4d083af](https://github.com/OpenNHP/opennhp/commit/4d083af885b64a590e87fed6de0fd18ad4ab2f66))
* **demo:** address code review feedback for demo.nhp TLS ([c2f23ac](https://github.com/OpenNHP/opennhp/commit/c2f23acde90f8d4be9b0b1778a410c6463cc6e66))
* **demo:** address follow-up PR review issues for demo.nhp TLS ([3a779a4](https://github.com/OpenNHP/opennhp/commit/3a779a42b33030b6e976fff5c4c8131574010556))
* **demo:** address follow-up PR review issues in demo.nhp renewal workflow ([6be6d4d](https://github.com/OpenNHP/opennhp/commit/6be6d4df38757c8a616b578c5803656cfb7e5c3e))
* **demo:** address follow-up review issues in TLS automation ([ae4b87f](https://github.com/OpenNHP/opennhp/commit/ae4b87f70782d02aebe855e035b7e7830febae51))
* **demo:** address PR review issues for demo.nhp TLS proxy ([d3cc4b5](https://github.com/OpenNHP/opennhp/commit/d3cc4b518e1bb355334927bb42f1c7d17c88999e))
* **demo:** address PR review issues for demo.nhp TLS proxy ([b599278](https://github.com/OpenNHP/opennhp/commit/b5992780cdf73dbcd88ea6892662a64cb44bc33b))
* **demo:** address PR review issues for optional demo.nhp TLS deployment ([5747bee](https://github.com/OpenNHP/opennhp/commit/5747bee0dfc914def84ea1b0f1b74c71a5ce35da))
* **demo:** address review follow-ups for demo.nhp TLS ([c8f6dbc](https://github.com/OpenNHP/opennhp/commit/c8f6dbc9a1432d99050b0159777c1708e59b774d))
* **demoapp:** adopt relay scheme when configured public key is still a placeholder ([22aad4b](https://github.com/OpenNHP/opennhp/commit/22aad4b0451ac3454011243eef7fecaed40a5853))
* **demoapp:** allow IdP sign-in when email is held by a password squat ([4c9c18a](https://github.com/OpenNHP/opennhp/commit/4c9c18ad9d76ce53cbc42c8a621091c4585c1653))
* **demoapp:** block pre-hijack email merge, enforce OIDC email_verified, reject unknown server, add CI/tests + .dockerignore ([f8e85f7](https://github.com/OpenNHP/opennhp/commit/f8e85f7990282a8a2fb751a42cb7abfd5b7911fb))
* **demoapp:** bound rate-limiter map; O(1) per request ([1cc7e81](https://github.com/OpenNHP/opennhp/commit/1cc7e81501e30b9128389b8804092b2bf1d60365))
* **demoapp:** create external-IdP users pending so they complete NHP_REG ([ed6fe45](https://github.com/OpenNHP/opennhp/commit/ed6fe450a58c99aa93fda0fe5caa5d248294ab46))
* **demoapp:** detect legacy email UNIQUE via pragmas + cascade-safe rebuild ([0786c93](https://github.com/OpenNHP/opennhp/commit/0786c93d4c06da70e178acf63ad18c0d6901e14c))
* **demoapp:** drop unused cleartext session-key writes ([ae25912](https://github.com/OpenNHP/opennhp/commit/ae259122b7224725fb368ad0992cb5bdc9ca7751))
* **demoapp:** explicit columns for users SELECT/INSERT ([32cc7bf](https://github.com/OpenNHP/opennhp/commit/32cc7bf00cff0943c4cadcf93ad329f5147fdd90))
* **demoapp:** harden public endpoint layer (SPA MIME + /register/confirm limiter) ([b75c698](https://github.com/OpenNHP/opennhp/commit/b75c6980ed3d8e20d3e6c6fa1df915353a4e253b))
* **demoapp:** keep OAuth secret out of artifact, honor deploy_binaries, Makefile decoupling, subject namespacing, rate limiting ([e9968e8](https://github.com/OpenNHP/opennhp/commit/e9968e85bbfbeaede17a16851b512678c8285070))
* **demoapp:** make X-Real-IP trust explicit via TrustProxyHeaders ([7fd365a](https://github.com/OpenNHP/opennhp/commit/7fd365ad01a7b535a46c55ca6f8bf63bba9ba1eb))
* **demoapp:** persist autogen sidecar before validation errors ([06feb90](https://github.com/OpenNHP/opennhp/commit/06feb906aecd9a4617649621f35b2f92867d8da5))
* **demoapp:** pin pragma + tx to one *sql.Conn in dropEmailUnique ([558ccdf](https://github.com/OpenNHP/opennhp/commit/558ccdfccfe8b251914a68d31906f713710e91bc))
* **demoapp:** reap expired pending users + only 409 on status=active ([9edb7cf](https://github.com/OpenNHP/opennhp/commit/9edb7cfbcf85fd4632e2756c1cb15dd84f030e52))
* **demoapp:** relay probe ctx, deterministic email lookup, password 72-byte cap, register/retry ([ba25a87](https://github.com/OpenNHP/opennhp/commit/ba25a87bd9b1174c68635885bd5d2f3a98b09a9e))
* **demoapp:** remove dead /api/register/retry that returned private key on token alone ([2aa36f5](https://github.com/OpenNHP/opennhp/commit/2aa36f5cefaddcfbd546730d9f1efbeef78b6659))
* **demoapp:** security review fixes — jose vuln, IdP username lockout, case-insensitive uniqueness, loopback bind, SPA type-check ([f43ffeb](https://github.com/OpenNHP/opennhp/commit/f43ffeb75fc215d3cd9eb05fb1a8ff940207b8a6))
* **demoapp:** serve SPA files from disk in non-webdist builds ([e265435](https://github.com/OpenNHP/opennhp/commit/e265435c9e803e527caf6a52afd4570e482a79a0))
* **demoapp:** serveSPA 404 on directories; run ratelimit GC on every Allow ([55ea6f6](https://github.com/OpenNHP/opennhp/commit/55ea6f6208a84037fed1a268c58bdc95328412e7))
* **demoapp:** session cookie Secure flag, OIDC panic, rebind guard, state invalidation, GH_OAUTH TOML hygiene ([bc425e2](https://github.com/OpenNHP/opennhp/commit/bc425e21ccc3d5aef9fd8e60ec0a6b18c88e0098))
* **demoapp:** stop service before binary upload to avoid ETXTBSY ([c5ce9b8](https://github.com/OpenNHP/opennhp/commit/c5ce9b8e08e46cf0d205aac2880319ada199d1e0))
* **demoapp:** tighten secret handling, non-root container, rate limiter GC, OAuth merge ([ace43df](https://github.com/OpenNHP/opennhp/commit/ace43df63ab680eb3202c78af5484e2ff6e59a01))
* **demoapp:** use /usr/sbin/nologin shell for demoapp system user ([f239d10](https://github.com/OpenNHP/opennhp/commit/f239d10bc89b23b8cb93562094fbbd3aa96224e0))
* **demo:** convert install-demo-nhp-cert.sh to LF line endings ([14d1013](https://github.com/OpenNHP/opennhp/commit/14d101352185b4aea630878114873c29fcacc02d))
* **demo:** correct step ordering, full cert chain, and add -target comment ([f85ddd8](https://github.com/OpenNHP/opennhp/commit/f85ddd88d26c66133bbae8377e299c298273e1f6))
* **demo:** create logs (plural) dir before starting nhp daemons ([742530e](https://github.com/OpenNHP/opennhp/commit/742530e071c20d23a07ff51b52dd2621f0a312ba))
* **demo:** force fresh connection + no-store on acdemo vhosts ([1516585](https://github.com/OpenNHP/opennhp/commit/1516585879f4404bba7e6c440e4da57c8fabbac8))
* **demo:** grant nhp-acd CAP_NET_RAW and CAP_DAC_OVERRIDE ([3230f57](https://github.com/OpenNHP/opennhp/commit/3230f5791014d21bfb0c661fc388b0ee9edf62b7))
* **demo:** null-guard scanPorts labels in acdemo changeLanguage ([f7a5316](https://github.com/OpenNHP/opennhp/commit/f7a53168d2b3a110cd7b14c8cfef2a0a240b3081))
* **demo:** per-stack resource.toml overrides so shared default stays :443 ([1c08665](https://github.com/OpenNHP/opennhp/commit/1c086651ac44a6707955472f19ef5483f6eb6095))
* **demo:** scan cluster-2 server2/ac2 SSH host keys in infra apply ([b686494](https://github.com/OpenNHP/opennhp/commit/b6864942701f2b1b884ea1c50edbea2f94e602b1))
* **demo:** use relative paths in multicluster knock-test scripts ([29f93f2](https://github.com/OpenNHP/opennhp/commit/29f93f2e2f7d8eb8783d45a700d8e971c34fc6a9))
* **deploy:** add envsubst for SMTP placeholders in server2 plugin config ([535e43e](https://github.com/OpenNHP/opennhp/commit/535e43ef330f12dd0c9e2cdf7b5fe5010de27d0c))
* **deploy:** align server2 AC_PRIVATE_IP with server1 pattern ([94fde22](https://github.com/OpenNHP/opennhp/commit/94fde2246d21dbffa08a0142084126f0cdcfdde4))
* **deploy:** fix SMTP config not rendered on server2 and add missing DB migration ([d8c0823](https://github.com/OpenNHP/opennhp/commit/d8c0823aea56b55d5fc38ba261c85db613002894))
* **deploy:** register SM2 public keys for js-agent in server agent.toml ([7950650](https://github.com/OpenNHP/opennhp/commit/795065026bece3ff00ae418f48865cc7df552c48))
* **deploy:** rewrite ac/server.toml template to new [[Servers.Instances]] schema ([2f4f680](https://github.com/OpenNHP/opennhp/commit/2f4f680b1611a2a4b0f67ee21627b54a8c0177f1))
* **deploy:** rewrite import map path in reg.html for production deployment ([b1c71d9](https://github.com/OpenNHP/opennhp/commit/b1c71d995828f5c3c0b0103ac6e055b52788ede5))
* **deps:** bump vite to ^8.0.16 in docs (Dependabot [#108](https://github.com/OpenNHP/opennhp/issues/108)) ([b8a898b](https://github.com/OpenNHP/opennhp/commit/b8a898b52e69578483ad2972106c134bcf689936))
* **deps:** bump vite to ^8.0.16 in docs to fix CVE server.fs.deny bypass ([5764feb](https://github.com/OpenNHP/opennhp/commit/5764feb1ddd617941c39f6405bb93eb38ffc7ba3))
* **deps:** fix basic-ftp and ws vulnerabilities in docs ([e5542bd](https://github.com/OpenNHP/opennhp/commit/e5542bdf3bf2279664689ec077c1014dc8bc2ffa))
* **docker:** root entrypoint chowns bind mounts then drops to demoapp ([d5f990a](https://github.com/OpenNHP/opennhp/commit/d5f990af215fe198615fbd8ff56c15e938aef795))
* **endpoints/ac:** fail-close expandServerPeers when an entry's Endpoints all fail to parse ([488cc87](https://github.com/OpenNHP/opennhp/commit/488cc874c717942ef81876d9838a30ad17a2fc4e))
* **endpoints/server:** keep s.config.CookieSigningKeyBase64 in sync with the running device key on reload ([71124c7](https://github.com/OpenNHP/opennhp/commit/71124c75b84ed15320ae26c77fd95bf61c2ed957))
* gofmt formatting in nhpmsg.go ([01b9b38](https://github.com/OpenNHP/opennhp/commit/01b9b3815db3effdb669b3f3d3cb016819795506))
* guard register config overwrite; derive SM2 pubkey instead of rotating ([0f6ad4b](https://github.com/OpenNHP/opennhp/commit/0f6ad4b4cdaffff381c7876e01be4ff2d807af90))
* initialize EXPAND_FLAG before use in bootstrap-tls.sh ([e9c17d5](https://github.com/OpenNHP/opennhp/commit/e9c17d5e740d48b316ad7c3914c5336eca9b23fd))
* **js-agent:** address code review feedback for CBOR token modal ([08598cc](https://github.com/OpenNHP/opennhp/commit/08598cc5b5915ba97137854003c44dcc225145ae))
* **js-agent:** authenticate knock HeaderType (mirror wire type in body) ([d10afec](https://github.com/OpenNHP/opennhp/commit/d10afec2612e68e2afaea9916b058ed65adb4022))
* **js-agent:** map protected-host picker to cluster by explicit index ([322fa9d](https://github.com/OpenNHP/opennhp/commit/322fa9d1f2056d2dbbcbc3e5c933bf46537cba93))
* **js-agent:** navigate reg Knock button to agent vhost via URL fragment ([981c6f5](https://github.com/OpenNHP/opennhp/commit/981c6f51840d30e3bcd3166b83124958824f6efb))
* **js-agent:** remove hardcoded relay URL default from reg.html ([ca6b540](https://github.com/OpenNHP/opennhp/commit/ca6b540998e5cbdf73b2693c63f7148208a5cc49))
* **js-agent:** use Curve25519 fingerprint for relay routing in GMSM mode ([7fb23cb](https://github.com/OpenNHP/opennhp/commit/7fb23cb2cc081c48377f0b40b4ef8c16a65e4d78))
* **js-agent:** use RAK packet in registerPublicKey expiresAt tests ([4620032](https://github.com/OpenNHP/opennhp/commit/46200325bec5375c513a36b96b1a3d25778291ca))
* **keystore:** add incremental migration for otp_records.pub_key column ([f15ec9a](https://github.com/OpenNHP/opennhp/commit/f15ec9a29f6a8b17cfa0b0b396c4b585eacf2e02))
* **lint:** correct British-spelling misspells flagged by golangci-lint 2.7.2 ([c2e12d7](https://github.com/OpenNHP/opennhp/commit/c2e12d7b6b9446b6e5833011eb53b2bc4713f6e2))
* **lint:** satisfy golangci-lint 2.7.2 (gosec G404, misspell) ([cd2bb33](https://github.com/OpenNHP/opennhp/commit/cd2bb3333eb111333ee80d88a89583be2975c7e2))
* **lint:** use US spelling in comments flagged by misspell (analog, penalized) ([33cb8cf](https://github.com/OpenNHP/opennhp/commit/33cb8cf576d4bcb67c8e19a6d75ed8ee4e4009ab))
* **nginx:** serve /nhp-js/ bundle from parent dir on reg vhost ([6511851](https://github.com/OpenNHP/opennhp/commit/6511851fadc253ac87c63da6fb89a9ebad043baa))
* **nginx:** use try_files instead of alias to serve config.json on reg vhost ([4360699](https://github.com/OpenNHP/opennhp/commit/4360699107dd8aee73df9db14a501e9f0847714c))
* **nhp/core:** route sendCookie through PrevParserData so the wire counter matches the agent KNK ([a4388e9](https://github.com/OpenNHP/opennhp/commit/a4388e9b4d1419f7853d0c4bf7f3d9f3a131afc3))
* nil config dereference in relay routing test helper ([57ff354](https://github.com/OpenNHP/opennhp/commit/57ff354a272caa7ba881d7ef6ebde8823ae324a2))
* **noise:** never carry zeroed intermediate chain key between packets ([e7886f8](https://github.com/OpenNHP/opennhp/commit/e7886f8ec675f7a06d3151c8da24900cdf5ced9f))
* OTP rate-limit info leak and sweep retention=0 regression ([d580d9b](https://github.com/OpenNHP/opennhp/commit/d580d9b653d48e864247c577890725c5d391b0af))
* pass --expand to certbot when cert already exists ([a5fad5f](https://github.com/OpenNHP/opennhp/commit/a5fad5f18b585b5ea46de6e559301ea3c3b714c0))
* prevent DOM-based XSS in js-agent demo pages via innerHTML ([6f8e450](https://github.com/OpenNHP/opennhp/commit/6f8e4509b4dc005215263c561792439feca401bd))
* re-issue cert when EXTRA_DOMAINS missing from existing SAN ([fb1c4d6](https://github.com/OpenNHP/opennhp/commit/fb1c4d6cc9001bf80ab5054b08c639e95ec62081))
* **relay:** bound concurrent forwards per instance to cap pendingRequests ([48dd472](https://github.com/OpenNHP/opennhp/commit/48dd472b6ddceaa69a6a704b6df12b51afcac110))
* **relay:** scope instance-address dedupe to (pubkey, addr) ([1230386](https://github.com/OpenNHP/opennhp/commit/1230386fe643c72def19df9c1b65cb12117d7201))
* remove IAM user from ses.tf, use manually-provisioned SMTP creds ([cf39b4e](https://github.com/OpenNHP/opennhp/commit/cf39b4e3b37a0190c55a581c1fc296eb34448c0a))
* remove WebAuthn and restore OTP/REG flow ([5200e1a](https://github.com/OpenNHP/opennhp/commit/5200e1a3b8cbf2bb59195df06d255a1e70239f65))
* remove WebAuthn UI from reg.html ([4ce46f4](https://github.com/OpenNHP/opennhp/commit/4ce46f4d6d926132befecffb2e1b2e598541cf1c))
* repoint recv channel + restart routine on ReinitWithKey; flag plugin API break ([ba864ec](https://github.com/OpenNHP/opennhp/commit/ba864ec3ce490baa5885582bea37170cc6cda01f))
* resolve TTL test flake from Unix-second truncation race ([495c838](https://github.com/OpenNHP/opennhp/commit/495c8387a8b4552f43f0b37044cbccc6e5ba0f3c))
* **server,agent:** authenticate knock HeaderType (reject on-path header flips) ([cfa0871](https://github.com/OpenNHP/opennhp/commit/cfa08718c36e1549ac92ecb485ad5706652c4154))
* **server,agent:** authenticate knock HeaderType to block on-path header flips ([306a73f](https://github.com/OpenNHP/opennhp/commit/306a73f0ab14c9a6111ae988d1402acac33abb2c))
* **server:** bind stateless cookie to agent static pubkey ([8bb8244](https://github.com/OpenNHP/opennhp/commit/8bb824457fdeb7308a092f0a12ab1b0d6d6d5151))
* **server:** close races and unbounded growth on hot config + handler paths ([bc499d7](https://github.com/OpenNHP/opennhp/commit/bc499d7cfcdc5e8d934445c198cd8ab2c3699af9))
* **server:** identity-check map entry on conn teardown to match counter accounting ([5c23ba2](https://github.com/OpenNHP/opennhp/commit/5c23ba27de49f91e9365830ba694a0b0b6c9c57c))
* **server:** IPv6-safe relay conn key, prevent counter leak ([e89e566](https://github.com/OpenNHP/opennhp/commit/e89e566445415da1e49b02adb20c37007ff9ace5))
* **server:** make relay stale-replace and teardown counter-safe ([db4d376](https://github.com/OpenNHP/opennhp/commit/db4d376896bdcbada913cf04887fb36510037038))
* **server:** model HRF fresh-insert branch in stale-replace race tests ([1ba54e4](https://github.com/OpenNHP/opennhp/commit/1ba54e47c6836bbea4f93dc1704653efe8c10796))
* **server:** preserve random cookie key on window-only reload (single-instance) ([c0f68fd](https://github.com/OpenNHP/opennhp/commit/c0f68fd280ebb71da362ae10be8e6841c080d63b))
* **server:** raise guard-disabling flags to Critical and warn on demo-key hot-reload ([4e27e51](https://github.com/OpenNHP/opennhp/commit/4e27e5186d51404f2e323e22ce344093667742c1))
* **server:** reclaim per-relay slot on global-cap reject after stale-replace ([f5ef3fe](https://github.com/OpenNHP/opennhp/commit/f5ef3febc674baad21ae7601ca8341a566d17b1b))
* **server:** surface ForceOverload reload changes instead of silently dropping ([4a7eb89](https://github.com/OpenNHP/opennhp/commit/4a7eb89987596c6712843f3ad6d22b8ba66e8e6b))
* **server:** warn loudly when CookieSigningKeyBase64 matches the shipped demo value ([93553b4](https://github.com/OpenNHP/opennhp/commit/93553b4b3674816b465006ccf560dd179f391d85))
* smtp_port TOML validity and relay StickyInstance default ([871fc56](https://github.com/OpenNHP/opennhp/commit/871fc566d09472e39df216ed4b49c0a703bcf607))
* **terraform:** mark demo_nhp_cert output as sensitive ([e903f92](https://github.com/OpenNHP/opennhp/commit/e903f92ca05264621342547cdd71c126d4cde020))
* **terraform:** mark demo_nhp_cert output as sensitive ([3e4a817](https://github.com/OpenNHP/opennhp/commit/3e4a817269c445e9f92e2e1a216330c1aabf593b))
* **terraform:** mark derived-from-sensitive outputs as nonsensitive ([73dbc24](https://github.com/OpenNHP/opennhp/commit/73dbc24445f69484edd5b347a22cdd596c652564))
* **terraform:** mark derived-from-sensitive outputs as nonsensitive ([9501ba2](https://github.com/OpenNHP/opennhp/commit/9501ba234b182ba5f945c29b0b8bd33aaa894a91))
* use --force-renewal instead of --keep-until-expiring with --expand ([29911b0](https://github.com/OpenNHP/opennhp/commit/29911b096dd831e55868c3cb71389de1a9ee7a6d))
* use correct aws_ses_domain_identity attributes for provider v5 ([c6c3650](https://github.com/OpenNHP/opennhp/commit/c6c3650cabebd2a69410d8a2f9a2a5535479a989))


### Performance Improvements

* **server:** make rknRateLimiter eviction O(1) via random sampling ([f17fc19](https://github.com/OpenNHP/opennhp/commit/f17fc19ace024da4f5e42b64f70aabb90a2ff6ea))


### Reverts

* **relay:** drop the multi-instance rejection introduced by f545851 ([2b5b41f](https://github.com/OpenNHP/opennhp/commit/2b5b41fde35db63ea8c74f85074e6906eb293d6e))

## 1.0.0 (2026-09-09)


### ⚠ BREAKING CHANGES

* **server,agent:** a server with this change rejects any agent that does not populate AgentKnockMsg.HeaderType. The agent half is included here; build and deploy agents from this change together with the server.
* **agent:** bind resources to clusters by name, drop ambiguous host fields
* **core,server:** stateless overload cookies for cluster verification
* **relay:** lift multi-instance restriction, pick by load balance scheme
* **core:** move recv-address stickiness from peer to ConnectionData
* **relay:** remove legacy POST /relay; tighten routing contract

### Features

* **ac:** fan-out AOL/KPL to all server endpoints in a cluster ([77f1fa5](https://github.com/OpenNHP/opennhp/commit/77f1fa5a6628fcc9738866ce2a577027467d983d))
* **ac:** support multiple endpoints per nhp-server identity ([066bdf1](https://github.com/OpenNHP/opennhp/commit/066bdf11a22d73a4f0cce2e0f90f2457a7ca028f))
* agent registration with OTP/REG/RAK, SQLite keystore, SES SMTP ([7fc976e](https://github.com/OpenNHP/opennhp/commit/7fc976eb4caf9785188c9e0b6d610a42c43b8db7))
* **agent-register:** complete NHP agent registration flow via relay ([397812f](https://github.com/OpenNHP/opennhp/commit/397812f4d51ee74e229ddeeddee46a4bc8905c02))
* **agent:** add interactive CLI registration command (OTP → REG two-step flow) ([c5ec008](https://github.com/OpenNHP/opennhp/commit/c5ec0080253234f58414c945b38a9b1697a1e2cb))
* **agent:** bind resources to clusters by name, drop ambiguous host fields ([a947e1c](https://github.com/OpenNHP/opennhp/commit/a947e1c5c3deedcdd2a16c5d7b47550f19e98708))
* **agent:** match register CLI cipher-scheme labels to the reg page ([58fb601](https://github.com/OpenNHP/opennhp/commit/58fb60167d0d55938b9e736e25e8517c950a8b49))
* **agent:** multi-instance server clusters with sticky/non-sticky modes ([187d1b3](https://github.com/OpenNHP/opennhp/commit/187d1b3c638d507b3e3b0f5c3c179a6c2a1ca598))
* **agent:** show both derived public keys in register CLI regardless of scheme ([cd168aa](https://github.com/OpenNHP/opennhp/commit/cd168aa8bd7edccbd5fafe87e5c0b82f44dd6528))
* **core,server:** stateless overload cookies for cluster verification ([d46bda1](https://github.com/OpenNHP/opennhp/commit/d46bda15f66e3f1f945b4bb9b7f4cfc0b3fa54c9))
* **core:** move recv-address stickiness from peer to ConnectionData ([9e40d88](https://github.com/OpenNHP/opennhp/commit/9e40d8808b5abe56e82e14e4080b2af43ca94342))
* **demo:** add demo.nhp TLS proxy to AC nginx ([cc0647c](https://github.com/OpenNHP/opennhp/commit/cc0647c9ab689524291d1fa1e80e6d45f07dc060))
* **demo:** add demo.nhp TLS proxy to AC nginx ([738a996](https://github.com/OpenNHP/opennhp/commit/738a996f061c8df9ee1e9bc62b8fc9781e451d27))
* **demo:** add second independent nhp-server+nhp-ac cluster (cluster 2) ([8cc75f7](https://github.com/OpenNHP/opennhp/commit/8cc75f715f0a9dfa11646d5f1edd072e7d17221e))
* **demoapp:** add account deregistration (local delete + server TTL) ([a364539](https://github.com/OpenNHP/opennhp/commit/a3645392c2431563ca4d4366d9b887b5b02e9464))
* **demoapp:** add GitHub OAuth login flow ([6cdae66](https://github.com/OpenNHP/opennhp/commit/6cdae66155f58d8df2629cbc54371976f7614116))
* **demoapp:** add integrated NHP demo app + relay/server registration fixes ([76a60f2](https://github.com/OpenNHP/opennhp/commit/76a60f2852bcd4cfbc1961ed77f87d0e5938ce8c))
* **demoapp:** add Simplified Chinese (i18n) + green source button ([ce2a1fa](https://github.com/OpenNHP/opennhp/commit/ce2a1faa74e3ea58b91788d8c4f7e2180afeee41))
* **demoapp:** deploy integrated demo app to demo.opennhp.org ([181b2db](https://github.com/OpenNHP/opennhp/commit/181b2dbc541cead536912c663e38d45628425033))
* **demoapp:** deploy integrated demo app to demo.opennhp.org ([622a1f9](https://github.com/OpenNHP/opennhp/commit/622a1f9ed2bc24f13d5ea8cd28baef4189940037))
* **demoapp:** match agent.opennhp.org language-switcher dropdown ([86ec671](https://github.com/OpenNHP/opennhp/commit/86ec6716cff35a0325c92cdf506931efbb46dbb4))
* **demoapp:** move language switcher inside the centered container ([1ff4da3](https://github.com/OpenNHP/opennhp/commit/1ff4da31ddf664af058796fdb2744e806b4e42e3))
* **demoapp:** multi-server + per-scheme registration ([8726d1b](https://github.com/OpenNHP/opennhp/commit/8726d1b8249ff6b730c766308bdba11baa936d61))
* **demoapp:** NHP binding chooser + login architecture diagram ([e8c4cbc](https://github.com/OpenNHP/opennhp/commit/e8c4cbc790d2c47188993a5bea500405817e9a3e))
* **demoapp:** open protected resource in a new tab on knock ([6d8e9aa](https://github.com/OpenNHP/opennhp/commit/6d8e9aa91f69147037ea48edd5d6987aa57a72d5))
* **demoapp:** restructure login layout, add footer + source link ([ac141d9](https://github.com/OpenNHP/opennhp/commit/ac141d948d07f20fdf08cf4699e3c91647245707))
* **demoapp:** restructure login layout, add footer + source link ([9970bf1](https://github.com/OpenNHP/opennhp/commit/9970bf114bb49758d75ef82e469c9bb16269ea4b))
* **demoapp:** retitle to "OpenNHP Login Integration Demo App" ([4ba2e2d](https://github.com/OpenNHP/opennhp/commit/4ba2e2d5124893b0fc73efce7bf024894959dbbb))
* **demoapp:** retitle, add Simplified Chinese (i18n) + language switcher ([819e1b3](https://github.com/OpenNHP/opennhp/commit/819e1b31e8ad0f028fe1de41789d8bd6c5f1cd6d))
* **demoapp:** show cipher scheme + auth provider after login ([9c045b1](https://github.com/OpenNHP/opennhp/commit/9c045b12c6ddf240eabc4be76e7fd9fdd52775d2))
* **deploy:** support dual cipher schemes (Curve25519 + SM2) in demo ([fd34319](https://github.com/OpenNHP/opennhp/commit/fd34319a6ee8ee3ba28572b32aaeb31c17b9aee2))
* interactive agent registration CLI + dual-cipher (Curve25519 + SM2) demo support ([6acdb5d](https://github.com/OpenNHP/opennhp/commit/6acdb5d42481979e135ee5e29b593301e81907e8))
* **js-agent:** add CBOR token support for loading NHP-Agent parameters ([1fb9793](https://github.com/OpenNHP/opennhp/commit/1fb979382c69d2a289a4fa51b888e069da422cd9))
* **js-agent:** add CBOR token support for loading NHP-Agent parameters ([cc36a68](https://github.com/OpenNHP/opennhp/commit/cc36a684348b57bf348301bcf126f17d8a8c04e2))
* **js-agent:** email as primary ID + CBOR token + 24h key expiry hint ([155cd1a](https://github.com/OpenNHP/opennhp/commit/155cd1a31f152cf69787a59a392092a93d47c629))
* **plugin:** improve OTP verification email (code-in-subject, headers, injection-safe) ([4cc3f0b](https://github.com/OpenNHP/opennhp/commit/4cc3f0b67b77b89dc32fdfd18c5db25af35d2f30))
* **plugin:** include OTP code in email subject and add opennhp.org link ([c881e2b](https://github.com/OpenNHP/opennhp/commit/c881e2bccf5d833056bcf3b60e4c6c2f67e80ba3))
* **reg:** add NHP-OTP / NHP-REG protocol workflow diagram to reg page ([afee0f9](https://github.com/OpenNHP/opennhp/commit/afee0f9f40bbbbcd86a1f87595d94ee0f0d75353))
* **reg:** add page header "NHP-Agent Key Registration Workflow Demo" ([ed5c0aa](https://github.com/OpenNHP/opennhp/commit/ed5c0aa55611c9d5167b34b8aad0798243a0f23a))
* **registration:** add WebAuthn/FIDO2 hardware key support ([e114d55](https://github.com/OpenNHP/opennhp/commit/e114d55fba1aa5ec43dd8d2a4278d65600c6446b))
* **reg:** redesign registration page — 2-step flow, colorful protocol diagram, message spec ([2565d52](https://github.com/OpenNHP/opennhp/commit/2565d5208cfd5a94f015710b2219210c2f0a88cc))
* **reg:** replace message spec with tabbed API examples panel ([112ea9f](https://github.com/OpenNHP/opennhp/commit/112ea9f910e5ea06a341b3784918e7d0006e1aea))
* **reg:** replace message spec with tabbed API examples panel ([3e6345b](https://github.com/OpenNHP/opennhp/commit/3e6345b6614290821d9d54397c4fe16655c84b8e))
* **relay:** lift multi-instance restriction, pick by load balance scheme ([66c1730](https://github.com/OpenNHP/opennhp/commit/66c1730c159f5dcc093ebb01097cac5295b0d203))
* **relay:** support multiple nhp-server clusters via pubkey-derived id ([eef8b56](https://github.com/OpenNHP/opennhp/commit/eef8b56dedeb75e0302080b5a31c552df4d16f63))
* **server:** add AllowPrivateRelaySource flag for local-demo NAT ([fe50276](https://github.com/OpenNHP/opennhp/commit/fe50276c35d84d8f2ceb6d0e31c6daa456c6aff3))
* **server:** add ForceOverload debug flag to exercise the cookie path ([43d1b6a](https://github.com/OpenNHP/opennhp/commit/43d1b6a8d421718d45fb06838edcf5e3eadf7466))
* **server:** per-source-IP rate limit for RKN-under-overload cookie ECDH ([2a3ef64](https://github.com/OpenNHP/opennhp/commit/2a3ef642e4451eb9add39d756ff06e83b922f381))


### Bug Fixes

* **ac,core:** post-review cleanup — lock config.Servers, skip empty SrcIP, comment fixes ([3e56ffc](https://github.com/OpenNHP/opennhp/commit/3e56ffc7879e98565d7cdaa99bd3d89439ee2630))
* **ac:** fail-close on initial etcd peer-table load ([16b7180](https://github.com/OpenNHP/opennhp/commit/16b7180988759ff56503a76a62e40e8fab70d872))
* add OTP generation cooldown and reorder identity check before OTP ([f3d583b](https://github.com/OpenNHP/opennhp/commit/f3d583be481b96d9ecfdbb64609e8dfad9f81855))
* add per-userId and distinct-device OTP rate limits to prevent cooldown bypass ([f4ea94a](https://github.com/OpenNHP/opennhp/commit/f4ea94a624a7965daf2b2f6cb33e96c8b5830e49))
* address code review feedback for CBOR token modal ([c245470](https://github.com/OpenNHP/opennhp/commit/c245470358412b8650496aa58536d8ff4a916ade))
* address code review findings for agent registration ([310bcab](https://github.com/OpenNHP/opennhp/commit/310bcabd22e85872c86ae24ee751422e17d51398))
* address review — enforce OTP-key binding, wire WebAuthn verification, mask SMTP secret ([b5dd9d3](https://github.com/OpenNHP/opennhp/commit/b5dd9d3260672aba2a7e55b80297ea185234af92))
* address review — WebAuthn fail-closed, verifier hardening, handshake key binding ([0520613](https://github.com/OpenNHP/opennhp/commit/0520613ca062a2fc561a69af05d0530112936475))
* **agent,ac,relay:** make config-reload paths preserve cluster bindings and fail-close ([f545851](https://github.com/OpenNHP/opennhp/commit/f545851bf555ee4c72a7defd8b44c7f6894d0fc1))
* **agent,ac,server:** close nil-deref, sticky-pin wedge, and attestation bypass ([e9be6c7](https://github.com/OpenNHP/opennhp/commit/e9be6c7a90742303f4532107fbe640bcae5a0a90))
* **agent,ac:** repair SDK knock crash and AC endpoint-key collision ([c6f9c76](https://github.com/OpenNHP/opennhp/commit/c6f9c76921affc738ef7eb65d61aa9fd151890c8))
* **agent:** clear stale cookie on cluster swap; non-blocking SDK signals ([568cb53](https://github.com/OpenNHP/opennhp/commit/568cb53fb9227a0bb62bbcee8707fc07517327b9))
* **agent:** guard SDK request sends against post-Stop channel close ([af93143](https://github.com/OpenNHP/opennhp/commit/af9314327fc04b05597d0014af0034be740fb02c))
* **agent:** preserve extension response errors ([71a36b4](https://github.com/OpenNHP/opennhp/commit/71a36b4bdef62d68e6986236411fab6c9fa01d37))
* **agent:** preserve extension response errors ([bdaad29](https://github.com/OpenNHP/opennhp/commit/bdaad29a8f7a45d62dc984ec11d66e3b8f22414c))
* **agent:** prevent double-close and post-stop send panics in lifecycle ([8e983f1](https://github.com/OpenNHP/opennhp/commit/8e983f1d7be903c568d40349c987097a08c97243))
* **agent:** propagate specific cluster-lookup errors to SDK callers ([c318abd](https://github.com/OpenNHP/opennhp/commit/c318abd55b156ecbcc149525baea11fc57ac6b1f))
* **agent:** re-arm knock-stop Once per Start; guard ExitKnockRequest send ([bf3e5ef](https://github.com/OpenNHP/opennhp/commit/bf3e5efeb7e48880d6e39691685f529e406d738a))
* **agent:** scope missing-config tolerance to register; make run fail loudly ([ae05338](https://github.com/OpenNHP/opennhp/commit/ae05338caee146ada0208d1d84375fa9e20975d4))
* **agent:** send email in NHP-OTP UserData from register CLI ([d3eaf6b](https://github.com/OpenNHP/opennhp/commit/d3eaf6b2870b641b0e715b8e6da2f21892243622))
* **bootstrap-tls:** add verbose SAN diagnostic logging ([972258c](https://github.com/OpenNHP/opennhp/commit/972258c3ff0a5f29074e8c3e125e65fd3bd74a0a))
* **bootstrap-tls:** force certbot to use correct lineage when expanding SANs ([e351be3](https://github.com/OpenNHP/opennhp/commit/e351be3b9c5cff3842eb6c6fe46b3e75de2e2af2))
* **bootstrap-tls:** include all existing SANs when expanding cert with --expand ([4010c70](https://github.com/OpenNHP/opennhp/commit/4010c70263ce6ef0dfbffaf4ee7d72bacef5418d))
* bounds-check cborSkipValue and recover panics in message handlers ([94a5ff6](https://github.com/OpenNHP/opennhp/commit/94a5ff6736f4102ee357b1b56d93807589c8ec98))
* bump go-toml to v2.4.1 in plugin modules to match endpoints ([38459d9](https://github.com/OpenNHP/opennhp/commit/38459d999cabdf28c4b57c1f88dfdf420fd570ea))
* bump go-toml to v2.4.1 in plugin modules to match endpoints ([a3c3e8f](https://github.com/OpenNHP/opennhp/commit/a3c3e8f67e43b784c43c98b8cfab095493aa0c86))
* **ci:** add release-please manifest anchored at 1.0.0 ([b60abff](https://github.com/OpenNHP/opennhp/commit/b60abff19d22ba1738147d70be5c93dc0d5c2c39))
* **ci:** add release-please manifest anchored at 1.0.0 ([2f43208](https://github.com/OpenNHP/opennhp/commit/2f43208c5955ed2df8fb120a8a61f75e4b1aea3d))
* **ci:** allow fork contributors to trigger claude-pr-review ([133d527](https://github.com/OpenNHP/opennhp/commit/133d5272bb92c4446969378a142decbaef24af43))
* **ci:** fix claude-pr-review for fork PRs with gh token scrub bypass ([0705438](https://github.com/OpenNHP/opennhp/commit/07054388904d6b56c89d76c667db8d8405087080))
* **ci:** mask demoapp master keys at source; drop key summary prefix echo ([d849645](https://github.com/OpenNHP/opennhp/commit/d8496455b5bca07792f7ddbf5bd65a810c8b3cfc))
* **ci:** move CLAUDE_CODE_SUBPROCESS_ENV_SCRUB override to job level ([71a67a2](https://github.com/OpenNHP/opennhp/commit/71a67a288fe8d391a1ff898c31de446578a988a9))
* **ci:** serialize deploy-demoapp after deploy-jsagent to avoid certbot lock race ([16072f6](https://github.com/OpenNHP/opennhp/commit/16072f60c8535a76a0b6866dcd46f4d663ac92ef))
* **ci:** stop demoapp before binary scp to avoid ETXTBSY on redeploy ([a4b3172](https://github.com/OpenNHP/opennhp/commit/a4b317275e29f58532fa593eb26c111969d1c5ca))
* **core,server:** post-second-review correctness + comment hardening ([751529b](https://github.com/OpenNHP/opennhp/commit/751529bd4aaa320b8922360698cefee928720d45))
* **core:** copy cookie key out of StatelessCookieParams under the lock ([a4f7322](https://github.com/OpenNHP/opennhp/commit/a4f73223c3da93039bbd79a98dcc98dbed828c2a))
* **core:** isolate asynchronous packet ownership ([c27ac84](https://github.com/OpenNHP/opennhp/commit/c27ac842a3477c80d108c5bd148c70dc987b675c))
* **core:** isolate asynchronous packet ownership ([cda5f54](https://github.com/OpenNHP/opennhp/commit/cda5f54fff1d5c97002cbb154318a6401e63116b))
* **core:** key cookies on real client addr, not relay addr ([c828f75](https://github.com/OpenNHP/opennhp/commit/c828f75869192d98466e4fb7c6682996f2323209))
* **core:** remove cgo dependency from errors ([a7aa3e6](https://github.com/OpenNHP/opennhp/commit/a7aa3e63cbec97cefa3f0489ba48fa30ff2efffb))
* **core:** remove cgo dependency from errors ([6558da6](https://github.com/OpenNHP/opennhp/commit/6558da644bfe391ab9ac88c6375e15827c4b6f6d))
* correct SAN extraction in bootstrap-tls.sh ([635774f](https://github.com/OpenNHP/opennhp/commit/635774fc4a50daeddbaa04da87791388b3d2571b))
* default require_email_match to true in demo plugin ([4d083af](https://github.com/OpenNHP/opennhp/commit/4d083af885b64a590e87fed6de0fd18ad4ab2f66))
* **demo:** address code review feedback for demo.nhp TLS ([c2f23ac](https://github.com/OpenNHP/opennhp/commit/c2f23acde90f8d4be9b0b1778a410c6463cc6e66))
* **demo:** address follow-up PR review issues for demo.nhp TLS ([3a779a4](https://github.com/OpenNHP/opennhp/commit/3a779a42b33030b6e976fff5c4c8131574010556))
* **demo:** address follow-up PR review issues in demo.nhp renewal workflow ([6be6d4d](https://github.com/OpenNHP/opennhp/commit/6be6d4df38757c8a616b578c5803656cfb7e5c3e))
* **demo:** address follow-up review issues in TLS automation ([ae4b87f](https://github.com/OpenNHP/opennhp/commit/ae4b87f70782d02aebe855e035b7e7830febae51))
* **demo:** address PR review issues for demo.nhp TLS proxy ([d3cc4b5](https://github.com/OpenNHP/opennhp/commit/d3cc4b518e1bb355334927bb42f1c7d17c88999e))
* **demo:** address PR review issues for demo.nhp TLS proxy ([b599278](https://github.com/OpenNHP/opennhp/commit/b5992780cdf73dbcd88ea6892662a64cb44bc33b))
* **demo:** address PR review issues for optional demo.nhp TLS deployment ([5747bee](https://github.com/OpenNHP/opennhp/commit/5747bee0dfc914def84ea1b0f1b74c71a5ce35da))
* **demo:** address review follow-ups for demo.nhp TLS ([c8f6dbc](https://github.com/OpenNHP/opennhp/commit/c8f6dbc9a1432d99050b0159777c1708e59b774d))
* **demoapp:** adopt relay scheme when configured public key is still a placeholder ([22aad4b](https://github.com/OpenNHP/opennhp/commit/22aad4b0451ac3454011243eef7fecaed40a5853))
* **demoapp:** allow IdP sign-in when email is held by a password squat ([4c9c18a](https://github.com/OpenNHP/opennhp/commit/4c9c18ad9d76ce53cbc42c8a621091c4585c1653))
* **demoapp:** block pre-hijack email merge, enforce OIDC email_verified, reject unknown server, add CI/tests + .dockerignore ([f8e85f7](https://github.com/OpenNHP/opennhp/commit/f8e85f7990282a8a2fb751a42cb7abfd5b7911fb))
* **demoapp:** bound rate-limiter map; O(1) per request ([1cc7e81](https://github.com/OpenNHP/opennhp/commit/1cc7e81501e30b9128389b8804092b2bf1d60365))
* **demoapp:** create external-IdP users pending so they complete NHP_REG ([ed6fe45](https://github.com/OpenNHP/opennhp/commit/ed6fe450a58c99aa93fda0fe5caa5d248294ab46))
* **demoapp:** detect legacy email UNIQUE via pragmas + cascade-safe rebuild ([0786c93](https://github.com/OpenNHP/opennhp/commit/0786c93d4c06da70e178acf63ad18c0d6901e14c))
* **demoapp:** drop unused cleartext session-key writes ([ae25912](https://github.com/OpenNHP/opennhp/commit/ae259122b7224725fb368ad0992cb5bdc9ca7751))
* **demoapp:** explicit columns for users SELECT/INSERT ([32cc7bf](https://github.com/OpenNHP/opennhp/commit/32cc7bf00cff0943c4cadcf93ad329f5147fdd90))
* **demoapp:** harden public endpoint layer (SPA MIME + /register/confirm limiter) ([b75c698](https://github.com/OpenNHP/opennhp/commit/b75c6980ed3d8e20d3e6c6fa1df915353a4e253b))
* **demoapp:** keep OAuth secret out of artifact, honor deploy_binaries, Makefile decoupling, subject namespacing, rate limiting ([e9968e8](https://github.com/OpenNHP/opennhp/commit/e9968e85bbfbeaede17a16851b512678c8285070))
* **demoapp:** make X-Real-IP trust explicit via TrustProxyHeaders ([7fd365a](https://github.com/OpenNHP/opennhp/commit/7fd365ad01a7b535a46c55ca6f8bf63bba9ba1eb))
* **demoapp:** persist autogen sidecar before validation errors ([06feb90](https://github.com/OpenNHP/opennhp/commit/06feb906aecd9a4617649621f35b2f92867d8da5))
* **demoapp:** pin pragma + tx to one *sql.Conn in dropEmailUnique ([558ccdf](https://github.com/OpenNHP/opennhp/commit/558ccdfccfe8b251914a68d31906f713710e91bc))
* **demoapp:** reap expired pending users + only 409 on status=active ([9edb7cf](https://github.com/OpenNHP/opennhp/commit/9edb7cfbcf85fd4632e2756c1cb15dd84f030e52))
* **demoapp:** relay probe ctx, deterministic email lookup, password 72-byte cap, register/retry ([ba25a87](https://github.com/OpenNHP/opennhp/commit/ba25a87bd9b1174c68635885bd5d2f3a98b09a9e))
* **demoapp:** remove dead /api/register/retry that returned private key on token alone ([2aa36f5](https://github.com/OpenNHP/opennhp/commit/2aa36f5cefaddcfbd546730d9f1efbeef78b6659))
* **demoapp:** security review fixes — jose vuln, IdP username lockout, case-insensitive uniqueness, loopback bind, SPA type-check ([f43ffeb](https://github.com/OpenNHP/opennhp/commit/f43ffeb75fc215d3cd9eb05fb1a8ff940207b8a6))
* **demoapp:** serve SPA files from disk in non-webdist builds ([e265435](https://github.com/OpenNHP/opennhp/commit/e265435c9e803e527caf6a52afd4570e482a79a0))
* **demoapp:** serveSPA 404 on directories; run ratelimit GC on every Allow ([55ea6f6](https://github.com/OpenNHP/opennhp/commit/55ea6f6208a84037fed1a268c58bdc95328412e7))
* **demoapp:** session cookie Secure flag, OIDC panic, rebind guard, state invalidation, GH_OAUTH TOML hygiene ([bc425e2](https://github.com/OpenNHP/opennhp/commit/bc425e21ccc3d5aef9fd8e60ec0a6b18c88e0098))
* **demoapp:** stop service before binary upload to avoid ETXTBSY ([c5ce9b8](https://github.com/OpenNHP/opennhp/commit/c5ce9b8e08e46cf0d205aac2880319ada199d1e0))
* **demoapp:** tighten secret handling, non-root container, rate limiter GC, OAuth merge ([ace43df](https://github.com/OpenNHP/opennhp/commit/ace43df63ab680eb3202c78af5484e2ff6e59a01))
* **demoapp:** use /usr/sbin/nologin shell for demoapp system user ([f239d10](https://github.com/OpenNHP/opennhp/commit/f239d10bc89b23b8cb93562094fbbd3aa96224e0))
* **demo:** convert install-demo-nhp-cert.sh to LF line endings ([14d1013](https://github.com/OpenNHP/opennhp/commit/14d101352185b4aea630878114873c29fcacc02d))
* **demo:** correct step ordering, full cert chain, and add -target comment ([f85ddd8](https://github.com/OpenNHP/opennhp/commit/f85ddd88d26c66133bbae8377e299c298273e1f6))
* **demo:** create logs (plural) dir before starting nhp daemons ([742530e](https://github.com/OpenNHP/opennhp/commit/742530e071c20d23a07ff51b52dd2621f0a312ba))
* **demo:** force fresh connection + no-store on acdemo vhosts ([1516585](https://github.com/OpenNHP/opennhp/commit/1516585879f4404bba7e6c440e4da57c8fabbac8))
* **demo:** grant nhp-acd CAP_NET_RAW and CAP_DAC_OVERRIDE ([3230f57](https://github.com/OpenNHP/opennhp/commit/3230f5791014d21bfb0c661fc388b0ee9edf62b7))
* **demo:** null-guard scanPorts labels in acdemo changeLanguage ([f7a5316](https://github.com/OpenNHP/opennhp/commit/f7a53168d2b3a110cd7b14c8cfef2a0a240b3081))
* **demo:** per-stack resource.toml overrides so shared default stays :443 ([1c08665](https://github.com/OpenNHP/opennhp/commit/1c086651ac44a6707955472f19ef5483f6eb6095))
* **demo:** scan cluster-2 server2/ac2 SSH host keys in infra apply ([b686494](https://github.com/OpenNHP/opennhp/commit/b6864942701f2b1b884ea1c50edbea2f94e602b1))
* **demo:** use relative paths in multicluster knock-test scripts ([29f93f2](https://github.com/OpenNHP/opennhp/commit/29f93f2e2f7d8eb8783d45a700d8e971c34fc6a9))
* **deploy:** add envsubst for SMTP placeholders in server2 plugin config ([535e43e](https://github.com/OpenNHP/opennhp/commit/535e43ef330f12dd0c9e2cdf7b5fe5010de27d0c))
* **deploy:** align server2 AC_PRIVATE_IP with server1 pattern ([94fde22](https://github.com/OpenNHP/opennhp/commit/94fde2246d21dbffa08a0142084126f0cdcfdde4))
* **deploy:** fix SMTP config not rendered on server2 and add missing DB migration ([d8c0823](https://github.com/OpenNHP/opennhp/commit/d8c0823aea56b55d5fc38ba261c85db613002894))
* **deploy:** register SM2 public keys for js-agent in server agent.toml ([7950650](https://github.com/OpenNHP/opennhp/commit/795065026bece3ff00ae418f48865cc7df552c48))
* **deploy:** rewrite ac/server.toml template to new [[Servers.Instances]] schema ([2f4f680](https://github.com/OpenNHP/opennhp/commit/2f4f680b1611a2a4b0f67ee21627b54a8c0177f1))
* **deploy:** rewrite import map path in reg.html for production deployment ([b1c71d9](https://github.com/OpenNHP/opennhp/commit/b1c71d995828f5c3c0b0103ac6e055b52788ede5))
* **deps:** bump vite to ^8.0.16 in docs (Dependabot [#108](https://github.com/OpenNHP/opennhp/issues/108)) ([b8a898b](https://github.com/OpenNHP/opennhp/commit/b8a898b52e69578483ad2972106c134bcf689936))
* **deps:** bump vite to ^8.0.16 in docs to fix CVE server.fs.deny bypass ([5764feb](https://github.com/OpenNHP/opennhp/commit/5764feb1ddd617941c39f6405bb93eb38ffc7ba3))
* **deps:** fix basic-ftp and ws vulnerabilities in docs ([e5542bd](https://github.com/OpenNHP/opennhp/commit/e5542bdf3bf2279664689ec077c1014dc8bc2ffa))
* **docker:** root entrypoint chowns bind mounts then drops to demoapp ([d5f990a](https://github.com/OpenNHP/opennhp/commit/d5f990af215fe198615fbd8ff56c15e938aef795))
* **endpoints/ac:** fail-close expandServerPeers when an entry's Endpoints all fail to parse ([488cc87](https://github.com/OpenNHP/opennhp/commit/488cc874c717942ef81876d9838a30ad17a2fc4e))
* **endpoints/server:** keep s.config.CookieSigningKeyBase64 in sync with the running device key on reload ([71124c7](https://github.com/OpenNHP/opennhp/commit/71124c75b84ed15320ae26c77fd95bf61c2ed957))
* gofmt formatting in nhpmsg.go ([01b9b38](https://github.com/OpenNHP/opennhp/commit/01b9b3815db3effdb669b3f3d3cb016819795506))
* guard register config overwrite; derive SM2 pubkey instead of rotating ([0f6ad4b](https://github.com/OpenNHP/opennhp/commit/0f6ad4b4cdaffff381c7876e01be4ff2d807af90))
* initialize EXPAND_FLAG before use in bootstrap-tls.sh ([e9c17d5](https://github.com/OpenNHP/opennhp/commit/e9c17d5e740d48b316ad7c3914c5336eca9b23fd))
* **js-agent:** address code review feedback for CBOR token modal ([08598cc](https://github.com/OpenNHP/opennhp/commit/08598cc5b5915ba97137854003c44dcc225145ae))
* **js-agent:** authenticate knock HeaderType (mirror wire type in body) ([d10afec](https://github.com/OpenNHP/opennhp/commit/d10afec2612e68e2afaea9916b058ed65adb4022))
* **js-agent:** map protected-host picker to cluster by explicit index ([322fa9d](https://github.com/OpenNHP/opennhp/commit/322fa9d1f2056d2dbbcbc3e5c933bf46537cba93))
* **js-agent:** navigate reg Knock button to agent vhost via URL fragment ([981c6f5](https://github.com/OpenNHP/opennhp/commit/981c6f51840d30e3bcd3166b83124958824f6efb))
* **js-agent:** remove hardcoded relay URL default from reg.html ([ca6b540](https://github.com/OpenNHP/opennhp/commit/ca6b540998e5cbdf73b2693c63f7148208a5cc49))
* **js-agent:** use Curve25519 fingerprint for relay routing in GMSM mode ([7fb23cb](https://github.com/OpenNHP/opennhp/commit/7fb23cb2cc081c48377f0b40b4ef8c16a65e4d78))
* **js-agent:** use RAK packet in registerPublicKey expiresAt tests ([4620032](https://github.com/OpenNHP/opennhp/commit/46200325bec5375c513a36b96b1a3d25778291ca))
* **keystore:** add incremental migration for otp_records.pub_key column ([f15ec9a](https://github.com/OpenNHP/opennhp/commit/f15ec9a29f6a8b17cfa0b0b396c4b585eacf2e02))
* **lint:** correct British-spelling misspells flagged by golangci-lint 2.7.2 ([c2e12d7](https://github.com/OpenNHP/opennhp/commit/c2e12d7b6b9446b6e5833011eb53b2bc4713f6e2))
* **lint:** satisfy golangci-lint 2.7.2 (gosec G404, misspell) ([cd2bb33](https://github.com/OpenNHP/opennhp/commit/cd2bb3333eb111333ee80d88a89583be2975c7e2))
* **lint:** use US spelling in comments flagged by misspell (analog, penalized) ([33cb8cf](https://github.com/OpenNHP/opennhp/commit/33cb8cf576d4bcb67c8e19a6d75ed8ee4e4009ab))
* **nginx:** serve /nhp-js/ bundle from parent dir on reg vhost ([6511851](https://github.com/OpenNHP/opennhp/commit/6511851fadc253ac87c63da6fb89a9ebad043baa))
* **nginx:** use try_files instead of alias to serve config.json on reg vhost ([4360699](https://github.com/OpenNHP/opennhp/commit/4360699107dd8aee73df9db14a501e9f0847714c))
* **nhp/core:** route sendCookie through PrevParserData so the wire counter matches the agent KNK ([a4388e9](https://github.com/OpenNHP/opennhp/commit/a4388e9b4d1419f7853d0c4bf7f3d9f3a131afc3))
* nil config dereference in relay routing test helper ([57ff354](https://github.com/OpenNHP/opennhp/commit/57ff354a272caa7ba881d7ef6ebde8823ae324a2))
* **noise:** never carry zeroed intermediate chain key between packets ([e7886f8](https://github.com/OpenNHP/opennhp/commit/e7886f8ec675f7a06d3151c8da24900cdf5ced9f))
* OTP rate-limit info leak and sweep retention=0 regression ([d580d9b](https://github.com/OpenNHP/opennhp/commit/d580d9b653d48e864247c577890725c5d391b0af))
* pass --expand to certbot when cert already exists ([a5fad5f](https://github.com/OpenNHP/opennhp/commit/a5fad5f18b585b5ea46de6e559301ea3c3b714c0))
* prevent DOM-based XSS in js-agent demo pages via innerHTML ([6f8e450](https://github.com/OpenNHP/opennhp/commit/6f8e4509b4dc005215263c561792439feca401bd))
* re-issue cert when EXTRA_DOMAINS missing from existing SAN ([fb1c4d6](https://github.com/OpenNHP/opennhp/commit/fb1c4d6cc9001bf80ab5054b08c639e95ec62081))
* **relay:** bound concurrent forwards per instance to cap pendingRequests ([48dd472](https://github.com/OpenNHP/opennhp/commit/48dd472b6ddceaa69a6a704b6df12b51afcac110))
* **relay:** scope instance-address dedupe to (pubkey, addr) ([1230386](https://github.com/OpenNHP/opennhp/commit/1230386fe643c72def19df9c1b65cb12117d7201))
* **relay:** spell "behavior" the American way to satisfy misspell linter ([768725a](https://github.com/OpenNHP/opennhp/commit/768725a132b9151c8ab5165c4940289f19f4d8b2))
* remove IAM user from ses.tf, use manually-provisioned SMTP creds ([cf39b4e](https://github.com/OpenNHP/opennhp/commit/cf39b4e3b37a0190c55a581c1fc296eb34448c0a))
* remove WebAuthn and restore OTP/REG flow ([5200e1a](https://github.com/OpenNHP/opennhp/commit/5200e1a3b8cbf2bb59195df06d255a1e70239f65))
* remove WebAuthn UI from reg.html ([4ce46f4](https://github.com/OpenNHP/opennhp/commit/4ce46f4d6d926132befecffb2e1b2e598541cf1c))
* repoint recv channel + restart routine on ReinitWithKey; flag plugin API break ([ba864ec](https://github.com/OpenNHP/opennhp/commit/ba864ec3ce490baa5885582bea37170cc6cda01f))
* resolve TTL test flake from Unix-second truncation race ([495c838](https://github.com/OpenNHP/opennhp/commit/495c8387a8b4552f43f0b37044cbccc6e5ba0f3c))
* **server,agent:** authenticate knock HeaderType (reject on-path header flips) ([cfa0871](https://github.com/OpenNHP/opennhp/commit/cfa08718c36e1549ac92ecb485ad5706652c4154))
* **server,agent:** authenticate knock HeaderType to block on-path header flips ([306a73f](https://github.com/OpenNHP/opennhp/commit/306a73f0ab14c9a6111ae988d1402acac33abb2c))
* **server:** bind stateless cookie to agent static pubkey ([8bb8244](https://github.com/OpenNHP/opennhp/commit/8bb824457fdeb7308a092f0a12ab1b0d6d6d5151))
* **server:** close races and unbounded growth on hot config + handler paths ([bc499d7](https://github.com/OpenNHP/opennhp/commit/bc499d7cfcdc5e8d934445c198cd8ab2c3699af9))
* **server:** identity-check map entry on conn teardown to match counter accounting ([5c23ba2](https://github.com/OpenNHP/opennhp/commit/5c23ba27de49f91e9365830ba694a0b0b6c9c57c))
* **server:** IPv6-safe relay conn key, prevent counter leak ([e89e566](https://github.com/OpenNHP/opennhp/commit/e89e566445415da1e49b02adb20c37007ff9ace5))
* **server:** make relay stale-replace and teardown counter-safe ([db4d376](https://github.com/OpenNHP/opennhp/commit/db4d376896bdcbada913cf04887fb36510037038))
* **server:** model HRF fresh-insert branch in stale-replace race tests ([1ba54e4](https://github.com/OpenNHP/opennhp/commit/1ba54e47c6836bbea4f93dc1704653efe8c10796))
* **server:** preserve random cookie key on window-only reload (single-instance) ([c0f68fd](https://github.com/OpenNHP/opennhp/commit/c0f68fd280ebb71da362ae10be8e6841c080d63b))
* **server:** raise guard-disabling flags to Critical and warn on demo-key hot-reload ([4e27e51](https://github.com/OpenNHP/opennhp/commit/4e27e5186d51404f2e323e22ce344093667742c1))
* **server:** reclaim per-relay slot on global-cap reject after stale-replace ([f5ef3fe](https://github.com/OpenNHP/opennhp/commit/f5ef3febc674baad21ae7601ca8341a566d17b1b))
* **server:** surface ForceOverload reload changes instead of silently dropping ([4a7eb89](https://github.com/OpenNHP/opennhp/commit/4a7eb89987596c6712843f3ad6d22b8ba66e8e6b))
* **server:** warn loudly when CookieSigningKeyBase64 matches the shipped demo value ([93553b4](https://github.com/OpenNHP/opennhp/commit/93553b4b3674816b465006ccf560dd179f391d85))
* smtp_port TOML validity and relay StickyInstance default ([871fc56](https://github.com/OpenNHP/opennhp/commit/871fc566d09472e39df216ed4b49c0a703bcf607))
* **terraform:** mark demo_nhp_cert output as sensitive ([e903f92](https://github.com/OpenNHP/opennhp/commit/e903f92ca05264621342547cdd71c126d4cde020))
* **terraform:** mark demo_nhp_cert output as sensitive ([3e4a817](https://github.com/OpenNHP/opennhp/commit/3e4a817269c445e9f92e2e1a216330c1aabf593b))
* **terraform:** mark derived-from-sensitive outputs as nonsensitive ([73dbc24](https://github.com/OpenNHP/opennhp/commit/73dbc24445f69484edd5b347a22cdd596c652564))
* **terraform:** mark derived-from-sensitive outputs as nonsensitive ([9501ba2](https://github.com/OpenNHP/opennhp/commit/9501ba234b182ba5f945c29b0b8bd33aaa894a91))
* use --force-renewal instead of --keep-until-expiring with --expand ([29911b0](https://github.com/OpenNHP/opennhp/commit/29911b096dd831e55868c3cb71389de1a9ee7a6d))
* use correct aws_ses_domain_identity attributes for provider v5 ([c6c3650](https://github.com/OpenNHP/opennhp/commit/c6c3650cabebd2a69410d8a2f9a2a5535479a989))


### Performance Improvements

* **server:** make rknRateLimiter eviction O(1) via random sampling ([f17fc19](https://github.com/OpenNHP/opennhp/commit/f17fc19ace024da4f5e42b64f70aabb90a2ff6ea))


### Reverts

* **relay:** drop the multi-instance rejection introduced by f545851 ([2b5b41f](https://github.com/OpenNHP/opennhp/commit/2b5b41fde35db63ea8c74f85074e6906eb293d6e))


### Code Refactoring

* **relay:** remove legacy POST /relay; tighten routing contract ([bda88e1](https://github.com/OpenNHP/opennhp/commit/bda88e18108874bd38c02744f467cb37a4894321))

## [1.0.0](https://github.com/OpenNHP/opennhp/compare/v0.7.3...v1.0.0) (2026-05-15)


### ⚠ BREAKING CHANGES

* **relay:** remove legacy POST /relay; tighten routing contract

### Features

* **js-agent:** add EN/zh-cn language switcher to demo page ([5a7f89d](https://github.com/OpenNHP/opennhp/commit/5a7f89dd9c28b6bf32d1839f9693fce521b6b610))
* **js-agent:** add EN/zh-cn language switcher to demo page ([ca4604e](https://github.com/OpenNHP/opennhp/commit/ca4604e3883b1d99e005f527b1d8638455c94979))
* **js-agent:** expose NHPAgent.version + bump VERSION to 0.7.3 ([e9ba4a4](https://github.com/OpenNHP/opennhp/commit/e9ba4a42a93d485bb22e95f1ca303c169ae51cad))
* **js-agent:** expose NHPAgent.version sourced from nhp/version/VERSION ([0616094](https://github.com/OpenNHP/opennhp/commit/061609405b84098ce8f9a158aedaee3db1feaec0))
* **js-agent:** scope perf metric to network round trip; demo form polish ([1f5408d](https://github.com/OpenNHP/opennhp/commit/1f5408d752ba2a1a5037f3de0436d6f6760f34a3))
* **js-agent:** scope perf metric to network round trip; demo form polish ([8b4c869](https://github.com/OpenNHP/opennhp/commit/8b4c869ab227fdf86714f927351af2ad85671edd))
* **relay:** support multiple nhp-server clusters via pubkey-derived id ([eef8b56](https://github.com/OpenNHP/opennhp/commit/eef8b56dedeb75e0302080b5a31c552df4d16f63))
* **relay:** support multiple nhp-server clusters via pubkey-derived id ([d083653](https://github.com/OpenNHP/opennhp/commit/d0836539febc6b9ea4b264d2b55d1a30d2749270))


### Bug Fixes

* **js-agent:** prevent protected server section from wrapping to two lines ([fbc4ae1](https://github.com/OpenNHP/opennhp/commit/fbc4ae18e37774cb45d97c3f66fc6f98abd041d2))
* **js-agent:** prevent protected server section from wrapping to two lines ([ca398f4](https://github.com/OpenNHP/opennhp/commit/ca398f48625e72230edafce557c2c392566be82e))
* **js-agent:** shorten protected server text to prevent wrapping ([6a9d475](https://github.com/OpenNHP/opennhp/commit/6a9d4752939ff14f5cbc78a81a01244d09a6a615))
* **js-agent:** shorten protected server text to prevent wrapping ([d282fae](https://github.com/OpenNHP/opennhp/commit/d282fae22c036a1e47646802f7c2c71270bbe00a))
* **js-agent:** sync package-lock.json version with package.json ([811f1cf](https://github.com/OpenNHP/opennhp/commit/811f1cf47ba1125e2d403d8f41eb40296f63eb3e))
* **js-agent:** update i18n strings to match shortened text ([0daaba2](https://github.com/OpenNHP/opennhp/commit/0daaba2a4054ba601256bff6384ea24966868e14))
* **js-agent:** update i18n strings to match shortened text ([1000647](https://github.com/OpenNHP/opennhp/commit/1000647bb2759b9a5e93493ca8d7fd6e3656d9f1))
* **relay:** spell "behavior" the American way to satisfy misspell linter ([768725a](https://github.com/OpenNHP/opennhp/commit/768725a132b9151c8ab5165c4940289f19f4d8b2))


### Code Refactoring

* **relay:** remove legacy POST /relay; tighten routing contract ([bda88e1](https://github.com/OpenNHP/opennhp/commit/bda88e18108874bd38c02744f467cb37a4894321))

## [0.7.3](https://github.com/OpenNHP/opennhp/compare/v0.7.2...v0.7.3) (2026-05-08)


### Bug Fixes

* **js-agent:** always load demo config from server, drop localStorage cache ([7f80de1](https://github.com/OpenNHP/opennhp/commit/7f80de1eddcdb819730008c9597f1a222645ee0b))
* **js-agent:** always load demo config from server, drop localStorage… ([f1eb543](https://github.com/OpenNHP/opennhp/commit/f1eb543573a7b65bd7f17372f994b5af6b8895c4))
* **plugins:** align shared deps with endpoints to fix plugin.Open ([a4acc5f](https://github.com/OpenNHP/opennhp/commit/a4acc5fca84d2bd577f236054ddbcf2950643e91))
* **plugins:** align shared deps with endpoints to fix plugin.Open ([5390ffa](https://github.com/OpenNHP/opennhp/commit/5390ffa15b49b884baa87167f162e828b64046f8))

## [0.7.2](https://github.com/OpenNHP/opennhp/compare/v0.7.1...v0.7.2) (2026-05-07)


### Features

* **js-agent:** success overlay, IP footer, and code panel polish ([bd38ed7](https://github.com/OpenNHP/opennhp/commit/bd38ed7ae2675f170fe67f18afdaa261f4792c25))
* **js-agent:** success overlay, IP footer, and code panel polish ([b55f14c](https://github.com/OpenNHP/opennhp/commit/b55f14ced9bb89ec8061e40aa04703aba6094493))
* **server-plugin:** polish basic auth-plugin demo page ([2b7a3f9](https://github.com/OpenNHP/opennhp/commit/2b7a3f91936543d2d3466d45abf7a47d8267769f))
* **server-plugin:** polish basic auth-plugin demo page ([599eb8c](https://github.com/OpenNHP/opennhp/commit/599eb8cc9c4180da381c84f81eb7b0e9c06e1df0))


### Miscellaneous Chores

* release 0.7.2 ([3e83d00](https://github.com/OpenNHP/opennhp/commit/3e83d00b596e3387cdfc75177362c6f825875fd2))

## [Unreleased]

## [0.6.0] - 2025-06-11

### Added
- eBPF/XDP packet filtering support for high-performance knocking
- Docker local debugging environment
- `PASS_KNOCKIP_WITH_RANGE` mode for AC to include IP address ranges

### Changed
- Refactored peer hostname resolve logic
- Aligned UDP open resource behavior with HTTP version
- Server now continues when AC connections are lost in resource groups

### Fixed
- CGO compilation issues
- Escape mod bug
- Possible nil pointer dereference
- Size comparison error

## [0.5.0] - 2025-04-13

### Added
- Plugin system for NHP-Server with separate modules
- Improved build system for server plugins

### Changed
- Separated modules to accommodate building of nhp-serverd and its plugins

## [0.4.1] - 2025-04-06

### Added
- DHP (Data Hiding Protocol) function code
- SM2 P256 ECDH curve support
- Default cipher scheme configuration for DE

### Changed
- Using GMSM as default cipher scheme
- Updated Makefile for building DE on Linux

### Fixed
- Removed redundant logging
- Fixed SM2 P256 ECDH curve usage

## [0.4.0] - 2024-09-04

### Added
- Initial public release
- Jekyll-based documentation site
- GitHub Pages deployment

### Changed
- Updated code structure and symbols to be more self-explanatory

## [0.3.6] - 2024-09-03

### Added
- Pre-release version with core NHP protocol implementation
- Agent, Server, and AC components
- Noise Protocol Framework integration
- Curve25519 and SM2 cipher scheme support

[Unreleased]: https://github.com/OpenNHP/opennhp/compare/v0.6.0...HEAD
[0.6.0]: https://github.com/OpenNHP/opennhp/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/OpenNHP/opennhp/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/OpenNHP/opennhp/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/OpenNHP/opennhp/compare/v0.3.6...v0.4.0
[0.3.6]: https://github.com/OpenNHP/opennhp/releases/tag/v0.3.6
