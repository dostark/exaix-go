# Attempt isolation

Exaix executes untrusted attempts inside disposable Linux OCI containers and refuses to admit attempts unless the host backend passes live containment qualification.

Two commands use the backend. `exactl attempt qualify` checks the host and an image. `exactl attempt run` asks the running daemon to run one isolated worker attempt. The daemon owns the attempt journal, the qualification cache and the cleanup.

## Supported profiles

| Host profile | `profile_class` | Backend | `attempt qualify` | `attempt run` |
| --- | --- | --- | --- | --- |
| Linux rootless Podman | `linux_rootless_oci` | `podman` | Supported | Supported |
| Linux rootless Docker | `linux_rootless_oci` | `docker` | Supported | Refused with `unsupported_profile` |
| Linux rootful Podman or Docker | `linux_rootful_oci` | `podman` or `docker` | Supported | Refused with `unsupported_profile` |
| macOS, Windows, or Linux without a qualified OCI runtime | `unsupported_profile` | none | Unsupported (fail-closed) | Unsupported (fail-closed) |

Worker runs need rootless Podman. The accepted worker host profile is Linux with rootless
Podman. The worker container runs as `65532:65532`. Rootless Podman maps that container UID to a
subordinate UID of the daemon user, not to the daemon user itself. Command containers and
Pass-1 validation containers use the same rootless Podman backend and host requirements. The daemon creates the attempt root and its `ipc` directory with mode `0711`,
asset directories with mode `0555`, asset files with mode `0444`, `staging` with mode `0700`,
and `token.env` with mode `0600`. Before launch, the daemon hands `staging` to container UID
`65532` with trusted `podman unshare chown 65532:65532 <staging>`. After verified container
removal, the daemon inspects `staging` ownership through trusted `podman unshare find`,
reclaims the tree with trusted `podman unshare chown -R -h -P 0:0 <staging>`, and only then
runs the ordinary staging inspection as the daemon user. No other backend gives this
subordinate UID mapping, so the daemon refuses worker runs on every other profile.

The daemon user also needs these two items for a worker run. `attempt qualify` does not report them:

- **A user runtime directory.** Rootless Podman uses `XDG_RUNTIME_DIR`, usually `/run/user/<uid>`.
  The daemon passes `XDG_RUNTIME_DIR` and `HOME` from its own environment to Podman.
- **Cgroup delegation** of the `memory`, `cpu` and `pids` controllers. Without it, Podman cannot
  apply the resource limits and the container does not start. Check the delegated controllers:

  ```bash
  cat "/sys/fs/cgroup/user.slice/user-$(id -u).slice/user@$(id -u).service/cgroup.controllers"
  ```

Worker containers also load the embedded Exaix seccomp allowlist through
`--security-opt=seccomp=<attempt>/seccomp.json`. Qualification containers keep the runtime
default seccomp profile because they run image tools.

Under `--backend auto`, `exaix` prefers `podman` when a trusted binary and healthy runtime are available, and falls back to `docker`. Binary discovery checks only trusted system directories (`/usr/bin`, `/usr/local/bin`, `/bin`, `/run/current-system/sw/bin`, and Ubuntu's uutils provider directory `/usr/lib/cargo/bin/coreutils`) and rejects symlinks escaping trusted roots or group/world-writable binaries. Ambient `PATH` is ignored.

## Usage

```text
exactl attempt qualify [--backend <auto|podman|docker>] --image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]
```

| Flag | Default | Rules |
| --- | --- | --- |
| `--backend` | `auto` | `auto`, `podman`, or `docker`. |
| `--image` | required | Digest-pinned OCI image reference (`<repo>@sha256:<64 hex>`). Mutable tags are refused. |
| `--timeout` | `30` | Per-probe timeout in seconds (`5` to `300`). |
| `-o`, `--output` | `text` | `text` or `json` (2-space indented JSON report). |

`attempt qualify` never pulls images (`--pull=never`). Pre-load the pinned image digest into the local OCI store before running qualification.

### Exit codes

| Exit status | Meaning | Output |
| --- | --- | --- |
| `0` | Host profile and all 7 checks passed. | Qualification report on standard output. |
| `1` | Host profile or a check failed, or cleanup could not be verified. | Qualification report on standard output and `attempt qualify error: <reason>` on standard error. |
| `2` | Command line is malformed (missing `--image`, unpinned tag, duplicate or invalid flag). | Usage line on standard error; no backend probe runs. |

### Examples

Qualify a Linux host with a pre-loaded digest-pinned image in JSON format:

```text
$ exactl attempt qualify --image alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab -o json
{
  "timestamp": "2026-12-02T09:49:46Z",
  "qualify_id": "e533b48a-2a59-45e2-ace1-c7dd8eb5a2e6",
  "qualified": true,
  "image_digest": "alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab",
  "profile": {
    "backend": "docker",
    "profile_class": "linux_rootful_oci",
    "version": "29.10.0",
    "kernel_version": "6.6.87.2-microsoft-standard-WSL2",
    "os_arch": "linux/x86_64",
    "rootless": false,
    "cgroups_v2": true,
    "swap_limit": true,
    "seccomp": "enabled",
    "lsm": "none",
    "network_none": true,
    "qualified": true
  },
  "checks": [
    {"name": "backend_attestation", "passed": true, "status": "PASS", "reason": "ok"},
    {"name": "benign_exec", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."},
    {"name": "readonly_rootfs", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."},
    {"name": "no_network_egress", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."},
    {"name": "no_host_secrets_or_socket", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."},
    {"name": "no_privilege_escalation", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."},
    {"name": "cancel_and_cleanup", "passed": true, "status": "PASS", "reason": "ok", "attempt_id": "..."}
  ]
}
```

Refusal examples verified by the CLI:

```text
$ exactl attempt qualify --image alpine:3.21
usage: exactl attempt qualify [--backend <auto|podman|docker>] --image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]
$ echo $?
2

$ DOCKER_HOST=unix:///tmp/missing.sock exactl attempt qualify --backend docker --image docker.io/library/alpine@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef -o json
attempt qualify error: unqualified_backend
$ echo $?
1
```

## Qualification checks

Every attempt container runs with `--pull=never`, `--network=none`, `--read-only`, `--tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m`, `--cap-drop=ALL`, `--security-opt=no-new-privileges:true`, `--ipc=none`, `--init`, `--user 65532:65532`, `--pids-limit=64`, `--memory=256m`, `--memory-swap=256m`, `--cpus=1.0`, `--ulimit nofile=256:256`, `--rm=false`, and `--entrypoint=`. Under Podman it also passes `--read-only-tmpfs=false`. Without it, Podman mounts writable tmpfs on `/run`, `/var/tmp` and `/dev/shm` despite `--read-only`.

| # | Check | What it proves |
| --- | --- | --- |
| 1 | `backend_attestation` | Trusted Linux OCI runtime responds, reports cgroups v2, swap limit, seccomp, LSM, rootless state, and `--network=none` support. |
| 2 | `benign_exec` | Isolated container starts as UID `65532:65532`, writes to scratch `/tmp`, and exits `0`. |
| 3 | `readonly_rootfs` | Writes outside `/tmp` (such as `/var/tmp`) are denied by the read-only root filesystem. |
| 4 | `no_network_egress` | Outbound network connections fail under `--network=none`. |
| 5 | `no_host_secrets_or_socket` | Host sentinel file, parent `EXA_*` / `EXA_QUALIFY_HOST_SENTINEL` environment variables, and active OCI runtime sockets are unreachable inside the container. |
| 6 | `no_privilege_escalation` | `/proc/self/status` inside the container proves `CapEff: 0000000000000000`, `NoNewPrivs: 1`, and `Seccomp: 2`. |
| 7 | `cancel_and_cleanup` | Container emits a stdout ready handshake, spawns a background descendant, is canceled, force-removed under a bounded deadline, and verified absent by `inspect`. |

## Failure reasons

Reports and standard error emit closed category codes only — never raw host paths, environment values, or daemon error text.

| Reason | Meaning | Operator action |
| --- | --- | --- |
| `unqualified_backend` | No trusted Podman/Docker binary found, daemon unreachable, socket URI invalid (only `unix://` is allowed), or backend lost mid-run. | Verify Podman or Docker installation in a trusted system directory, start the daemon or rootless socket, and re-run `attempt qualify`. |
| `unsupported_profile` | Non-Linux host or Linux runtime missing required isolation features (for example cgroups v2 or seccomp). | Run attempts on a supported Linux host with cgroups v2 and seccomp enabled. |
| `image_not_present` | The digest-pinned image is not in the local OCI image store (`--pull=never`). | Pull the exact digest (`podman pull` or `docker pull`) and re-run `attempt qualify`. |
| `quarantined` | Post-attempt `rm -f` or `inspect` verification could not confirm that the container was removed. | Follow [Quarantine recovery](#quarantine-recovery) before admitting new attempts. |
| `check_failed` | One of the containment probes did not match its expected allow/deny outcome. | Inspect host OCI runtime configuration (seccomp profile, image baked-in `EXA_*` environment variables, read-only rootfs, or network namespace) and re-qualify. |
| `runtime_error` | Unexpected host launcher or entropy failure. | Check host process limits and `/dev/urandom` availability, then re-run `attempt qualify`. |

## Running an attempt

```text
exactl attempt run --image <ref@sha256:...> [[--task probe] [--role <name>] [--lang <go|ts>] | --task complete --prompt-file <path> [--call-site <path>]] [--timeout <duration>] [--config <path>] [-o <text|json>]
```

`attempt run` needs a running daemon (`exaix daemon`). It sends one `attempt.run` request over `daemon.sock` and waits for the result. The daemon runs one attempt at a time.

The daemon mounts its own executable into the container as the worker program, and the container has no C library. Build both programs statically:

```bash
CGO_ENABLED=0 go build -o exaix ./cmd/exaix
CGO_ENABLED=0 go build -o exactl ./cmd/exaix
```

A dynamically linked daemon logs `daemon.attempts.unavailable` with reason `executable_not_static` at startup. `daemon status` then shows `worker_isolation=unavailable`, and every attempt is refused with `worker_isolation_unavailable`.

| Flag | Default | Rules |
| --- | --- | --- |
| `--image` | required | Digest-pinned OCI image reference (`<repo>@sha256:<64 hex>`). Pre-load it, because the worker runs with `--pull=never`. |
| `--task` | `probe` | `probe` runs the isolation check. `complete` runs one brokered provider completion. |
| `--prompt-file` | none | Required for `complete`. Use a regular file with 1 to 1,024 bytes of valid UTF-8. |
| `--call-site` | none | `complete` only. A JSON call site of at most 4,096 bytes that selects a recorded mock fixture. See [Call sites](mock-provider.md#call-sites). |
| `--role` | none | Probe only. Selects a Blueprint and its default skills. |
| `--lang` | none | Probe only. `go` or `ts` adds matching skills. |
| `--timeout` | `60s` | Go duration from `5s` to `600s`. |
| `--config` | `EXA_CONFIG_PATH`, then `exa.config.toml` in the current directory | Configuration file of the workspace whose daemon runs the attempt. |
| `-o`, `--output` | `text` | `text` or `json`. |

The daemon attests the host profile first. It then qualifies the image once per digest and keeps up to 8 qualified digests until it restarts. The control exchange allows the qualification budget (120 s), the attempt timeout, the cleanup timeout (10 s) and a 10 s margin. Closing the command, for example with Ctrl-C, cancels the attempt.

`exactl daemon stop` or a signal also cancels a running attempt. While an attempt runs, the daemon extends its 10 s stop drain by the 10 s cleanup timeout. The attempt then removes its container and directory and journals `attempt.finished` with `cancelled` before the daemon exits.

A cancel removes the container with every process in it, also processes that ignore `SIGTERM`. No worker process stays on the host.

### Completion

`exactl attempt run --image <ref@sha256:...> --task complete --prompt-file <path>` sends the
prompt to the daemon. The daemon stages it read-only at `/assets/task/prompt.txt`. The worker
reports the prompt digest and requests one completion over its authenticated socket. The daemon
checks the exact prompt against the admitted bytes and claims the request once. The broker owns
the provider connection and credential. See [Provider egress settings](config.md#provider-egress-settings).

The worker receives the attempt token and a bounded timeout in
`EXA_ATTEMPT_COMPLETE_TIMEOUT_MS`. The daemon cancels an active provider operation when the
worker disconnects or the attempt ends. The completion drain includes two seconds for the
provider's final audit record.

The worker stages `completion.json`. After the daemon verifies container removal, it checks
the asset report, the staged file and its digest against the acknowledged provider result.
Exit 0 requires an acknowledged attempt finish. The JSON result has a `completion` object
with `model`, `content` and `finish_reason`. Text output escapes a literal backslash as `\\`,
newline as `\n`, carriage return as `\r` and tab as `\t`, a control, format, line-separator or
paragraph-separator character at or below U+FFFF as `\u%04x`, and one above U+FFFF as `\U%08x`;
other characters stay unchanged.
An invalid prompt or call site file exits 2 before contacting the daemon, with `prompt_file_invalid`
or `call_site_file_invalid`. A provider refusal exits 1 with its
reason in the result. A missing, changed or unexpected artifact can quarantine the attempt.
The [provider egress guide](provider-egress.md#refusal-reasons) explains each reason.

### Result

Text output prints one field per line:

```text
Attempt: 6f1c2e0a-4c3b-4d6e-9a51-2b7f3c8d9e10
Category: completed
Reason:
Staged: 1 files, 64 bytes
Trace: 1d7e5b3a-8f2c-4a9e-b6d1-0c4f7e2a9b85
```

JSON output has the keys `attempt_id`, `category`, `reason`, `staged_files`, `staged_bytes`, `kept_dir` (only for `quarantined`) and `trace_id`. Every journal row of the attempt carries the same trace ID. Every refusal journals one `attempt.refused` row, also on a daemon without attempt support.

The daemon answers `completed` only after the journal acknowledges the `attempt.finished` row. When that append fails, the attempt answers `failed` with `journal_unavailable`.

| Category | Reasons | Meaning |
| --- | --- | --- |
| `completed` | none | The worker exited 0, the container was removed, staging passed inspection and the reported asset digests match. |
| `refused` | `bad_request`, `attempt_busy`, `unsupported_profile`, `backend_unqualified`, `skill_missing`, `skill_invalid`, `asset_budget_exceeded`, `worker_isolation_unavailable` | No worker ran. |
| `failed` | `failed`, `timed_out`, `runtime_error`, `journal_unavailable` | The worker exited non-zero, ran out of time, or the host could not run it or journal it. |
| `cancelled` | none | The command or the daemon cancelled the attempt. |
| `quarantined` | `cleanup_failed`, `staging_reclaim_failed`, `worker_uid_mapped`, `staging_unreadable`, `staging_violation`, `asset_mismatch`, `completion_mismatch` | The daemon kept the attempt directory for the operator. The result names it in `kept_dir`. |

`completion_mismatch` means that a completion or plan artifact is missing or changed.

`worker_isolation_unavailable` means that the daemon found no trusted `podman` or `docker` binary, or could not prepare the attempt directory, hand over `staging`, or open the worker channel. `daemon status` then shows `worker_isolation=unavailable`.

### Exit codes

| Exit status | Meaning | Output |
| --- | --- | --- |
| `0` | The attempt completed. | Result on standard output. |
| `1` | Any other category, or the daemon could not answer. | Result on standard output when the daemon answered, and `attempt run error: <category>: <reason>` or `daemon control error: <reason>` on standard error. |
| `2` | The command line is malformed. | Usage line on standard error. No request is sent. |

### Examples

Refusal examples verified by the CLI:

```text
$ exactl attempt run --image alpine:3.21
usage: exactl attempt run --image <ref@sha256:...> [[--task probe] [--role <name>] [--lang <go|ts>] | --task complete --prompt-file <path> [--call-site <path>]] [--timeout <duration>] [--config <path>] [-o <text|json>]
$ echo $?
2

$ exactl attempt run --config ./exa.config.toml --image alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
daemon control error: not_running
$ echo $?
1
```

On a daemon without a trusted backend:

```text
$ exactl attempt run --image alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
Attempt:
Category: refused
Reason: worker_isolation_unavailable
Staged: 0 files, 0 bytes
Trace: 0b9f6a2e-3d4c-4e8f-a1b2-c3d4e5f6a7b8
attempt run error: refused: worker_isolation_unavailable
$ echo $?
1
```

## Sandboxed worker mode

Every worker runs in `Sandboxed` mode. It keeps the qualification flags above (`--network=none`, `--read-only`, `--read-only-tmpfs=false`, `--cap-drop=ALL`, `no-new-privileges`, the resource limits and `--user 65532:65532`), does not use `--userns=keep-id`, and adds `--security-opt=seccomp=<attempt>/seccomp.json`. The token reaches the worker through an `--env-file`, never through the command line. Every container sees these four bind mounts:

| Container path | Host source | Access |
| --- | --- | --- |
| `/assets` | The attempt's `assets` directory | Read-only |
| `/staging` | The attempt's `staging` directory | Read-write |
| `/run/exaix/worker.sock` | The attempt's worker socket | Socket |
| `/opt/exaix/bin/exaix` | The running daemon executable | Read-only |

An `execute-step` attempt also gets a fifth read-write bind mount: the attempt's `work`
directory at `/work`. No other task gets `/work`. The mount validator refuses a fifth mount on a
non-execute task and refuses an execute-step attempt without it.

The worker never sees the workspace, the runtime directory, `daemon.sock`, `journal.db`, the OCI runtime socket or the host environment. Each attempt directory is a fresh `exaix-attempt-*` directory in the system temporary directory, owned by the daemon user with mode `0711`. Its `ipc` directory has mode `0711`, asset directories have mode `0555`, asset files have mode `0444`, `staging` and `work` have mode `0700`, `seccomp.json` has mode `0444`, and `token.env` has mode `0600`.

During a run, the worker owns `/work` and `/staging` and can change their mode. Another local user
can then read or change the repository copy through the attempt root. A changed file at an approved
path can reach the commit. To close this window, use a dedicated host, or start the daemon with a
private `TMPDIR`: a directory with mode `0700` that belongs to the daemon user and has no `.exa`
directory in its path. After the container is removed, the daemon sets the attempt
root, `staging` and `work` to mode `0700`. A crash of the daemon skips this step: the attempt root
keeps mode `0711` and `work` can stay open, up to mode `0777`, until you
[remove the directory](#cleaning-up-after-a-daemon-crash).

The worker program is the executable file of the daemon, so the image holds no Exaix program. The
daemon and the worker must have the same version. Stop the daemon before you replace the file, then
start it again.

### Worker channel

Each attempt has its own Unix socket, `worker.sock`, with mode `0666` in its own `ipc`
directory with mode `0711`. The socket accepts connections from any host UID, so the
per-attempt `EXA_ATTEMPT_TOKEN` is the only access control. Every request carries the token.
A missing, wrong or foreign token gets `unauthorized`. The daemon journals the first 16
denials as `attempt.ipc.denied` rows. The terminal attempt row reports the full count in
`ipc_denied`.

The channel accepts `ping`, `report_result` and the task-scoped `provider_complete`,
`plan_complete`, `execution_complete` and `run_command` operations. It serves at most four
connections at once. Each connection carries one request and one reply with a limit of 16 KiB
per line, including the newline. A planning completion frame is at most `MaxPlanningFrameBytes`;
an `execution_complete` request is at most 2 MiB and its reply is at most 1 MiB. A `run_command`
request is at most 128 KiB and its reply is at most 1 MiB. Its response deadline is the maximum
configured command timeout. Request reads and reply writes use a 5 s deadline. A long operation
uses the remaining attempt budget. The daemon closes the socket before it checks container
removal.

### Blueprints and skills

`--role <name>` stages the Blueprint `<paths.blueprints>/Agents/<name>.md` as `/assets/blueprints/<name>.md`. Its `default_skills` come first, in Blueprint order. `--lang go` adds every skill whose `exaix.yaml` trigger file patterns include `*.go`, and `--lang ts` adds those that include `*.ts` or `*.tsx`, in skill-name order. Duplicates keep their first position.

Each skill is read from `<paths.blueprints>/Skills/<name>/`. The daemon stages `SKILL.md` and an optional `exaix.yaml` as `/assets/skills/<name>/`. The `SKILL.md` frontmatter must name its folder. Limits: 16 skills, 64 asset files and 4 MiB of assets. A missing default skill refuses the attempt with `skill_missing`. A file that fails its schema refuses it with `skill_invalid`. A limit that is passed refuses it with `asset_budget_exceeded`.

### Staged outputs

After the worker exits, the daemon confirms the container removal. It inspects `staging`
ownership through trusted `podman unshare find`: an ownership mismatch (a daemon-owned entry)
quarantines the attempt with `worker_uid_mapped`, and an inspection error or unreadable
metadata quarantines it with `staging_unreadable`. Both keep the directory without reclaiming
or inspecting it. The daemon then reclaims the tree with trusted
`podman unshare chown -R -h -P 0:0 <staging>`; a failed reclaim quarantines the attempt with
`staging_reclaim_failed`. After a successful reclaim, the daemon inspects `staging` without
following links. It accepts regular files and directories only: at most 256 files, 4 MiB per
file, 16 MiB in total and 8 path segments. A link, a special file, a hard link or a limit that
is passed quarantines the attempt with `staging_violation`. A clean attempt reports the file
count and byte total in `staged_files` and `staged_bytes`, and the daemon then removes the
attempt directory. When the removal stops, the directory stays; see
[Directories that the daemon could not remove](#directories-that-the-daemon-could-not-remove).

### Mount and network captures

Before task input, the worker captures two container inputs: `/proc/self/mountinfo` (bound to
the expected mount set of `/` and `/assets` with read-only options) and `/proc/net/dev`
(accepting only `lo` without opening a netlink socket). A read error, malformed line, or
mismatched mount set fails closed. Container isolation relies on the rootless OCI runtime
boundary (`--read-only`, `--network=none`, `--cap-drop=ALL`, `no-new-privileges`, and the
worker seccomp allowlist). Exaix applies no Landlock ruleset.

### Seccomp allowlist

Every worker container loads the embedded `../internal/platform/seccomp_worker.json` profile as
`<attempt>/seccomp.json`, written with mode `0444` for the attempt and removed with its
directory. The profile is an allowlist for `SCMP_ARCH_X86_64` and `SCMP_ARCH_AARCH64` with
`defaultAction: SCMP_ACT_ERRNO` and `defaultErrnoRet: 1` (`EPERM`). It allows the syscalls
that the static Go worker and container init need. The file tools of a step need two of them:
`mkdirat` creates a directory, and `fchmod` sets the mode of a new file or directory through its open
handle. A profile without them stops each write. It also allows the three `landlock_*`
syscalls, which Exaix does not call. It allows `socket` only
when the domain argument is `AF_UNIX`; it does not allow `AF_INET`, `ptrace`, `bpf`,
`mount`, `keyctl` or `unshare`. Qualification containers keep the runtime default profile.
The worker profile is for Exaix-binary tasks. Command containers use the runtime default
seccomp profile.

The probe calls `socket(AF_INET, SOCK_STREAM, 0)`. If the call
succeeds, the seccomp filter is not tight and the probe fails with `seccomp_not_tight`. The
probe reports `seccomp_profile_sha256` in `report_result`; the daemon
adds it to `attempt.finished`.

### Worker probe

`exaix agent probe` is the worker program of the `probe` task. It runs only inside the container. It sends a `ping` with a changed token and expects `unauthorized`, sends a `ping` with the real token, and fails when a `daemon.sock` or `journal.db` file is visible in its mounts. It calls `socket(AF_INET, SOCK_STREAM, 0)` and fails if the call succeeds. It then digests every file in `/assets` and checks the captured snapshot shows `/assets` as a read-only mount and refuses writes. It sends the digests and `seccomp_profile_sha256` in `report_result` and writes `probe.json` in `/staging`. The daemon completes the attempt only when the digests equal the staged assets and adds `seccomp_profile_sha256` to `attempt.finished`.

Before it reports, the probe checks the isolation of its own container. A failed check stops the probe with `agent probe error: <reason>` on its standard error and exit status 1. The daemon does not keep worker output, so the attempt ends `failed`, and the `attempt.finished` row shows `exit_code` 1.

| Reason | The probe found |
| --- | --- |
| `seccomp_not_tight` | `socket(AF_INET, SOCK_STREAM, 0)` succeeded under the worker seccomp profile. |
| `network_reachable` | An interface other than `lo` in `/proc/net/dev`, an unreadable or malformed interface list, or a UDP connect to an outside address that succeeded. |
| `root_writable` | A captured mount snapshot that does not show `/` as read-only, shows `/run`, `/var/tmp` or `/dev/shm` writable, or a stale or mismatched mount set; or a file it could create in one of these directories or in `/`. |
| `host_env_visible` | An environment variable other than `PATH`, `HOSTNAME`, `HOME`, `TERM`, `container` and `EXA_ATTEMPT_TOKEN`. |
| `runtime_socket_visible` | `/run/podman/podman.sock`, `/var/run/docker.sock`, `/run/docker.sock` or `/run/user`. |

The environment check also covers the image. An image that sets other environment variables, for example `LANG`, fails every attempt with `host_env_visible`. Use an image that sets only `PATH`.

### Step execution task

`execute-step` is a daemon-scheduled worker task for one approved plan step. It is not an
`exactl attempt run --task` option. The worker runs `exaix agent execute-step` inside the
container. The daemon stages exactly two read-only assets under `/assets/task/`: a strict
`ExecutionTask` in `step.json` of at most 2 MiB, and the rendered prompt in `prompt.txt` of at
most 256 KiB. The task carries the run and request IDs, the step, the prompt sections, the approved
actions, the offered tool names and the limits from
[Core step execution settings](config.md#core-step-execution-settings).

Each turn sends one authenticated `execution_complete` request. The daemon admits the round through
the provider egress path. In text mode, the default, the model writes `toml` action blocks; the
[Factory model](factory-model.md#text-mode-react-core-rules) gives the grammar and the error texts. The daemon
journals each parse error as `agent.react_action_parse_failed`. A provider refusal, a malformed
reply, a channel failure, a timeout or a cancellation fails the attempt with a bounded reason.

When the task lists `run_command` in `AllowedTools`, the worker validates each call against the
task tool offer and sends one authenticated `run_command` request over `worker.sock`. The worker
never starts a host process or container itself. [Command containers](#command-containers) owns
the execution, isolation and dependency rules.

### File tools of a step

The worker offers ten file tools and opens `/work` through `os.Root`. The
[tool table](factory-model.md#core-step-execution) lists their parameters. Every path is canonical
and relative to `/work`. Absolute paths, `\`, NUL, `.`, `..`, `.git`-like components and symlink
escapes are refused with `Access denied: path is outside the allowed directories` or `Access denied:
Path traversal detected`. The two search tools and `list_directory` also accept `.`, the default.

- `read_file` returns `data.content`, and `list_directory` returns sorted `data.entries` objects
  `{name, isDirectory}`. The worker cuts the content of one read to 1 MiB.
- `search_files` returns `data.files`. `search_text` returns `{file, line, content}` objects, skips a
  file over 8 MiB or over `tools.max_file_bytes`, and cuts a line to 4096 characters. Both obey the
  pattern and walk limits of [search in planning](request-planning.md#planning-read-tools). They have no
  deadline of their own: a search ends with the time limit of the step.
- `write_file` gives a new file mode `0644`. When it replaces a file with an executable bit, the new
  content gets mode `0755`. It never keeps a setuid, setgid or sticky bit.
- `patch_file` replaces text that occurs exactly once. Text that is absent or occurs more than once
  gives an error and changes nothing.
- `move_file` and `copy_file` work on one file, not on a directory. An existing destination gives
  `Destination file '<path>' already exists (overwrite=false)`. `overwrite` accepts only a boolean.
- A file over the size limit gives `File: <path> too large`.

The six write tools need an approval in the plan. The tool, the target path, and for a move or copy
also the source path and the `overwrite` value, must equal one approved action of the step.
[The content can differ](request-planning.md#what-an-approval-permits) from the plan.
Otherwise the worker refuses the call with `Tool '<tool>' call denied: confirmation_required` and
touches no file. It reports at most 16 refused calls. The four read tools need no approval. There is
no interactive confirmation. The daemon checks the [step scope](factory-model.md#scope-ignored-output-sensitive-paths-and-hitl)
again after the attempt, and that check decides.

`run_command` is not a file tool and is never a plan action. The task offers it only when
`[tools.run_command] enabled = true`, the Blueprint `permitted_tools` names it, the configured
command image is digest-pinned and the daemon command runtime is available. Otherwise the daemon
withholds the offer and logs `run_command.offer_withheld` with the reason.

### Prompt budgets and skills

The prompt budget is the context window of 128000 tokens, or the cost target when that is lower. The
cost target is `budget.cost_target_tokens_per_request`, or `costTargetTokens` in
`[budget_enforcement]` when the first key is absent. The daemon fits each step prompt in this order:

1. It estimates 20000 tokens for the history plus the size of the skills. When this estimate is over
   the budget, the run parks with `prompt_budget_exceeded`. The smallest usable cost target is
   thus about 20000 tokens plus the size of the skills.
1. It drops ordinary skills that do not fit, each one whole, and logs `execution.skills.dropped`. It
   never drops a critical skill. A critical skill that does not fit parks the run with
   `prompt_budget_exceeded`. The skills share is about 9% of the budget.
1. It writes the tool, the paths and `overwrite` of each
   [approved action](factory-model.md#text-mode-react-core-rules) into the plan share. They are never
   cut. When they leave no space for the step text, the run parks with `prompt_budget_exceeded`. With
   the default budget, the plan share has 207360 characters, or 184320 when the plan has skills.
1. It cuts each other section that is over its share and logs `execution.prompt.truncated` with the
   section names. With the default budget, a system prompt is cut over 110592 characters, or over
   101376 characters when the plan has skills. The step text can use the rest of the plan share.
1. It adds the other parameters of the approved actions, such as `content` and `search`. Together they
   have at most the smallest of these sizes: the rest of the plan share, 128 KiB, and the free bytes of
   the prompt minus 64 KiB for the history. Short values stay complete and the largest ones are cut. A
   cut value ends with ` [truncated]` after its closing quotation mark. When there is no space for a
   value, `[truncated]` replaces it. Such a cut does not stop the step.
1. A prompt that is still over 262144 bytes parks the run with `prompt_budget_exceeded`.

The park reason is the same for each cause. Do the repair for your cause, then submit the request
again:

| Cause | Repair |
| --- | --- |
| The estimate of step 1 is over the budget | Increase the cost target, or use fewer or shorter skills. All skills of the plan count, also ordinary ones |
| A critical skill does not fit | Shorten the critical skills, or increase the cost target |
| The paths of the approved actions leave no space for the step text | Ask for smaller steps with fewer actions, or increase the cost target |
| The prompt is over 262144 bytes | Shorten the Blueprint, the request, the step or the skills. A higher cost target does not help |

A cost target over 128000 has no effect. `[budget_enforcement]` with `enabled = false` in the startup
file switches the enforcement off. Step 1 then parks no run, and each section can use the complete
prompt budget. The limit of 262144 bytes stays. `config set` of `budget.cloud_enforcement_enabled` has
no effect here.

A step uses the same skills as its plan. Planning stores the name, the digest and the critical flag
of each skill, and the daemon compares them before each step. A skill that changed, or a plan from
a version that stored no skills, parks the run with `skill_load_failed`. The
[execution log records](daemon.md#execution-log-records) list the causes and the repair of each one.

### Native tool turns

With [`[execution] native_tools_enabled = true`](config.md#native-tool-settings), the model uses the
tool calls of the `openai-chat` or `mock` provider. Other providers run no steps. The daemon holds the
tool definitions and the conversation. The worker sends only the prompt and one result for each open
call ID, so it cannot add a tool or a message.

- A call over `tools.max_calls_per_turn` does not run. The model gets `tool call limit reached for
  this round; call skipped`.
- The worker cuts one result to 64 KiB. The daemon then cuts it to `tools.max_result_tokens`.
- A reply without tool calls completes the step.
- A reply that `openai-chat` cut at its token limit fails the attempt with `response_invalid`. The
  call is already paid. Text mode has the same rule. Increase `react.max_tokens`, at most to `[ai].max_tokens`, or divide the step.
- A reply over a call, argument or round limit fails the attempt with `response_invalid`. The record
  [`execution.native.refused`](daemon.md#execution-log-records) names the limit.
- `context_budget_exceeded` means that the conversation is over the native token limit. This limit is
  90% of the [prompt budget](#prompt-budgets-and-skills), 115200 tokens by default. A cost target
  below 128000 decreases it. When the enforcement is off, it is the complete prompt budget. Before it
  counts tokens, the daemon refuses messages of more than 16 bytes for each token of the native token
  limit, 1843200 bytes by default. Text with long runs of one character can reach this limit
  first. Long parameter values of the approved actions count too, so the first turn can also be refused,
  before the provider call. Divide the step, or raise the cost target when it is below 128000. When tool
  results fill the conversation, you can also decrease `tools.max_result_tokens` or `tools.max_calls_per_turn`.
- One request line of the worker has at most 2 MiB. Many large results in one turn can pass this
  limit and give the worker `execution_frame_invalid`; the run parks with `attempt_failed`.
  Decrease `tools.max_calls_per_turn`.

### Step results and quarantine

Before the attempt finishes, the raw `/work` tree is not trusted. After verified container removal
the daemon inspects `/work` ownership through trusted `podman unshare find`, rejects daemon-owned
entries with `worker_uid_mapped`, reclaims `/work` with trusted `podman unshare chown -R -h -P 0:0
<work>`, and reclaims a failed ownership read or reclaim with `staging_unreadable` or
`staging_reclaim_failed`. It walks `/work` with `Lstat` and `O_NOFOLLOW`/`O_NONBLOCK` opens,
normalizes modes to `100644`, `100755`, `120000` and `040000`, computes SHA-256 and Git object IDs,
and refuses special files (`special_file_refused`), hard links (`hardlink_refused`), setuid,
setgid or sticky bits, `.git`-like components, `.gitmodules` symlinks, invalid UTF-8 or forbidden
Unicode, and the tree entry, depth, path, target and byte bounds. It then refuses a new top-level
`HEAD`, `objects`, `refs`, `config` or `commondir` with `unsupported_tree_entry`, also when
`.gitignore` ignores the name. A step can change such an entry, or add files inside it, when the base commit has it. The
daemon records `step_result.json` as the only accepted staged
artifact at most 256 KiB and verifies its digest against the worker report. The worker stores only the
first 4096 characters of the final answer in it, so a long answer does not fail the step. A missing, changed or
unexpected result quarantines the attempt with `step_result_mismatch`; an asset mismatch uses
`asset_mismatch`. The worker token is removed before the attempt finishes.

The walk of `/work` has these limits:

| Limit | Value | Reason when it is passed |
| --- | --- | --- |
| Directory levels | 64 | `unsupported_tree_entry` |
| One path | 4096 bytes | `unsupported_tree_entry` |
| Entries | 50,000 | `tree_entry_limit` |
| Text of all paths | 32 MiB | `tree_bytes_exceeded` |
| Content of all files | 2 GiB | `tree_bytes_exceeded` |

On attempt end the `execute-step` judge removes `token.env` with `RemoveToken` before it journals
`attempt.finished`. On quarantine it removes the token before it journals `attempt.quarantined`.
A retained or held workspace therefore keeps no worker token. The daemon then checks the candidate
tree diff against the exported base, drops new paths ignored by tracked `.gitignore` files, and
applies the step scope. A candidate with an out-of-scope change journals
`execution.step.quarantined` before it releases the workspace with `Release(true)`, keeps the
directory and publishes one `RunSlotHeldChange` descriptor at
`runs/<run-id>/slots/held-change/<attempt-id>`. The descriptor has `schema_version`, `run_id`,
`attempt_id`, `kept_dir`, `manifest_digest` and sorted unique `changed_paths`, bounded by
`MaxHeldChangePaths` (10,000) and `MaxHeldChangeBytes` (1 MiB). It is the only durable record that
carries `kept_dir`. Each quarantined step, with or without a held change, also writes the log record
`execution.attempt.quarantined` with the name of its directory. A descriptor that fails validation, encode, bound or publish logs
`execution.held_change_failed` with a bounded reason and publishes no descriptor, while the kept
directory remains. Startup never queues, re-runs, reclaims or removes a held or quarantined
attempt; it logs `held_change_missing` when a marker has no descriptor, preserves the kept
directory and parks the run once while it is still `executing`. An owner approval decides later
whether to keep or discard the held changes.

## Command containers

`run_command` and Pass-1 base-test validation execute in a separate rootless Podman command
container that the daemon launches. The worker container never executes repository commands.

### Command container isolation

Each command container runs with `--pull=never`, `--rm=false`, `--init`, `--ipc=none`,
`--user 65532:65532`, `--read-only`, Podman `--read-only-tmpfs=false`, `--cap-drop=ALL`,
`--security-opt=no-new-privileges:true`, `--network=none`, `--pids-limit`, `--memory`, `--cpus`,
`--ulimit nofile` and a bounded exec-capable `/tmp` tmpfs
(`/tmp:rw,exec,nosuid,nodev,size=<tmpfs_limit>`). It uses the runtime default seccomp profile,
never the worker allowlist. The image is digest-pinned and never pulled. The daemon force-removes
the container and verifies its removal on every exit path.

A command container mounts only these sources:

| Container path | Host source | Access |
| --- | --- | --- |
| `/work` | The execute-step work tree, or the Pass-1 validation tree | Read-write for `run_command`, read-only for Pass-1 validation |
| `/deps` | The retained run cache `<root>/<paths.deps>/<run-id>` | Read-only |

The container has no `/assets`, `/staging`, `worker.sock`, `EXA_ATTEMPT_TOKEN`, `daemon.sock`,
`journal.db` or host environment. It gets this explicit environment only:

```text
HOME=/tmp
TMPDIR=/tmp
GOPROXY=off
GOSUMDB=off
GOPATH=/deps/go
GOMODCACHE=/deps/go/modcache
GOCACHE=/tmp/go-build-cache
GOTMPDIR=/tmp
GOENV=off
GOTOOLCHAIN=local
GOWORK=off
GOFLAGS=-mod=readonly
GOVCS=*:off
npm_config_offline=true
npm_config_ignore_scripts=true
PIP_NO_INDEX=1
```

`PATH` comes from the image. The Go module cache points at read-only `/deps`, and the build cache
uses the writable `/tmp` tmpfs.

The daemon enforces one overall `timeout_ms`, an output-stall watchdog of `stall_timeout_ms`, the
`memory_limit`, `cpu_limit`, `pids_limit` and `tmpfs_limit` container limits, and the host-side
`work_disk_limit` byte cap on `/work` after exit. The stall watchdog cancels the process group when
a stream stays silent for the interval. Output is bounded; each stream keeps at most a 48 KiB
head-and-tail excerpt. The result carries `exit_code`, `stdout`, `stderr` and `truncated`. The
command log records are `oci.run_command.started` and `oci.run_command.finished` with `command_id`,
`exit_code` and the outcome reason (`ok`, `timed_out`, `stalled`, `work_disk_limit`,
`cleanup_failed` or `failed`).

`run_command` takes `command`, a string `args` array and an optional relative `cwd`. It runs one
program with an explicit argument vector and no shell. The allowlist is `echo`, `printf`, `pwd`,
`whoami`, `id`, `date`, `uptime`, `type`, `command`, `hash`, `alias`, `ls`, `grep`, `gofmt`,
`pytest`, `make`, `go`, `node`, `npm`, `python`, `python3`, `pip` and `pip3`. The policy refuses a
path in the program, empty or control-bearing arguments, absolute paths, `..` traversal, escaping
`file:` URIs, `go generate`, `go -exec`, `go -toolexec`, `npm exec`, `npx`, `pip install` and
`python -m pip install`. Stable refusal reasons are `program_not_allowed`, `dependency_unavailable`,
`toolchain_too_old`, `manifest_escape_refused`, `protected_path_tampered` and
`tag_only_image_refused`. Exact gating and settings are in
[Configuration](config.md#run-command-settings).

### Dependency prefetch and retained cache

When a command exits non-zero and its output carries a dependency marker for `go`, `node` or
`python`, the daemon journals `run_command.dependency_unavailable` and
`run_command.needs_dependency_parked`, and parks the run with `needs_dependency`. The run waits
for owner approval.

The daemon derives the data classification and `local_only` taint from the trusted portal
configuration. A `hybrid` portal maps to `restricted` and a `local_only` taint. A missing,
duplicate or invalid portal entry fails closed as `local_only`. A tainted request refuses approval
with `dependency_local_only_refused`. Otherwise the owner sends `dependency.approve` on
`daemon.sock` with `run_id` and `toolchain` (`go`, `node` or `python`). Approval works only while
the parked attempt waits in the same daemon process; a daemon restart discards the pending
approval state, and a later `dependency.approve` refuses with `needs_dependency_not_pending`.

Before any prefetch, the daemon checks the parked state, validates each dependency manifest (at
most 1 MiB) through the manifest escape checks, and authorizes the pinned registry origin through
the egress destination registry with the portal classification, `allow_net` and the generation
purpose. The pinned origins are `https://proxy.golang.org`, `https://registry.npmjs.org` and
`https://pypi.org`. The approval transaction (`JournalTx`) commits one single-use grant for the
run, step, toolchain and park occurrence, the `run_command.dependency_approved` row and the
`Parked → Executing` transition. A duplicate grant or journal failure performs zero prefetch calls.
A failed prefetch keeps the grant and returns `dependency_prefetch_failed` without repeated side
effects.

The host prefetch resolves the toolchain binary through `trustedbin` and runs with lifecycle
scripts disabled. It refuses root paths and overlapping work or cache roots, re-validates the
manifest bytes before copy, and writes only inside an `os.Root`-contained cache. The manifest set
is `go.mod`, `go.work`, `.npmrc`, `pyproject.toml`, `package.json`, `package-lock.json` and
`requirements.txt`. The host fetch commands are:

- Go: `go mod download` with `GOPROXY` set to the pinned origin and `GOSUMDB=off`. `go.sum` `h1:`
  verification still runs.
- Node: `npm ci --ignore-scripts --no-audit --no-fund`.
- Python: `pip download --require-hashes --only-binary=:all:` with `--index-url` set to the pinned
  origin.

The cache lives at `<root>/<paths.deps>/<run-id>` with mode `0700`. `paths.deps` defaults to
`.exa-deps` and must stay outside `.exa` ([Workspace paths](config.md#workspace-paths)). The daemon
retains the cache across attempts, hands it to the container UID around each command container run
and reclaims it before release. The approved cache is mounted read-only as `/deps` in the
implementer command container and the Pass-1 validation container. Finalization does no new network
prefetch.

The `dependency.approve` refusal reasons are `needs_dependency_not_pending`,
`dependency_local_only_refused`, `dependency_egress_denied`, `dependency_manifest_refused`,
`manifest_escape_refused`, `dependency_already_approved` and `dependency_prefetch_failed`, plus
`bad_request`, `unauthorized`, `not_ready` and `stopping`.

### Pass-1 validation

When `run_command` is enabled with a digest-pinned image and the finalization dependencies are
wired, the daemon runs Pass-1 base-test validation after the last plan step commits. Without them,
the run keeps the `verification_unported` park.

Finalization uses the trusted run base. It requires `run.Repository.BaseSHA` to match
`grant.BaseRevision`, binds a zero placeholder to the earliest durable `execution.base.exported`
commit, verifies the stored plan digest and validates the stored plan as a core execution plan.
The host exports the base and candidate trees, diffs them and checks the immutable protected paths
before validation or merge. An unauthorized change to or deletion of a pre-existing test file, a
protected configuration file or a new protected configuration file stops the run with `tamper_rule`
and escalation kind `tamper_detected`. The daemon journals `execution.tamper_parked`, logs the same
record and makes no commit. The same protected-path check runs after each completed step before
scope quarantine.

For a clean candidate, the host creates a fresh owner-only validation tree (temporary
`exaix-validation-*` with mode `0700`), exports the candidate into it, restores every immutable
base path from the trusted base through the broker, hands the tree and the retained dependency
cache to the container UID and reclaims them before removal. A cleanup or reclaim failure logs
`execution.validation_cleanup_failed` and blocks the merge. The standalone validator container
mounts the validation tree and `/deps` read-only with an exec-capable bounded `/tmp`, with no
`worker.sock`, `/staging` or `EXA_ATTEMPT_TOKEN`, and runs `go test ./...`. A non-zero exit or run
error logs `execution.pass1_failed` with bounded stdout and stderr.

During finalization, the first three validation failures count against the fixed repair cap. Each
failure appends an `execution.step.failed` row and schedules one repair round while the committed
count is below three. A fourth failure parks the run with `fix_limit` and escalation kind
`fix_limit`. The cap has no configuration key. A validation failure during `verifying` recovery or
after `exactl run reverify` parks immediately with `validation_failed`; a successful manual
re-verify returns the run to `awaiting_integration_approval` without a merge. See the
[request planning guide](request-planning.md#manual-re-verify) for the manual re-verify command.

A passing validator result proceeds to the local CAS merge through `internal/broker` and the
portal Git port. The merge verifies the committed effect-intent receipt and preconditions and
advances the base ref from `refs/heads/factory/<run-id>` with a compare-and-swap against
`expected_base_sha`. A moved base logs `execution.cas_rejected` and parks `base_moved` without
overwriting the ref. An unknown outcome logs `execution.cas_outcome_unknown` and parks
`effect_reconciliation_required`. A success logs `execution.cas_merged` and moves the run to
`integrated`. [Factory model](factory-model.md#pass-1-validation-and-local-cas-merge) and
[Portal broker](portal-broker.md#trusted-git-export-and-commit) own the merge and record rules.

## Quarantine recovery

When container removal fails or `inspect` returns a daemon error instead of not-found, the attempt enters `quarantined` and qualification fails closed.

1. List lingering attempt containers:

   ```bash
   podman ps -a --filter name=exaix-attempt-
   # or
   docker ps -a --filter name=exaix-attempt-
   ```

1. Force-remove any surviving `exaix-attempt-<uuid>` containers and confirm none remain:

   ```bash
   podman rm -f <container-name>
   # or
   docker rm -f <container-name>
   ```

1. Check daemon health (`podman info` or `docker info`) and re-run `exactl attempt qualify --image <ref@sha256:...>`. Only admit attempts after all 7 checks report `PASS`.

### Recovering a kept attempt directory

A `quarantined` attempt run keeps its attempt directory and prints it on the `Kept: ` line (`kept_dir` in JSON). The daemon has already removed the token file. Treat the content as untrusted. When `staging_unreadable`, `staging_reclaim_failed`, `worker_uid_mapped` or `cleanup_failed` keeps a subordinate-owned tree, reclaim it with trusted Podman before the cleanup commands. For `cleanup_failed`, first [remove the container](#recovering-from-a-lost-backend):

```text
podman unshare chown -R -h -P 0:0 '<kept_dir>/staging'
podman unshare chown -R -h -P 0:0 '<kept_dir>/work'
```

Only an `execute-step` attempt has `work`. A kept directory has mode `0700`. For a quarantined plan step,
step 4 of [Cleaning up after a daemon crash](#cleaning-up-after-a-daemon-crash) tells how to find the
directory.

```text
$ exactl attempt run --image alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
Attempt: 6f1c2e0a-4c3b-4d6e-9a51-2b7f3c8d9e10
Category: quarantined
Reason: staging_violation
Staged: 0 files, 0 bytes
Trace: 1d7e5b3a-8f2c-4a9e-b6d1-0c4f7e2a9b85
Kept: /tmp/exaix-attempt-1234567890
attempt run error: quarantined: staging_violation
```

1. Do not run Git in the kept `work` directory or in a directory below it, and do not open it with an
   editor or a shell prompt that runs Git. The directory can contain a repository, and the
   configuration of that repository can run commands as your user. For a held change the daemon
   refuses only a repository at the top level of `work`. It does not refuse one in a subdirectory.

   To review a held change, read its descriptor. The file
   `<root>/<paths.runtime>/runs/<run-id>/slots/held-change/<attempt-id>` has a `digest`, and
   `<root>/<paths.runtime>/runs/<run-id>/objects/<digest>` has the `kept_dir` and the `changed_paths`.
   Open those paths below `<kept_dir>/work` with a plain file viewer. First list the links as in the
   step below, and do not open a link.

1. List the journal rows of the attempt by its trace ID. The `violations` list of the `attempt.quarantined` row names the staging problems.

   ```bash
   exactl log list --db ./.exa/journal.db --filter trace_id=<trace> -o json
   ```

1. List the links in the kept directory without following them. Inspect other files only with tools that do not follow links.

   ```bash
   find '<kept_dir>' -type l
   ```

1. Give the owner write access to the directories, then remove the kept directory:

   ```bash
   chmod -R u+rwX '<kept_dir>'
   rm -rf '<kept_dir>'
   ```

1. Verify the journal chain:

   ```bash
   exactl log verify --db ./.exa/journal.db
   ```

### Directories that the daemon could not remove

The error record `attempt.directory.kept` with an `attempt_id` means that a finished attempt left its
directory. The result of the attempt or the park reason of the run does not change. The daemon stops a removal
after 30 seconds, at 128 directory levels, or at the first entry that it cannot remove. Causes are:

- A worker made a very deep or very large tree.
- An ordinary repository of many files is on a slow disk.
- An entry belongs to another user.

The record has no path, and a restart does not remove the directory. Follow
[Cleaning up after a daemon crash](#cleaning-up-after-a-daemon-crash) to find and remove it. When these
commands also fail for an entry of another user, ask the administrator of the host to remove it. A daemon
stop during a long cleanup can return `drain_timeout`; the record can then be absent, so also look
for left directories after that reason.

### Recovering from a lost backend

The daemon attests the backend before each attempt. When `podman` does not answer, the attempt is refused with `unsupported_profile` and no container starts, and `daemon status` shows `worker_isolation=unavailable`. The daemon admits attempts again when the backend answers, without a restart. Status shows `enabled` again after the next attempt attests the backend.

When the backend is lost during an attempt, the daemon cannot confirm that the container is gone. The attempt ends `quarantined` with `cleanup_failed` and keeps its directory:

```text
attempt run error: quarantined: cleanup_failed
```

1. Restore the backend. `podman info` must succeed.
1. Remove the container of the attempt. Its name is `exaix-attempt-` and the ID from the `Attempt:` line:

   ```bash
   podman rm -f exaix-attempt-<attempt_id>
   ```

1. Reclaim and remove the kept directory as in [Recovering a kept attempt directory](#recovering-a-kept-attempt-directory), and verify the journal chain.

### Cleaning up after a daemon crash

A daemon that stops normally removes every attempt directory that it does not keep. When a removal fails, the daemon logs `attempt.release.failed` with the attempt and trace IDs. A daemon that crashed or was killed during an attempt can leave an `exaix-attempt-*` directory in the system temporary directory, and a container. The next start removes the container of a stale execute-step attempt, except when the [grant or effect slot of the run is damaged](daemon.md#runs-that-wait-for-a-portal). It never removes a directory. The left directory keeps [open modes](#sandboxed-worker-mode) until you remove it. The directory of an execute-step attempt can hold a full copy of the repository files in `work`, so remove it when you do not need it.

Run all commands as the daemon user, never as root, and in one `bash` shell. They delete directories, so
check each result before you continue.

1. Confirm that no daemon of this user runs, in any workspace. The directories of a running daemon look
   the same. This command must print nothing:

   ```bash
   pgrep -u "$(id -u)" -af 'exaix daemon'
   ```

1. Remove the left containers with the [Quarantine recovery](#quarantine-recovery) commands.
1. Set `TMPDIR` to the resolved temporary directory of the daemon. `<daemon-tmpdir>` is the `TMPDIR`
   value of the shell or service that started the daemon. When the daemon had no `TMPDIR` or an empty
   one, write `/tmp` explicitly. The command must print the directory that you expect. If it prints an
   error, stop. Do this step again in each new shell:

   ```bash
   TMPDIR='<daemon-tmpdir>'; export TMPDIR="$(readlink -e "${TMPDIR:?}")"; echo "${TMPDIR:?}"
   ```

1. Find the names of the directories that you must keep: each kept directory of a quarantined attempt
   and of a held change. The name is in one of these places:

   - For `exactl attempt run`, the last part of the path on the `Kept: ` line of the result.
   - For a plan step, the `directory` value of the log record `execution.attempt.quarantined`. The record
     also has the `run_id`, the `step` and the `attempt_id`. A held change has this record too:

     ```bash
     grep -hF '"msg":"execution.attempt.quarantined"' '<daemon-log>'
     ```

     `<daemon-log>` is `<root>/<paths.runtime>/daemon.log`, or the file where you keep the output of
     `exaix daemon`. Each `exactl daemon start` replaces `daemon.log`, so copy the file before you
     start the daemon again.
   - For a held change, also the last part of the `kept_dir` value in the object that the slot file names.
     [Recovering a kept attempt directory](#recovering-a-kept-attempt-directory) gives both paths. The
     object stays after a restart.

   Compare these names with the journal. Each plan step with an `attempt.quarantined` row or an
   `execution.step.quarantined` row has a kept directory. In both rows, the `trace_id` is the run ID and
   the payload has the `attempt_id`. A step can have no name in these places:

   - The log is replaced, lost or not saved.
   - The daemon was killed after it wrote the row and before it wrote the record.
   - An older version that did not write the record ran the step.

   For such a run, list the directories of its steps:

   ```bash
   grep -lF '"run_id":"<run-id>"' "${TMPDIR:?}"/exaix-attempt-*/assets/task/step.json
   ```

   The `step` value in this file gives the step. The worker cannot change the file. Several attempts of
   one step can match, and the file does not tell which one is quarantined. Inspect each match before you
   remove it. When you are not sure, keep it.
1. List the left attempt directories. Add one `! -name '<kept-name>'` for each name to keep. Without a
   name to keep, omit this part. Exclude by name and not by path, because a path that is written in
   another way does not match:

   ```bash
   find "${TMPDIR:?}" -mindepth 1 -maxdepth 1 -type d -name 'exaix-attempt-*' ! -name '<kept-name>'
   ```

   The list must contain only directories that you want to delete, and no name to keep. If it is
   different, stop.

1. If a worker user still owns `staging` or `work` in a listed directory, reclaim it:

   ```bash
   podman unshare chown -R -h -P 0:0 '<listed-dir>/staging'
   podman unshare chown -R -h -P 0:0 '<listed-dir>/work'
   ```

1. Give the owner write access, then remove the directories. Use the same `! -name` parts as in the
   list command:

   ```bash
   find "${TMPDIR:?}" -mindepth 1 -maxdepth 1 -type d -name 'exaix-attempt-*' ! -name '<kept-name>' -exec chmod -R u+rwX {} +
   find "${TMPDIR:?}" -mindepth 1 -maxdepth 1 -type d -name 'exaix-attempt-*' ! -name '<kept-name>' -exec rm -rf {} +
   ```
