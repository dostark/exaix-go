# Local portal broker

The Solo daemon lets its authenticated owner activate and deactivate a configured portal,
issue and revoke short-lived grants, and read regular files. It reports
`portal_broker: enabled` when the broker is attached. The same broker runs the trusted Git
export and commit plumbing for approved step execution.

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

## Runs and portal activations

An `executing` run uses Git only under one activation of its portal:

- **Same daemon process.** A deactivation or a second activation ends the authority of the run. Its
  next Git call is refused and the run parks. A later activation does not restore it. A deactivation
  during a commit can leave the effect as `outcome_unknown`, as the
  [daemon guide](daemon.md#execution-lifecycle-and-recovery) explains.
- **After a restart.** The run [waits](daemon.md#runs-that-wait-for-a-portal) until the owner activates
  the alias. It then takes the new generation once and journals `execution.portal.rebound` before it
  uses Git again. The alias, target path and policy revision must be the same. The daemon never
  activates a portal itself.
- **Ended before the restart.** When the portal was deactivated, activated again or failed to activate
  before the restart, the run parks. A restart does not restore an authority that the owner ended.

Before the run takes the new generation, the daemon checks that the repository has the recorded base
commit and that the factory branch is at the recorded commit. A run that never exported a base has no
recorded commit. Only the configured path identifies its repository, so make sure that the correct
repository is at that path before you activate the portal.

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
The read tools also refuse a path with a `.git` component and leave out such an entry from a result.
`portal read` has no such rule: an operator with a grant can read a file in `.git`.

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

## Trusted Git export and commit

The daemon resolves `git` once at startup through `internal/platform/trustedbin.Resolve` from the
fixed system directories `/usr/bin`, `/usr/local/bin`, `/bin`, `/run/current-system/sw/bin` and
`/usr/lib/cargo/bin/coreutils`. Ambient `PATH` is ignored. A resolved binary must be a regular
executable inside a resolved trusted root, and must not be group- or world-writable. A symlink
escape, a relative directory or a path separator in the binary name is refused. The daemon then
runs `git --version` with the hardened environment and accepts exact `git version <major>.<minor>.<patch>`
output when the major is above `2`, or the major is `2` and the minor is at least `30`. Below
`2.30.0`, missing or malformed output refuses the daemon start with `git_version_unsupported`,
even when no portal is configured.

A portal Git port binds one `PortalRef` of alias, activation generation and repository ID. The
alias is derived from the portal repository ID `portal/<alias>`. Each call rechecks the active
alias, generation and repository ID map. The repository `<target>/.git` must be a real directory
by `Lstat`; a symlinked or non-directory `.git` refuses `portal_git_not_active` before any Git
argv. `Deactivate`, `Close` and a replacement activation cancel and wait for in-flight Git calls
for the affected bindings. A stale or mismatched reference refuses `portal_git_not_active`.

Before every Git operation the port runs `git config --no-includes --list --null` through a bounded
stream and validates the repository configuration. Output over 1 MiB, more than 4096 records,
truncation, a non-zero exit (except context cancellation), malformed keys or an empty record
refuse `portal_git_config_unsafe`. The configuration is refused for these keys:

| Key | Refusal rule |
| --- | --- |
| `filter.*` | Any entry. |
| `core.fsmonitor`, `core.hooksPath` | Any entry. |
| `include.*`, `includeIf.*` | Any entry. |
| `extensions.partialClone` | Any entry, including a valueless entry. |
| `remote.*.promisor` | A valueless or true value (`true`, `yes`, `on`, `1`) or any value outside the false set (`false`, `no`, `off`, `0`, empty). |
| `extensions.objectFormat` | A valueless entry or a value other than `sha1` or `sha256`. |

Every invocation uses the resolved binary, an explicit argument slice, no shell, `--git-dir=<repo>/.git`
and no working directory inside `/work`. The fixed environment is `GIT_CONFIG_GLOBAL=/dev/null`,
`GIT_CONFIG_NOSYSTEM=1`, `GIT_ATTR_NOSYSTEM=1`, `GIT_TERMINAL_PROMPT=0` and `HOME=/dev/null`.
Git before `2.32.0` ignores `GIT_CONFIG_GLOBAL`; the `HOME` value stops it from reading a user
configuration file. All other arguments, configuration keys and variables exist in Git `2.30.0`. The
global flags are `--no-replace-objects`, `--no-optional-locks`, `-c core.hooksPath=/dev/null`,
`-c core.fsmonitor=false` and `-c protocol.allow=never`. There is no `--no-lazy-fetch` flag. A base
ref is at most 1024 bytes and refuses an empty value, leading `-`, `..`, `\`, invalid UTF-8, control
or format characters, line or paragraph separators, whitespace and refspec characters `^~{}:?*[]`
with `base_ref_invalid` before any argv. Both SHA-1 and SHA-256 repositories are supported.

Base export reads `git ls-tree -r -t -z --full-tree <base>` through a fail-closed streaming parser
bounded by `TreeEntryCap` (50,000 entries with one record of headroom), a maximum record length and
a total output bound. It reads the blobs with `git cat-file --batch`: one process for the
`.gitignore` files and symlinks, and one process for the other files. The number of Git processes
does not grow with the number of files. The daemon matches each blob header to the requested object
ID in order, limits the size and verifies the Go-computed blob OID. A missing object, a different
order, a short blob or extra output refuses the export. One batch has a time limit of 10 minutes.
This time includes the write and the disk sync of each file in the work tree, so a slow disk with
many files can reach the limit. An export that needs more time refuses with `export_failed`.
No export attribute, `export-ignore` or `export-subst` runs, and the export never includes a
`.git` directory or untracked file. The export refuses, and returns no manifest, for:

- `.git` in any spelling, `.` or `..` segments, gitlinks, a symlinked `.gitmodules`, duplicate or
  unsorted paths, path components or total paths over 4096 bytes, depth over 64, and symlink
  targets over 4096 bytes;
- symlink chains over 40 hops, a cycle, an escaping symlink, a `.git` component in a target, and
  more than 1,000,000 aggregate symlink resolution component steps;
- invalid UTF-8 and forbidden Unicode `\p{Cc}`, `\p{Cf}`, U+2028 or U+2029 in paths or symlink
  targets;
- a base commit that has `HEAD` and `commondir`, or `HEAD`, `objects` and `refs`, at its top level,
  because Git can open such a tree as a repository;
- entries over 50,000, and total bytes over 2 GiB;
- tracked `.gitignore` content over 256 KiB per file or 1 MiB in total, or invalid UTF-8.

`Broker.ExportBase` computes the manifest tree OID and compares it with `TreeOIDOfCommit(base)`
before writing any sink entry. A mismatch or read failure refuses `export_failed`. The other files
are then streamed, so a file blob can fail after earlier files are in the private work tree. A file
gets its name there only after its blob passes the OID check, and a refused export never starts the
step.

The top-level names `HEAD`, `objects`, `refs`, `config` and `commondir` are bare-repository markers.
With `commondir`, Git reads `objects`, `refs` and `config` from the directory that this file names. A
base commit can have any markers that do not include one of the two refused sets above, so a project
with a root `config` directory exports.
A step can change a marker that the base has, but it cannot add a new one. See
[attempt isolation](attempt-isolation.md#step-execution-task). The names are case-sensitive.

Refused exports write `portal.git.export_refused` at warning level with the normalized `reason` and no path.

An exact commit verifies a single-row effect-intent receipt through the mandatory
`IntentVerifier` before any Git call. It then validates the seven preconditions (`base_commit`,
`candidate_tree_oid`, `expected_old_ref`, `plan_digest`, `portal_generation`, `repository_id` and
`target_ref`), the intent digest and binding, the candidate tree OID and the identity and dates.
`broker.CommitMessage` is the single message builder. It normalizes the subject and step title:
every control character, line or paragraph separator becomes a space, space runs collapse, and
both ends trim. An empty subject becomes `Exaix plan` and an empty step title becomes `step <n>`.
The message has exactly five lines:

```text
<subject>: step <n> — <step title>
Exaix-Run: <run-id>/<step>
Exaix-Request: <request-id>
Exaix-Plan: <plan-digest>
Assisted-by: Exaix <exaix@localhost>
```

The commit identity is `Exaix <exaix@localhost>`. The author and committer dates are one pinned
RFC3339 UTC second value derived from the approval time. The branch is
`refs/heads/factory/<run-id>`. The single parent is the resolved base commit for step 1 round 1 and
the previous factory commit for a later step or a repair round; the commit argv always passes `-p`,
so the factory branch shares history with the base. Blobs are written with
`git hash-object -w --stdin` and never with `--path`; the broker checks every returned blob and tree
OID against its Go-computed OID. Trees are built bottom-up with `git mktree -z`, commits with
`git commit-tree <tree> -p <parent> -F -`, and the ref with
`git update-ref <ref> <new> <old>` as a compare-and-swap. A moved ref fails without overwriting
the competing head: a failed ref update reads the ref and treats the current value as success only
when it equals the new commit, as `commit_failed` when it still matches the expected old value, and
as `effect_preconditions_mismatch` otherwise. Commit failures return `commit_failed`,
`commit_outcome_unknown`, `effect_preconditions_mismatch`, `receipt_verifier_missing`,
`commit_message_invalid` or `commit_date_invalid`. No error or log record carries a host path.

`Broker.MergeLocal` advances the run base ref from `refs/heads/factory/<run-id>` with
`git update-ref` compare-and-swap under the verified effect-intent receipt. Through
`validateLocalMergeIntent`, it binds the full intent digest, the ordered preconditions,
`expected_base_sha`, the candidate tree and factory head, the factory `target_ref`, effect ID, step
and round, portal generation, repository and `plan_digest` validity. For a later step or round the
expected base must match or be an ancestor of the candidate. `BaseRef` is validated separately as a
ref name and is not an intent field. A moved target ref refuses `base_moved` without overwriting the
competing head; a cancelled or unreadable ref outcome returns `commit_outcome_unknown`. The daemon
logs `execution.cas_merged`, `execution.cas_rejected` or `execution.cas_outcome_unknown` and parks
an unknown outcome at `effect_reconciliation_required`.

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
| `portal_git_not_active` | The portal Git reference has no active alias, generation and repository ID binding, or its `.git` is not a real directory. |
| `git_version_unsupported` | No trusted `git` exists, or its version is below `2.30.0` or malformed. |
| `portal_git_config_unsafe` | The repository configuration could execute code, fetch lazily or change object identity, or the config stream was malformed or over bound. |
| `base_ref_invalid` | The base ref is empty, oversized, option-like or contains a refused character or `..`. |
| `unsupported_tree_entry` | The exported tree has a hostile or unsupported entry, invalid Unicode or an over-cap symlink target or `.gitignore` content. |
| `tree_entry_limit` | The tree has more than 50,000 entries or its tracked `.gitignore` content exceeds a content bound. |
| `tree_bytes_exceeded` | The exported tree exceeds 2 GiB. |
| `export_failed` | The base export failed, the manifest tree OID did not equal the commit tree, or the sink returned a failure. |
| `effect_preconditions_mismatch` | A commit intent precondition, tree OID, binding, identity or moved ref did not match. |
| `receipt_verifier_missing` | The commit request had no intent verifier. |
| `commit_failed` | The Git commit plumbing failed before the ref update, or the ref update failed while the ref still held the expected old value. |
| `commit_outcome_unknown` | The ref update failed and its result could not be verified. |
| `base_moved` | A local CAS merge found the target base ref no longer at the expected base. |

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
- A deactivation that is refused with `audit_unavailable` can have no journal row. A restart cannot see
  such a deactivation, so do not activate that portal again when its runs must not continue.
- The broker refuses symbolic links, a hard link inside a portal and a mount point inside a
  portal for every scoped read and listing. Keep hard links that lead to other data out of
  the target directory and do not rely on a portal to cross a mount boundary.
- Revocation and deactivation wait for reads in flight. The 2-second journal wait and the
  1 MiB read limit bound each read, but a stalled filesystem can extend the wait.
- The broker reads regular files, runs hardened Git plumbing for base export and exact commit,
  and serves no attempt worker. It does not expose a general command runner or a worker Git tool.
- A step commit writes to `refs/heads/factory/<run-id>` only through the compare-and-swap path. The
  original base ref is never advanced.
- The journal is local. Replicated audit storage is not available.
- The broker runs on Linux only. Other hosts report `unsupported_profile`.
