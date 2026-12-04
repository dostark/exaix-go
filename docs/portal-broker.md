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
exaix exactl portal activate docs --config ./exa.config.toml
exaix exactl portal grant issue docs --ttl 300 --config ./exa.config.toml -o json
```

Set `grant_id` to the `grant_id` from the issue reply, then run:

```bash
exaix exactl portal read docs guide.md --grant "$grant_id" --config ./exa.config.toml
exaix exactl portal grant revoke "$grant_id" --config ./exa.config.toml
exaix exactl portal deactivate docs --config ./exa.config.toml
```

A grant is bound to the peer UID,
the portal's activation generation and the built-in policy revision. The TTL defaults to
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
`Status: revoked`, or `grant_id` and `status` in JSON mode. `read` prints the file bytes
in text mode, or `portal`, `generation`, `grant_id`, `size` and `content_base64` in JSON
mode. A refusal leaves standard output empty, prints its reason on standard error and
exits `1`. A usage error exits `2`, and a control timeout exits `5`. Non-Linux hosts
report `daemon control error: unsupported_profile`.

## Verify the audit trail

Activation and grant issuance acknowledge `broker.portal.activated` and
`broker.grant.issued` before their success replies. Grant revocation and portal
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
