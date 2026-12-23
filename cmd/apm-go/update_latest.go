package main

import (
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/semver"
)

type updateScope struct {
	keys   map[string]bool
	direct map[string]bool
}

func newUpdateScope(m *manifest.Manifest, lock *lockfile.Lockfile, pkg string) *updateScope {
	if pkg == "" {
		return nil
	}
	if lock == nil {
		lock = &lockfile.Lockfile{}
	}
	s := &updateScope{keys: resolver.LockedSubtree(lock, pkg), direct: map[string]bool{}}
	for _, dep := range allDirectDeps(m) {
		s.direct[deploy.DepRefKey(dep)] = true
	}
	return s
}

func (s *updateScope) has(key string, locked bool) bool {
	return s == nil || s.keys[key] || !locked && !s.direct[key]
}

func updatePin(ref *manifest.DependencyReference, resolvedRef string, locked *lockfile.LockedDep, scope *updateScope, tags *tagCommits) gitops.Pin {
	var pin gitops.Pin
	if locked != nil {
		pin.Commit = locked.ResolvedCommit
	}
	switch {
	case !scope.has(deploy.DepRefKey(ref), locked != nil):
	case resolver.ClassifyReference(ref) == resolver.KindGitSemver:
		pin.Head = tags.commit(ref, resolvedRef)
	default:
		pin.Latest = true
	}
	return pin
}

type tagCommits struct {
	next    resolver.TagLister
	commits map[string]string
}

func newTagCommits(next resolver.TagLister) *tagCommits {
	return &tagCommits{next: next, commits: map[string]string{}}
}

func (t *tagCommits) commit(ref *manifest.DependencyReference, tag string) string {
	if t == nil {
		return ""
	}
	return t.commits[ref.RepoURL+"\x00"+tag]
}

func (t *tagCommits) record(repoURL string, tags []semver.TagInfo, err error) ([]semver.TagInfo, error) {
	for _, tag := range tags {
		t.commits[repoURL+"\x00"+tag.Name] = tag.Commit
	}
	return tags, err
}

func (t *tagCommits) ListTags(repoURL string) ([]semver.TagInfo, error) {
	tags, err := t.next.ListTags(repoURL)
	return t.record(repoURL, tags, err)
}

func (t *tagCommits) ListTagsForRef(ref *manifest.DependencyReference) ([]semver.TagInfo, error) {
	if next, ok := t.next.(resolver.ReferenceTagLister); ok {
		tags, err := next.ListTagsForRef(ref)
		return t.record(ref.RepoURL, tags, err)
	}
	return t.ListTags(ref.RepoURL)
}
