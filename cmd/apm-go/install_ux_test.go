package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/semver"
)

// captureInstallStdout redirects os.Stdout for the duration of fn and
// returns everything written to it, mirroring
// uninstall_local_survivor_test.go's captureUninstallStdout so install's ux
// output (written directly to os.Stdout, not cmd.OutOrStdout()) can be
// inspected.
func captureInstallStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestRunInstall_SummaryDistinguishesNewFromExisting: the validation step
// names each requested package, and the summary has one block per resolved
// dependency, the already-declared one too (the Oracle's transcript, issue
// #50 ruling R10). A package that was already in apm.yml is marked so in
// words, not only by color.
func TestRunInstall_SummaryDistinguishesNewFromExisting(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.WriteFile("apm.yml", []byte("name: test\nversion: \"1.0.0\"\ndependencies:\n  apm:\n    - org/monorepo/skills/a\n"), 0644)

	deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}}

	out := captureInstallStdout(t, func() {
		if err := runInstall(deps, false, true, "claude", nil, []string{"org/monorepo/skills/b", "org/monorepo/skills/a"}); err != nil {
			t.Fatalf("runInstall: %v", err)
		}
	})

	for _, want := range []string{
		" + org/monorepo/skills/b\n",
		// Oracle 0.33.0 says so of a declared package whatever its ref
		// (install/package_resolution.py:345-378, issue #156 scenario s5); with
		// a new package in the call it prints no "dependency entries" line
		// (commands/install.py:702-711).
		" + org/monorepo/skills/a (updated ref in apm.yml)\n",
		" + Updated apm.yml with 1 new package(s)\n",
		// A subdirectory package is headed by str(dep_ref), host included,
		// and "#default" when no ref was asked for (measured with Oracle
		// 0.33.0: "127.0.0.1/o/m/sub #default @0395c819";
		// deps/github_downloader.py:1746). The mock loader has no commit.
		"   + github.com/org/monorepo/skills/a #default\n",
		"   + github.com/org/monorepo/skills/b #default\n",
		" > Resolving monorepo-a...\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "org/monorepo/skills/b (already in apm.yml)") || strings.Contains(out, "org/monorepo/skills/b (updated ref") {
		t.Errorf("a newly requested package must not be marked as declared:\n%s", out)
	}
	if strings.Contains(out, "dependency entries") {
		t.Errorf("a call with a new package prints no \"dependency entries\" line:\n%s", out)
	}
}

// TestRunInstall_SummaryBareInstall_AllExistingDepsMuted covers a bare
// `apm-go install` (no positional packages): there is no validation step, so
// nothing is marked, and the dependency still gets its summary block.
func TestRunInstall_SummaryBareInstall_AllExistingDepsMuted(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.WriteFile("apm.yml", []byte("name: test\nversion: \"1.0.0\"\ndependencies:\n  apm:\n    - acme/foo\n"), 0644)

	deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}}

	out := captureInstallStdout(t, func() {
		if err := runInstall(deps, false, true, "claude", nil, nil); err != nil {
			t.Fatalf("runInstall: %v", err)
		}
	})

	if !strings.Contains(out, "   + acme/foo\n") {
		t.Errorf("expected a summary block for acme/foo, got:\n%s", out)
	}
	if strings.Contains(out, "Validating") || strings.Contains(out, "(already in apm.yml)") {
		t.Errorf("a bare install has no validation step, got:\n%s", out)
	}
}

func TestDepVersionLabel(t *testing.T) {
	tests := []struct {
		name string
		dep  resolver.ResolvedDep
		want string
	}{
		{
			name: "tag takes priority over ref and commit",
			dep:  resolver.ResolvedDep{ResolvedTag: "v1.0.0", ResolvedRef: "main", Commit: "e9fcdf9512345678"},
			want: "@v1.0.0",
		},
		{
			name: "ref used when tag absent",
			dep:  resolver.ResolvedDep{ResolvedRef: "main", Commit: "e9fcdf9512345678"},
			want: "@main",
		},
		{
			name: "short commit fallback when tag and ref both empty",
			dep:  resolver.ResolvedDep{Commit: "e9fcdf9512345678"},
			want: "@e9fcdf95",
		},
		{
			name: "commit shorter than 8 chars is used as-is, no panic",
			dep:  resolver.ResolvedDep{Commit: "abc"},
			want: "@abc",
		},
		{
			name: "no tag, ref, or commit yields no suffix",
			dep:  resolver.ResolvedDep{},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := depVersionLabel(tt.dep); got != tt.want {
				t.Errorf("depVersionLabel(%+v) = %q, want %q", tt.dep, got, tt.want)
			}
		})
	}
}

// TestDeployedFilesTree_AggregatesSkillsByKindAndRoot is the R10b regression:
// 22 skills each mirrored to both the canonical .agents/skills/ root and the
// Claude-specific .claude/skills/ root must collapse into a single "skill"
// tree entry naming both roots, not one line per skill subdirectory.
func TestDeployedFilesTree_AggregatesSkillsByKindAndRoot(t *testing.T) {
	var files []string
	for i := 0; i < 22; i++ {
		name := fmt.Sprintf("skill-%02d", i)
		files = append(files,
			".agents/skills/"+name+"/SKILL.md",
			".claude/skills/"+name+"/SKILL.md",
		)
	}

	node := deployedFilesTree("owner/pkg", files)

	if node.Text != "owner/pkg" {
		t.Fatalf("root label = %q, want %q", node.Text, "owner/pkg")
	}
	if len(node.Children) != 1 {
		t.Fatalf("expected exactly 1 aggregated child, got %d: %+v", len(node.Children), node.Children)
	}
	want := "22 skills -> .agents/skills/, .claude/skills/"
	if node.Children[0].Text != want {
		t.Errorf("child = %q, want %q", node.Children[0].Text, want)
	}
}

// TestDeployedFilesTree_MixedKindsProduceOneLineEach covers multiple
// primitive kinds in one dep's file list, verifying each kind aggregates to
// exactly one line and singular/plural wording still depends on the
// deduplicated primitive count (not the raw file count).
func TestDeployedFilesTree_MixedKindsProduceOneLineEach(t *testing.T) {
	files := []string{
		".claude/agents/reviewer.md",
		".github/agents/reviewer.agent.md",
		".claude/commands/deploy.md",
		".github/instructions/style.instructions.md",
	}

	node := deployedFilesTree("owner/pkg", files)

	byText := make(map[string]bool, len(node.Children))
	for _, c := range node.Children {
		byText[c.Text] = true
	}

	// "reviewer" was mirrored to two roots under two different filename
	// conventions (.md vs .agent.md) -- it must still count as ONE agent.
	if !byText["1 agent -> .claude/agents/, .github/agents/"] {
		t.Errorf("expected deduplicated single-agent line, got children: %+v", node.Children)
	}
	if !byText["1 command -> .claude/commands/"] {
		t.Errorf("expected single-command line, got children: %+v", node.Children)
	}
	if !byText["1 instruction -> .github/instructions/"] {
		t.Errorf("expected single-instruction line, got children: %+v", node.Children)
	}
	if len(node.Children) != 3 {
		t.Errorf("expected exactly 3 aggregated lines (agent/command/instruction), got %d: %+v", len(node.Children), node.Children)
	}
}

// TestDeployAndFinalize_LocalNodeLabel is the R14 regression: the deploy
// tree's local-primitives bucket must be labeled with an unambiguous
// "<project root> (local)" instead of a bare "(local)".
func TestRunInstall_LocalDeployTreeLabel(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.WriteFile("apm.yml", []byte("name: test\nversion: \"1.0.0\"\n"), 0644)
	os.MkdirAll(dir+"/.apm/agents", 0755)
	os.WriteFile(dir+"/.apm/agents/demo.md", []byte("# demo agent"), 0644)

	deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}}

	out := captureInstallStdout(t, func() {
		if err := runInstall(deps, false, true, "claude", nil, nil); err != nil {
			t.Fatalf("runInstall: %v", err)
		}
	})

	if !strings.Contains(out, "<project root> (local)") {
		t.Errorf("expected deploy tree to label the local bucket \"<project root> (local)\", got: %s", out)
	}
	if strings.Contains(out, "  (local)\n") || strings.Contains(out, "● (local)") {
		t.Errorf("bare \"(local)\" label should have been replaced, got: %s", out)
	}
}

// TestUpdateGitignoreForApmModules_MatchesOracleAppend verifies the exact
// project-scope append and its idempotence (Oracle:
// src/apm_cli/commands/_helpers.py:489-527).
func TestUpdateGitignoreForApmModules_MatchesOracleAppend(t *testing.T) {
	chdirTemp(t)

	out := captureInstallStdout(t, updateGitignoreForApmModules)
	got, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	want := "\n# APM dependencies\napm_modules/\n"
	if string(got) != want {
		t.Fatalf(".gitignore = %q, want %q", got, want)
	}
	if !strings.Contains(out, " i Added apm_modules/ to .gitignore") {
		t.Errorf("output = %q, want Oracle progress line", out)
	}

	secondOut := captureInstallStdout(t, updateGitignoreForApmModules)
	second, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != want || secondOut != "" {
		t.Errorf("second update changed .gitignore or output: bytes=%q output=%q", second, secondOut)
	}

	if err := os.WriteFile(".gitignore", []byte("existing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	captureInstallStdout(t, updateGitignoreForApmModules)
	withExisting, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	if string(withExisting) != "existing\n\n"+want {
		t.Errorf(".gitignore with an existing entry = %q, want %q", withExisting, "existing\n\n"+want)
	}
	if err := os.WriteFile(".gitignore", []byte("existing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeErrorOut := captureInstallStdout(t, func() {
		updateGitignoreForApmModulesWithWrite(func(io.Writer, string) (int, error) {
			return 0, errors.New("write failed")
		})
	})
	if !strings.Contains(writeErrorOut, " ! Could not update .gitignore: write failed") {
		t.Errorf("write-error output = %q, want Oracle warning", writeErrorOut)
	}

	if err := os.Remove(".gitignore"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(".gitignore", 0755); err != nil {
		t.Fatal(err)
	}
	readErrorOut := captureInstallStdout(t, updateGitignoreForApmModules)
	if !strings.Contains(readErrorOut, " ! Could not read .gitignore:") {
		t.Errorf("read-error output = %q, want Oracle warning", readErrorOut)
	}

	if err := os.Remove(".gitignore"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/version", ".gitignore"); err != nil {
		t.Fatal(err)
	}
	openErrorOut := captureInstallStdout(t, updateGitignoreForApmModules)
	if !strings.Contains(openErrorOut, " ! Could not update .gitignore:") {
		t.Errorf("open-error output = %q, want Oracle warning", openErrorOut)
	}
}

type moduleDirLoader struct {
	t       *testing.T
	origin  string
	next    resolver.PackageLoader
	commits map[string]string
}

func (l *moduleDirLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	dir := filepath.Join("apm_modules", filepath.FromSlash(ref.ModuleDir()))
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return nil, err
		}
		gitCmd(l.t, ".", "clone", "-q", "-c", "core.autocrlf=false", l.origin, dir)
		if ref.VirtualType == "file" {
			if l.commits == nil {
				l.commits = map[string]string{}
			}
			l.commits[ref.ModuleDir()] = gitCmd(l.t, dir, "rev-parse", "HEAD")
		}
	}
	return l.next.LoadPackage(ref, resolvedRef)
}

func (l *moduleDirLoader) SubdirCommit(dir string) string {
	return l.commits[dir]
}

func TestRunInstall_VirtualPackageHeaderFetchedThenCached(t *testing.T) {
	origin := t.TempDir()
	gitCmd(t, origin, "init", "-q", "-b", "main")
	for _, f := range []string{"sub/SKILL.md", "sub.prompt.md"} {
		if err := os.MkdirAll(filepath.Join(origin, filepath.Dir(f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(origin, f), []byte("---\nname: sub\ndescription: d\n---\nbody\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitCmd(t, origin, "add", "-A")
	gitCmd(t, origin, "commit", "-q", "-m", "init")
	gitCmd(t, origin, "tag", "v1.0.1")
	commit := gitCmd(t, origin, "rev-parse", "HEAD")
	short := commit[:8]
	for _, tc := range []struct {
		name, entry string
		want        [2]string
	}{
		{
			name:  "semver range of a subdirectory package names the resolved tag when fetched and the range when cached",
			entry: "    - git: https://github.com/o/m.git\n      path: sub\n      ref: \"~1.0.0\"\n",
			want: [2]string{
				"   + github.com/o/m/sub#v1.0.1 #v1.0.1 @" + short + "\n",
				"   + github.com/o/m/sub#~1.0.0 #v1.0.1 @" + short + " (cached)\n",
			},
		},
		{
			name:  "semver range of a virtual file package names the resolved tag when fetched and the range when cached",
			entry: "    - git: https://github.com/o/m.git\n      path: sub.prompt.md\n      ref: \"~1.0.0\"\n",
			want: [2]string{
				"   + github.com/o/m/sub.prompt.md#v1.0.1 #v1.0.1 @" + short + "\n",
				"   + github.com/o/m/sub.prompt.md#~1.0.0 #v1.0.1 @" + short + " (cached)\n",
			},
		},
		{
			name:  "artifactory prefix of a subdirectory package follows the host on both runs",
			entry: "    - art.corp/artifactory/github/owner/repo/sub#main\n",
			want: [2]string{
				"   + art.corp/artifactory/github/owner/repo/sub#main #main\n",
				"   + art.corp/artifactory/github/owner/repo/sub#main #main (cached)\n",
			},
		},
		{
			name:  "artifactory prefix of a virtual file package follows the host on both runs",
			entry: "    - art.corp/artifactory/github/owner/repo/sub.prompt.md#main\n",
			want: [2]string{
				"   + art.corp/artifactory/github/owner/repo/sub.prompt.md#main #main @" + short + "\n",
				"   + art.corp/artifactory/github/owner/repo/sub.prompt.md#main #main @" + short + " (cached)\n",
			},
		},
		{
			name:  "a plain git package keeps its repository path",
			entry: "    - o/m#~1.0.0\n",
			want: [2]string{
				"   + o/m #v1.0.1 @" + short + "\n",
				"   + o/m #v1.0.1 @" + short + " (cached)\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("apm.yml", []byte("name: test\nversion: \"1.0.0\"\ndependencies:\n  apm:\n"+tc.entry), 0o644); err != nil {
				t.Fatal(err)
			}
			deps := &installDeps{
				tags:   &mockInstallTagLister{tags: map[string][]semver.TagInfo{"o/m": {{Name: "v1.0.1", Commit: commit}}}},
				loader: &moduleDirLoader{t: t, origin: origin, next: &mockInstallLoader{}},
			}
			for i, want := range tc.want {
				out := captureInstallStdout(t, func() {
					if err := runInstall(deps, false, true, "claude", nil, nil); err != nil {
						t.Fatalf("install %d: %v", i+1, err)
					}
				})
				if !strings.Contains(out, want) {
					t.Errorf("install %d: header %q missing in:\n%s", i+1, want, out)
				}
			}
		})
	}
}
