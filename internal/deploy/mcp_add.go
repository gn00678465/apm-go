package deploy

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/pelletier/go-toml/v2"
)

type AddedMCP struct {
	File  string
	Kept  []string
	Diags []string
}

type mcpRenderer interface {
	MCPTarget
	mcpEntries(prims []Primitive) (map[string]map[string]any, []string)
}

func AddMCPServers(root, target string, prims []Primitive, force bool) (*AddedMCP, error) {
	adapter, ok := Adapters[target].(mcpRenderer)
	if !ok {
		return nil, nil
	}
	t, ok := mcpRemoveTargetFor(target)
	if !ok {
		return nil, nil
	}
	entries, diags := adapter.mcpEntries(prims)
	added := &AddedMCP{Diags: diags}
	unmarshal, managed := json.Unmarshal, managedMCPKeys
	if t.isTOML {
		unmarshal = toml.Unmarshal
	}
	if t.ordered != nil {
		managed = t.ordered.managed
	}
	doc, err := readExistingMCPRoot(root, t.relPath, unmarshal)
	if err != nil {
		return added, err
	}
	if doc == nil {
		return added, fmt.Errorf("existing %s holds no object, refusing to overwrite", t.relPath)
	}
	servers, declared := doc[t.topKey]
	existing, isObject := servers.(map[string]any)
	if declared && !isObject {
		return added, fmt.Errorf("existing %s has a %q that holds no servers by name, refusing to overwrite", t.relPath, t.topKey)
	}

	var write []Primitive
	for _, p := range prims {
		entry, ok := entries[p.Name]
		if !ok {
			continue
		}
		current, exists := existing[p.Name]
		switch {
		case exists && sameMCPEntry(current, entry, managed):
			added.File = t.relPath
		case exists && !force:
			added.Kept = append(added.Kept, p.Name)
			added.Diags = append(added.Diags, fmt.Sprintf("keeping MCP server %q in %s: a server with other content is there; run again with --force to overwrite it", p.Name, t.relPath))
		default:
			write = append(write, p)
		}
	}
	if len(write) == 0 {
		return added, nil
	}
	if _, _, _, err := adapter.WriteMCP(write, root); err != nil {
		return added, err
	}
	added.File = t.relPath
	return added, nil
}

func sameMCPEntry(current any, entry map[string]any, managed map[string]bool) bool {
	existing, ok := current.(map[string]any)
	if !ok {
		return false
	}
	for key := range managed {
		have, inFile := existing[key]
		want, inEntry := entry[key]
		if inFile != inEntry || inFile && !sameJSON(have, want) {
			return false
		}
	}
	return true
}

func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}
