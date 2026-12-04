# Local portal broker

The Solo daemon accepts portal read requests from its owner on the local control socket.
The broker checks the configured alias and grant, then records the refusal in the daemon's
activity journal. The current capability posture is `portal_broker: unavailable`. The
daemon cannot activate a portal or issue a grant.

On Linux, start the daemon and wait for `daemon.ready` as described in the
[daemon guide](daemon.md#starting-and-waiting-for-readiness). To request a read of a configured
portal:

```bash
exaix exactl portal read docs guide.md --grant grant-12345678-1234-4234-8234-123456789abc --config ./exa.config.toml
```

With a configured, eligible `docs` portal and an unknown grant, the command prints
`broker error: grant_not_found` on standard error and exits `1`. Both output modes
(`-o text` and `-o json`) leave standard output empty on refusal. A missing required argument
returns exit `2` before the command contacts the daemon. A control timeout returns
`daemon control error: unavailable` and exit `5`. Non-Linux hosts refuse the operation with
`daemon control error: unsupported_profile`.

A decoded portal read refusal commits one `broker.portal.read.denied` row. A rejected
owner line with an identifiable portal operation commits one `broker.portal.request.denied`
row. Each row has a fresh trace ID that also appears in the socket response.
The actor comes from the authenticated peer UID, in the form `uid:<decimal>`. The journal
uses the configured alias when available and stores a digest of a decoded read's path.
An invalid line contributes only the recognized operation name or `unknown`, never the
portal, grant, path or identity text supplied by that line.

If the refusal cannot be recorded, the broker replies with `audit_unavailable` and writes
a `broker.audit.degraded` error record. A recorded refusal writes a `broker.request.refused`
warning. Verify the journal with [the daemon recovery command](daemon.md#recovery-after-interruption).
