package resolver

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

type monoRepo struct {
	refs     map[string]string
	packages map[string]map[string][]*manifest.DependencyReference
	at       map[string]string
	loads    int
}

func (m *monoRepo) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	m.loads++
	commit := cmp.Or(ref.PinnedCommit, m.refs[resolvedRef])
	if commit == "" {
		return nil, fmt.Errorf("no ref %q", resolvedRef)
	}
	if m.at == nil {
		m.at = map[string]string{}
	}
	m.at[ref.IdentityKey()] = commit
	return &manifest.Manifest{Name: ref.VirtualPath, ParsedDeps: m.packages[commit][ref.VirtualPath]}, nil
}

func (m *monoRepo) config() ResolverConfig {
	return ResolverConfig{LoadedCommit: func(ref *manifest.DependencyReference) string { return m.at[ref.IdentityKey()] }}
}

func mono(path, ref string) *manifest.DependencyReference {
	return &manifest.DependencyReference{RepoURL: "acme/mono", Owner: "acme", Repo: "mono", Source: "git", VirtualPath: path, VirtualType: "subdirectory", Reference: ref}
}

func sibling(path string) *manifest.DependencyReference {
	return &manifest.DependencyReference{IsLocal: true, LocalPath: path, Source: "local"}
}

func parentPath(path, ref string) *manifest.DependencyReference {
	return &manifest.DependencyReference{IsParent: true, VirtualPath: path, VirtualType: "subdirectory", Reference: ref}
}

var (
	commit1 = strings.Repeat("1", 40)
	commit2 = strings.Repeat("2", 40)
)

func twoCommits(deps map[string][]*manifest.DependencyReference) *monoRepo {
	return &monoRepo{
		refs:     map[string]string{"": commit2, "main": commit2, "v1.0.0": commit1, "1.1.0": commit2, commit1: commit1, commit2: commit2},
		packages: map[string]map[string][]*manifest.DependencyReference{commit1: deps, commit2: deps},
	}
}

func monoTags() *mockTagLister {
	return &mockTagLister{tags: map[string][]semver.TagInfo{"acme/mono": {{Name: "v1.0.0", Commit: commit1}, {Name: "1.1.0", Commit: commit2}}}}
}

func resolved(t *testing.T, result *ResolutionResult, key string) ResolvedDep {
	t.Helper()
	for _, d := range result.Deps {
		if d.Key == key {
			return d
		}
	}
	t.Fatalf("%s was not resolved: %+v", key, result.Deps)
	return ResolvedDep{}
}

func TestResolve_OwnRepositoryPackagesAreTakenAtTheCommitOfTheirPackage(t *testing.T) {
	for _, tc := range []struct{ rootRef, commit, parentRef string }{
		{"", commit2, ""}, {"main", commit2, "main"}, {"v1.0.0", commit1, "v1.0.0"}, {"^1.0.0", commit2, "1.1.0"}, {"~1.0.0", commit1, "v1.0.0"},
	} {
		repo := twoCommits(map[string][]*manifest.DependencyReference{
			"a": {sibling("../b"), parentPath("tools/c", ""), parentPath("d", "v1.0.0")},
			"b": {sibling("../a"), sibling("./in")},
		})
		result, err := Resolve(makeManifest("root", mono("a", tc.rootRef)), nil, monoTags(), repo, repo.config())
		if err != nil {
			t.Fatalf("%q: %v", tc.rootRef, err)
		}
		for key, want := range map[string]ResolvedDep{
			"acme/mono/b":       {ResolvedRef: tc.commit, Depth: 2, ResolvedBy: "acme/mono/a"},
			"acme/mono/b/in":    {ResolvedRef: tc.commit, Depth: 3, ResolvedBy: "acme/mono/b"},
			"acme/mono/tools/c": {ResolvedRef: tc.parentRef, Depth: 2, ResolvedBy: "acme/mono/a"},
			"acme/mono/d":       {ResolvedRef: "v1.0.0", Depth: 2, ResolvedBy: "acme/mono/a"},
		} {
			got := resolved(t, result, key)
			if got.Kind != KindGitLiteral || got.ResolvedRef != want.ResolvedRef || got.Depth != want.Depth || got.ResolvedBy != want.ResolvedBy || got.RepoURL != "acme/mono" {
				t.Errorf("%q: %s = %+v, want %+v", tc.rootRef, key, got, want)
			}
			commit := tc.commit
			if key == "acme/mono/d" {
				commit = commit1
			}
			if repo.at[key] != commit {
				t.Errorf("%q: %s was taken at %s, want %s", tc.rootRef, key, repo.at[key], commit)
			}
		}
		if a := resolved(t, result, "acme/mono/a"); a.Depth != 1 || a.ResolvedBy != "" || a.Constraint != tc.rootRef {
			t.Errorf("%q: the declared package became %+v", tc.rootRef, a)
		}
		if repo.loads != 5 {
			t.Errorf("%q: %d loads, want one for each of the 5 packages", tc.rootRef, repo.loads)
		}
	}
}

func TestResolve_OwnRepositoryPackageThatIsAlsoDeclared(t *testing.T) {
	deps := map[string][]*manifest.DependencyReference{"a": {sibling("../b")}, "z": {mono("b", "v1.0.0")}, "x": {mono("z", "v1.0.0")}}
	for _, tc := range []struct {
		name     string
		roots    []*manifest.DependencyReference
		ref, tag string
		conflict bool
	}{
		{"declared at the same commit under another ref", []*manifest.DependencyReference{mono("a", "v1.0.0"), mono("b", commit1)}, commit1, "", false},
		{"declared with a range that gives the same commit", []*manifest.DependencyReference{mono("a", "v1.0.0"), mono("b", "~1.0.0")}, "", "v1.0.0", false},
		{"declared deeper after the package named it", []*manifest.DependencyReference{mono("a", "v1.0.0"), mono("x", "v1.0.0")}, "v1.0.0", "", false},
		{"declared at another commit", []*manifest.DependencyReference{mono("a", "v1.0.0"), mono("b", "main")}, "", "", true},
		{"declared at another commit first", []*manifest.DependencyReference{mono("b", "main"), mono("a", "v1.0.0")}, "", "", true},
		{"declared deeper at another commit", []*manifest.DependencyReference{mono("a", "main"), mono("x", "v1.0.0")}, "", "", true},
		{"declared with a range that gives another commit", []*manifest.DependencyReference{mono("a", "v1.0.0"), mono("b", "^1.0.0")}, "", "", true},
	} {
		repo := twoCommits(deps)
		result, err := Resolve(makeManifest("root", tc.roots...), nil, monoTags(), repo, repo.config())
		if tc.conflict {
			if err == nil || !strings.Contains(err.Error(), "dependency conflict for acme/mono/b") || !strings.Contains(err.Error(), commit1) || !strings.Contains(err.Error(), commit2) {
				t.Errorf("%s: %v, want a conflict that names both commits", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if b := resolved(t, result, "acme/mono/b"); b.ResolvedRef != tc.ref || b.ResolvedTag != tc.tag || repo.at["acme/mono/b"] != commit1 {
			t.Errorf("%s: %+v at %s", tc.name, b, repo.at["acme/mono/b"])
		}
	}
}

func TestResolve_OwnRepositoryRefusedBeforeItIsLoaded(t *testing.T) {
	repo := twoCommits(map[string][]*manifest.DependencyReference{"a": {sibling("../../b")}, "ok": {sibling("../b")}, "p": {parentPath("b", "")}})
	for name, tc := range map[string]struct {
		root  *manifest.DependencyReference
		cfg   ResolverConfig
		want  []string
		loads int
	}{
		"outside":                    {mono("a", ""), repo.config(), []string{`"acme/mono/a"`, `"../../b"`, "outside its repository"}, 1},
		"unknown commit":             {mono("ok", ""), ResolverConfig{}, []string{`"acme/mono/ok"`, `"../b"`, "commit"}, 1},
		"unknown commit of a parent": {mono("p", "main"), ResolverConfig{}, []string{`"acme/mono/p"`, `"b"`, "commit"}, 1},
		"root":                       {parentPath("b", ""), repo.config(), []string{"apm.yml", `"b"`}, 0},
	} {
		repo.loads = 0
		_, err := Resolve(makeManifest("root", tc.root), nil, monoTags(), repo, tc.cfg)
		if err == nil || repo.loads != tc.loads {
			t.Errorf("%s: %v after %d loads, want %d", name, err, repo.loads, tc.loads)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v\nlacks %q", name, err, want)
			}
		}
	}
}

func TestResolve_CommitIsReadOnlyForPackagesOfTheSameRepository(t *testing.T) {
	plain := &manifest.DependencyReference{RepoURL: "acme/plain", Owner: "acme", Repo: "plain", Source: "git"}
	ranged := &manifest.DependencyReference{RepoURL: "acme/ranged", Owner: "acme", Repo: "ranged", Source: "git", Reference: "^1.0.0"}
	leaf := &manifest.DependencyReference{RepoURL: "acme/leaf", Owner: "acme", Repo: "leaf", Source: "git", Reference: "main"}
	whole := &manifest.DependencyReference{RepoURL: "acme/mono", Owner: "acme", Repo: "mono", Source: "git"}
	local := &manifest.DependencyReference{IsLocal: true, LocalPath: "./pkg", RepoURL: "_local/pkg", Source: "local"}
	localGit := &manifest.DependencyReference{RepoURL: "_local/repo", LocalSourcePath: "/src/repo", Source: "git", Reference: "v1.0.0"}
	registry := &manifest.DependencyReference{RepoURL: "own/ga", Owner: "own", Repo: "ga", Source: "registry", Reference: "1.0.0"}

	for _, tc := range []struct {
		name     string
		roots    []*manifest.DependencyReference
		packages map[string][]*manifest.DependencyReference
		want     []string
	}{
		{"local directory", []*manifest.DependencyReference{local}, map[string][]*manifest.DependencyReference{"./pkg": {leaf}}, nil},
		{"local git repository", []*manifest.DependencyReference{localGit}, nil, nil},
		{"registry", []*manifest.DependencyReference{registry}, map[string][]*manifest.DependencyReference{"own/ga": {leaf}}, nil},
		{"git", []*manifest.DependencyReference{plain, ranged, plain}, map[string][]*manifest.DependencyReference{"acme/plain": {leaf}, "acme/ranged": {leaf}}, nil},
		{"own repository at another ref", []*manifest.DependencyReference{whole}, map[string][]*manifest.DependencyReference{"acme/mono": {parentPath("b", "main")}}, nil},
		{"own repository beside the others", []*manifest.DependencyReference{local, localGit, registry, plain, whole}, map[string][]*manifest.DependencyReference{"acme/plain": {leaf}, "acme/mono": {parentPath("b", "")}}, []string{"acme/mono", "acme/mono/b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var read, loads []string
			loader := loaderFunc(func(ref *manifest.DependencyReference, _ string) (*manifest.Manifest, error) {
				loads = append(loads, depKey(ref))
				return &manifest.Manifest{Name: depKey(ref), ParsedDeps: tc.packages[depKey(ref)]}, nil
			})
			tags := &mockTagLister{tags: map[string][]semver.TagInfo{"acme/ranged": {{Name: "v1.0.0", Commit: commit1}}}}
			cfg := ResolverConfig{LoadedCommit: func(ref *manifest.DependencyReference) string {
				read = append(read, depKey(ref))
				return commit1
			}}

			if _, err := Resolve(makeManifest("root", tc.roots...), nil, tags, loader, cfg); err != nil {
				t.Fatal(err)
			}

			for key, deps := range tc.packages {
				if !slices.Contains(loads, key) || len(deps) > 0 && len(loads) <= len(tc.packages) {
					t.Fatalf("loaded %v, want %s and its dependencies", loads, key)
				}
			}
			if !slices.Equal(read, tc.want) {
				t.Errorf("read the commit of %v, want %v", read, tc.want)
			}
		})
	}
}

type loaderFunc func(*manifest.DependencyReference, string) (*manifest.Manifest, error)

func (f loaderFunc) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	return f(ref, resolvedRef)
}

func TestResolve_OwnRepositoryPackagesShareOneCommitProperty(t *testing.T) {
	const law = "a package a package of the same repository names by its path has the commit of that package, whatever else declares it"
	r := rand.New(rand.NewPCG(62, 63))
	paths := []string{"a", "b", "c", "d"}
	refs := []string{"", "main", "v1.0.0", "^1.0.0", "~1.0.0"}
	took, refused, edges := 0, 0, 0
	for i := 0; i < 3000; i++ {
		deps := map[string][]*manifest.DependencyReference{}
		for _, p := range paths {
			for n := r.IntN(3); n > 0; n-- {
				to := paths[r.IntN(len(paths))]
				switch r.IntN(4) {
				case 0:
					deps[p] = append(deps[p], parentPath(to, ""))
				case 1:
					deps[p] = append(deps[p], mono(to, refs[r.IntN(3)]))
				default:
					deps[p] = append(deps[p], sibling("../"+to))
				}
			}
		}
		var roots []*manifest.DependencyReference
		shared := refs[r.IntN(len(refs))]
		for _, p := range r.Perm(len(paths))[:1+r.IntN(2)] {
			if r.IntN(4) == 0 {
				shared = refs[r.IntN(len(refs))]
			}
			roots = append(roots, mono(paths[p], shared))
		}
		repo := twoCommits(deps)
		result, err := Resolve(makeManifest("root", roots...), nil, monoTags(), repo, repo.config())
		if err != nil {
			if !strings.Contains(err.Error(), "dependency conflict for acme/mono/") {
				t.Fatalf("roots %v, packages %v: %v", roots, deps, err)
			}
			refused++
			continue
		}
		took++
		for _, d := range result.Deps {
			for _, dep := range deps[d.VirtualPath] {
				if !dep.NamesOwnRepository() {
					continue
				}
				edges++
				key := "acme/mono/" + strings.TrimPrefix(cmp.Or(dep.LocalPath, dep.VirtualPath), "../")
				resolved(t, result, key)
				if repo.at[key] != repo.at[d.Key] {
					t.Fatalf("%s: %s is at %s and names %s, which is at %s", law, d.Key, repo.at[d.Key], key, repo.at[key])
				}
			}
		}
	}
	if took < 500 || refused < 300 || edges < 1000 {
		t.Fatalf("the generated graphs are one-sided: %d resolved, %d refused, %d edges", took, refused, edges)
	}
}
