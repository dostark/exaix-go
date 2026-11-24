package schemas

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestVerificationCheckPathConfinement(t *testing.T) {
	t.Parallel()
	const schema = "portal_verification.VerificationCheckSchema"

	for _, path := range []string{".", "src", "a/b", "a/../b"} {
		doc := `{"kind":"deno_task","task":"test","path":"` + path + `"}`
		if _, err := decodeAs[VerificationCheck](t, schema, doc); err != nil {
			t.Errorf("path %q must pass: %v", path, err)
		}
	}
	for _, path := range []string{"/etc", "..", "../x", "a/../../b", "a/../.."} {
		assertRejected(t, schema, `{"kind":"deno_task","task":"test","path":"`+path+`"}`, "path must be relative")
	}
}

func TestVerificationCheckForbiddenArgs(t *testing.T) {
	t.Parallel()
	const schema = "portal_verification.VerificationCheckSchema"

	for _, arg := range []string{
		"-A", "--allow-all", "--fix", "-P", "--permission-set", "-RW", "-Ar", "--allow-read",
		"--allow-net=", "-P=x", "--fix=true",
	} {
		assertRejected(t, schema, `{"kind":"deno_task","task":"test","args":["`+arg+`"]}`, "forbidden verification arg")
	}
	for _, arg := range []string{"--allow-read=./src", "--filter=x", "-q", "--coverage", "--quiet", "-v"} {
		if _, err := decodeAs[VerificationCheck](t, schema, `{"kind":"deno_task","task":"test","args":`+
			`["`+arg+`"]}`); err != nil {
			t.Errorf("arg %q must pass: %v", arg, err)
		}
	}
	assertRejected(t, schema, `{"kind":"deno_task","task":"deploy"}`, "task")
	assertRejected(t, schema, `{"kind":"shell","task":"test"}`, "kind")
	assertRejected(t, schema, `{"task":"test"}`, "kind")
}

func TestDenoLintCheckRules(t *testing.T) {
	t.Parallel()
	const schema = "portal_verification.DenoLintCheckSchema"

	got, err := decodeAs[DenoLintCheck](t, schema, `{"kind":"deno_lint"}`)
	wantInclude := []string{"**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts"}
	if err != nil || got.Policy != "unslop" || !slices.Equal(got.Include, wantInclude) ||
		!slices.Equal(got.Exclude, []string{"node_modules/**", "vendor/**"}) {
		t.Fatalf("defaults: %v %+v", err, got)
	}
	assertRejected(t, schema, `{"kind":"deno_lint","policy":"Bad Policy"}`, "policy")
	assertRejected(t, schema, `{"kind":"deno_lint","include":[]}`, "include")
	assertRejected(t, schema, `{"kind":"deno_lint","include":["/abs/**"]}`, "include[0]")
	assertRejected(t, schema, `{"kind":"deno_lint","include":["a/../b"]}`, "include[0]")
	assertRejected(t, schema, `{"kind":"deno_lint","exclude":["\\root"]}`, "exclude[0]")
	assertRejected(t, schema, `{"kind":"deno_lint","include":["a\u0000b"]}`, "include[0]")
	assertRejected(t, schema, `{"kind":"deno_lint","extra":1}`, "unrecognized")
}

func TestPortalVerificationRules(t *testing.T) {
	t.Parallel()
	const schema = "portal_verification.PortalVerificationSchema"

	got, err := decodeAs[PortalVerification](
		t, schema, `{"checks":[{"kind":"deno_lint"},{"kind":"deno_task","task":"fmt"}]}`,
	)
	if err != nil || got.MaxRepairAttempts != 2 || got.CheckTimeoutMs != 300000 ||
		got.OutputMaxChars != 4000 || len(got.Checks) != 2 {
		t.Fatalf("defaults: %v %+v", err, got)
	}
	assertRejected(t, schema, `{"checks":[]}`, "checks")
	assertRejected(t, schema, `{"checks":[{"kind":"deno_lint"}],"max_repair_attempts":6}`, "max_repair_attempts")
	assertRejected(t, schema, `{"checks":[{"kind":"deno_lint"}],"check_timeout_ms":0}`, "check_timeout_ms")
	assertRejected(t, schema, `{"checks":[{"kind":"deno_lint"}],"output_max_chars":0}`, "output_max_chars")
}

func TestPortalPermissionsRules(t *testing.T) {
	t.Parallel()
	const schema = "portal_permissions.PortalPermissionsSchema"

	got, err := decodeAs[PortalPermissions](t, schema, `{"alias":"a","target_path":"/p"}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.DefaultBranch != "main" || len(got.AgentsAllowed) != 1 || got.AgentsAllowed[0] != "*" ||
		len(got.Operations) != 3 || got.Operations[2] != leaf.PortalOperationGit {
		t.Errorf("defaults = %+v", got)
	}
	full := `{"alias":"a","target_path":"/p","description":"d","default_branch":"dev","execution_strategy":` +
		`"worktree",` +
		`"created":"x","agents_allowed":["coder"],"operations":["read"],` +
		`"permissions":[{"resource":"/p/*","action":["read","write"],"conditions":{"timeWindow":{"start":"09:00",` +
		`"end":"17:00"},` +
		`"ipWhitelist":["10.0.0.0/8"],"maxOperations":5}},{"resource":"/q","action":"delete"}],` +
		`"security":{"mode":"hybrid"},"verification":{"checks":[{"kind":"deno_lint"}]},"session_delegate":{"tool":` +
		`"claude-code","gates":["code_changes"]}}`
	authored, err := decodeAs[PortalPermissions](t, schema, full)
	if err != nil {
		t.Fatalf("full document: %v", err)
	}
	assertPortalPermissionProjection(t, authored)
	assertRejected(t, schema, `{"alias":"a"}`, "target_path")
	assertRejected(t, schema, `{"alias":"a","target_path":"/p","operations":["sudo"]}`, "operations[0]")
	assertRejected(
		t,
		schema,
		`{"alias":"a","target_path":"/p","permissions":[{"resource":"r","action":"fly"}]}`,
		"permissions[0].action",
	)
	assertRejected(
		t,
		schema,
		`{"alias":"a","target_path":"/p","permissions":[{"resource":"r","action":["read","fly"]}]}`,
		"permissions[0].action[1]",
	)
	assertRejected(
		t,
		schema,
		`{"alias":"a","target_path":"/p","permissions":[{"resource":"r","action":"read","conditions":{"maxOperations":`+
			`0}}]}`,
		"maxOperations",
	)
	assertRejected(t, schema, `{"alias":"a","target_path":"/p","security":{"mode":"open"}}`, "security.mode")
	assertRejected(t, schema, `{"alias":"a","target_path":"/p","verification":{"checks":[]}}`, "verification.checks")
}

func assertPortalPermissionProjection(t *testing.T, got PortalPermissions) {
	t.Helper()
	want := []PortalPermission{
		{Resource: "/p/*", Actions: []leaf.PermissionAction{"read", "write"}, Conditions: Set(PermissionConditions{
			TimeStart: Set("09:00"), TimeEnd: Set("17:00"), IPWhitelist: Set([]string{"10.0.0.0/8"}),
			MaxOperations: Set(5.0),
		})},
		{Resource: "/q", Actions: []leaf.PermissionAction{"delete"}},
	}
	if got.Alias != "a" || got.TargetPath != "/p" || got.Description != Set("d") ||
		got.DefaultBranch != "dev" || got.ExecutionStrategy != Set(leaf.PortalExecutionStrategy("worktree")) ||
		got.Created != Set("x") || !slices.Equal(got.AgentsAllowed, []string{"coder"}) ||
		!slices.Equal(got.Operations, []leaf.PortalOperation{"read"}) ||
		!reflect.DeepEqual(got.Permissions, Set(want)) {
		t.Errorf("permissions = %+v, want %+v and the authored portal fields", got, want)
	}
	if !got.Security.IsSet() || got.Security.Value.Mode != "hybrid" || !got.Verification.IsSet() ||
		!got.SessionDelegate.IsSet() {
		t.Errorf("portal policy sections = %+v", got)
	}
}

func TestOpencodeConfigRules(t *testing.T) {
	t.Parallel()
	const schema = "opencode_config.OpencodeConfigSchema"

	valid := `{"agent":{"build":{"edit":{"*":"ask"},"external_directory":{"*":"deny"},"bash":{"git *":"allow"}}},` +
		`"mcp":{"exaix":{"type":"remote","url":"http://x","oauth":false,"headers":{"a":"b"}}}}`
	want := OpencodeConfig{
		Agent: map[string]OpencodeAgentPermission{"build": {
			Edit: map[string]string{"*": "ask"}, ExternalDirectory: map[string]string{"*": "deny"},
			Bash: map[string]string{"git *": "allow"},
		}},
		MCP: Set(map[string]OpencodeRemoteServer{"exaix": {URL: "http://x", Headers: map[string]string{"a": "b"}}}),
	}
	got, err := decodeAs[OpencodeConfig](t, schema, valid)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("opencode config = %+v, want %+v, error %v", got, want, err)
	}
	empty, err := decodeAs[OpencodeConfig](t, schema, `{"agent":{}}`)
	if err != nil || empty.Agent == nil || len(empty.Agent) != 0 || !empty.MCP.IsAbsent() {
		t.Errorf("empty agent map = %+v, error %v", empty, err)
	}
	assertRejected(t, schema, `{}`, "agent")
	assertRejected(
		t, schema, strings.Replace(valid, `"edit":{"*":"ask"}`, `"edit":{"*":"maybe"}`, 1), "agent.build.edit",
	)
	assertRejected(t, schema, strings.Replace(valid, `"bash":{"git *":"allow"}`, `"x":1`, 1), "agent.build.bash")
	assertRejected(t, schema, strings.Replace(valid, `"oauth":false`, `"oauth":true`, 1), "mcp.exaix.oauth")
	assertRejected(t, schema, strings.Replace(valid, `"type":"remote"`, `"type":"local"`, 1), "mcp.exaix.type")
	assertRejected(
		t, schema, strings.Replace(valid, `"headers":{"a":"b"}`, `"headers":{"a":1}`, 1), "mcp.exaix.headers.a",
	)
}
