package main

import (
	"os"
	"sort"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/ux"
)

// staleMCPRemoval is the servers to take out of one target's MCP config.
type staleMCPRemoval struct {
	target string
	names  []string
}

func staleMCPRemovals(targets, declared []string, existingLock *lockfile.Lockfile) []staleMCPRemoval {
	if existingLock == nil {
		return nil
	}
	var active []string
	isActive := map[string]bool{}
	for _, t := range targets {
		if deploy.MCPConfigLabel(t) != "" && !isActive[t] {
			isActive[t] = true
			active = append(active, t)
		}
	}
	sort.Strings(active)
	recorded := make([]string, 0, len(existingLock.MCPTargetServers))
	for t := range existingLock.MCPTargetServers {
		if deploy.MCPConfigLabel(t) != "" {
			recorded = append(recorded, t)
		}
	}
	sort.Strings(recorded)

	var out []staleMCPRemoval
	add := func(target string, names []string) {
		if len(names) > 0 {
			out = append(out, staleMCPRemoval{target: target, names: names})
		}
	}
	if len(declared) == 0 {
		old := stringSet(existingLock.MCPServers)
		for _, t := range recorded {
			var names []string
			for _, name := range existingLock.MCPTargetServers[t] {
				if old[name] {
					names = append(names, name)
				}
			}
			add(t, names)
		}
		return out
	}
	for _, t := range recorded {
		if !isActive[t] {
			add(t, existingLock.MCPTargetServers[t])
		}
	}
	kept := stringSet(declared)
	var stale []string
	for _, name := range existingLock.MCPServers {
		if !kept[name] {
			stale = append(stale, name)
		}
	}
	written := recordedMCP(existingLock)
	for _, t := range active {
		var names []string
		for _, name := range stale {
			if written[t][name] {
				names = append(names, name)
			}
		}
		add(t, names)
	}
	return out
}

func stringSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// cleanStaleMCPServers removes from the MCP config files under root the
// servers staleMCPRemovals lists, and prints a line for each server removed.
//
// Deviation: the Oracle cleans .mcp.json only when .claude/ is a directory
// and opencode.json only when .opencode/ is one; apm-go writes
// opencode.json without making .opencode/, so it cleans both files whatever
// the directories.
func cleanStaleMCPServers(root string, targets, declared []string, existingLock *lockfile.Lockfile) error {
	return removeStaleMCPServers(root, root, targets, declared, existingLock, func(target, name string) {
		label := deploy.MCPConfigLabel(target)
		if target == "codex" || target == "copilot" {
			ux.Success(os.Stdout, "Removed stale MCP server '%s' from %s", name, label)
		} else {
			ux.Info(os.Stdout, "Removed stale MCP server '%s' from %s", name, label)
		}
	})
}

func removeStaleMCPServers(project, root string, targets, declared []string, existingLock *lockfile.Lockfile, removed func(target, name string)) error {
	for _, r := range staleMCPRemovals(targets, declared, existingLock) {
		if err := deploy.RefuseSymlinkedMCPConfig(project, r.target); err != nil {
			return err
		}
		names, err := deploy.RemoveStaleMCPServers(root, r.target, r.names)
		if err != nil {
			return err
		}
		for _, name := range names {
			removed(r.target, name)
		}
	}
	return nil
}
