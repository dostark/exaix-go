package schemas

const (
	// Config keys.
	keyEditPerm          = "edit"
	keyExternalDirectory = "external_directory"
	keyBash              = "bash"
	keyOAuth             = "oauth"
	keyURL               = "url"
	keyHeadersMap        = "headers"

	// Names.
	opencodeRemoteType = "remote"
)

// OpencodeAgentPermission holds the glob permissions of one OpenCode agent.
type OpencodeAgentPermission struct {
	Edit              map[string]string
	ExternalDirectory map[string]string
	Bash              map[string]string
}

// OpencodeRemoteServer is one remote MCP server entry of an OpenCode config.
type OpencodeRemoteServer struct {
	URL     string
	Headers map[string]string
}

// OpencodeConfig is the OpenCode config file that Exaix writes for a delegated session.
type OpencodeConfig struct {
	Agent map[string]OpencodeAgentPermission
	MCP   Field[map[string]OpencodeRemoteServer]
}

func registerOpencodeConfigDecoders(registry map[string]Decoder) {
	registry["opencode_config.OpencodeConfigSchema"] = structuredDecoder(decodeOpencodeConfigValue)
}

func decodeGlobPermissions(val Value, base Path) (map[string]string, error) {
	if val.Kind != KindMap {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}}
	}
	var issues []Issue
	out := make(map[string]string, len(val.Fields))
	for _, glob := range sortedKeys(val.Fields) {
		item := val.Fields[glob]
		perm, err := parseEnumField(item, base.Append(KeySeg(glob)), ParseOpencodePermissionValue)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out[glob] = string(perm)
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeOpencodeAgentValue(val Value, base Path) (OpencodeAgentPermission, error) {
	known := []string{keyEditPerm, keyExternalDirectory, keyBash}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpencodeAgentPermission{}, &ValidationError{Issues: issues}
	}
	var out OpencodeAgentPermission
	out.Edit, issues = decodeRequiredObject(kept, keyEditPerm, base, decodeGlobPermissions, issues)
	out.ExternalDirectory, issues = decodeRequiredObject(
		kept, keyExternalDirectory, base, decodeGlobPermissions, issues,
	)
	out.Bash, issues = decodeRequiredObject(kept, keyBash, base, decodeGlobPermissions, issues)
	if len(issues) > 0 {
		return OpencodeAgentPermission{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeOpencodeRemoteValue(val Value, base Path) (OpencodeRemoteServer, error) {
	known := []string{keyType, keyURL, keyOAuth, keyHeadersMap}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpencodeRemoteServer{}, &ValidationError{Issues: issues}
	}
	var out OpencodeRemoteServer
	if tv, ok := kept[keyType]; !ok || tv.Kind != KindString || tv.Text != opencodeRemoteType {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyType)), Code: IssueInvalidValue, Message: "expected " + opencodeRemoteType,
		})
	}
	out.URL, issues = requireString(kept, keyURL, base, issues)
	if ov, ok := kept[keyOAuth]; !ok || ov.Kind != KindBool || ov.Bool {
		issues = append(
			issues, Issue{Path: base.Append(KeySeg(keyOAuth)), Code: IssueInvalidValue, Message: "expected false"},
		)
	}
	out.Headers, issues = requireNonEmptyOrEmptyStringMap(kept, keyHeadersMap, base, issues)
	if len(issues) > 0 {
		return OpencodeRemoteServer{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// requireNonEmptyOrEmptyStringMap reads a required object whose values are strings of any length.
func requireNonEmptyOrEmptyStringMap(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]string, []Issue) {
	if _, ok := fields[key]; !ok {
		return nil, append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedObject,
		})
	}
	return optionalStringMap(fields, key, base, issues)
}

func decodeOpencodeMapValue[T any](decode func(Value, Path) (T, error)) func(Value, Path) (map[string]T, error) {
	return func(val Value, base Path) (map[string]T, error) {
		if val.Kind != KindMap {
			return nil, &ValidationError{
				Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
			}
		}
		var issues []Issue
		out := make(map[string]T, len(val.Fields))
		for _, name := range sortedKeys(val.Fields) {
			item := val.Fields[name]
			parsed, err := decode(item, base.Append(KeySeg(name)))
			if err != nil {
				issues = append(issues, extractIssues(err)...)
				continue
			}
			out[name] = parsed
		}
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return out, nil
	}
}

func decodeOpencodeConfigValue(val Value, base Path) (OpencodeConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyAgent, keyMCP}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpencodeConfig{}, &ValidationError{Issues: issues}
	}
	var out OpencodeConfig
	out.Agent, issues = decodeRequiredObject(
		kept, keyAgent, base, decodeOpencodeMapValue(decodeOpencodeAgentValue), issues,
	)
	out.MCP, issues = optionalDecoded(kept, keyMCP, base, decodeOpencodeMapValue(decodeOpencodeRemoteValue), issues)
	if len(issues) > 0 {
		return OpencodeConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
