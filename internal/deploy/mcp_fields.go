package deploy

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"go.yaml.in/yaml/v4"
)

type mcpFieldSet struct {
	both, stdio, remote map[string]mcpCheck
}

var mcpFieldSets = map[string]mcpFieldSet{
	"claude": {
		both: map[string]mcpCheck{"timeout": wholeNumber(1, maxSafeInteger, true), "alwaysLoad": aBoolean},
		remote: map[string]mcpCheck{"headersHelper": aString, "oauth": members(map[string]mcpCheck{
			"clientId": aString, "scopes": stringThat("a string that is not empty", notEmpty),
			"authServerMetadataUrl": stringThat("an https:// URL", isHTTPSURL), "callbackPort": wholeNumber(1, maxSafeInteger, true),
		})},
	},
	"codex": {
		both: map[string]mcpCheck{
			"environment_id": aString, "startup_timeout_sec": codexSeconds, "startup_timeout_ms": wholeNumber(0, math.MaxInt64, false),
			"tool_timeout_sec": codexSeconds, "required": aBoolean, "startup_readiness": oneOf("connection", "catalog"),
			"supports_parallel_tool_calls": aBoolean, "tool_input_schema_max_bytes": wholeNumber(1, math.MaxInt64, false),
			"omit_tools_from": listOf(oneOf("code_mode", "deferred", "direct")), "default_tools_approval_mode": codexApproval,
			"enabled_tools": listOf(aString), "disabled_tools": listOf(aString), "scopes": listOf(aString),
			"tools": mappingOf(members(map[string]mcpCheck{"approval_mode": codexApproval, "output_token_limit": wholeNumber(1, math.MaxInt64, false)})),
		},
		stdio: map[string]mcpCheck{"cwd": aString, "env_vars": listOf(codexEnvVar)},
		remote: map[string]mcpCheck{
			"auth": oneOf("oauth", "chatgpt", "ema_auth"), "http_headers_helper": stringThat("a string that is not blank", notBlank),
			"oauth": codexOAuth, "oauth_resource": aString,
		},
	},
	"copilot": {
		both:   map[string]mcpCheck{"timeout": wholeNumber(1, math.MaxUint64, true), "tools": listOf(aString)},
		stdio:  map[string]mcpCheck{"cwd": aString},
		remote: map[string]mcpCheck{"oauthClientId": aString, "oauthScopes": kindOf("a list")},
	},
	"antigravity": {
		both: map[string]mcpCheck{
			"disabled": aBoolean, "enabledTools": listOf(orNull(aString)), "disabledTools": listOf(orNull(aString)),
			"tools":          mappingOf(orNull(members(map[string]mcpCheck{"eager": orNull(aBoolean)}))),
			"timeoutSeconds": wholeNumber(math.MinInt64, math.MaxInt64, false),
		},
		stdio: map[string]mcpCheck{"cwd": aString},
		remote: map[string]mcpCheck{
			"oauth":            members(map[string]mcpCheck{"clientId": orNull(aString), "clientSecret": orNull(aString)}),
			"authProviderType": oneOf("google_credentials"),
		},
	},
	"opencode": {
		both:   map[string]mcpCheck{"timeout": wholeNumber(1, maxSafeInteger, true)},
		stdio:  map[string]mcpCheck{"cwd": aString},
		remote: map[string]mcpCheck{"oauth": opencodeOAuth},
	},
}

func addMCPFields(target string, r *ResolvedMCPServer, entry map[string]any) (dropped []string) {
	stdio, kind := r.Transport == "stdio", "remote"
	unused := map[string]bool{"command": r.Command != "", "args": len(r.Args) > 0, "env": len(r.Env) > 0}
	if stdio {
		kind = "stdio"
		unused = map[string]bool{"url": r.URL != "", "headers": len(r.Headers) > 0}
	}
	for _, name := range slices.Sorted(maps.Keys(unused)) {
		if unused[name] {
			dropped = append(dropped, name)
		}
	}
	for _, f := range r.Fields {
		if refusal := mcpFieldRefusal(target, stdio, f); refusal != "" {
			dropped = append(dropped, refusal)
		} else {
			entry[f.Name] = jsonValue(f.Value)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("mcp %q: %s does not take these fields for a %s server, so they are not in %s: %s",
		r.Name, target, kind, mcpConfigPath(target), strings.Join(dropped, ", "))}
}

func mcpFieldRefusal(target string, stdio bool, f manifest.MCPField) string {
	set := mcpFieldSets[target]
	own := set.remote
	if stdio {
		own = set.stdio
	}
	check, known := own[f.Name]
	if !known {
		check, known = set.both[f.Name]
	}
	switch modeled, reserved := manifest.MCPFieldAlias(f.Name); {
	case reserved && modeled == f.Name:
		return fmt.Sprintf("extra.%s (declare it outside extra)", f.Name)
	case modeled != "":
		return fmt.Sprintf("%s (declare it as %s)", f.Name, modeled)
	case !known:
		return f.Name
	}
	problem := check(f.Value)
	if problem == "" && target == "codex" {
		problem = notTOML(f.Value)
	}
	if problem == "" {
		return ""
	}
	return fmt.Sprintf("%s (%s)", f.Name, problem)
}

func writtenMCPFields(target string, current any, recorded []manifest.MCPField) []string {
	entry, _ := current.(map[string]any)
	_, stdio := entry["command"]
	var names []string
	for _, f := range recorded {
		if _, there := entry[f.Name]; there && mcpFieldRefusal(target, stdio, f) == "" {
			names = append(names, f.Name)
		}
	}
	return names
}

func MCPFieldsLeft(root, target, server string, old, now []manifest.MCPField) []manifest.MCPField {
	servers, err := mcpServersIn(root, target)
	entry, _ := servers[server].(map[string]any)
	_, stdio := entry["command"]
	taken := func(f manifest.MCPField) bool {
		if err != nil {
			return mcpFieldRefusal(target, true, f) == "" || mcpFieldRefusal(target, false, f) == ""
		}
		_, there := entry[f.Name]
		return there && mcpFieldRefusal(target, stdio, f) == ""
	}
	var left []manifest.MCPField
	for _, f := range old {
		if taken(f) && !slices.ContainsFunc(now, func(n manifest.MCPField) bool { return n.Name == f.Name && taken(n) }) {
			left = append(left, f)
		}
	}
	return left
}

func mcpConfigPath(target string) string {
	t, _ := mcpRemoveTargetFor(target)
	return t.relPath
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
