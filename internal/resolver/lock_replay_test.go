package resolver

import (
	"errors"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

func TestShouldReplay(t *testing.T) {
	tests := []struct {
		name       string
		manifest   string
		locked     string
		wantReplay bool
	}{
		{"exact match", "^1.2.0", "^1.2.0", true},
		{"whitespace differs", "^1.2.0", "^ 1.2.0", false},
		{"range changed", "^1.3.0", "^1.2.0", false},
		{"both empty", "", "", true},
		{"semantically equal different string", ">=1.0.0, <2.0.0", ">=1.0.0,<2.0.0", false},
		{"leading space", " ^1.2.0", "^1.2.0", false},
		{"trailing space", "^1.2.0 ", "^1.2.0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ShouldReplay(tt.manifest, tt.locked)
			if got != tt.wantReplay {
				t.Errorf("ShouldReplay(%q, %q) = %v, want %v", tt.manifest, tt.locked, got, tt.wantReplay)
			}
		})
	}
}

func TestReplayDecision(t *testing.T) {
	lock := &lockfile.Lockfile{
		Version: "1",
		Dependencies: []lockfile.LockedDep{
			{RepoURL: "acme/foo", Constraint: "^1.2.0", ResolvedTag: "v1.9.0"},
		},
	}

	tests := []struct {
		name string
		ref  *manifest.DependencyReference
		lock *lockfile.Lockfile
		want ReplayAction
	}{
		{
			"replay: same constraint",
			&manifest.DependencyReference{RepoURL: "acme/foo", Reference: "^1.2.0", Source: "git"},
			lock, ReplayLocked,
		},
		{
			"re-resolve: constraint changed",
			&manifest.DependencyReference{RepoURL: "acme/foo", Reference: "^1.5.0", Source: "git"},
			lock, ReResolve,
		},
		{
			"new dep: not in lock",
			&manifest.DependencyReference{RepoURL: "acme/bar", Reference: "^1.0.0", Source: "git"},
			lock, NewDep,
		},
		{
			"new dep: no lockfile",
			&manifest.DependencyReference{RepoURL: "acme/foo", Reference: "^1.2.0", Source: "git"},
			nil, NewDep,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReplayDecision(tt.ref, tt.lock)
			if got != tt.want {
				t.Errorf("ReplayDecision() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSameRemote(t *testing.T) {
	locked := lockfile.LockedDep{RepoURL: "o/a", Host: "github.com"}
	for _, tc := range []struct {
		name   string
		ref    manifest.DependencyReference
		locked lockfile.LockedDep
		want   bool
	}{
		{"same host", manifest.DependencyReference{RepoURL: "o/a", Host: "github.com"}, locked, true},
		{"default host", manifest.DependencyReference{RepoURL: "o/a"}, locked, true},
		{"host case", manifest.DependencyReference{RepoURL: "o/a", Host: "GitHub.com"}, locked, true},
		{"ssh scheme", manifest.DependencyReference{RepoURL: "o/a", Host: "github.com", Scheme: "ssh"}, locked, true},
		{"other host", manifest.DependencyReference{RepoURL: "o/a", Host: "gitlab.com"}, locked, false},
		{"other port", manifest.DependencyReference{RepoURL: "o/a", Host: "github.com", Port: 7999}, locked, false},
		{"port dropped", manifest.DependencyReference{RepoURL: "o/a", Host: "git.example.com"}, lockfile.LockedDep{RepoURL: "o/a", Host: "git.example.com", Port: 7999}, false},
		{"proxy added", manifest.DependencyReference{RepoURL: "o/a", Host: "art.corp", ArtifactoryPrefix: "artifactory/github"}, lockfile.LockedDep{RepoURL: "o/a", Host: "art.corp"}, false},
		{"proxy dropped", manifest.DependencyReference{RepoURL: "o/a", Host: "github.com"}, lockfile.LockedDep{RepoURL: "o/a", Host: "art.corp", RegistryPrefix: "artifactory/github"}, false},
		{"registry", manifest.DependencyReference{RepoURL: "o/a", Source: "registry", Host: "registry.example"}, locked, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SameRemote(&tc.ref, &tc.locked); got != tc.want {
				t.Errorf("SameRemote = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReplayDecision_HostChangedReResolves(t *testing.T) {
	lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{RepoURL: "o/t", Host: "gitlab.com", Constraint: "^1.0.0", ResolvedTag: "v1.0.0"}}}
	lock.Reindex()
	ref := &manifest.DependencyReference{RepoURL: "o/t", Host: "github.com", Reference: "^1.0.0"}
	if got := ReplayDecision(ref, lock); got != ReResolve {
		t.Errorf("ReplayDecision = %v, want ReResolve", got)
	}
	ref.Host = "gitlab.com"
	if got := ReplayDecision(ref, lock); got != ReplayLocked {
		t.Errorf("ReplayDecision on the same host = %v, want ReplayLocked", got)
	}
}

type noTagLister struct{ t *testing.T }

func (l noTagLister) ListTags(repoURL string) ([]semver.TagInfo, error) {
	l.t.Errorf("listed the tags of %s", repoURL)
	return nil, errors.New("asked the remote")
}

func TestResolve_ReplaysTheLockedTagWithoutAskingTheRemote(t *testing.T) {
	for _, tc := range []struct {
		name, repo, host string
	}{
		{"github.com", "acme/lib", "github.com"},
		{"mixed case", "Acme/Lib", "github.com"},
		{"another host", "acme/lib", "gitlab.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner, repo, _ := strings.Cut(tc.repo, "/")
			dep := func(constraint string) *manifest.DependencyReference {
				return &manifest.DependencyReference{RepoURL: tc.repo, Owner: owner, Repo: repo, Host: tc.host, Reference: constraint, Source: "git"}
			}
			top := &manifest.DependencyReference{RepoURL: "acme/top", Owner: "acme", Repo: "top", Reference: "main", Source: "git"}
			root := &manifest.Manifest{Name: "root", ParsedDeps: []*manifest.DependencyReference{dep("^1.0.0"), top}}
			loader := &mockPackageLoader{packages: map[string]*manifest.Manifest{
				"acme/top@main": {Name: "top", ParsedDeps: []*manifest.DependencyReference{dep("~1.0.0")}},
			}}
			lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{
				{RepoURL: tc.repo, Host: tc.host, Constraint: "^1.0.0", ResolvedTag: "v1.0.0", ResolvedCommit: strings.Repeat("a", 40)},
			}}
			result, err := Resolve(root, lock, noTagLister{t}, loader, ResolverConfig{})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range result.Deps {
				if d.RepoURL == tc.repo && d.ResolvedTag != "v1.0.0" {
					t.Errorf("resolved_tag = %q, want v1.0.0", d.ResolvedTag)
				}
			}
		})
	}
}
