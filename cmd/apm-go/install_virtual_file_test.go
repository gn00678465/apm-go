package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

const (
	virtualInstruction = "---\napplyTo: \"**/*.go\"\n---\n# Testing\n"
	virtualPrompt      = "---\ndescription: Review the change in front of you, file by file, and report every problem you find with its line\n---\nReview it.\n"
	virtualAgent       = "---\nname: helper\ndescription: 'yes'\n---\nHelp.\n"
)

type virtualFileCase struct {
	path, file, moduleDir, name, apmYML, contentHash string
	deployed                                         []string
}

var virtualFileCases = []virtualFileCase{
	{
		path:        ".github/instructions/testing.instructions.md",
		file:        ".apm/instructions/testing.instructions.md",
		moduleDir:   "acme/tools-testing",
		name:        "tools-testing",
		apmYML:      "name: tools-testing\nversion: 1.0.0\ndescription: Virtual package containing testing.instructions.md\nauthor: acme\n",
		contentHash: "sha256:cbefcc005659395ace418fc0fe98d8e808848d65564040911fcc6a35c55b309d",
		deployed:    []string{".claude/rules/testing.md", ".github/instructions/testing.instructions.md"},
	},
	{
		path:        ".github/prompts/review.prompt.md",
		file:        ".apm/prompts/review.prompt.md",
		moduleDir:   "acme/tools-review",
		name:        "tools-review",
		apmYML:      "name: tools-review\nversion: 1.0.0\ndescription: Review the change in front of you, file by file, and report every problem\n  you find with its line\nauthor: acme\n",
		contentHash: "sha256:88fc42733c1b561f14730390bfc06698cbfcd06d84e9d6afd42d8a40e27d4486",
		deployed:    []string{".claude/commands/review.md", ".github/prompts/review.prompt.md"},
	},
	{
		path:        ".github/agents/helper.agent.md",
		file:        ".apm/agents/helper.agent.md",
		moduleDir:   "acme/tools-helper",
		name:        "tools-helper",
		apmYML:      "name: tools-helper\nversion: 1.0.0\ndescription: 'yes'\nauthor: acme\n",
		contentHash: "sha256:b19a547d07c9992c3792fd151b88441d37ad7faa018bec90f238029d9e539f26",
		deployed:    []string{".claude/agents/helper.md", ".github/agents/helper.agent.md"},
	},
}

func virtualFileRepo(t *testing.T, tags ...string) string {
	t.Helper()
	return summaryGitRepo(t, "acme/tools", map[string]string{
		"apm.yml":                    "name: tools\nversion: 1.0.0\n",
		".apm/agents/other.agent.md": summaryAgentFile("other", "other"),
		".apm/instructions/style.instructions.md": "# Style\n",
		"README.md": "tools\n",
		".github/instructions/testing.instructions.md": virtualInstruction,
		".github/prompts/review.prompt.md":             virtualPrompt,
		".github/agents/helper.agent.md":               virtualAgent,
	}, tags...)
}

func virtualFileProject(t *testing.T, path, ref string) {
	t.Helper()
	entry := "    - git: acme/tools\n      path: " + path + "\n"
	if ref != "" {
		entry += "      ref: \"" + ref + "\"\n"
	}
	summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude, copilot]\ndependencies:\n  apm:\n" + entry})
	useLocalGitRemotes(t)
}

func virtualFileInstall(t *testing.T, frozen bool) (string, error) {
	t.Helper()
	deps := &installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}
	var err error
	out := captureInstallStdout(t, func() {
		err = runInstall(deps, frozen, true, "", nil, nil)
	})
	return elapsed86.ReplaceAllString(out, "in <t>s."), err
}

func projectFiles(t *testing.T, roots ...string) []string {
	t.Helper()
	var files []string
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, filepath.ToSlash(p))
			}
			return nil
		})
	}
	slices.Sort(files)
	return files
}

func TestInstall_VirtualFilePackageDeploysOnlyThatFile(t *testing.T) {
	for _, c := range virtualFileCases {
		t.Run(filepath.Base(c.path), func(t *testing.T) {
			virtualFileProject(t, c.path, "")
			commit := virtualFileRepo(t)

			out, err := virtualFileInstall(t, false)
			if err != nil {
				t.Fatalf("install: %v\n%s", err, out)
			}
			if want := " > Resolving " + c.name + "...\n"; !strings.Contains(out, want) {
				t.Errorf("install output:\n%s\nwant %q", out, want)
			}
			if want := "acme/tools/" + c.path + " #main @" + commit[:8] + "\n"; !strings.Contains(out, want) {
				t.Errorf("install output:\n%s\nwant a header ending %q", out, want)
			}
			if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
				t.Errorf("deployed files = %q, want %q", got, c.deployed)
			}
			dir := filepath.Join("apm_modules", filepath.FromSlash(c.moduleDir))
			wantModule := []string{filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(c.file))), filepath.ToSlash(filepath.Join(dir, "apm.yml"))}
			if got := projectFiles(t, "apm_modules"); !slices.Equal(got, wantModule) {
				t.Errorf("apm_modules holds %q, want %q", got, wantModule)
			}
			if got := readTestFile(t, filepath.Join(dir, "apm.yml")); got != c.apmYML {
				t.Errorf("apm.yml =\n%q\nwant the Oracle's\n%q", got, c.apmYML)
			}
			source := readTestFile(t, filepath.Join("acme", "tools", filepath.FromSlash(c.path)))
			if got := readTestFile(t, filepath.Join(dir, filepath.FromSlash(c.file))); got != source {
				t.Errorf("%s = %q, want the source's bytes %q", c.file, got, source)
			}

			entry := subdirLockEntry(t, ".", "acme/tools/"+c.path)
			if entry.ResolvedCommit != commit {
				t.Errorf("resolved_commit = %q, want %q", entry.ResolvedCommit, commit)
			}
			if entry.ContentHash != c.contentHash {
				t.Errorf("content_hash = %q, want the Oracle's %q", entry.ContentHash, c.contentHash)
			}
			if entry.TreeSHA256 != "" {
				t.Errorf("tree_sha256 = %q, want none", entry.TreeSHA256)
			}
			if entry.Name != c.name || entry.PackageType != "apm_package" || !entry.IsVirtual || entry.Version != "1.0.0" {
				t.Errorf("entry name=%q package_type=%q is_virtual=%v version=%q, want %q apm_package true 1.0.0",
					entry.Name, entry.PackageType, entry.IsVirtual, entry.Version, c.name)
			}
			deployed := slices.Clone(entry.DeployedFiles)
			slices.Sort(deployed)
			if !slices.Equal(deployed, c.deployed) {
				t.Errorf("deployed_files = %q, want %q", deployed, c.deployed)
			}
		})
	}
}

func TestInstall_VirtualFilePackageReusesCopy(t *testing.T) {
	c := virtualFileCases[0]
	virtualFileProject(t, c.path, "")
	commit := virtualFileRepo(t)
	if out, err := virtualFileInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	lock := readTestFile(t, "apm.lock.yaml")
	if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
		t.Fatalf("first install deployed %q, want %q", got, c.deployed)
	}
	if err := os.Rename("acme", "gone"); err != nil {
		t.Fatal(err)
	}

	out, err := virtualFileInstall(t, false)
	if err != nil {
		t.Fatalf("second install with the remote gone: %v\n%s", err, out)
	}
	if want := " @" + commit[:8] + " (cached)\n"; !strings.Contains(out, want) || strings.Contains(out, "Resolving") {
		t.Errorf("second install output:\n%s\nwant a header ending %q and no Resolving line", out, want)
	}
	if got := readTestFile(t, "apm.lock.yaml"); got != lock {
		t.Errorf("second install changed the lock:\n%s\nwant:\n%s", got, lock)
	}
	if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
		t.Errorf("second install left %q deployed, want %q", got, c.deployed)
	}
}

func TestInstall_VirtualFilePackageRefetchesChangedCopy(t *testing.T) {
	c := virtualFileCases[0]
	virtualFileProject(t, c.path, "")
	virtualFileRepo(t)
	if out, err := virtualFileInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	lock := readTestFile(t, "apm.lock.yaml")
	copied := filepath.Join("apm_modules", filepath.FromSlash(c.moduleDir), filepath.FromSlash(c.file))
	writeCompileFile(t, ".", filepath.ToSlash(copied), "# edited\n")

	out, err := virtualFileInstall(t, false)
	if err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	if !strings.Contains(out, " > Resolving "+c.name+"...\n") || strings.Contains(out, "(cached)") {
		t.Errorf("second install output:\n%s\nwant a Resolving line and no (cached)", out)
	}
	if got := readTestFile(t, copied); got != virtualInstruction {
		t.Errorf("%s = %q after the install, want the source again", copied, got)
	}
	if got := readTestFile(t, "apm.lock.yaml"); got != lock {
		t.Errorf("second install changed the lock:\n%s\nwant:\n%s", got, lock)
	}
}

func TestInstall_VirtualFilePackageFrozenFromLockOnly(t *testing.T) {
	c := virtualFileCases[1]
	virtualFileProject(t, c.path, "")
	virtualFileRepo(t)
	if out, err := virtualFileInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	lock := readTestFile(t, "apm.lock.yaml")
	want := map[string]string{}
	for _, rel := range c.deployed {
		want[rel] = readTestFile(t, rel)
	}
	for _, dir := range []string{"apm_modules", ".claude", ".github"} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}

	out, err := virtualFileInstall(t, true)
	if err != nil {
		t.Fatalf("frozen install from the lock alone: %v\n%s", err, out)
	}
	for rel, content := range want {
		if got := readTestFile(t, rel); got != content {
			t.Errorf("%s = %q after the frozen install, want %q", rel, got, content)
		}
	}
	if got := readTestFile(t, "apm.lock.yaml"); got != lock {
		t.Errorf("frozen install changed the lock:\n%s\nwant:\n%s", got, lock)
	}
}

func TestInstall_VirtualFilePackageAnnotatedTag(t *testing.T) {
	c := virtualFileCases[2]
	virtualFileProject(t, c.path, "^1.0.0")
	commit := virtualFileRepo(t)
	gitCmd(t, "acme/tools", "tag", "-a", "v1.0.0", "-m", "release")

	out, err := virtualFileInstall(t, false)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if want := " #v1.0.0 @" + commit[:8] + "\n"; !strings.Contains(out, want) {
		t.Errorf("install output:\n%s\nwant a header ending %q", out, want)
	}
	entry := subdirLockEntry(t, ".", "acme/tools/"+c.path)
	if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
		t.Errorf("deployed files = %q, want %q", got, c.deployed)
	}
	if entry.ResolvedCommit != commit || entry.Version != "1.0.0" {
		t.Errorf("resolved_commit = %q version = %q, want the commit %q and 1.0.0", entry.ResolvedCommit, entry.Version, commit)
	}
}

func TestInstall_VirtualFilePackageRefusesWhatIsNoFile(t *testing.T) {
	for _, tc := range []struct{ name, path, want string }{
		{"missing", ".github/prompts/absent.prompt.md", `virtual file ".github/prompts/absent.prompt.md" not found in cloned repository`},
		{"directory", "dir.prompt.md", `virtual file "dir.prompt.md" is not a regular file`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			virtualFileProject(t, tc.path, "")
			writeCompileFile(t, "acme/tools", "dir.prompt.md/x.md", "x\n")
			virtualFileRepo(t)

			out, err := virtualFileInstall(t, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install error = %v, want one holding %q\n%s", err, tc.want, out)
			}
			if _, err := os.Stat("apm.lock.yaml"); !os.IsNotExist(err) {
				t.Errorf("the failed install wrote a lock (%v)", err)
			}
			if got := projectFiles(t, ".claude", ".github"); len(got) != 0 {
				t.Errorf("the failed install deployed %q", got)
			}
		})
	}
}

func TestInstall_VirtualFilePackageRefusesSymlinkOutOfTheRepository(t *testing.T) {
	virtualFileProject(t, ".github/prompts/link.prompt.md", "")
	writeCompileFile(t, "..", "gitconfig", "[core]\n\tsymlinks = true\n")
	writeCompileFile(t, "..", "outside.prompt.md", "outside\n")
	if err := os.MkdirAll(filepath.Join("acme", "tools", ".github", "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "..", "..", "..", "outside.prompt.md"), filepath.Join("acme", "tools", ".github", "prompts", "link.prompt.md")); err != nil {
		t.Skipf("cannot make a symlink: %v", err)
	}
	virtualFileRepo(t)

	out, err := virtualFileInstall(t, false)
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("install error = %v, want the symlink refused\n%s", err, out)
	}
	if _, err := os.Stat("apm.lock.yaml"); !os.IsNotExist(err) {
		t.Errorf("the failed install wrote a lock (%v)", err)
	}
	if got := projectFiles(t, ".claude", ".github", "apm_modules"); len(got) != 0 {
		t.Errorf("the failed install wrote %q", got)
	}
}

func TestUninstall_VirtualFilePackage(t *testing.T) {
	c := virtualFileCases[0]
	virtualFileProject(t, c.path, "")
	virtualFileRepo(t)
	if out, err := virtualFileInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
		t.Fatalf("install deployed %q, want %q", got, c.deployed)
	}

	var err error
	out := captureUninstallStdout(t, func() { err = runUninstall([]string{"acme/tools/" + c.path}, uninstallOptions{}) })
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if got := projectFiles(t, ".claude", ".github", "apm_modules"); len(got) != 0 {
		t.Errorf("uninstall left %q", got)
	}
	if strings.Contains(readTestFile(t, "apm.yml"), c.path) {
		t.Errorf("uninstall left the entry in apm.yml:\n%s", readTestFile(t, "apm.yml"))
	}
	if data, err := os.ReadFile("apm.lock.yaml"); err == nil && strings.Contains(string(data), c.path) {
		t.Errorf("uninstall left the entry in the lock:\n%s", data)
	}
}

func TestManifestDeclaredKey_VirtualFileIsNamedAfterItsLastPart(t *testing.T) {
	for _, vpath := range []string{
		".github/prompts/review.prompt.md",
		`.github\prompts\review.prompt.md`,
		`.github/prompts/q\..\review.prompt.md`,
	} {
		ref := &manifest.DependencyReference{RepoURL: "acme/tools", VirtualPath: vpath}
		if got := manifestDeclaredKey(ref); got != "acme/tools-review" {
			t.Errorf("manifestDeclaredKey(%q) = %q, want %q", vpath, got, "acme/tools-review")
		}
		if got := ref.ModuleDir(); got != "acme/tools-review" {
			t.Errorf("ModuleDir(%q) = %q, want %q", vpath, got, "acme/tools-review")
		}
	}
}

func TestInstall_VirtualFilePackageBackslashPathOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a backslash separates a path on Windows alone")
	}
	c := virtualFileCases[0]
	virtualFileProject(t, `'.github\instructions\testing.instructions.md'`, "")
	virtualFileRepo(t)

	out, err := virtualFileInstall(t, false)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	dir := filepath.Join("apm_modules", filepath.FromSlash(c.moduleDir))
	wantModule := []string{filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(c.file))), filepath.ToSlash(filepath.Join(dir, "apm.yml"))}
	if got := projectFiles(t, "apm_modules"); !slices.Equal(got, wantModule) {
		t.Errorf("apm_modules holds %q, want %q", got, wantModule)
	}
	if got := readTestFile(t, filepath.Join(dir, "apm.yml")); got != c.apmYML {
		t.Errorf("apm.yml =\n%q\nwant the Oracle's\n%q", got, c.apmYML)
	}
	if got := projectFiles(t, ".claude", ".github"); !slices.Equal(got, c.deployed) {
		t.Errorf("deployed files = %q, want %q", got, c.deployed)
	}
}

func TestInstall_VirtualFilePackageBackslashCannotLeaveTheClone(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a backslash separates a path on Windows alone")
	}
	virtualFileProject(t, `'..\..\secret.prompt.md'`, "")
	virtualFileRepo(t)
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	if err := os.WriteFile(filepath.Join(tmp, "secret.prompt.md"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := virtualFileInstall(t, false)
	if err == nil {
		t.Fatalf("install succeeded:\n%s", out)
	}
	if want := `path ..\..\secret.prompt.md leaves the package`; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want it to hold %q", err, want)
	}
	if got := projectFiles(t, "apm_modules", ".claude", ".github"); len(got) != 0 {
		t.Errorf("install left %q", got)
	}
	if _, err := os.Stat("apm.lock.yaml"); !os.IsNotExist(err) {
		t.Errorf("apm.lock.yaml: %v, want none", err)
	}
}

func TestInstall_VirtualFilePackageRefusesADirectorySymlinkOutOfTheRepository(t *testing.T) {
	paths := []string{".github/linked/x.prompt.md"}
	if runtime.GOOS == "windows" {
		paths = append(paths, `'.github\linked\x.prompt.md'`)
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			virtualFileProject(t, p, "")
			writeCompileFile(t, "..", "gitconfig", "[core]\n\tsymlinks = true\n")
			outside, err := filepath.Abs(filepath.Join("..", "outside"))
			if err != nil {
				t.Fatal(err)
			}
			writeCompileFile(t, outside, "x.prompt.md", "outside\n")
			if err := os.MkdirAll(filepath.Join("acme", "tools", ".github"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join("acme", "tools", ".github", "linked")); err != nil {
				t.Skipf("cannot make a symlink: %v", err)
			}
			virtualFileRepo(t)

			out, err := virtualFileInstall(t, false)
			if err == nil || !strings.Contains(err.Error(), "outside the package") {
				t.Fatalf("install error = %v, want the directory symlink refused\n%s", err, out)
			}
			if _, err := os.Stat("apm.lock.yaml"); !os.IsNotExist(err) {
				t.Errorf("the failed install wrote a lock (%v)", err)
			}
			if got := projectFiles(t, ".claude", ".github", "apm_modules"); len(got) != 0 {
				t.Errorf("the failed install wrote %q", got)
			}
		})
	}
}

func TestInstall_VirtualFilePackageTakesTheFileOfTheNewHost(t *testing.T) {
	gitFetchProject(t, "    - o/v/prompts/x.prompt.md\n")
	summaryGitRepo(t, "o/v", map[string]string{"prompts/x.prompt.md": "first\n", "prompts/y.prompt.md": "other\n"})
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	writeCompileFile(t, "o/v", "prompts/x.prompt.md", "second\n")
	gitCmd(t, "o/v", "commit", "-am", "second")
	gitFetchMoveHost(t, "o/v/prompts/x.prompt.md", "gitlab.com/o/v/prompts/x.prompt.md")

	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("install after the host change: %v\n%s", err, out)
	}
	if got := projectFiles(t, "apm_modules"); !slices.Equal(got, []string{"apm_modules/o/v-x/.apm/prompts/x.prompt.md", "apm_modules/o/v-x/apm.yml"}) {
		t.Errorf("apm_modules = %q", got)
	}
	if got := readTestFile(t, "apm_modules/o/v-x/.apm/prompts/x.prompt.md"); got != "second\n" {
		t.Errorf("the package holds %q, want the file of the new host's commit", got)
	}
	if got := readTestFile(t, ".claude/commands/x.md"); !strings.HasSuffix(got, "\nsecond") {
		t.Errorf("deployed command = %q, want the file of the new host's commit", got)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := lockfile.ComputePackageHash(filepath.Join("apm_modules", "o", "v-x"))
	if err != nil {
		t.Fatal(err)
	}
	if entry := subdirLockEntry(t, wd, "o/v/prompts/x.prompt.md"); entry.ContentHash != want || entry.Host != "gitlab.com" {
		t.Errorf("lock records content_hash %q at host %q, want %q at gitlab.com", entry.ContentHash, entry.Host, want)
	}
}

func TestInstall_VirtualFilePackageParentAfterAMissingComponentCannotLeaveTheClone(t *testing.T) {
	paths := []string{"missing/../../../sample.prompt.md"}
	if runtime.GOOS == "windows" {
		paths = append(paths, `'missing\..\..\..\sample.prompt.md'`)
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			virtualFileProject(t, p, "")
			virtualFileRepo(t)
			tmp := t.TempDir()
			t.Setenv("TMP", tmp)
			t.Setenv("TMPDIR", tmp)
			if err := os.WriteFile(filepath.Join(tmp, "sample.prompt.md"), []byte("sample\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			out, err := virtualFileInstall(t, false)
			if err == nil {
				t.Fatalf("install succeeded:\n%s", out)
			}
			if want := "leaves the package"; !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want it to hold %q", err, want)
			}
			if got := projectFiles(t, "apm_modules", ".claude", ".github"); len(got) != 0 {
				t.Errorf("install left %q", got)
			}
			if _, err := os.Stat("apm.lock.yaml"); !os.IsNotExist(err) {
				t.Errorf("apm.lock.yaml: %v, want none", err)
			}
		})
	}
}

func TestInstall_VirtualFilePackageWrapsAnEscapedDescription(t *testing.T) {
	virtualFileProject(t, "review.prompt.md", "")
	summaryGitRepo(t, "acme/tools", map[string]string{"review.prompt.md": "---\ndescription: " + strings.Repeat("a", 75) + "\tb\n---\nReview.\n"})

	out, err := virtualFileInstall(t, false)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	want := "name: tools-review\nversion: 1.0.0\ndescription: \"" + strings.Repeat("a", 75) + "\\t\\\n  b\"\nauthor: acme\n"
	if got := readTestFile(t, filepath.Join("apm_modules", "acme", "tools-review", "apm.yml")); got != want {
		t.Errorf("apm.yml =\n%q\nwant the Oracle's\n%q", got, want)
	}
}

func TestDepsList_VirtualFilePackageOnlyTheLockDeclares(t *testing.T) {
	summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude, copilot]\ndependencies:\n  apm:\n    - acme/parent\n"})
	useLocalGitRemotes(t)
	summaryGitRepo(t, "acme/parent", map[string]string{"apm.yml": "name: parent\nversion: 1.0.0\ndependencies:\n  apm:\n    - git: acme/tools\n      path: .github/prompts/review.prompt.md\n"})
	virtualFileRepo(t)
	if out, err := virtualFileInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}

	var list strings.Builder
	if err := runDepsList(&list, false, false, false, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(list.String(), "orphaned") {
		t.Errorf("deps list calls a package the lock declares orphaned:\n%s", list.String())
	}
	row := regexp.MustCompile(`│ acme/tools-review +│ 1\.0\.0 +│ github +│ +1 +│`)
	if !row.MatchString(list.String()) {
		t.Errorf("deps list has no github row for acme/tools-review:\n%s", list.String())
	}

	var tree strings.Builder
	if err := runDepsTree(&tree, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tree.String(), "acme/tools/.github/prompts/review.prompt.md@1.0.0") || strings.Contains(tree.String(), "could not place") {
		t.Errorf("deps tree does not hang the package under its parent:\n%s", tree.String())
	}
}
