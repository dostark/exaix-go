package schemas

import "github.com/dostark/exaix-go/internal/leaf"

const (
	// Defaults.
	defaultMCPEnabled      = true
	defaultMCPServerName   = "exaix"
	defaultMCPVersion      = "1.0.0"
	defaultMCPAuthTokenEnv = "MCP_AUTH_TOKEN" //nolint:gosec // Environment variable name, not a credential.

	// MCP server.
	defaultMCPAuthExpirySec = 3153600000
)

func defaultMCPConfig() MCPConfig {
	return MCPConfig{
		Enabled:                defaultMCPEnabled,
		Transport:              leaf.MCPTransportStdio,
		ServerName:             defaultMCPServerName,
		Version:                defaultMCPVersion,
		RequireAuth:            false,
		AuthTokenEnv:           defaultMCPAuthTokenEnv,
		AuthTokenExpirySeconds: defaultMCPAuthExpirySec,
	}
}

func decodeMCPConfig(val Value, fallback MCPConfig, base Path, issues []Issue) (MCPConfig, []Issue) {
	known := []string{
		keyEnabled, keyTransport, "server_name", keyVersion,
		"require_auth", "auth_token_env", "auth_token_expiry_seconds",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Transport, issues = optionalEnumDefault(
		kept, keyTransport, out.Transport, leaf.ParseMCPTransportType, base, issues,
	)
	out.ServerName, issues = optionalStringDefault(kept, "server_name", out.ServerName, base, issues)
	out.Version, issues = optionalStringDefault(kept, keyVersion, out.Version, base, issues)
	out.RequireAuth, issues = optionalBool(kept, "require_auth", out.RequireAuth, base, issues)
	out.AuthTokenEnv, issues = optionalStringDefault(kept, "auth_token_env", out.AuthTokenEnv, base, issues)
	out.AuthTokenExpirySeconds, issues = optionalIntDefault(
		kept, "auth_token_expiry_seconds", out.AuthTokenExpirySeconds, minInt(1), base, issues,
	)
	return out, issues
}

// MCPConfig holds the [mcp] configuration section.
type MCPConfig struct {
	Enabled                bool
	Transport              leaf.MCPTransportType
	ServerName             string
	Version                string
	RequireAuth            bool
	AuthTokenEnv           string
	AuthTokenExpirySeconds int
}

func decodeMCPConfigValue(val Value, base Path) (MCPConfig, error) {
	cfg, issues := decodeMCPConfig(val, defaultMCPConfig(), base, nil)
	if len(issues) > 0 {
		return MCPConfig{}, &ValidationError{Issues: issues}
	}
	return cfg, nil
}
