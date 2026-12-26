package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/manifest"
)

var gitFetchTraceRe = regexp.MustCompile(`(?m)trace: built-in: git (?:-c \S+ )*(clone|fetch)\b.*$`)

func traceGitFetches(t *testing.T) func() []string {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	return func() []string {
		data, err := os.ReadFile(trace)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(trace); err != nil {
			t.Fatal(err)
		}
		return gitFetchTraceRe.FindAllString(string(data), -1)
	}
}

const invariantGitDeps = `    - o/branch
    - o/tag#v1.0.0
    - o/range#^1.0.0
    - o/annotated#v1.0.0
    - o/annotatedrange#^1.0.0
    - git: o/mono
      path: pkg
    - git: o/monotag
      path: pkg
      ref: ^1.0.0
    - git: o/file
      path: .github/prompts/review.prompt.md
      ref: ^1.0.0
`

func mustFixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := fixtureGit(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func invariantGitProject(t *testing.T) (commits map[string]string) {
	t.Helper()
	gitFetchProject(t, invariantGitDeps)
	useLocalGitRemotes(t)
	commits = map[string]string{
		"o/branch":         gitFetchRepo(t, "o/branch", "branch"),
		"o/tag":            gitFetchRepo(t, "o/tag", "tag", "v1.0.0"),
		"o/range":          gitFetchRepo(t, "o/range", "range", "v1.0.0"),
		"o/annotated":      gitFetchRepo(t, "o/annotated", "annotated"),
		"o/annotatedrange": gitFetchRepo(t, "o/annotatedrange", "annotatedrange"),
		"o/mono/pkg":       gitFetchMonoRepo(t, "o/mono"),
		"o/monotag/pkg":    gitFetchMonoRepo(t, "o/monotag"),
		"o/file/.github/prompts/review.prompt.md": summaryGitRepo(t, "o/file", map[string]string{
			".github/prompts/review.prompt.md": virtualPrompt, "README.md": "file\n",
		}),
	}
	for _, repo := range []string{"o/annotated", "o/annotatedrange", "o/monotag", "o/file"} {
		mustFixtureGit(t, repo, "tag", "-a", "v1.0.0", "-m", "release")
		if kind := mustFixtureGit(t, repo, "cat-file", "-t", "v1.0.0"); kind != "tag" {
			t.Fatalf("v1.0.0 of %s is a %s, want an annotated tag", repo, kind)
		}
	}
	return commits
}

func TestInvariant_CachedPackageIsNotFetchedAgain(t *testing.T) {
	commits := invariantGitProject(t)
	fetches := traceGitFetches(t)
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	if got := fetches(); len(got) < len(commits) {
		t.Fatalf("the trace shows %d fetches of %d packages, so it cannot show a missing one: %q", len(got), len(commits), got)
	}
	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	if got := fetches(); len(got) != 0 {
		t.Errorf("the second install fetched again:\n%s", strings.Join(got, "\n"))
	}
	if got := strings.Count(out, " (cached)\n"); got != len(commits) || strings.Contains(out, "Resolving") {
		t.Errorf("the second install names %d cached packages, want %d and no Resolving line:\n%s", got, len(commits), out)
	}
}

func TestInvariant_LockedCommitIsACommit(t *testing.T) {
	commits := invariantGitProject(t)
	run := map[string]func() error{
		"install": func() error { _, err := gitFetchInstall(t, false); return err },
		"update": func() error {
			var err error
			captureInstallStdout(t, func() {
				err = runUpdate(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, "", false)
			})
			return err
		},
	}
	for _, name := range []string{"install", "update"} {
		if err := run[name](); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for key, commit := range commits {
			got := gitFetchLockedCommit(t, key)
			repo := strings.Join(strings.Split(key, "/")[:2], "/")
			if kind := mustFixtureGit(t, repo, "cat-file", "-t", got); kind != "commit" || got != commit {
				t.Errorf("%s records %s for %s, a %s; want the commit %s", name, got, key, kind, commit)
			}
		}
	}
}

func TestInvariant_VirtualFilePackageHoldsAndDeploysOnlyItsFile(t *testing.T) {
	entries := ""
	var wantModules, wantDeployed []string
	for _, c := range virtualFileCases {
		entries += "    - git: acme/tools\n      path: " + c.path + "\n"
		wantModules = append(wantModules, "apm_modules/"+c.moduleDir+"/"+c.file, "apm_modules/"+c.moduleDir+"/apm.yml")
		wantDeployed = append(wantDeployed, c.deployed...)
	}
	slices.Sort(wantModules)
	slices.Sort(wantDeployed)
	summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude, copilot]\ndependencies:\n  apm:\n" + entries})
	useLocalGitRemotes(t)
	virtualFileRepo(t)
	steps := []struct {
		name string
		run  func() error
	}{
		{"install", func() error { _, err := virtualFileInstall(t, false); return err }},
		{"second install", func() error { _, err := virtualFileInstall(t, false); return err }},
		{"update", func() error {
			var err error
			captureInstallStdout(t, func() {
				err = runUpdate(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, "", false)
			})
			return err
		}},
		{"frozen install of a clean clone", func() error {
			for _, dir := range []string{"apm_modules", ".claude", ".github"} {
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
			}
			_, err := virtualFileInstall(t, true)
			return err
		}},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := projectFiles(t, "apm_modules"); !slices.Equal(got, wantModules) {
			t.Errorf("after %s apm_modules holds\n%q\nwant\n%q", step.name, got, wantModules)
		}
		if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, wantDeployed) {
			t.Errorf("after %s the deployed files are\n%q\nwant\n%q", step.name, got, wantDeployed)
		}
	}
}

func localCopies(project string) string {
	entries, err := os.ReadDir(filepath.Join(project, "apm_modules", "_local"))
	if err != nil && !os.IsNotExist(err) {
		return err.Error()
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func TestInvariant_FailedRunLeavesNoNewLocalCopy(t *testing.T) {
	t.Parallel()
	pkg := func(name string) map[string]string {
		return map[string]string{name + "/apm.yml": "name: " + name + "\nversion: 1.0.0\n",
			name + "/.apm/agents/" + name + ".agent.md": summaryAgentFile(name, name)}
	}
	failures := map[string]struct{ removed, reason string }{
		"the package is missing":     {"pkg", "Local package path does not exist: ./pkg"},
		"the package has no apm.yml": {"pkg/apm.yml", "Local package is not a valid APM package (no apm.yml, SKILL.md, or plugin.json): ./pkg"},
	}
	commands := map[string][]string{"install": {"install"}, "update": {"update"}, "update dry run": {"update", "--dry-run"}, "frozen install": {"install", "--frozen"}}
	for failure, broken := range failures {
		for command, args := range commands {
			t.Run(command+"/"+failure, func(t *testing.T) {
				t.Parallel()
				base := t.TempDir()
				project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
				if err := os.MkdirAll(home, 0o755); err != nil {
					t.Fatal(err)
				}
				files := map[string]string{"apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./old\n    - ./ok\n    - ./pkg\n"}
				for _, name := range []string{"old", "ok", "pkg"} {
					maps.Copy(files, pkg(name))
				}
				if err := writeAll(project, files, nil); err != nil {
					t.Fatal(err)
				}
				if res := mustRunChild(t, project, home, nil, "install"); res.code != 0 {
					t.Fatalf("first install: exit %d\n%s", res.code, res.text())
				}
				for _, name := range []string{"ok", "pkg"} {
					if err := os.RemoveAll(filepath.Join(project, "apm_modules", "_local", name)); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.RemoveAll(filepath.Join(project, filepath.FromSlash(broken.removed))); err != nil {
					t.Fatal(err)
				}
				before, err := readTree(project, "apm_modules")
				if err != nil {
					t.Fatal(err)
				}
				res := mustRunChild(t, project, home, nil, args...)
				after, err := readTree(project, "apm_modules")
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasSuffix(res.text(), ": "+broken.reason+"\n") {
					t.Errorf("%s when %s does not end with the reason %q\n%s", command, failure, broken.reason, res.text())
				}
				copied := map[string]string{}
				for rel, content := range files {
					copied["apm_modules/_local/"+rel] = content
				}
				got := fmt.Sprintf("exit %d\n%s", res.code, diffTrees(after, before)+changedLeftovers(after, before, copied))
				checkKnown(t, command+" when "+failure, got, "exit 1\n", nil)
			})
		}
	}
}

func TestInvariant_FrozenMismatchKeepsFetchedSources(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeAll(project, map[string]string{
		"apm.yml":                    "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./ok\n",
		"ok/apm.yml":                 "name: ok\nversion: 1.0.0\n",
		"ok/.apm/agents/ok.agent.md": summaryAgentFile("ok", "one"),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if res := mustRunChild(t, project, home, nil, "install"); res.code != 0 {
		t.Fatalf("install: exit %d\n%s", res.code, res.text())
	}
	for _, dir := range []string{"apm_modules", ".claude"} {
		if err := os.RemoveAll(filepath.Join(project, dir)); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(project, "ok", ".apm", "agents", "ok.agent.md"), summaryAgentFile("ok", "two"))
	res := mustRunChild(t, project, home, nil, "install", "--frozen")
	if got := fmt.Sprintf("exit %d, _local: %s", res.code, localCopies(project)); got != "exit 1, _local: ok" {
		t.Errorf("a frozen install whose trial does not match the lock: %s, want exit 1 and the fetched source kept\n%s", got, res.text())
	}
}

func depsListPackages(t *testing.T, project string) string {
	t.Helper()
	var printed strings.Builder
	rows, orphans, ok := resolveScopeDeps(&printed, project, false)
	var names []string
	for _, r := range rows {
		names = append(names, r.name)
	}
	slices.Sort(names)
	if len(orphans) > 0 {
		names = append(names, fmt.Sprintf("orphans %q", orphans))
	}
	if !ok {
		names = append(names, "no packages directory")
	}
	if printed.Len() > 0 {
		names = append(names, strings.TrimSpace(printed.String()))
	}
	return strings.Join(names, " ")
}

func depsTreePackages(project string) string {
	var names []string
	for _, n := range buildDepsTree(io.Discard, project).Children {
		names = append(names, n.Label)
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func TestInvariant_DepsListNamesEveryDeclaredPackage(t *testing.T) {
	names := []string{".apm", ".github", ".x", "x"}
	for mask := 1; mask < 1<<len(names); mask++ {
		var declared []string
		for i, name := range names {
			if mask&(1<<i) != 0 {
				declared = append(declared, "acme/"+name)
			}
		}
		for _, tc := range []struct{ declaredBy, content string }{
			{"apm.yml", "apm.yml"}, {"apm.lock.yaml", "apm.yml"},
			{"apm.yml", "skills/demo/SKILL.md"}, {"apm.lock.yaml", "skills/demo/SKILL.md"},
		} {
			declaredBy := tc.declaredBy
			t.Run(declaredBy+"/with "+tc.content+"/"+strings.Join(declared, " "), func(t *testing.T) {
				project := t.TempDir()
				manifestText, lockText := "name: p\nversion: 1.0.0\n", "lockfile_version: '1'\ndependencies:\n"
				if declaredBy == "apm.yml" {
					manifestText += "dependencies:\n  apm:\n"
				}
				for _, key := range declared {
					writeTestFile(t, filepath.Join(project, "apm_modules", filepath.FromSlash(key), filepath.FromSlash(tc.content)), "---\nname: "+filepath.Base(key)+"\nversion: 1.0.0\n")
					if declaredBy == "apm.yml" {
						manifestText += "    - " + key + "\n"
					}
					lockText += "- repo_url: " + key + "\n  host: github.com\n  resolved_commit: " + strings.Repeat("a", 40) + "\n"
				}
				writeTestFile(t, filepath.Join(project, "apm.yml"), manifestText)
				if declaredBy == "apm.lock.yaml" {
					writeTestFile(t, filepath.Join(project, "apm.lock.yaml"), lockText)
				}
				checkKnown(t, "deps list", depsListPackages(t, project), strings.Join(declared, " "), nil)
				if declaredBy == "apm.yml" && tc.content == "apm.yml" {
					checkKnown(t, "deps tree", depsTreePackages(project), strings.ReplaceAll(strings.Join(declared, "@1.0.0 ")+"@1.0.0", "acme/", ""), nil)
				}
			})
		}
	}
}

func TestInvariant_DepsListLeavesOutWhatIsNoPackage(t *testing.T) {
	project := t.TempDir()
	for rel, content := range map[string]string{
		"apm.yml":                    "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/x\n    - acme/invalid\n",
		"apm_modules/acme/x/apm.yml": "name: x\nversion: 1.0.0\n",
		"apm_modules/acme/x/examples/demo/apm.yml": "name: demo\nversion: 1.0.0\n",
		"apm_modules/acme/invalid/apm.yml":         "name: invalid\n",
	} {
		writeTestFile(t, filepath.Join(project, filepath.FromSlash(rel)), content)
	}
	if got := depsListPackages(t, project); got != "acme/x ! Failed to inspect package acme/invalid. Check its package files and rerun." {
		t.Errorf("deps list names %q, want acme/x alone and a warning for acme/invalid: a package with no version and one inside another package are not listed", got)
	}
}

func TestInvariant_DepsJudgesNestingByPackagesAlone(t *testing.T) {
	valid := func(name string) string { return "name: " + name + "\nversion: 1.0.0\n" }
	for _, tc := range []struct {
		name, declared, list, tree string
		modules                    map[string]string
	}{
		{name: "a repository named apm.yml", declared: "    - acme/apm.yml\n    - acme/foo\n",
			modules: map[string]string{"acme/apm.yml/apm.yml": valid("yml"), "acme/foo/apm.yml": valid("foo")},
			list:    "acme/apm.yml acme/foo", tree: "foo@1.0.0 yml@1.0.0"},
		{name: "an undeclared repository named .apm", declared: "    - acme/foo\n",
			modules: map[string]string{"acme/.apm/apm.yml": valid("dot"), "acme/foo/apm.yml": valid("foo")},
			list:    "acme/foo", tree: "foo@1.0.0"},
		{name: "an orphan beside a declared .apm", declared: "    - acme/.apm\n",
			modules: map[string]string{"acme/.apm/apm.yml": valid("dot"), "acme/bar/apm.yml": valid("bar")},
			list:    `acme/.apm acme/bar orphans ["acme/bar"]`, tree: "bar@1.0.0 dot@1.0.0"},
		{name: "a directory of a repository named .apm", declared: "    - acme/.apm/pkg\n    - acme/foo\n",
			modules: map[string]string{"acme/.apm/pkg/apm.yml": valid("pkg"), "acme/foo/apm.yml": valid("foo")},
			list:    "acme/.apm/pkg acme/foo", tree: "foo@1.0.0 pkg@1.0.0"},
		{name: "a local package named .apm", declared: "    - ./src/.apm\n    - ./src/foo\n",
			modules: map[string]string{"_local/.apm/apm.yml": valid("dot"), "_local/foo/apm.yml": valid("foo")},
			list:    "_local/.apm _local/foo", tree: "dot@1.0.0 foo@1.0.0"},
		{name: "an alias", declared: "    - git: acme/real\n      alias: .apm\n    - acme/foo\n",
			modules: map[string]string{".apm/apm.yml": valid("dot"), "acme/foo/apm.yml": valid("foo")},
			list:    "acme/foo acme/real", tree: "dot@1.0.0 foo@1.0.0"},
		{name: "packages inside a declared package", declared: "    - acme/.apm\n    - acme/foo\n    - acme/foo/sub\n",
			modules: map[string]string{"acme/.apm/apm.yml": valid("dot"), "acme/.apm/examples/demo/apm.yml": valid("demo"),
				"acme/foo/apm.yml": valid("foo"), "acme/foo/.apm/skills/s/SKILL.md": "s", "acme/foo/examples/demo/apm.yml": valid("demo"), "acme/foo/sub/apm.yml": valid("sub")},
			list: "acme/.apm acme/foo", tree: "dot@1.0.0 foo@1.0.0"},
		{name: "a package inside an undeclared package", declared: "    - acme/foo\n",
			modules: map[string]string{"acme/foo/apm.yml": valid("foo"), "acme/bar/apm.yml": valid("bar"), "acme/bar/sub/apm.yml": valid("sub")},
			list:    `acme/bar acme/foo orphans ["acme/bar"]`, tree: "bar@1.0.0 foo@1.0.0"},
		{name: "a declared package with no version", declared: "    - acme/.apm\n    - acme/foo\n",
			modules: map[string]string{"acme/.apm/apm.yml": "name: dot\n", "acme/foo/apm.yml": valid("foo")},
			list:    "acme/foo ! Failed to inspect package acme/.apm. Check its package files and rerun.", tree: "dot@unknown foo@1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			writeTestFile(t, filepath.Join(project, "apm.yml"), "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n"+tc.declared)
			for rel, content := range tc.modules {
				writeTestFile(t, filepath.Join(project, "apm_modules", filepath.FromSlash(rel)), content)
			}
			if got := depsListPackages(t, project); got != tc.list {
				t.Errorf("deps list names %q, want %q", got, tc.list)
			}
			if got := depsTreePackages(project); got != tc.tree {
				t.Errorf("deps tree names %q, want %q", got, tc.tree)
			}
		})
	}
}

func TestInvariant_NoTargetErrorListsTheDetectionTable(t *testing.T) {
	var listed []string
	for line := range strings.Lines(errNoDeployTarget(true).Error()) {
		if signal, ok := strings.CutPrefix(line, "  - "); ok {
			listed = append(listed, strings.TrimSpace(signal))
		}
	}
	var detected []string
	for _, sig := range manifest.HarnessSignals {
		if _, deployable := deploy.Adapters[sig.Target]; deployable {
			detected = append(detected, sig.Path)
		}
	}
	slices.Sort(listed)
	slices.Sort(detected)
	want := []string{
		".claude/", ".codex/", ".github/agents/", ".github/copilot-instructions.md", ".github/hooks/", ".github/instructions/",
		".github/mcp.json", ".github/prompts/", ".opencode/", "CLAUDE.md",
	}
	if !slices.Equal(detected, want) {
		t.Errorf("the signals of targets apm-go deploys to are\n%q\nwant\n%q", detected, want)
	}
	checkKnown(t, "the signals the no-target error lists", strings.Join(listed, " "), strings.Join(want, " "),
		nil)
}
