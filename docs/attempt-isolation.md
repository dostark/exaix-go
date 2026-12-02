# Attempt isolation

Exaix executes untrusted attempts inside disposable Linux OCI containers and refuses to admit attempts unless the host backend passes live containment qualification.

## Supported profiles

| Host profile | `profile_class` | Backend | Status |
| --- | --- | --- | --- |
| Linux rootless Podman or Docker | `linux_rootless_oci` | `podman` (preferred under `auto`) or `docker` | Supported |
| Linux rootful Docker | `linux_rootful_oci` | `docker` | Supported |
| macOS, Windows, or Linux without a qualified OCI runtime | `unsupported_profile` | none | Unsupported (fail-closed) |

Under `--backend auto`, `exaix` prefers `podman` when a trusted binary and healthy runtime are available, and falls back to `docker`. Binary discovery checks only trusted system directories (`/usr/bin`, `/usr/local/bin`, `/bin`, `/run/current-system/sw/bin`) and rejects symlinks escaping trusted roots or group/world-writable binaries. Ambient `PATH` is ignored.

## Usage

```text
exaix exactl attempt qualify [--backend <auto|podman|docker>] --image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]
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
$ exaix exactl attempt qualify --image alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab -o json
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
$ exaix exactl attempt qualify --image alpine:3.21
usage: exaix exactl attempt qualify [--backend <auto|podman|docker>] --image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]
$ echo $?
2

$ DOCKER_HOST=unix:///tmp/missing.sock exaix exactl attempt qualify --backend docker --image docker.io/library/alpine@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef -o json
attempt qualify error: unqualified_backend
$ echo $?
1
```

## Qualification checks

Every attempt container runs with `--pull=never`, `--network=none`, `--read-only`, `--tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m`, `--cap-drop=ALL`, `--security-opt=no-new-privileges:true`, `--ipc=none`, `--init`, `--user 65532:65532`, `--pids-limit=64`, `--memory=256m`, `--memory-swap=256m`, `--cpus=1.0`, `--ulimit nofile=256:256`, `--rm=false`, and `--entrypoint=`.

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

1. Check daemon health (`podman info` or `docker info`) and re-run `exaix exactl attempt qualify --image <ref@sha256:...>`. Only admit attempts after all 7 checks report `PASS`.
