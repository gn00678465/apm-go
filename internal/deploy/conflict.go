package deploy

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type conflictKey struct {
	Name string
	Type PrimitiveType
}

func nameKey(p Primitive) conflictKey { return conflictKey{Name: p.Name, Type: p.Type} }

func targetKey(target string) func(Primitive) conflictKey {
	return func(p Primitive) conflictKey {
		switch {
		case p.Type != TypeHooks:
			return nameKey(p)
		case target == "copilot":
			return conflictKey{Name: copilotHookFile(p), Type: p.Type}
		}
		return conflictKey{Name: p.DepKey + "\x00" + p.Name, Type: p.Type}
	}
}

// ResolvePrimitives applies req-pr-002 (local wins) and req-pr-003 (first-declared wins).
// Input must be ordered: locals first, then deps in manifest declaration order,
// then transitive in lockfile sorted order (repo_url, virtual_path).
func ResolvePrimitives(primitives []Primitive) ([]Primitive, []string) {
	return resolvePrimitivesBy(primitives, nameKey)
}

func resolvePrimitivesBy(primitives []Primitive, keyOf func(Primitive) conflictKey) ([]Primitive, []string) {
	winners := make(map[conflictKey]Primitive)
	var order []conflictKey
	var diags []string

	for _, p := range primitives {
		key := keyOf(p)
		existing, exists := winners[key]
		if !exists {
			winners[key] = p
			order = append(order, key)
			continue
		}

		isLocalNew := p.Source == "local"
		isLocalExisting := existing.Source == "local"

		if isLocalNew && !isLocalExisting {
			// req-pr-002: local overrides dependency
			winners[key] = p
			diags = append(diags, fmt.Sprintf(
				"local %s %q overrides %s", p.Type, p.Name, existing.Source))
		} else if !isLocalNew && isLocalExisting {
			// dependency can't override local
			diags = append(diags, fmt.Sprintf(
				"%s %q from %s shadowed by local", p.Type, p.Name, p.Source))
		} else {
			// req-pr-003: same source class → first-declared wins
			diags = append(diags, fmt.Sprintf(
				"%s %q from %s shadowed by %s (first-declared wins)",
				p.Type, p.Name, p.Source, existing.Source))
		}
	}

	result := make([]Primitive, 0, len(order))
	for _, key := range order {
		result = append(result, winners[key])
	}
	return result, diags
}

type CaseConflict struct {
	DepKey  string
	Warning string
}

func keepFirstSpelling(root string, targets []string, ordered []Primitive, byTarget map[string][]Primitive) []CaseConflict {
	type claim struct {
		file string
		prim Primitive
	}
	owners := map[string]claim{}
	var diags []CaseConflict
	eligible := map[primitiveID][]string{}
	for _, target := range targets {
		for _, p := range byTarget[target] {
			eligible[idOf(p)] = append(eligible[idOf(p)], target)
		}
	}
	for _, p := range ordered {
		if p.Type == TypeMCP || p.Type == TypeHooks {
			continue
		}
		for _, target := range eligible[idOf(p)] {
			adapter := Adapters[target]
			if adapter == nil || !adapterSupports(adapter, p.Type) {
				continue
			}
			var file string
			switch {
			case p.Type == TypeSkills:
				file = path.Join(adapter.(skillRooter).skillRoot(p), p.Name)
			case p.Type == TypeInstructions:
				switch target {
				case "claude":
					file = claudeRulePath(p)
				case "antigravity":
					file = antigravityRulePath(p)
				case "copilot":
					file = copilotInstructionPath(p)
				}
			default:
				if a, ok := adapter.(filePlacer); ok {
					file = a.filePath(p)
				}
			}
			if file == "" {
				continue
			}
			key := strings.ToUpper(file)
			first, ok := owners[key]
			if !ok {
				owners[key] = claim{file, p}
				continue
			}
			if first.file == file || !sameDestination(root, first.file, file) {
				continue
			}
			byTarget[target] = slices.DeleteFunc(byTarget[target], func(w Primitive) bool { return idOf(w) == idOf(p) })
			warning := CaseConflict{p.DepKey, fmt.Sprintf("keeping %s from %s because %s from %s differs only in case", filepath.Base(first.prim.origin()), first.prim.Source, filepath.Base(p.origin()), p.Source)}
			if !slices.Contains(diags, warning) {
				diags = append(diags, warning)
			}
		}
	}
	return diags
}

func sameDestination(root, a, b string) bool {
	if SameFile(root, a, b) {
		return true
	}
	dir := filepath.Join(root, filepath.FromSlash(path.Dir(a)))
	for {
		entries, err := os.ReadDir(dir)
		if err == nil {
			for _, entry := range entries {
				name := entry.Name()
				other := strings.ToUpper(name)
				if other == name {
					other = strings.ToLower(name)
				}
				if other != name {
					return SameFile(dir, name, other)
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
