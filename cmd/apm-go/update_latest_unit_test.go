package main

import (
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

func TestUpdatePin(t *testing.T) {
	branch := &manifest.DependencyReference{RepoURL: "acme/a", Reference: "main"}
	ranged := &manifest.DependencyReference{RepoURL: "acme/r", Reference: "^1.0.0"}
	added := &manifest.DependencyReference{RepoURL: "acme/new", Reference: "main"}
	transitive := &manifest.DependencyReference{RepoURL: "acme/deep", Reference: "main"}
	lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{RepoURL: "acme/a", ResolvedCommit: "ca"}, {RepoURL: "acme/r", ResolvedCommit: "cr"}, {RepoURL: "acme/deep", ResolvedCommit: "cd", ResolvedBy: "acme/a", Depth: 2}}}
	m := &manifest.Manifest{ParsedDeps: []*manifest.DependencyReference{branch, ranged, added}}
	tags := newTagCommits(nil)
	if _, err := tags.record("acme/r", []semver.TagInfo{{Name: "v1.2.0", Commit: "c12"}, {Name: "v1.3.0", Commit: "c13"}}, nil); err != nil {
		t.Fatal(err)
	}
	everything := newUpdateScope(m, lock, "")
	if everything != nil {
		t.Fatalf("an update of every package has the scope %+v", everything)
	}
	onlyA := newUpdateScope(m, lock, "acme/a")
	for _, tc := range []struct {
		name   string
		ref    *manifest.DependencyReference
		tag    string
		locked *lockfile.LockedDep
		scope  *updateScope
		tags   *tagCommits
		want   gitops.Pin
	}{
		{"every package", branch, "main", &lock.Dependencies[0], everything, tags, gitops.Pin{Commit: "ca", Latest: true}},
		{"every package, one the lock does not have", added, "main", nil, everything, tags, gitops.Pin{Latest: true}},
		{"a range", ranged, "v1.3.0", &lock.Dependencies[1], everything, tags, gitops.Pin{Commit: "cr", Head: "c13"}},
		{"a range with no tags listed", ranged, "v1.3.0", &lock.Dependencies[1], everything, nil, gitops.Pin{Commit: "cr"}},
		{"the named package", branch, "main", &lock.Dependencies[0], onlyA, tags, gitops.Pin{Commit: "ca", Latest: true}},
		{"what the named package brings in", transitive, "main", &lock.Dependencies[2], onlyA, tags, gitops.Pin{Commit: "cd", Latest: true}},
		{"what the named package newly brings in", &manifest.DependencyReference{RepoURL: "acme/fresh"}, "", nil, onlyA, tags, gitops.Pin{Latest: true}},
		{"another package", ranged, "v1.3.0", &lock.Dependencies[1], onlyA, tags, gitops.Pin{Commit: "cr"}},
		{"another direct package the lock does not have", added, "main", nil, onlyA, tags, gitops.Pin{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := updatePin(tc.ref, tc.tag, tc.locked, tc.scope, tc.tags)
			if got.Commit != tc.want.Commit || got.Head != tc.want.Head || got.Latest != tc.want.Latest {
				t.Errorf("updatePin = %+v, want %+v", got, tc.want)
			}
		})
	}
	if scope := newUpdateScope(m, nil, "acme/a"); !scope.has("acme/fresh", false) || scope.has("acme/r", false) {
		t.Errorf("the scope with no lock is %+v", scope)
	}
}
