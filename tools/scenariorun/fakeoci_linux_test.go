package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const (
	fakeOCITag        = "exaix_fakeoci"
	fakePodmanName    = "podman"
	fakePlanAgentName = "run-plan-agent"
	fakeOCIDirMode    = 0o700
)

// fakePodmanScript passes every qualification probe by matching the probe script text, and runs a plan
// worker through run-plan-agent. It is a copy of the cmd/exaix test stub.
const fakePodmanScript = `#!/bin/sh
PATH=/usr/bin:/bin
export PATH
dir=$(dirname "$0")
worker_args() {
	case " $* " in
	*" --userns=keep-id"*|*" keep-id:"*)
		printf 'keep_id_refused\n' >&2
		exit 125 ;;
	esac
	network= seccomp= assets= staging= socket= agent= envfile= mounts=0
	while [ "$#" -gt 3 ]; do
		case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--env-file) shift; envfile=$1 ;;
		--mount) mounts=$((mounts + 1)) ;;
		type=bind,source=*,target=/assets,readonly)
			assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
		type=bind,source=*,target=/staging)
			staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
		type=bind,source=*,target=/run/exaix/worker.sock)
			socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
		type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
			agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
		esac
		shift
	done
	[ "$network" = none ] && [ "$mounts" -eq 4 ] && [ "$agent" = "$dir/exaix" ] &&
		[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ] &&
		[ -d "$assets" ] && [ -d "$staging" ] && [ -S "$socket" ] && [ -f "$envfile" ] ||
		{ printf 'worker_args_refused\n' >&2; exit 125; }
	printf 'worker\n' >> "$dir/worker-runs"
}
case "$1" in
info)
	printf '%s\n' '{"version":{"Version":"5.0.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.6",` +
	`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":true}}}'
	exit 0 ;;
inspect)
	printf 'Error: no such container\n' >&2
	exit 125 ;;
rm)
	exit 0 ;;
unshare)
	printf '%s\n' "$*" >> "$dir/unshare-runs"
	exit 0 ;;
run) ;;
*)
	exit 125 ;;
esac
case "$*" in
*"/opt/exaix/bin/exaix agent complete"*)
	worker_args "$@"
	exec "$dir/run-completion-agent" "$@" ;;
*"/opt/exaix/bin/exaix agent plan"*)
	worker_args "$@"
	exec "$dir/run-plan-agent" "$@" ;;
*"/opt/exaix/bin/exaix agent probe"*)
	worker_args "$@"
	staging=""
	for arg in "$@"; do
		case "$arg" in
		type=bind,source=*,target=/staging)
			staging=${arg#type=bind,source=}
			staging=${staging%,target=/staging} ;;
		esac
	done
	if [ -f "$dir/tamper" ]; then ln -s /etc/passwd "$staging/escape"; fi
	if [ -f "$dir/hang" ]; then exec sleep 60; fi
	exit 1 ;;
*exaix-ro-probe*) exit 1 ;;
*/dev/tcp/*) exit 1 ;;
*clean*) printf 'clean\n'; exit 0 ;;
*/proc/self/status*)
	printf 'CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n'
	exit 0 ;;
*EXAIX_READY*)
	printf 'EXAIX_READY\n'
	exec sleep 60 ;;
*exaix-probe*) printf 'ok\n'; exit 0 ;;
esac
exit 1
`

// fakePlanAgent runs the bind-mounted exaix agent plan on the host with the fake OCI variables. It is a copy
// of the cmd/exaix test stub.
const fakePlanAgent = `#!/bin/sh
set -eu
dir=$(dirname "$0")
assets= staging= socket= agent= envfile= network= seccomp=
while [ "$#" -gt 3 ]; do
	case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--userns=keep-id*) exit 9 ;;
		--env-file) shift; envfile=$1 ;;
		type=bind,source=*,target=/assets,readonly)
			assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
		type=bind,source=*,target=/staging)
			staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
		type=bind,source=*,target=/run/exaix/worker.sock)
			socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
		type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
			agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
	esac
	shift
done
[ "$#" -eq 3 ] && [ "$1" = "/opt/exaix/bin/exaix" ] && [ "$2" = agent ] && [ "$3" = plan ]
[ "$network" = none ] && [ "$agent" = "$dir/exaix" ]
[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ]
[ -d "$assets" ] && [ -d "$staging" ] && [ -S "$socket" ] && [ -f "$envfile" ]
token= timeout=
while IFS= read -r line; do
	case "$line" in
		EXA_ATTEMPT_TOKEN=*) [ -z "$token" ]; token=${line#*=} ;;
		EXA_ATTEMPT_COMPLETE_TIMEOUT_MS=*) [ -z "$timeout" ]; timeout=${line#*=} ;;
		*) exit 7 ;;
	esac
done < "$envfile"
[ -n "$token" ] && [ -n "$timeout" ]
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
printf '36 35 0:41 / / ro,relatime - tmpfs none ro\n' > "$fixture/mountinfo"
printf '36 35 0:42 / %s ro,relatime - tmpfs none ro\n' "$assets" >> "$fixture/mountinfo"
printf 'Inter-|   Receive\n' > "$fixture/dev"
printf ' face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop\n' >> "$fixture/dev"
printf '  lo: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\n' >> "$fixture/dev"
env -i EXA_FAKE_OCI_ASSETS="$assets" EXA_FAKE_OCI_SOCKET="$socket" EXA_FAKE_OCI_STAGING="$staging" \
	EXA_FAKE_OCI_MOUNTINFO="$fixture/mountinfo" EXA_FAKE_OCI_NETDEV="$fixture/dev" \
	EXA_ATTEMPT_TOKEN="$token" EXA_ATTEMPT_COMPLETE_TIMEOUT_MS="$timeout" "$agent" agent plan
`

// buildFakeOCIPrograms builds exaix and exactl with the fake OCI tag into one owner-only directory, writes
// the podman and run-plan-agent stubs beside them, and returns the exaix path and the fake image digest.
func buildFakeOCIPrograms(t *testing.T) (bin, image string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{runtimeProgramName, controllerProgramName} {
		build := exec.CommandContext(t.Context(), "go", "build", "-tags", fakeOCITag,
			"-o", filepath.Join(dir, name), commandPackage)
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, output)
		}
	}
	for name, script := range map[string]string{fakePodmanName: fakePodmanScript, fakePlanAgentName: fakePlanAgent} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	writeTestGitStub(t, dir)
	return filepath.Join(dir, runtimeProgramName), testImage
}

// writeTestGitStub stages a Git wrapper that reports an accepted version and delegates real Git.
func writeTestGitStub(t *testing.T, dir string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(gitPath)
	if err != nil {
		t.Fatalf("resolve host git: %v", err)
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n"+
		"  printf 'git version 2.44.4\\n'\n  exit 0\nfi\nexec %q \"$@\"\n", resolved)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), fakeOCIDirMode); err != nil {
		t.Fatalf("write test git wrapper: %v", err)
	}
}
