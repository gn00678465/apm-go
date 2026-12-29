package main

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
)

type declaredPlacement struct{ dir, key, source, host string }

func manifestPlacements(scope string) []declaredPlacement {
	m, err := loadStrictManifest(filepath.Join(scope, "apm.yml"))
	if err != nil {
		return nil
	}
	var placements []declaredPlacement
	for _, dep := range allDirectDeps(m) {
		ref := *dep
		normalizeLocalDep(&ref)
		local := ref.LocalSourcePath != "" || ref.IsLocal
		source := depsSourceLabel(ref.Host, local, ref.Source)
		if alias := strings.TrimSpace(ref.Alias); alias != "" {
			key := ref.RepoURL
			switch {
			case local && ref.LocalDeclaredPath != "":
				key = ref.LocalDeclaredPath
			case ref.VirtualPath != "":
				key = placedKey(key + "/" + ref.VirtualPath)
			}
			placements = append(placements, declaredPlacement{alias, key, source, ref.Host})
			continue
		}
		if key := placedKey(manifestDeclaredKey(&ref)); key != "" {
			placements = append(placements, declaredPlacement{key, key, source, ref.Host})
		}
	}
	return placements
}

func placedKey(key string) string {
	slashed := filepath.ToSlash(key)
	if key == "" || strings.Contains(key, "://") || hasNoSchemeCredentials(key) || slices.Contains(strings.Split(slashed, "/"), "..") {
		return key
	}
	return path.Clean(slashed)
}

func hasNoSchemeCredentials(key string) bool {
	if !strings.ContainsRune(key, '@') || !strings.ContainsRune(key, ':') {
		return false
	}
	for s := key; ; {
		if manifest.NoSchemeCredentials(s) != "" {
			return true
		}
		_, rest, ok := strings.Cut(s, "/")
		if !ok {
			return false
		}
		s = rest
	}
}

func nestedUnderPackage(dir, modules string, roots map[string]bool) bool {
	rel, err := filepath.Rel(modules, dir)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	declared := roots[rel]
	for i := strings.LastIndex(rel, "/"); i > 0; i = strings.LastIndex(rel, "/") {
		rel = rel[:i]
		parent := filepath.Join(modules, filepath.FromSlash(rel))
		if roots[rel] || isFile(filepath.Join(parent, "apm.yml")) || isFile(filepath.Join(parent, "SKILL.md")) {
			return true
		}
		if !declared && pathExists(filepath.Join(parent, ".apm")) && !holdsRoot(roots, rel+"/.apm") {
			return true
		}
	}
	return false
}

func holdsRoot(roots map[string]bool, dir string) bool {
	for root := range roots {
		if root == dir || strings.HasPrefix(root, dir+"/") {
			return true
		}
	}
	return false
}
