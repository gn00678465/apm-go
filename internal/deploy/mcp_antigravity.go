package deploy

import (
	"github.com/apm-go/apm/internal/manifest"
)

func (a *antigravityAdapter) MCPResolveMode() manifest.ResolveMode { return manifest.ResolveBake }

func (a *antigravityAdapter) mcpEntries(prims []Primitive) (map[string]map[string]any, []string) {
	return buildMCPEntries("antigravity", prims, manifest.ResolveBake, manifest.PosEnvDict, manifest.ResolveBake, antigravityMCPEntry)
}

func (a *antigravityAdapter) WriteMCP(prims []Primitive, projectDir string) ([]string, []string, []string, error) {
	entries, diags := a.mcpEntries(prims)
	if len(prims) == 0 {
		return nil, nil, diags, nil
	}
	keepPrimOrder(prims, entries, "env", "headers")
	relPath := ".agents/mcp_config.json"
	if err := writeOrderedMCP(projectDir, relPath, "mcpServers", entries, consideredNames(prims, entries), primNames(prims), antigravityMCPFile); err != nil {
		return nil, nil, diags, err
	}
	return []string{relPath}, entryNames(entries), diags, nil
}

// antigravityMCPKeyOrder: stdio is command, env, args; remote is the URL,
// then headers (adapters/client/gemini.py:153-205).
var antigravityMCPKeyOrder = []string{"command", "env", "args", "serverUrl", "headers"}

func antigravityMCPEntry(r *ResolvedMCPServer) (map[string]any, bool, string) {
	if r.Transport == "sse" {
		return nil, false, "SSE transport is not supported by antigravity; skipped"
	}
	if r.Transport == "stdio" {
		// args is always written, [] when there is none (gemini.py:166).
		args := r.Args
		if args == nil {
			args = []string{}
		}
		e := map[string]any{"command": r.Command, "args": args}
		if len(r.Env) > 0 {
			e["env"] = r.Env
		}
		return e, true, ""
	}
	e := map[string]any{"serverUrl": r.URL}
	if len(r.Headers) > 0 {
		e["headers"] = r.Headers
	}
	return e, true, ""
}
