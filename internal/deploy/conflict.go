package deploy

import "fmt"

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
