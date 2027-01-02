package resolver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

func RegistryMatches(version, spec string) bool {
	if version == "" {
		return false
	}
	if version == spec {
		return true
	}
	if !semver.IsSemverRange(spec) {
		return false
	}
	ok, err := semver.Satisfies(semver.StripVPrefix(version), spec)
	return err == nil && ok
}

func registrySatisfiesAll(version string, cs []ConstraintEntry) bool {
	for _, c := range cs {
		if !RegistryMatches(version, c.Constraint) {
			return false
		}
	}
	return true
}

func (cfg ResolverConfig) registryPin(ref *manifest.DependencyReference, cs []ConstraintEntry, pending []queueEntry, lock *lockfile.Lockfile) (string, error) {
	key := bfsKey(ref)
	for _, entry := range pending {
		next := entry.ref
		if next.Source == "registry" && bfsKey(next) == key {
			cs = append(cs, ConstraintEntry{Constraint: next.Reference})
		}
	}
	if !slices.ContainsFunc(cs, func(c ConstraintEntry) bool { return semver.IsSemverRange(c.Constraint) }) {
		return ref.Reference, nil
	}
	if lock != nil {
		if row := lock.FindByKey(depKey(ref)); row != nil && row.Source == "registry" && registrySatisfiesAll(row.Version, cs) {
			return row.Version, nil
		}
	}
	if cfg.RegistryVersions == nil {
		return "", fmt.Errorf("cannot list registry versions for %q", ref.RepoURL)
	}
	name, versions, err := cfg.RegistryVersions(ref)
	if err != nil {
		return "", fmt.Errorf("listing versions for %s: %w", ref.RepoURL, err)
	}
	versions = slices.Sorted(slices.Values(versions))
	var specs []string
	candidates := versions
	for _, c := range cs {
		specs = append(specs, c.Constraint)
		if slices.Contains(versions, c.Constraint) {
			candidates = []string{c.Constraint}
		}
	}
	best := ""
	for _, v := range candidates {
		if registrySatisfiesAll(v, cs) && (best == "" || semver.CompareVersions(semver.StripVPrefix(v), semver.StripVPrefix(best)) >= 0) {
			best = v
		}
	}
	if best != "" {
		return best, nil
	}
	slices.Sort(specs)
	if len(versions) == 0 {
		versions = []string{"<none>"}
	}
	return "", fmt.Errorf("no version of %q matches %q in registry %q (available: %s)", ref.RepoURL, strings.Join(specs, ", "), name, strings.Join(versions, ", "))
}
