package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// mcpRemoveTarget describes one MCP config file's removal shape: the target
// that writes it, the name the Oracle's stale cleanup gives it in its output
// (integration/mcp_integrator.py:705-965), the path (relative to the deploy
// root, forward-slash form), the top-level key servers live under, whether
// the file is TOML (else JSON), and the permission writeMergedMCP*/
// writeFileWithPerm enforces on rewrite. Every field here mirrors the
// corresponding target's WriteMCP exactly (mcp_claude.go/mcp_codex.go/
// mcp_copilot.go/mcp_antigravity.go/mcp_opencode.go), so removal and install
// never diverge on where a server lives.
type mcpRemoveTarget struct {
	target  string
	label   string
	relPath string
	topKey  string
	isTOML  bool
	perm    os.FileMode
	// ordered is set for a file written through writeOrderedMCP.
	ordered *orderedMCPFile
}

var mcpRemoveTargets = []mcpRemoveTarget{
	{target: "claude", label: ".mcp.json", relPath: ".mcp.json", topKey: "mcpServers", ordered: &claudeMCPFile},
	{target: "codex", label: "Codex CLI config", relPath: ".codex/config.toml", topKey: "mcp_servers", isTOML: true, ordered: &codexMCPFile},
	{target: "copilot", label: "Copilot CLI config", relPath: ".github/mcp-config.json", topKey: "mcpServers", perm: 0644},
	{target: "antigravity", label: "Antigravity MCP config", relPath: ".agents/mcp_config.json", topKey: "mcpServers", ordered: &antigravityMCPFile},
	{target: "opencode", label: "OpenCode MCP config", relPath: "opencode.json", topKey: "mcp", perm: 0600},
}

const userCopilotMCPPath = ".copilot/mcp-config.json"

func RemoveMCPServersFromTargets(projectDir string, serverNames []string, recorded map[string]map[string]bool) (diags []string, failed error) {
	for _, t := range mcpRemoveTargets {
		present, err := MCPServersIn(projectDir, t.target)
		if err != nil {
			writes, rest := SplitWriteErrors(err)
			owned := slices.ContainsFunc(serverNames, func(name string) bool { return recorded[t.target][name] })
			if rest == nil && owned {
				failed = errors.Join(failed, writes[0])
			} else {
				diags = append(diags, fmt.Sprintf("mcp uninstall %s: %v", t.relPath, err))
			}
			continue
		}
		var names []string
		for _, name := range serverNames {
			switch {
			case !present[name]:
			case recorded[t.target][name]:
				names = append(names, name)
			default:
				diags = append(diags, fmt.Sprintf("keeping MCP server %q in %s: apm.lock.yaml does not record that apm-go wrote it there", name, t.relPath))
			}
		}
		if len(names) == 0 {
			continue
		}
		if _, err := removeMCPServers(projectDir, t, names); err != nil {
			writes, rest := SplitWriteErrors(err)
			for _, w := range writes {
				failed = errors.Join(failed, w)
			}
			if rest != nil {
				diags = append(diags, fmt.Sprintf("mcp uninstall %s: %v", t.relPath, rest))
			}
		}
	}
	return diags, failed
}

func MCPTargets() []string {
	targets := make([]string, len(mcpRemoveTargets))
	for i, t := range mcpRemoveTargets {
		targets[i] = t.target
	}
	return targets
}

func MCPServersIn(root, target string) (map[string]bool, error) {
	servers, err := mcpServersIn(root, target)
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(servers))
	for name := range servers {
		present[name] = true
	}
	return present, nil
}

func OracleCopilotMCPServersIn(root string) (map[string]bool, error) {
	doc, err := readExistingMCPRoot(root, ".github/mcp.json", false)
	if err != nil {
		return nil, err
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	present := make(map[string]bool, len(servers))
	for name := range servers {
		present[name] = true
	}
	return present, nil
}

func mcpServersIn(root, target string) (map[string]any, error) {
	t, ok := mcpRemoveTargetFor(target)
	if !ok {
		return nil, nil
	}
	doc, err := readExistingMCPRoot(root, t.relPath, t.isTOML)
	if err != nil {
		return nil, err
	}
	servers, _ := doc[t.topKey].(map[string]any)
	return servers, nil
}

// MCPConfigLabel is the name the Oracle's stale cleanup gives target's MCP
// config file, or "" when target writes none.
func MCPConfigLabel(target string) string {
	if t, ok := mcpRemoveTargetFor(target); ok {
		return t.label
	}
	return ""
}

func RemoveStaleMCPServers(root, target string, names []string) ([]string, error) {
	t, ok := mcpRemoveTargetFor(target)
	if !ok || len(names) == 0 {
		return nil, nil
	}
	if err := refuseSymlinkedMCPConfig(root, t); err != nil {
		return nil, err
	}
	removed, err := removeMCPServers(root, t, names)
	if err != nil {
		return nil, fmt.Errorf("MCP cleanup failed for %s: %v. Check the config path and permissions, then retry.", t.label, err)
	}
	return removed, nil
}

func RefuseSymlinkedMCPConfig(root, target string) error {
	if t, ok := mcpRemoveTargetFor(target); ok {
		return refuseSymlinkedMCPConfig(root, t)
	}
	return nil
}

func mcpRemoveTargetFor(target string) (mcpRemoveTarget, bool) {
	for _, t := range mcpRemoveTargets {
		if t.target == target {
			return t, true
		}
	}
	return mcpRemoveTarget{}, false
}

func refuseSymlinkedMCPConfig(root string, t mcpRemoveTarget) error {
	parts := strings.Split(t.relPath, "/")
	for i := range parts {
		info, err := os.Lstat(filepath.Join(root, filepath.Join(parts[:i+1]...)))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		// The Oracle counts a path it cannot inspect as a symlink.
		if err == nil && info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		abs, absErr := filepath.Abs(filepath.Join(root, filepath.FromSlash(t.relPath)))
		if absErr != nil {
			abs = filepath.Join(root, filepath.FromSlash(t.relPath))
		}
		return fmt.Errorf("Refusing to clean symlinked MCP config: %s (%s). Replace the symlink with a regular file or directory, then retry.", t.label, abs)
	}
	return nil
}

// removeMCPServers writes t's config file without names and returns the
// ones it had, sorted; a file with none of them is not written.
func removeMCPServers(root string, t mcpRemoveTarget, names []string) ([]string, error) {
	doc, err := readExistingMCPRoot(root, t.relPath, t.isTOML)
	if err != nil {
		return nil, err
	}
	existing, _ := doc[t.topKey].(map[string]any)
	considered := make(map[string][]string, len(names))
	var present []string
	for _, name := range names {
		_, seen := considered[name]
		if _, ok := existing[name]; ok && !seen {
			present = append(present, name)
		}
		considered[name] = nil
	}
	if len(present) == 0 {
		return nil, nil
	}
	sort.Strings(present)

	entries := map[string]map[string]any{}
	if t.ordered != nil {
		err = writeOrderedMCP(root, t.relPath, t.topKey, entries, considered, nil, *t.ordered)
	} else {
		err = writeMergedMCPJSON(root, t.relPath, t.topKey, entries, considered, t.perm)
	}
	if err != nil {
		return nil, err
	}
	return present, nil
}
