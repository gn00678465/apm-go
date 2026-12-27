package deploy

import (
	"fmt"
	"slices"
	"strings"
)

var hookFileTargets = map[string][]string{
	"copilot": {"copilot", "vscode"}, "vscode": {"copilot", "vscode"}, "cursor": {"cursor"}, "claude": {"claude"}, "codex": {"codex"},
	"gemini": {"gemini"}, "antigravity": {"antigravity"}, "windsurf": {"windsurf"}, "kiro": {"kiro"},
}

func hookFileRoute(stem string) (targets, unresolved []string) {
	stem = strings.ToLower(stem)
	if token, ok := strings.CutPrefix(stem, "hooks-"); ok && hookFileTargets[token] != nil {
		return hookFileTargets[token], nil
	}
	prefix, ok := strings.CutSuffix(stem, "-hooks")
	if !ok {
		return nil, nil
	}
	segments := strings.Split(prefix, "-")
	for len(segments) > 0 && hookFileTargets[segments[len(segments)-1]] != nil {
		targets = append(targets, hookFileTargets[segments[len(segments)-1]]...)
		segments = segments[:len(segments)-1]
	}
	for _, s := range segments {
		if hookFileTargets[s] != nil {
			unresolved = append(unresolved, s)
		}
	}
	return sortedUnique(targets), sortedUnique(unresolved)
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func routeHooks(target string, winners []Primitive, note hookNote) []Primitive {
	specific := map[string]bool{}
	routes := make([][]string, len(winners))
	for i, p := range winners {
		if p.Type != TypeHooks {
			continue
		}
		var unresolved []string
		routes[i], unresolved = hookFileRoute(p.Name)
		if len(unresolved) > 0 {
			note(p, fmt.Sprintf("Hook file %s names %s before other words, which apm-go does not read as a target. Name it '<prefix>-<target>-hooks.json', or set 'targets:' on the dependency in apm.yml.",
				hookFileName(p), strings.Join(unresolved, ", ")))
		}
		if slices.Contains(routes[i], target) {
			specific[p.DepKey] = true
			text := fmt.Sprintf("Hook file %s is installed for %s alone because of its name", hookFileName(p), strings.Join(routes[i], ", "))
			if isBundleHook(p) {
				note(p, text+".")
			} else {
				note(p, text+", which is deprecated. Set 'targets:' on the dependency in apm.yml instead.")
			}
		}
	}
	var out []Primitive
	for i, p := range winners {
		if p.Type != TypeHooks || slices.Contains(routes[i], target) || len(routes[i]) == 0 && !specific[p.DepKey] {
			out = append(out, p)
		}
	}
	return out
}
