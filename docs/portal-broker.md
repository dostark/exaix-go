# Local portal broker

The Solo daemon lets its authenticated owner activate and deactivate a configured portal,
issue and revoke short-lived grants, and read regular files. It reports
`portal_broker: enabled` when the broker is attached.

## Activate, issue, read, revoke and deactivate

Declare the portal in the daemon configuration with an absolute target path:

```toml
[[portals]]
alias = "docs"
target_path = "/srv/project/docs"
operations = ["read"]
```

On Linux, start the daemon and wait for `daemon.ready` as described in the
[daemon guide](daemon.md#starting-and-waiting-for-readiness). Activate the alias, issue a
grant, read a relative file, then revoke the grant or deactivate the portal:

```bash
exactl portal activate docs --config ./exa.config.toml
exactl portal grant issue docs --ttl 300 --config ./exa.config.toml -o json
exactl daemon status --config ./exa.config.toml
exactl portal grant ack --config ./exa.config.toml
```

Set `grant_id` to the `grant_id` from the issue reply, then run:

```bash
exactl portal read docs guide.md --grant "$grant_id" --config ./exa.config.toml
exactl portal grant revoke "$grant_id" --config ./exa.config.toml
exactl portal deactivate docs --config ./exa.config.toml
```

A grant is bound to the peer UID,
the portal's activation generation and the built-in policy revision. Each acknowledged
`broker.grant.issued` row raises one grant alert. `exactl daemon status` reports the
unacknowledged count as `grant_alerts=<n>`. `exactl portal grant ack` journals
`broker.grant.alert.acknowledged` with `count`, `actor` and `covered_head`, then clears the
visible count. A failed acknowledgement leaves the count unchanged, and the count is rebuilt
from journal rows after the last acknowledgement on startup. The rebuild requires each
acknowledgement row to carry a non-negative count, a non-empty actor and, unless it is a
zero-count acknowledgement before any grant, a 64-character lowercase `covered_head` digest
that matches an earlier journal row; a malformed or unmatched acknowledgement row refuses
daemon startup instead of clearing the alert count. A grant issued after the covered head
stays visible after a restart. The TTL defaults to
300 seconds and accepts whole seconds from 1 to 3600. The daemon keeps at most 32 active
portals and 64 unexpired grants in memory. Revoked grants count against the 64-grant limit
until they expire. Restarting clears activations and grants. Activating the alias again
advances its generation, so a grant from its previous activation is stale. Revoking an
already revoked grant or deactivating an already inactive portal succeeds without error.

An alias must occur once in the activated configuration and allow `read`. If
`operations` is omitted, the configuration allows reads. The broker reads a relative path
under the activated root. It checks the path for traversal and symbolic links, then
checks the opened file's type and identity. The read limit is 1 MiB.

`activate` and `deactivate` print `Portal: <alias>` and `Generation: <n>` in text mode, or
`portal` and `generation` in JSON mode (`0` when `deactivate` finds the portal inactive).
`grant issue` prints `Grant: <id>` and `Expires: <RFC 3339>`, or `grant_id`, `portal`,
`generation` and `expires_at` in JSON mode. `grant revoke` prints `Grant: <id>` and
`Status: revoked`, or `grant_id` and `status` in JSON mode. `grant ack` prints
`Grant alerts acknowledged`, or `outcome` set to `acknowledged` in JSON mode. `read` prints
the file bytes in text mode, or `portal`, `generation`, `grant_id`, `size` and `content_base64`
in JSON mode. A refusal leaves standard output empty, prints its reason on standard error and
exits `1`. A usage error exits `2`, and a control timeout exits `5`. Non-Linux hosts
report `daemon control error: unsupported_profile`.

## Verify the audit trail

Activation and grant issuance acknowledge `broker.portal.activated` and
`broker.grant.issued` before their success replies. `exactl portal grant ack` acknowledges
`broker.grant.alert.acknowledged` with `count`, `actor` and `covered_head` before clearing
the count. Grant revocation and portal
deactivation apply in memory first and then record `broker.grant.revoked` or
`broker.portal.deactivated` with outcome `ok` (or `unchanged` on a repeat call); if the
journal append fails, the state change remains in effect and the command reports
`audit_unavailable`. Each allowed read records
`broker.portal.read.allowed`. The broker checks the committed permit receipt under the
activation lease before opening the file. It returns content after
`broker.portal.read.completed` is acknowledged. A failed read after a permit records
`broker.portal.read.failed`. The permit and outcome share a trace ID.

For a decoded read that fails authorization, the daemon records `broker.portal.read.denied`.
A rejected management operation or malformed owner line with an identifiable operation
records `broker.portal.request.denied`. Journal rows use the verified UID as the actor.
Path and target digests stand in for the actual paths. If a required append fails, the
broker reports `audit_unavailable` and writes a `broker.audit.degraded` error record.
Verify the journal with [the daemon recovery command](daemon.md#recovery-after-interruption).

## Tool read rounds

Planning tool rounds use the same grant and activation authority as `portal read`. One round
holds one activation lease and acknowledges one permit before the first file open. The
broker records these rows for each round:

| Row | Fields | Written when |
| --- | --- | --- |
| `broker.portal.tools.allowed` | `grant_id`, `alias`, `generation`, `calls` | The permit is acknowledged before the first open. |
| `broker.portal.tools.completed` | `calls`, `bytes` | Every call in the round returned a bounded result. |
| `broker.portal.tools.failed` | `reason` (`generation_changed`, `io_error`, `deadline_exceeded`), `calls` | The round stopped before returning results. |

A refused grant records `broker.portal.read.denied` and opens no file. A round that returns
results is capped by the result byte limit, and each call has a five-second deadline. A hard
link or a mount crossing inside the portal is refused for `portal read` and for every read
tool: `portal read` reports `not_regular`, and a read tool returns `Access denied: path is
outside allowed roots`. The scoped root refuses a regular file whose link count is above 1 or
whose device differs from the root, and a listing skips a directory on another device. On a
platform that cannot supply the file identity, the read or listing returns `unsupported`.

On Linux, `TestBrokerReadsRefuseHardLinksAndMounts/mount_crossing` and
`TestReadToolsRefuseEscapes/mount_crossing` mount a tmpfs inside the activated root and assert
that reads and listings refuse it. When the direct mount returns `EPERM`, each test re-executes
only its subtest in a child user and mount namespace (`CLONE_NEWUSER | CLONE_NEWNS`) mapped to
the caller, so the refusal runs without root. The test skips when
`/proc/sys/kernel/unprivileged_userns_clone` is `0`, when the namespace clone returns `EPERM`,
or when mounting tmpfs inside the child user namespace is refused (`EPERM` or `EACCES`), and
logs the reason. A mutation that removes only the device comparison in the scoped file identity
check, keeping the link-count check, fails both tests.

```json
{"id":"hard","tool":"read_file","params":{"path":"hard.md"},"result":{"success":false,"error":"Access denied: path is outside allowed roots"}}
```

## Refusal reasons

A broker refusal prints `broker error: <reason>` on standard error and exits `1`. Control
refusals before the broker sees the request, such as `not_ready`, `stopping` and
`bad_request`, are listed in the [daemon guide](daemon.md#refusal-and-failure-reasons).

| Reason | Meaning |
| --- | --- |
| `unknown_portal` | The alias has no configuration entry. |
| `portal_ineligible` | The alias occurs more than once, or its `operations` do not allow `read`. |
| `portal_inactive` | The portal is not activated. |
| `activation_failed` | The configured target could not be opened as a portal root. |
| `limit_reached` | 32 portals are active, or 64 unexpired grants exist. |
| `grant_not_found` | The grant ID is unknown. |
| `principal_mismatch` | The grant belongs to another peer UID. |
| `grant_revoked` | The grant was revoked. |
| `grant_expired` | The grant reached its expiry time. |
| `grant_portal_mismatch` | The grant was issued for another alias. |
| `stale_generation` | The portal was activated again or deactivated after the grant was issued. |
| `unregistered_action` | The request names an action other than the read the grant allows. |
| `policy_denied` | The built-in policy did not approve the request. |
| `path_traversal` | The path is not a plain relative name under the portal root, for example an absolute path or one with `..`. |
| `symlink_refused` | The path contains a symbolic link. |
| `not_regular` | The final entry is not a regular file, or a parent component is not a directory. |
| `file_missing` | The path does not exist under the portal root. |
| `file_too_large` | The file exceeds the 1 MiB read limit. |
| `file_unreadable` | The file could not be opened or read. |
| `unsupported` | The platform cannot supply the scoped file identity, so the read or listing is refused. |
| `canceled` | The request was interrupted before the read finished. |
| `audit_unavailable` | The journal did not acknowledge a required row. |

A refused activation, deactivation, grant issue or grant revocation records
`broker.portal.request.denied`. A read refused by authorization records
`broker.portal.read.denied` and opens no file. The path and file reasons arise inside the
activated root after the permit, so the read records `broker.portal.read.allowed` and then
`broker.portal.read.failed` with the reason.

## Security residual

- The daemon authenticates its peer by effective UID. Any process that runs under the same
  user, including another AI coding agent, can activate portals, issue grants and read
  granted files.
- A grant allows any number of reads until it is revoked, expires, its portal is activated
  again or deactivated, or the daemon stops.
- Activations and grants live in daemon memory only. A restart clears them, and the journal
  keeps the record.
- The broker refuses symbolic links, a hard link inside a portal and a mount point inside a
  portal for every scoped read and listing. Keep hard links that lead to other data out of
  the target directory and do not rely on a portal to cross a mount boundary.
- Revocation and deactivation wait for reads in flight. The 2-second journal wait and the
  1 MiB read limit bound each read, but a stalled filesystem can extend the wait.
- The broker reads regular files only. It does not write, publish, run Git or serve
  attempt workers.
- The journal is local. Replicated audit storage is not available.
- The broker runs on Linux only. Other hosts report `unsupported_profile`.
