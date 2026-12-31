package resolver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
)

func isLocalPackage(ref *manifest.DependencyReference) bool {
	return ref.LocalSourcePath != "" || isLocalFilesystemDep(ref)
}

func (c ResolverConfig) commitOf(ref *manifest.DependencyReference) string {
	if c.LoadedCommit == nil || ref == nil {
		return ""
	}
	return c.LoadedCommit(ref)
}

func expandOwnRepository(declarer, dep *manifest.DependencyReference, resolvedRef string, cfg ResolverConfig) (*manifest.DependencyReference, error) {
	child, err := dep.InRepositoryOf(declarer)
	if err != nil {
		return nil, err
	}
	if child.Reference != "" {
		return child, nil
	}
	commit := cfg.commitOf(declarer)
	if commit == "" {
		declared := "'git: parent' with the path"
		if dep.IsLocal {
			declared = "the local path"
		}
		return nil, fmt.Errorf("package %q declares %s %q, but the commit of %s is not known, so it cannot be taken from the same commit",
			manifest.SafeSource(depKey(declarer)), declared, writtenPath(dep), manifest.SafeSource(depKey(declarer)))
	}
	child.PinnedCommit = commit
	child.Reference = commit
	if dep.IsParent {
		child.Reference = resolvedRef
	}
	return child, nil
}

func declaredConstraints(entries []ConstraintEntry) []ConstraintEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(e ConstraintEntry) bool { return e.Commit != "" })
}

func shallowest(entries []ConstraintEntry) ConstraintEntry {
	return slices.MinFunc(entries, func(a, b ConstraintEntry) int { return a.Depth - b.Depth })
}

func (c ResolverConfig) checkPinnedCommits(key string, entries []ConstraintEntry, ref *manifest.DependencyReference) error {
	if !slices.ContainsFunc(entries, func(e ConstraintEntry) bool { return e.Commit != "" }) {
		return nil
	}
	commit := c.commitOf(ref)
	for _, e := range entries {
		if e.Commit != "" && !strings.EqualFold(e.Commit, commit) {
			if commit == "" {
				commit = "an unknown commit"
			}
			return fmt.Errorf("%s\n%s would be installed at %s, but %s takes it from its own commit %s; give both the same ref in apm.yml, or run 'apm-go update' to move both",
				formatConflictDiagnostic(key, entries), key, commit, extractParentKey(e), e.Commit)
		}
	}
	return nil
}

func writtenPath(dep *manifest.DependencyReference) string {
	if dep.IsLocal {
		return dep.LocalPath
	}
	return dep.VirtualPath
}
