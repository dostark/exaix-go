package schemas

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestMCPRequestRetainsAuthoredPortalAndRoleClaims(t *testing.T) {
	t.Parallel()

	args, err := decodeAs[MCPToolArgs](t, "mcp.ReadFileToolArgsSchema",
		`{"portal":"tenant-b-portal","path":"a.txt","agent_role":"tenant-b-admin"}`)
	if err != nil {
		t.Fatalf("a valid request must decode: %v", err)
	}
	if args.Claims.Portal.Value != "tenant-b-portal" || args.Claims.AgentRole != "tenant-b-admin" {
		t.Errorf("claims = %+v, want the supplied names kept as claims", args.Claims)
	}
	if args.Args["path"].Text != "a.txt" {
		t.Errorf("args = %+v", args.Args)
	}
}

func TestSchemaExportNamesExcludeAuthorityTerms(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, testFileSuffix) {
			continue
		}
		assertNoAuthorityNames(t, name)
	}
}

func assertNoAuthorityNames(t *testing.T, name string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	for _, decl := range file.Decls {
		for _, id := range declaredNames(decl) {
			if id.IsExported() && namesAuthority(id.Name) {
				t.Errorf("%s declares %s: schema names describe claims", name, id.Name)
			}
		}
	}
}

func declaredNames(decl ast.Decl) []*ast.Ident {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return []*ast.Ident{d.Name}
	case *ast.GenDecl:
		var names []*ast.Ident
		for _, spec := range d.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok {
				names = append(names, ts.Name)
			}
		}
		return names
	}
	return nil
}

func namesAuthority(name string) bool {
	for _, word := range []string{"Principal", "Permit", "Trusted", "Authenticated"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

func TestMCPRequestOverTheLimitIsRejected(t *testing.T) {
	t.Parallel()

	oversize := `{"portal":"p","path":"` + strings.Repeat("x", 2048) + `"}`
	want := make(map[string]bool)
	for _, c := range mcpArgumentFixtures() {
		want["mcp."+c.schema+"ToolArgsSchema"] = true
	}
	got := make(map[string]bool)
	for name, decode := range Decoders() {
		if !strings.HasPrefix(name, "mcp.") || !strings.HasSuffix(name, "ToolArgsSchema") {
			continue
		}
		got[name] = true
		_, err := decode([]byte(oversize), Limits{MaxDocumentBytes: 512})
		var verr *ValidationError
		if !errors.As(err, &verr) || len(verr.Issues) == 0 || verr.Issues[0].Code != IssueLimitExceeded {
			t.Errorf("%s: error = %v, want a limit_exceeded issue", name, err)
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("MCP argument schemas: got %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

func TestMCPToolArgsDefaultsAndRejections(t *testing.T) {
	t.Parallel()

	type tc struct{ schema, raw, want string }
	rejected := []tc{
		{"ReadFile", `{"portal":"","path":"a"}`, "portal"},
		{"ReadFile", `{"portal":"p","path":""}`, "path"},
		{"ReadFile", `{"portal":"p","path":"a","agent_role":""}`, "agent_role"},
		{"ReadFile", `{"path":"a"}`, "portal"},
		{"WriteFile", `{"portal":"p","path":"a"}`, "content"},
		{"GitCreateBranch", `{"portal":"p","branch":"main"}`, "branch"},
		{"GitCommit", `{"portal":"p","message":""}`, "message"},
		{"GitStatus", `{"portal":"p","format":"pretty"}`, "format"},
		{"GitLog", `{"portal":"p","max_count":0}`, "max_count"},
		{"GitLog", `{"portal":"p","skip":-1}`, "skip"},
		{"GitLog", `{"portal":"p","format":"xml"}`, "format"},
		{"GitWorktree", `{"portal":"p","action":"add"}`, "path"},
		{"GitWorktree", `{"portal":"p","action":"explode"}`, "action"},
		{"PatchFile", `{"portal":"p","path":"a","search":"","replace":""}`, "search"},
		{"MoveFile", `{"portal":"p","from":"a"}`, "to"},
		{"CreateRequest", `{"description":""}`, "description"},
		{"ListPlans", `{"status":"someday"}`, "status"},
		{"ApprovePlan", `{}`, "plan_id"},
		{"QueryJournal", `{"limit":0}`, "limit"},
		{"RunCommand", `{"portal":"p","command":"ls","args":[1]}`, "args[0]"},
		{"SearchFiles", `{"portal":"p"}`, "pattern"},
		{"PortalSymbols", `{"portal":"p","kind":"widget"}`, "kind"},
		{"QuerySymbolReferences", `{"portal":"p","symbol":"s","direction":"sideways"}`, "direction"},
	}
	for _, c := range rejected {
		assertRejected(t, "mcp."+c.schema+"ToolArgsSchema", c.raw, c.want)
	}
	for _, c := range mcpArgumentFixtures() {
		t.Run(c.schema+" "+c.raw, func(t *testing.T) {
			t.Parallel()
			assertMCPAuthoredProjection(t, c)
		})
	}
}

type mcpArgumentFixture struct{ schema, raw string }

func mcpArgumentFixtures() []mcpArgumentFixture {
	return []mcpArgumentFixture{
		{"ReadFile", `{"portal":"p","path":"a"}`},
		{"WriteFile", `{"portal":"p","path":"a","content":""}`},
		{"ListDirectory", `{"portal":"p"}`},
		{"GitCreateBranch", `{"portal":"p","branch":"feat/x","track":"origin/x","force":true}`},
		{"GitCommit", `{"portal":"p","message":"m","files":["a"],"amend":true}`},
		{"GitStatus", `{"portal":"p"}`},
		{"GitLog", `{"portal":"p","ref":"main","max_count":5,"format":"oneline","custom_format":"%h"}`},
		{"GitWorktree", `{"portal":"p","action":"list"}`},
		{"GitWorktree", `{"portal":"p","action":"add","path":"../w","branch":"b"}`},
		{"PatchFile", `{"portal":"p","path":"a","search":"s","replace":""}`},
		{"DeleteFile", `{"portal":"p","path":"a"}`},
		{"MoveFile", `{"portal":"p","from":"a","to":"b"}`},
		{"CreateDirectory", `{"portal":"p","path":"d"}`},
		{"CreateRequest", `{"description":"d"}`},
		{"ListPlans", `{"status":"review"}`},
		{"ApprovePlan", `{"plan_id":"x"}`},
		{"QueryJournal", `{}`},
		{"RunCommand", `{"portal":"p","command":"ls","args":["-l"]}`},
		{"SearchFiles", `{"portal":"p","pattern":"*.go"}`},
		{"PortalSymbols", `{"portal":"p","kind":"function","limit":3}`},
		{"QuerySymbolReferences", `{"portal":"p","symbol":"s","direction":"referenced_by"}`},
	}
}

func assertMCPAuthoredProjection(t *testing.T, c mcpArgumentFixture) {
	t.Helper()
	got, err := decodeAs[MCPToolArgs](t, "mcp."+c.schema+"ToolArgsSchema", c.raw)
	if err != nil {
		t.Fatal(err)
	}
	var authored map[string]any
	if err := json.Unmarshal([]byte(c.raw), &authored); err != nil {
		t.Fatal(err)
	}
	wantPortal := Absent[string]()
	if portal, ok := authored["portal"].(string); ok {
		wantPortal = Set(portal)
	}
	delete(authored, "portal")
	if got.Claims.Portal != wantPortal || got.Claims.AgentRole != "system" {
		t.Errorf("claims = %+v, want authored portal %v and system role", got.Claims, wantPortal)
	}
	for key, want := range authored {
		if actual := valueToAny(got.Args[key]); !reflect.DeepEqual(actual, want) {
			t.Errorf("argument %s: got %#v, want %#v", key, actual, want)
		}
	}
}

func TestMCPToolArgsFillDefaults(t *testing.T) {
	t.Parallel()

	log, err := decodeAs[MCPToolArgs](t, "mcp.GitLogToolArgsSchema", `{"portal":"p"}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if log.Claims.AgentRole != "system" || log.Args["max_count"].Number != "50" ||
		log.Args["format"].Text != string(leaf.GitLogOneline) || log.Args["no_merges"].Bool {
		t.Errorf("defaults = %+v", log)
	}
	req, err := decodeAs[MCPToolArgs](t, "mcp.CreateRequestToolArgsSchema", `{"description":"d"}`)
	if err != nil || req.Claims.Portal.IsSet() || req.Args["agent"].Text != "default" {
		t.Errorf("create_request defaults: %v %+v", err, req)
	}
}

func TestMCPConfigAndResponseDecoders(t *testing.T) {
	t.Parallel()

	cfg, err := decodeAs[MCPConfig](t, "mcp.MCPConfigSchema", `{}`)
	if err != nil || cfg.ServerName != "exaix" || cfg.RequireAuth || cfg.Transport != leaf.MCPTransportStdio {
		t.Errorf("config defaults: %v %+v", err, cfg)
	}
	assertRejected(t, "mcp.MCPConfigSchema", `{"auth_token_expiry_seconds":0}`, "auth_token_expiry_seconds")
	assertRejected(t, "mcp.MCPConfigSchema", `{"transport":"carrier-pigeon"}`, "transport")

	ok := `{"content":[{"type":"text","text":"hi"},{"type":"exaix_structured_data","data":{"a":[1,null]}}],"isError":` +
		`false}`
	response, err := decodeAs[MCPToolResponse](t, "mcp.MCPToolResponseSchema", ok)
	if err != nil || len(response.Content) != 2 || response.IsError != Set(false) ||
		response.Content[0].Type != "text" || response.Content[0].Text != "hi" ||
		response.Content[1].Type != "exaix_structured_data" {
		t.Fatalf("response = %+v, error %v", response, err)
	}
	assertReportValue(t, Set(response.Content[1].Data), `{"a":[1,null]}`)
	assertRejected(t, "mcp.MCPToolResponseSchema", `{"content":[{"type":"image","text":"x"}]}`, "content[0].type")
	assertRejected(t, "mcp.MCPToolResponseSchema", `{"content":[{"type":"text"}]}`, "content[0].text")
	assertRejected(t, "mcp.MCPToolResponseSchema", `{"content":[{"type":"exaix_structured_data"}]}`, "content[0].data")
	assertRejected(t, "mcp.MCPToolResponseSchema", `{}`, "content")
}

func TestStep9DecodersRegistered(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "port", "inventory", "schemas.json"))
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	var inv struct {
		Entries []struct {
			Step     int `json:"step"`
			Evidence struct {
				Decoder string `json:"decoder"`
			} `json:"evidence"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatalf("parse inventory: %v", err)
	}
	decoders := Decoders()
	checked := 0
	for _, entry := range inv.Entries {
		if entry.Step != 9 {
			continue
		}
		checked++
		if _, ok := decoders[entry.Evidence.Decoder]; !ok {
			t.Errorf("Step 9 decoder %q is not registered in Decoders()", entry.Evidence.Decoder)
		}
	}
	if checked == 0 {
		t.Fatal("inventory contains zero Step 9 entries")
	}
}
