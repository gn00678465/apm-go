package deploy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"go.yaml.in/yaml/v4"
)

type mcpFieldSet struct {
	both, stdio, remote map[string]string
}

var mcpFieldSets = map[string]mcpFieldSet{
	"claude": {
		both:   map[string]string{"timeout": "a number", "alwaysLoad": "a boolean"},
		remote: map[string]string{"headersHelper": "a string", "oauth": "a mapping"},
	},
	"codex": {
		both: map[string]string{
			"environment_id": "a string", "startup_timeout_sec": "a number", "startup_timeout_ms": "a number",
			"tool_timeout_sec": "a number", "required": "a boolean", "startup_readiness": "a string",
			"supports_parallel_tool_calls": "a boolean", "tool_input_schema_max_bytes": "a number",
			"omit_tools_from": "a list", "default_tools_approval_mode": "a string", "enabled_tools": "a list",
			"disabled_tools": "a list", "scopes": "a list", "tools": "a mapping",
		},
		stdio:  map[string]string{"cwd": "a string", "env_vars": "a list"},
		remote: map[string]string{"auth": "a string", "http_headers_helper": "a string", "oauth": "a mapping", "oauth_resource": "a string"},
	},
	"copilot": {
		both:   map[string]string{"timeout": "a number", "tools": "a list"},
		stdio:  map[string]string{"cwd": "a string"},
		remote: map[string]string{"oauthClientId": "a string", "oauthScopes": "a list"},
	},
	"antigravity": {
		both: map[string]string{
			"disabled": "a boolean", "enabledTools": "a list", "disabledTools": "a list",
			"tools": "a mapping", "timeoutSeconds": "a number",
		},
		stdio:  map[string]string{"cwd": "a string"},
		remote: map[string]string{"oauth": "a mapping", "authProviderType": "a string"},
	},
	"opencode": {
		both:   map[string]string{"timeout": "a number"},
		stdio:  map[string]string{"cwd": "a string"},
		remote: map[string]string{"oauth": "a mapping"},
	},
}

func addMCPFields(target string, r *ResolvedMCPServer, entry map[string]any) (dropped []string) {
	set, kind := mcpFieldSets[target], "remote"
	own := set.remote
	unused := map[string]bool{"command": r.Command != "", "args": len(r.Args) > 0, "env": len(r.Env) > 0}
	if r.Transport == "stdio" {
		own, kind = set.stdio, "stdio"
		unused = map[string]bool{"url": r.URL != "", "headers": len(r.Headers) > 0}
	}
	for _, name := range slices.Sorted(maps.Keys(unused)) {
		if unused[name] {
			dropped = append(dropped, name)
		}
	}
	for _, f := range r.Fields {
		want, known := own[f.Name]
		if !known {
			want, known = set.both[f.Name]
		}
		modeled, reserved := manifest.MCPFieldAlias(f.Name)
		got := manifest.NodeKind(f.Value)
		switch {
		case reserved && modeled == f.Name:
			dropped = append(dropped, fmt.Sprintf("extra.%s (declare it outside extra)", f.Name))
		case reserved && modeled != "":
			dropped = append(dropped, fmt.Sprintf("%s (declare it as %s)", f.Name, modeled))
		case !known:
			dropped = append(dropped, f.Name)
		case want != got && !(target == "opencode" && f.Name == "oauth" && f.Value.Value == "false"):
			dropped = append(dropped, fmt.Sprintf("%s (%s, not %s)", f.Name, want, got))
		case target == "codex" && holdsNull(f.Value):
			dropped = append(dropped, f.Name+" (TOML has no null)")
		default:
			entry[f.Name] = jsonValue(f.Value)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("mcp %q: %s does not take these fields for a %s server, so they are not in %s: %s",
		r.Name, target, kind, mcpConfigPath(target), strings.Join(dropped, ", "))}
}

func mcpConfigPath(target string) string {
	t, _ := mcpRemoveTargetFor(target)
	return t.relPath
}

func holdsNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null" || slices.ContainsFunc(n.Content, holdsNull)
}

func orderedNodeValue(n *yaml.Node) any {
	switch n.Kind {
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			out = append(out, orderedNodeValue(c))
		}
		return out
	case yaml.MappingNode:
		out := newOrderedObject()
		for i := 0; i+1 < len(n.Content); i += 2 {
			out.set(jsonKey(n.Content[i]), orderedNodeValue(n.Content[i+1]))
		}
		return out
	}
	return jsonValue(n)
}
