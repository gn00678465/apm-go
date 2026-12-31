package deploy

import (
	"fmt"
	"maps"
	"slices"

	"github.com/apm-go/apm/internal/manifest"
)

const RunAgainWithForce = "run again with --force to overwrite it"

type AddedMCP struct {
	File  string
	Kept  []string
	Diags []string
}

type KeptMCPConfigError struct{ err error }

func (e *KeptMCPConfigError) Error() string { return e.err.Error() }
func (e *KeptMCPConfigError) Unwrap() error { return e.err }

type mcpPlan struct {
	same, write, refused map[string]bool
	kept                 []string
	diags                []string
}

func planMCP(root string, adapter MCPTarget, t mcpRemoveTarget, prims []Primitive, recorded map[string]bool, fields map[string][]manifest.MCPField, force bool) (mcpPlan, error) {
	entries, diags := adapter.mcpEntries(prims)
	plan := mcpPlan{same: map[string]bool{}, write: map[string]bool{}, refused: map[string]bool{}, diags: diags}
	managed := managedMCPKeys
	if t.ordered != nil {
		managed = t.ordered.managed
	}
	doc, err := readExistingMCPRoot(root, t.relPath, t.isTOML)
	if err != nil {
		return plan, err
	}
	if doc == nil {
		return plan, &KeptMCPConfigError{fmt.Errorf("existing %s holds no object, refusing to overwrite", t.relPath)}
	}
	servers, declared := doc[t.topKey]
	existing, isObject := servers.(map[string]any)
	if declared && !isObject {
		return plan, &KeptMCPConfigError{fmt.Errorf("existing %s has a %q that holds no servers by name, refusing to overwrite", t.relPath, t.topKey)}
	}
	for i := range prims {
		if name := prims[i].Name; recorded[name] {
			prims[i].MCPFields = writtenMCPFields(t.target, existing[name], fields[name])
		}
	}
	for _, p := range prims {
		entry, usable := entries[p.Name]
		current, exists := existing[p.Name]
		switch {
		case !usable:
			plan.refused[p.Name] = recorded[p.Name] && exists
		case exists && sameMCPEntry(current, entry, managed, p.mcpFieldNames(entry), t.isTOML):
			plan.same[p.Name] = true
		case exists && !force && !recorded[p.Name]:
			plan.kept = append(plan.kept, p.Name)
			plan.diags = append(plan.diags, fmt.Sprintf("keeping MCP server %q in %s: a server with other content is there; %s", p.Name, t.relPath, RunAgainWithForce))
		default:
			plan.write[p.Name] = true
		}
	}
	return plan, nil
}

func mcpWriterFor(target string) (MCPTarget, mcpRemoveTarget, bool) {
	adapter, ok := Adapters[target].(MCPTarget)
	t, known := mcpRemoveTargetFor(target)
	return adapter, t, ok && known
}

func primsNamed(prims []Primitive, sets ...map[string]bool) []Primitive {
	var out []Primitive
	for _, p := range prims {
		if slices.ContainsFunc(sets, func(set map[string]bool) bool { return set[p.Name] }) {
			out = append(out, p)
		}
	}
	return out
}

func AddMCPServers(root, target string, prims []Primitive, force bool) (*AddedMCP, error) {
	adapter, t, ok := mcpWriterFor(target)
	if !ok {
		return nil, nil
	}
	plan, err := planMCP(root, adapter, t, prims, nil, nil, force)
	added := &AddedMCP{Kept: plan.kept, Diags: plan.diags}
	if err != nil {
		return added, err
	}
	if write := primsNamed(prims, plan.write); len(write) > 0 {
		if _, _, _, err := adapter.WriteMCP(write, root); err != nil {
			return added, err
		}
		added.File = t.relPath
	} else if len(plan.same) > 0 {
		added.File = t.relPath
	}
	return added, nil
}

func DeployMCPServers(root, target string, prims []Primitive, recorded map[string]bool, fields map[string][]manifest.MCPField, force bool) (files, written []string, changed map[string]bool, diags []string, err error) {
	return DeployMCPServersWithCheck(root, target, prims, recorded, fields, force, nil)
}

func DeployMCPServersWithCheck(root, target string, prims []Primitive, recorded map[string]bool, fields map[string][]manifest.MCPField, force bool, beforeWrite func() error) (files, written []string, changed map[string]bool, diags []string, err error) {
	adapter, t, ok := mcpWriterFor(target)
	if !ok || len(prims) == 0 {
		return nil, nil, nil, nil, nil
	}
	prims = slices.Clone(prims)
	plan, err := planMCP(root, adapter, t, prims, recorded, fields, force)
	if err != nil {
		return nil, nil, nil, plan.diags, err
	}
	write := primsNamed(prims, plan.same, plan.write, plan.refused)
	if len(write) == 0 {
		return nil, nil, nil, plan.diags, nil
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return nil, nil, nil, plan.diags, err
		}
	}
	files, written, _, err = adapter.WriteMCP(write, root)
	return files, written, plan.write, plan.diags, err
}

func sameMCPEntry(current any, entry map[string]any, managed map[string]bool, fields []string, isTOML bool) bool {
	existing, ok := current.(map[string]any)
	if !ok {
		return false
	}
	for _, key := range slices.Concat(slices.Collect(maps.Keys(managed)), fields) {
		have, inFile := existing[key]
		want, inEntry := entry[key]
		if inFile != inEntry || inFile && !sameValue(have, want, isTOML) {
			return false
		}
	}
	return true
}
