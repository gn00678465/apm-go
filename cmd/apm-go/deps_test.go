package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testdata/deps holds Oracle 0.33.0's stdout with apm-go's status symbols and
// without the Oracle's "Run 'apm prune'" line.
var depsTestdata, _ = filepath.Abs(filepath.Join("testdata", "deps"))

func depsGolden(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(depsTestdata, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Package rows and their warnings follow the file system's directory order.
func normalizeDepsList(out string) string {
	lines := strings.Split(out, "\n")
	kind := func(line string) int {
		switch {
		case strings.HasPrefix(line, "│"):
			return 1
		case strings.HasPrefix(line, " ! Failed to inspect package "):
			return 2
		case strings.HasPrefix(line, "  - "):
			return 3
		default:
			return 0
		}
	}
	for i := 0; i < len(lines); {
		k := kind(lines[i])
		j := i + 1
		for k != 0 && j < len(lines) && kind(lines[j]) == k {
			j++
		}
		if k != 0 {
			slices.Sort(lines[i:j])
		}
		i = j
	}
	return strings.Join(lines, "\n")
}

func TestNormalizeDepsList(t *testing.T) {
	want := " ! Failed to inspect package a\n ! Failed to inspect package b\n│ a │\n│ b │\n i Skills by package:\n  - a: one\n  - b: two\n"
	shuffled := " ! Failed to inspect package b\n ! Failed to inspect package a\n│ b │\n│ a │\n i Skills by package:\n  - b: two\n  - a: one\n"
	if normalizeDepsList(shuffled) != normalizeDepsList(want) {
		t.Fatal("equivalent output differs by directory order")
	}
	if normalizeDepsList(strings.Replace(shuffled, "│ a │", "│ c │", 1)) == normalizeDepsList(want) {
		t.Fatal("a different package row compared equal")
	}
}

func TestDepsList_FilesystemOrder(t *testing.T) {
	root := t.TempDir()
	depsWriteFiles(t, root,
		"apm_modules/acme/one/apm.yml", "name: one\nversion: 1.0.0\n",
		"apm_modules/acme/two/apm.yml", "name: two\nversion: 1.0.0\n",
	)
	f, err := os.Open(filepath.Join(root, "apm_modules", "acme"))
	if err != nil {
		t.Fatal(err)
	}
	names, err := f.Readdirnames(-1)
	closeErr := f.Close()
	if err != nil || closeErr != nil || len(names) != 2 {
		t.Fatalf("directory entries %v, read error %v, close error %v", names, err, closeErr)
	}
	out, err := runDeps(t, root, t.TempDir(), "deps", "list")
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Index(out, "│ acme/"+names[0])
	second := strings.Index(out, "│ acme/"+names[1])
	if first < 0 || second < 0 || first >= second {
		t.Fatalf("directory order %v, output:\n%s", names, out)
	}
}

// depsWriteFiles writes files in the order given, path then content.
func depsWriteFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for i := 0; i+1 < len(files); i += 2 {
		rel, content := files[i], files[i+1]
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// runDeps runs `apm-go <args>` in proj with HOME set to home and returns
// stdout.
func runDeps(t *testing.T, proj, home string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(proj)
	setTestHome(t, home)
	t.Setenv("COLUMNS", "")
	t.Setenv("TTY_FORCE", "")
	var err error
	out := captureStdout(t, func() {
		root := buildRootCmd()
		root.SetArgs(args)
		_, err = root.ExecuteC()
	})
	return out, err
}

// depsOrphanProject is a project whose apm_modules holds its local package, a
// package with only SKILL.md that nothing declares, and three apm.yml files
// the Oracle refuses (no version, broken YAML, empty version).
func depsOrphanProject(t *testing.T) (proj, home string) {
	root := t.TempDir()
	proj, home = filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - ./dep\n",
		"apm_modules/_local/dep/apm.yml", "name: dep\nversion: 2.3.4\n",
		"apm_modules/_local/dep/.apm/agents/a.agent.md", "x\n",
		"apm_modules/_local/dep/.apm/skills/sk1/SKILL.md", "x\n",
		"apm_modules/_local/dep/.apm/prompts/p.prompt.md", "x\n",
		"apm_modules/_local/dep/.apm/instructions/i.instructions.md", "x\n",
		"apm_modules/_local/dep/hooks/h.json", "{}\n",
		"apm_modules/acme/noversion/apm.yml", "name: nov\n",
		"apm_modules/acme/badyaml/apm.yml", "name: [x\n",
		"apm_modules/acme/emptyver/apm.yml", "name: ev\nversion: \"\"\n",
		"apm_modules/acme/skillonly/SKILL.md", "x\n",
	)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return proj, home
}

func TestDepsList_OrphanAndFailedInspect(t *testing.T) {
	proj, home := depsOrphanProject(t)
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatalf("deps list: %v", err)
	}
	want := depsGolden(t, "orphan-project.stdout")
	if normalizeDepsList(out) != normalizeDepsList(want) {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

func TestDepsList_SkillsProject(t *testing.T) {
	proj, home := depsOrphanProject(t)
	out, err := runDeps(t, proj, home, "deps", "list", "--skills")
	if err != nil {
		t.Fatalf("deps list --skills: %v", err)
	}
	want := strings.Replace(depsGolden(t, "orphan-project.stdout"), " ! 1 orphaned",
		" i Skills by package:\n  - _local/dep: sk1\n  - acme/skillonly: skillonly\n ! 1 orphaned", 1)
	if normalizeDepsList(out) != normalizeDepsList(want) {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

// globalHome is ~/.apm with acme/pkg declared and its transitive acme/child,
// which an Oracle lock marks is_insecure.
func globalHome(t *testing.T) (proj, home string) {
	root := t.TempDir()
	proj, home = filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, home,
		".apm/apm.yml", "name: home\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/pkg\n",
		".apm/apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n"+
			"- repo_url: acme/pkg\n  resolved_commit: abc1234def5678abc1234def5678abc1234def56\n"+
			"- repo_url: acme/child\n  resolved_commit: fed9876cba5432fed9876cba5432fed9876cba54\n  depth: 2\n  resolved_by: acme/pkg\n  is_insecure: true\n",
		".apm/apm_modules/acme/pkg/apm.yml", "name: pkg\nversion: 1.2.0\n",
		".apm/apm_modules/acme/pkg/.apm/agents/a.agent.md", "x\n",
		".apm/apm_modules/acme/pkg/.apm/prompts/p.prompt.md", "x\n",
		".apm/apm_modules/acme/pkg/.apm/skills/s1/SKILL.md", "x\n",
		".apm/apm_modules/acme/child/SKILL.md", "x\n",
	)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	return proj, home
}

const noProjectDeps = " i No APM dependencies installed (Project scope)\n"

func TestDepsList_Global(t *testing.T) {
	skills := " i Skills by package:\n  - acme/pkg: s1\n  - acme/child: child\n"
	for _, tc := range []struct {
		name, golden, extra string
		args                []string
	}{
		{"global", "global.stdout", "", []string{"-g"}},
		{"all wins over global", "global-all.stdout", "", []string{"-g", "--all"}},
		{"insecure origin", "global-insecure.stdout", "", []string{"-g", "--insecure"}},
		{"all insecure", "global-all-insecure.stdout", "", []string{"--all", "--insecure"}},
		{"global skills", "global.stdout", skills, []string{"-g", "--skills"}},
		{"all skills", "global-all.stdout", skills, []string{"--all", "--skills"}},
		{"insecure skills", "global-insecure.stdout", " i Skills by package:\n  - acme/child: child\n", []string{"-g", "--insecure", "--skills"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := depsGolden(t, tc.golden) + tc.extra
			proj, home := globalHome(t)
			out, err := runDeps(t, proj, home, append([]string{"deps", "list"}, tc.args...)...)
			if err != nil {
				t.Fatalf("deps list: %v", err)
			}
			if normalizeDepsList(out) != normalizeDepsList(want) {
				t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
			}
		})
	}
}

func TestDepsTree_Global(t *testing.T) {
	proj, home := globalHome(t)
	out, err := runDeps(t, proj, home, "deps", "tree", "-g")
	if err != nil {
		t.Fatalf("deps tree -g: %v", err)
	}
	want := depsGolden(t, "global-tree.stdout")
	if out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

func TestDepsTree_Unresolved(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: tproj\nversion: 1.0.0\n",
		"apm.lock.yaml", `lockfile_version: '1'
dependencies:
- repo_url: a/one
  version: 3.0.0
  resolved_commit: aaaa111bbbbccccddddeeeeffff0000111122223
- repo_url: x/dup
  virtual_path: p1
  is_virtual: true
  resolved_ref: main
- repo_url: x/dup
  virtual_path: p2
  is_virtual: true
- repo_url: b/two
  depth: 2
  resolved_by: nobody/here
  resolved_commit: bbbb222ccccddddeeeeffff00001111222233334
- repo_url: c/three
  depth: 2
  resolved_by: x/dup
- repo_url: d/four
  depth: 3
  resolved_by: b/two
- repo_url: e/five
  depth: 2
  resolved_by: a/one
- repo_url: f/six
  depth: 3
  resolved_by: e/five
`,
	)
	out, err := runDeps(t, proj, home, "deps", "tree")
	if err != nil {
		t.Fatalf("deps tree: %v", err)
	}
	want := strings.ReplaceAll(depsGolden(t, "unresolved-tree.stdout"), "run apm install", "run apm-go install")
	if out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

// An absolute local_path replaces apm_modules in Python's apm_modules / key,
// so the Oracle summarizes the source directory; a relative one names no
// directory and gets no summary.
func TestDepsTree_LocalDependencySummary(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	src := filepath.Join(root, "src", "absdep")
	depsWriteFiles(t, src,
		"apm.yml", "name: absdep\nversion: 0.1.0\n",
		".apm/agents/a.agent.md", "x\n",
		"SKILL.md", "x\n",
	)
	depsWriteFiles(t, proj,
		"apm.yml", "name: lproj\nversion: 1.0.0\n",
		"apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n"+
			"- repo_url: _local/absdep\n  source: local\n  local_path: "+src+"\n  version: 0.1.0\n"+
			"- repo_url: _local/reldep\n  source: local\n  local_path: ./reldep\n  version: 0.2.0\n",
		"apm_modules/_local/reldep/apm.yml", "name: reldep\nversion: 0.2.0\n",
		"apm_modules/_local/reldep/.apm/agents/a.agent.md", "x\n",
	)
	out, err := runDeps(t, proj, home, "deps", "tree")
	if err != nil {
		t.Fatalf("deps tree: %v", err)
	}
	want := depsGolden(t, "local-tree.stdout")
	if out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

// Without a lock the tree comes from a scan of apm_modules: name@version from
// each apm.yml, @error for one that is not YAML, @unknown without a version.
func TestDepsTree_ScanWithoutLock(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm_modules/acme/good/apm.yml", "name: goodname\nversion: 1.0.0\n",
		"apm_modules/acme/good/.apm/prompts/p.prompt.md", "x\n",
		"apm_modules/acme/bad/apm.yml", "name: [x\n",
		"apm_modules/acme/nov/apm.yml", "name: novname\n",
		"apm_modules/acme/sk/SKILL.md", "x\n",
		"apm_modules/.hidden/pkg/apm.yml", "name: h\nversion: 1.0.0\n",
		"apm_modules/acme-b/z/apm.yml", "name: z\nversion: 9.9.9\n",
	)
	out, err := runDeps(t, proj, home, "deps", "tree")
	if err != nil {
		t.Fatalf("deps tree: %v", err)
	}
	want := depsGolden(t, "scan-tree.stdout")
	if out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}

	out, err = runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatalf("deps list: %v", err)
	}
	wantList := depsGolden(t, "scan-project.stdout")
	if normalizeDepsList(out) != normalizeDepsList(wantList) {
		t.Errorf("deps list stdout:\n%s\nwant:\n%s", out, wantList)
	}
}

// deps reads and never writes: with no ~/.apm, -g does not create it.
func TestDeps_GlobalWritesNothing(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	for _, d := range []string{proj, home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"deps", "list", "-g"}, {"deps", "list", "--all"}, {"deps", "tree", "-g"}} {
		out, err := runDeps(t, proj, home, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		want := map[string]string{
			"list": " i No APM dependencies installed (Global scope)\n",
			"tree": "my-project (local)\n└── No dependencies installed\n",
		}[args[1]]
		if args[2] == "--all" {
			want = noProjectDeps + "\n" + want
		}
		if out != want {
			t.Errorf("%v stdout:\n%s\nwant:\n%s", args, out, want)
		}
	}
	for _, d := range []string{proj, home} {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) != 0 {
			t.Errorf("%s: entries %v, err %v; want an empty directory", d, entries, err)
		}
	}
}

func TestDeps_NoSubcommandIsUsageError(t *testing.T) {
	root := t.TempDir()
	_, err := runDeps(t, root, root, "deps")
	if err == nil || exitCodeOf(err) != 2 {
		t.Fatalf("deps: err %v, exit %d; want exit 2", err, exitCodeOf(err))
	}
	_, err = runDeps(t, root, root, "deps", "nope")
	if err == nil || exitCodeOf(err) != 2 || err.Error() != `unknown command "nope" for "apm-go deps"` {
		t.Fatalf("deps nope: err %v; want the usage error unknown command", err)
	}
}

// ntJoin is ntpath.join, which PureWindowsPath(apm_modules) / key runs for the
// Oracle on Windows; each want is what Python 3.12's ntpath.join returned.
func TestNtJoin(t *testing.T) {
	const base = `C:\proj\apm_modules`
	tests := []struct{ base, key, want string }{
		{base, `C:\src\dep`, `C:\src\dep`},
		{base, `C:/src/dep`, `C:/src/dep`},
		{base, `D:\src\dep`, `D:\src\dep`},
		{base, `\\server\share\dep`, `\\server\share\dep`},
		{base, `//server/share/dep`, `//server/share/dep`},
		{base, `\\?\UNC\server\share\dep`, `\\?\UNC\server\share\dep`},
		{base, `\src\dep`, `C:\src\dep`},
		{base, `/src/dep`, `C:/src/dep`},
		{base, `C:dep`, `C:\proj\apm_modules\dep`},
		{base, `c:dep`, `c:\proj\apm_modules\dep`},
		{base, `D:dep`, `D:dep`},
		{base, `_local/dep`, `C:\proj\apm_modules\_local/dep`},
		{base, `..\dep`, `C:\proj\apm_modules\..\dep`},
		{base, `~\hdep`, `C:\proj\apm_modules\~\hdep`},
		{base, `\\server`, `\\server`},
		{`\\server\share\apm_modules`, `/src/dep`, `\\server\share/src/dep`},
		{`apm_modules`, `/src/dep`, `/src/dep`},
	}
	for _, tt := range tests {
		if got := ntJoin(tt.base, tt.key); got != tt.want {
			t.Errorf("ntJoin(%q, %q) = %q, want %q", tt.base, tt.key, got, tt.want)
		}
	}
}

func depsTableRows(out string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "│") {
			continue
		}
		var cells []string
		for _, c := range strings.Split(strings.Trim(line, "│"), "│") {
			cells = append(cells, strings.TrimSpace(c))
		}
		rows = append(rows, cells)
	}
	return rows
}

func TestDepsList_DeclaredPackageWithoutManifest(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n"+
			"    - acme/plug\n    - acme/bundle\n    - acme/mono/skills/foo\n",
		"apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n"+
			"- repo_url: acme/bundle\n  resolved_commit: 1111111111111111111111111111111111111111\n  version: unknown\n"+
			"- repo_url: acme/mono\n  virtual_path: skills/foo\n  resolved_commit: 2222222222222222222222222222222222222222\n  version: unknown\n"+
			"- repo_url: acme/plug\n  resolved_commit: 3333333333333333333333333333333333333333\n  version: 1.3.2\n",
		"apm_modules/acme/plug/.claude-plugin/plugin.json", `{"name": "plug", "version": "1.3.2"}`+"\n",
		"apm_modules/acme/plug/skills/a/SKILL.md", "x\n",
		"apm_modules/acme/plug/skills/b/SKILL.md", "x\n",
		"apm_modules/acme/bundle/skills/x/SKILL.md", "x\n",
		"apm_modules/acme/bundle/skills/y/SKILL.md", "x\n",
		"apm_modules/acme/mono/skills/foo/SKILL.md", "x\n",
	)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatalf("deps list: %v", err)
	}
	got := depsTableRows(out)
	slices.SortFunc(got, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	want := [][]string{
		{"acme/bundle", "unknown", "github", "-", "-", "-", "-", "-"},
		{"acme/mono/skills/foo", "unknown", "github", "-", "-", "-", "1", "-"},
		{"acme/plug", "1.3.2", "github", "-", "-", "-", "-", "-"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) || strings.Contains(out, "orphaned") {
		t.Errorf("rows %q, stdout:\n%s", got, out)
	}
}

func TestDepsListSkills_PluginIsOnePackage(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/plug\n",
		"apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n"+
			"- repo_url: acme/plug\n  resolved_commit: 3333333333333333333333333333333333333333\n  version: 1.3.2\n",
		"apm_modules/acme/plug/.claude-plugin/plugin.json", `{"name": "plug", "version": "1.3.2"}`+"\n",
		"apm_modules/acme/plug/skills/a/SKILL.md", "x\n",
		"apm_modules/acme/plug/skills/b/SKILL.md", "x\n",
	)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runDeps(t, proj, home, "deps", "list", "--skills")
	if err != nil {
		t.Fatalf("deps list --skills: %v", err)
	}
	_, section, found := strings.Cut(out, " i Skills by package:\n")
	lines := strings.Split(strings.TrimSuffix(section, "\n"), "\n")
	if !found || len(lines) != 1 || !strings.HasPrefix(lines[0], "  - acme/plug: ") || strings.Contains(out, "orphaned") {
		t.Errorf("deps list --skills: want one skills line for the plugin acme/plug and no orphaned package, got:\n%s", out)
	}
}

func TestDepsList_SameNameLocalSlotsKeepTheirOwnLockVersion(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	entry := func(n string) string {
		return "- repo_url: _local/foo\n  source: local\n  local_path: ./foo\n" +
			"  resolved_commit: 1111111111111111111111111111111111111111\n" +
			"  declaring_parent: _local/p" + n + "\n  anchored_local_path: p" + n + "/foo\n  version: " + n + ".0.0\n"
	}
	depsWriteFiles(t, proj,
		"apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n"+entry("1")+entry("2"),
		"apm_modules/_local/8e283b838ded/foo/skills/s1/SKILL.md", "x\n",
		"apm_modules/_local/a864f18bd81d/foo/skills/s2/SKILL.md", "x\n",
	)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatalf("deps list: %v", err)
	}
	var versions []string
	for _, r := range depsTableRows(out) {
		versions = append(versions, r[0]+" "+r[1])
	}
	slices.Sort(versions)
	want := []string{"_local/foo 1.0.0", "_local/foo 2.0.0"}
	if !slices.Equal(versions, want) || strings.Contains(out, "orphaned") {
		t.Errorf("each slot takes the version of its own lock entry: want rows %q, got %q, stdout:\n%s", want, versions, out)
	}
}

func TestDepsList_DeclaredPackageWithDotName(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/.github\n",
		"apm_modules/acme/.github/skills/x/SKILL.md", "x\n",
		"apm_modules/acme/.hidden/apm.yml", "name: hidden\nversion: 9.9.9\n",
	)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatalf("deps list: %v", err)
	}
	got := depsTableRows(out)
	slices.SortFunc(got, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	want := [][]string{
		{"acme/.github", "unknown", "github", "-", "-", "-", "-", "-"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) || strings.Contains(out, "orphaned") || strings.Contains(out, "hidden") {
		t.Errorf("declared dot-named packages are rows and an undeclared one stays hidden: want %q, got %q, stdout:\n%s", want, got, out)
	}
}

func TestDeps_LeftoverBackupIsNoPackage(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/pkg\n",
		"apm_modules/acme/pkg/apm.yml", "name: pkg\nversion: 1.0.0\n",
		"apm_modules/"+updateBackupPrefix+"1/"+scratchMarker, scratchMarkerText,
		"apm_modules/"+updateBackupPrefix+"1/0/content/apm.yml", "name: leftover\nversion: 9.9.9\n",
		"apm_modules/"+uninstallRefreshPrefix+"1/"+scratchMarker, scratchMarkerText,
		"apm_modules/"+uninstallRefreshPrefix+"1/_local/dep/apm.yml", "name: leftover\nversion: 9.9.9\n",
	)
	depsWriteFiles(t, home, ".keep", "")
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"acme/pkg", "1.0.0", "github", "-", "-", "-", "-", "-"}}; !slices.EqualFunc(depsTableRows(out), want, slices.Equal) || strings.Contains(out, "orphaned") {
		t.Errorf("want %q, stdout:\n%s", want, out)
	}
	out, err = runDeps(t, proj, home, "deps", "tree")
	if err != nil {
		t.Fatal(err)
	}
	if want := "proj (local)\n└── pkg@1.0.0\n"; out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}

func TestDepsList_AliasIsListedUnderWhatItNames(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n"+
			"    - path: ./dep\n      alias: mine\n"+
			"    - git: acme/mono\n      path: sub/tool\n      alias: tool\n",
		"apm_modules/mine/apm.yml", "name: dep\nversion: 1.0.0\n",
		"apm_modules/tool/apm.yml", "name: tool\nversion: 2.0.0\n",
	)
	depsWriteFiles(t, home, ".keep", "")
	out, err := runDeps(t, proj, home, "deps", "list")
	if err != nil {
		t.Fatal(err)
	}
	got := depsTableRows(out)
	slices.SortFunc(got, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	want := [][]string{
		{"./dep", "1.0.0", "local", "-", "-", "-", "-", "-"},
		{"acme/mono/sub/tool", "2.0.0", "github", "-", "-", "-", "-", "-"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) || strings.Contains(out, "orphaned") {
		t.Errorf("want %q, got %q, stdout:\n%s", want, got, out)
	}
}

func TestDepsTree_ScanSkipsAnUndeclaredDotName(t *testing.T) {
	root := t.TempDir()
	proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
	depsWriteFiles(t, proj,
		"apm.yml", "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/.github\n",
		"apm_modules/acme/.github/apm.yml", "name: declared\nversion: 1.0.0\n",
		"apm_modules/acme/.hidden/apm.yml", "name: hidden\nversion: 9.9.9\n",
	)
	depsWriteFiles(t, home, ".keep", "")
	out, err := runDeps(t, proj, home, "deps", "tree")
	if err != nil {
		t.Fatal(err)
	}
	if want := "proj (local)\n└── declared@1.0.0\n"; out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
}
