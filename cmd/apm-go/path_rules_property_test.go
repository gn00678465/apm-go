package main

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

const (
	taken   = "taken"
	refused = "refused"
)

func verdict(err error) string {
	if err != nil {
		return refused
	}
	return taken
}

func yamlQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func manifestEntry(t *testing.T, lines ...string) (*manifest.DependencyReference, error) {
	t.Helper()
	doc, err := yamlcore.SafeLoad([]byte(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatalf("%q: %v", lines, err)
	}
	return manifest.ParseDepDict(doc.Content[0], 0)
}

func lockWithEntry(t *testing.T, fields ...string) error {
	t.Helper()
	src := "lockfile_version: '1'\ndependencies:\n- " + strings.Join(fields, "\n  ") + "\n"
	doc, err := yamlcore.SafeLoad([]byte(src))
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	_, err = lockfile.ParseLockfile(doc)
	return err
}

func lockReads(t *testing.T, field, value string, fields ...string) string {
	t.Helper()
	src := "lockfile_version: '1'\ndependencies:\n- " + strings.Join(append(fields, field+": "+yamlQuoted(value)), "\n  ") + "\n"
	doc, err := yamlcore.SafeLoad([]byte(src))
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	lock, err := lockfile.ParseLockfile(doc)
	if err != nil {
		return refused
	}
	if len(lock.Dependencies) != 1 {
		t.Fatalf("%q has %d dependencies", src, len(lock.Dependencies))
	}
	dep := lock.Dependencies[0]
	if read := map[string]string{"repo_url": dep.RepoURL, "local_path": dep.LocalPath}[field]; read != value {
		return "read as another value"
	}
	return taken
}

type verdictTally map[string]map[string]string

func (v verdictTally) add(class, got, example string) {
	if v[class] == nil {
		v[class] = map[string]string{}
	}
	if v[class][got] == "" {
		v[class][got] = example
	}
}

func (v verdictTally) check(t *testing.T, law string, want map[string]string, known map[string]*knownIssue) {
	t.Helper()
	for _, class := range slices.Sorted(maps.Keys(want)) {
		if len(v[class]) == 0 {
			t.Errorf("%s: no generated value is %q", law, class)
			continue
		}
		got := slices.Sorted(maps.Keys(v[class]))
		checkKnown(t, fmt.Sprintf("%s: %s, for example %q", law, class, v[class][got[0]]), strings.Join(got, " and "), want[class], known[class])
	}
	for class := range v {
		if want[class] == "" {
			t.Errorf("%s: unexpected class %q", law, class)
		}
	}
}

func modelAlias(s string) bool {
	s = strings.TrimSpace(s)
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return s != "" && s != "." && s != ".."
}

func TestPathRules_AliasIsReadAlikeInManifestAndLockProperty(t *testing.T) {
	const law = "an alias is one directory name wherever it is read"
	r := rand.New(rand.NewSource(395))
	parts := []string{"a", "Z", "9", ".", "..", "_", "-", "/", `\`, ":", " ", "é", "x"}
	forms := [][]string{
		{"git: acme/tools"}, {"git: acme/tools", "path: pkg"}, {"path: ./dep"}, {"name: acme/tools"},
		{"git: parent", "path: pkg"}, {"id: acme/tools", "version: 1.0.0"},
	}
	verdicts := map[bool]int{}
	for i := 0; i < 4000; i++ {
		alias := ""
		for n := r.Intn(5); n >= 0; n-- {
			alias += parts[r.Intn(len(parts))]
		}
		want := refused
		if modelAlias(alias) {
			want = taken
		}
		verdicts[want == taken]++
		line := "alias: " + yamlQuoted(alias)
		for _, form := range forms {
			ref, err := manifestEntry(t, append(slices.Clone(form), line)...)
			if got := verdict(err); got != want {
				t.Fatalf("%s: apm.yml %q with alias %q: %s (%v), want %s", law, form, alias, got, err, want)
			}
			if err == nil && ref.Alias != strings.TrimSpace(alias) {
				t.Fatalf("%s: apm.yml %q reads alias %q as %q", law, form, alias, ref.Alias)
			}
		}
		if err := lockWithEntry(t, "repo_url: acme/tools", line); verdict(err) != want {
			t.Fatalf("%s: apm.lock.yaml with alias %q: %s (%v), want %s", law, alias, verdict(err), err, want)
		}
	}
	if verdicts[true] < 200 || verdicts[false] < 200 {
		t.Fatalf("the generated aliases are one-sided: %v", verdicts)
	}
}

func modelRelativePath(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(p, "/") || runtime.GOOS == "windows" && len(p) > 1 && p[1] == ':' {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}

func packageTree(t *testing.T, names []string, depth int) string {
	t.Helper()
	root := t.TempDir()
	var grow func(dir string, depth int)
	grow = func(dir string, depth int) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if depth == 0 {
			return
		}
		for _, name := range names {
			grow(filepath.Join(dir, name), depth-1)
		}
	}
	grow(root, depth)
	return root
}

func TestPathRules_PackagePathIsReadAlikeInManifestAndLockProperty(t *testing.T) {
	const law = "the path of a package in its repository is relative and has no .., in apm.yml and in apm.lock.yaml"
	r := rand.New(rand.NewSource(396))
	names := []string{"pkg", "a.b", "..x"}
	tree, modules := packageTree(t, names, 4), t.TempDir()
	prefixes := []string{"", "", "", "", "/", `\`, "//"}
	if runtime.GOOS == "windows" {
		prefixes = append(prefixes, "C:", "C:/", `C:\`)
	}
	manifestTakes := func(value, alias string) (string, error) {
		lines := []string{"git: acme/mono", "path: " + yamlQuoted(value)}
		if alias != "" {
			lines = append(lines, "alias: "+alias)
		}
		ref, err := manifestEntry(t, lines...)
		if err != nil {
			return "", err
		}
		if !archive.ContainedKey(modules, ref.ModuleDir()) {
			return "", fmt.Errorf("%s leaves apm_modules", ref.ModuleDir())
		}
		resolved, err := archive.ResolveIn(tree, ref.VirtualPath)
		if err != nil {
			return "", err
		}
		_, err = os.Stat(filepath.Join(tree, filepath.FromSlash(resolved)))
		return ref.VirtualPath, err
	}
	roundTrip := verdictTally{}
	seen := map[string]int{}
	for i := 0; i < 6000; i++ {
		value := prefixes[r.Intn(len(prefixes))]
		for n := r.Intn(4); n >= 0; n-- {
			switch r.Intn(9) {
			case 0:
				value += ".."
			case 1:
				value += "."
			case 2:
			default:
				value += names[r.Intn(len(names))]
			}
			if n > 0 {
				value += []string{"/", "/", "/", `\`}[r.Intn(4)]
			}
		}
		if value == "" {
			continue
		}
		want := refused
		if modelRelativePath(value) {
			want = taken
		}
		seen[want]++
		if err := lockWithEntry(t, "repo_url: acme/mono", "virtual_path: "+yamlQuoted(value)); verdict(err) != want {
			t.Fatalf("%s: apm.lock.yaml with virtual_path %q: %s (%v), want %s", law, value, verdict(err), err, want)
		}
		rooted := strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`)
		for _, alias := range []string{"", "short"} {
			recorded, err := manifestTakes(value, alias)
			if !rooted && (runtime.GOOS == "windows" || !strings.Contains(value, `\`)) && verdict(err) != want {
				t.Fatalf("%s: apm.yml with path %q and alias %q: %s (%v), want %s", law, value, alias, verdict(err), err, want)
			}
			if err != nil {
				continue
			}
			class := "a relative path"
			if rooted {
				class = "a path with a leading separator"
			}
			got := "the lock is taken"
			if err := lockWithEntry(t, "repo_url: acme/mono", "virtual_path: "+yamlQuoted(recorded)); err != nil {
				got = "the lock is refused: " + strings.ReplaceAll(err.Error(), fmt.Sprintf("%q", recorded), "<path>")
			}
			roundTrip.add(class, got, value)
		}
	}
	if seen[taken] < 500 || seen[refused] < 500 {
		t.Fatalf("the generated paths are one-sided: %v", seen)
	}
	roundTrip.check(t, "a path apm.yml takes gives a lock that is read again", map[string]string{
		"a relative path":                 "the lock is taken",
		"a path with a leading separator": "the lock is taken",
	}, map[string]*knownIssue{
		"a path with a leading separator": {id: "H2B-3", got: "the lock is refused: " + rootedPathRefusal("<path>")},
	})
}

func TestPathRules_RepositoryNamesNoOtherDirectoryProperty(t *testing.T) {
	const law = "a repository is owner/repo, each part the name of one directory, in apm.yml and in apm.lock.yaml"
	r := rand.New(rand.NewSource(397))
	names := []string{"acme", "tools", "a.b", "..x"}
	inManifest, inLock := verdictTally{}, verdictTally{}
	for i := 0; i < 3000; i++ {
		var parts []string
		for n := r.Intn(2); n >= 0; n-- {
			parts = append(parts, names[r.Intn(len(names))])
		}
		class := "two names"
		switch at := 1 + r.Intn(3); r.Intn(4) {
		case 0:
			parts, class = slices.Insert(parts, min(at, len(parts)), ".."), "a .. part"
		case 1:
			parts, class = slices.Insert(parts, min(at, len(parts)), "."), "a . part"
		case 2:
			parts, class = append(parts[:1:1], append([]string{""}, parts...)...), "an empty part"
		default:
			if len(parts) == 1 {
				class = "one name"
			}
		}
		value := strings.Join(parts, "/")
		_, err := manifest.ParseDepString(value)
		inManifest.add(class, verdict(err), value)
		inLock.add(class, lockReads(t, "repo_url", value), value)
	}
	want := map[string]string{"two names": taken, "a .. part": refused, "a . part": refused, "an empty part": refused, "one name": refused}
	inManifest.check(t, law+": apm.yml", want, nil)
	unchecked := &knownIssue{id: "H2B-5", got: taken}
	inLock.check(t, law+": apm.lock.yaml", want, map[string]*knownIssue{"a . part": unchecked, "an empty part": unchecked, "one name": unchecked})
}

func modelLocalPath(p string) bool {
	if strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\\`) {
		return false
	}
	separators := "/"
	rest := p
	if strings.Contains(p, `\`) {
		separators = `/\`
	}
	marked := strings.HasPrefix(p, "/")
	for _, lead := range []string{"./", "../", "~/", `.\`, `..\`, `~\`} {
		marked = marked || strings.HasPrefix(p, lead)
	}
	if len(p) > 2 && p[1] == ':' && strings.ContainsRune(`/\`, rune(p[2])) {
		marked, rest = true, p[3:]
	}
	if !marked {
		return false
	}
	last := ""
	for _, part := range strings.FieldsFunc(rest, func(c rune) bool { return strings.ContainsRune(separators, c) }) {
		if part != "." {
			last = part
		}
	}
	return last != "" && last != ".."
}

func TestPathRules_LocalPathIsReadAlikeInManifestAndLockProperty(t *testing.T) {
	const law = "a local package is a path that names a directory, in apm.yml and in apm.lock.yaml"
	r := rand.New(rand.NewSource(398))
	leads := []string{"./", "../", "/", "~/", `.\`, `..\`, "//", `\\`, "", ""}
	if runtime.GOOS == "windows" {
		leads = append(leads, "C:/", `C:\`)
	}
	parts := []string{"dep", "a.b", "..x", ".", "..", "dep", "sub"}
	inLock, driveRoot := verdictTally{}, verdictTally{}
	seen := map[string]int{}
	for i := 0; i < 4000; i++ {
		lead := leads[r.Intn(len(leads))]
		value := lead
		for n := r.Intn(4); n > 0; n-- {
			value += parts[r.Intn(len(parts))]
			if n > 1 || r.Intn(4) == 0 {
				value += "/"
			}
		}
		if value == "" || strings.HasPrefix(value, "//") != (lead == "//") {
			continue
		}
		want := refused
		if modelLocalPath(value) {
			want = taken
		}
		ref, err := manifestEntry(t, "path: "+yamlQuoted(value))
		if strings.HasPrefix(value, "C:/") && want == refused && strings.Trim(value[3:], "./") == "" && !strings.Contains(value, "..") {
			got := verdict(err)
			if err == nil && ref.LocalPath != value {
				got = "read as another value"
			}
			driveRoot.add("the root of a drive", got, value)
			continue
		}
		seen[want]++
		if verdict(err) != want {
			t.Fatalf("%s: apm.yml with path %q: %s (%v), want %s", law, value, verdict(err), err, want)
		}
		if err == nil && ref.LocalPath != value {
			t.Fatalf("%s: apm.yml reads path %q as %q", law, value, ref.LocalPath)
		}
		inLock.add("a path apm.yml has "+want, lockReads(t, "local_path", value, "repo_url: _local/dep", "source: local"), value)
	}
	if seen[taken] < 500 || seen[refused] < 500 {
		t.Fatalf("the generated paths are one-sided: %v", seen)
	}
	if runtime.GOOS == "windows" {
		driveRoot.check(t, law+": apm.yml", map[string]string{"the root of a drive": refused}, map[string]*knownIssue{"the root of a drive": {id: "H2B-6", got: taken}})
	}
	inLock.check(t, law+": apm.lock.yaml", map[string]string{
		"a path apm.yml has taken":   taken,
		"a path apm.yml has refused": refused,
	}, map[string]*knownIssue{"a path apm.yml has refused": {id: "H2B-4", got: taken}})
}

func writePathRuleProject(t *testing.T, repo, deps string) (string, string) {
	t.Helper()
	base := t.TempDir()
	project, home := filepath.Join(base, "proj"), filepath.Join(base, "home")
	files := map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + deps}
	if err := writeAll(project, files, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(project, "acme"), os.DirFS(repo)); err != nil {
		t.Fatal(err)
	}
	return project, home
}

func pathRuleRepos(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for repo, files := range map[string]map[string]string{
		"mono": {"pkg/apm.yml": "name: pkg\nversion: 1.0.0\n", "pkg/.apm/agents/a.agent.md": summaryAgentFile("a", "a"), "pkg/sub/SKILL.md": "---\nname: sub\ndescription: Sub\n---\nSub.\n"},
		"x":    {"apm.yml": "name: x\nversion: 1.0.0\n", ".apm/agents/x.agent.md": summaryAgentFile("x", "x")},
		"y":    {"apm.yml": "name: y\nversion: 1.0.0\n", ".apm/agents/y.agent.md": summaryAgentFile("y", "y")},
	} {
		dir := filepath.Join(root, repo)
		if err := writeAll(dir, files, nil); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
			if _, err := fixtureGit(dir, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func rootedPathRefusal(path string) string {
	return "lockfile: dependency virtual_path " + path + " must be a relative path (absolute path rejected)"
}

func unreadableLock(path string) *knownIssue {
	return &knownIssue{id: "H2B-3", got: "0" + strings.Repeat(" 1 (x validate apm.lock.yaml: "+rootedPathRefusal(`"`+path+`"`)+")", 3)}
}

func TestPathRules_InstalledPathIsReadByEveryLaterCommand(t *testing.T) {
	t.Parallel()
	repos := pathRuleRepos(t)
	for _, tc := range []struct {
		path, want string
		known      *knownIssue
	}{
		{path: "pkg", want: "0 0 0 0"},
		{path: "pkg/", want: "0 0 0 0"},
		{path: "./pkg", want: "0 0 0 0"},
		{path: "pkg//sub", want: "0 0 0 0"},
		{path: "pkg/./sub", want: "0 0 0 0"},
		{path: "/pkg", want: "0 0 0 0", known: unreadableLock("/pkg")},
		{path: "//pkg/sub", want: "0 0 0 0", known: unreadableLock("//pkg/sub")},
		{path: "pkg/../pkg", want: "1"},
		{path: "missing/../../x", want: "1"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			project, home := writePathRuleProject(t, repos, "    - git: acme/mono\n      path: "+tc.path+"\n")
			var codes []string
			var text string
			for _, args := range [][]string{{"install"}, {"install"}, {"install", "--frozen"}, {"update"}} {
				res := mustRunChild(t, project, home, nil, args...)
				code := fmt.Sprint(res.code)
				if len(codes) > 0 && res.code != 0 {
					code += " (" + strings.TrimSpace(res.text()) + ")"
				}
				codes = append(codes, code)
				text += "$ apm-go " + strings.Join(args, " ") + "\n" + res.text()
				if len(codes) == 1 && res.code != 0 {
					break
				}
			}
			if tc.known != nil && codes[0] == "1" {
				t.Fatalf("%s looks fixed: apm.yml refuses the path %q; expect exit 1 and remove the known marker", tc.known, tc.path)
			}
			checkKnown(t, "exit codes of install, install, install --frozen, update", strings.Join(codes, " "), tc.want, tc.known)
			if reason := fmt.Sprintf("refusing to resolve install path for %q outside apm_modules\n", "acme/mono/"+tc.path); tc.want == "1" && !strings.HasSuffix(text, reason) {
				t.Errorf("the refusal does not end with %q", reason)
			}
			if t.Failed() {
				t.Log(text)
			}
		})
	}
}

var lostSiblings = knownIssue{id: "H2B-5", got: `exit 0
missing: .claude/agents/x.md
missing: apm_modules/acme/
missing: apm_modules/acme/x/
missing: apm_modules/acme/x/.apm/
missing: apm_modules/acme/x/.apm/agents/
missing: apm_modules/acme/x/.apm/agents/x.agent.md
missing: apm_modules/acme/x/.git/
missing: apm_modules/acme/x/apm.yml
missing: apm_modules/acme/y/
missing: apm_modules/acme/y/.apm/
missing: apm_modules/acme/y/.apm/agents/
missing: apm_modules/acme/y/.apm/agents/y.agent.md
missing: apm_modules/acme/y/.git/
missing: apm_modules/acme/y/apm.yml
apm.yml without acme/x
lock: acme/y with .claude/agents/y.md`}

func uninstallState(t *testing.T, code int, before, after map[string]string) string {
	t.Helper()
	const manifestName, lockName = "apm.yml", "apm.lock.yaml"
	state := fmt.Sprintf("exit %d", code)
	names := []string{manifestName, lockName}
	if diff := diffTrees(withoutPaths(after, names), withoutPaths(before, names)); diff != "" {
		state += "\n" + diff
	}
	switch after[manifestName] {
	case before[manifestName]:
	case strings.Replace(before[manifestName], "    - acme/x\n", "", 1):
		state += "\napm.yml without acme/x"
	default:
		state += "\napm.yml: " + after[manifestName]
	}
	if after[lockName] != before[lockName] {
		keys, files := recordedFiles(t, after[lockName])
		state += "\nlock: " + strings.Join(keys, " ") + " with " + strings.Join(files, " ")
	}
	return state
}

func TestPathRules_MissingManifestsAloneAreNotTheKnownLoss(t *testing.T) {
	const lock = "lockfile_version: '1'\ndependencies:\n"
	entry := func(name string) string {
		return "- repo_url: acme/" + name + "\n  deployed_files:\n  - .claude/agents/" + name + ".md\n  deployed_file_hashes:\n    .claude/agents/" + name + ".md: sha256:" + strings.Repeat("a", 64) + "\n"
	}
	before := map[string]string{"apm.yml": "dependencies:\n  apm:\n    - acme/x\n    - acme/y\n", "apm.lock.yaml": lock + entry("x") + entry("y"),
		".claude/agents/x.md": "x", ".claude/agents/y.md": "y", "apm_modules/": "", "apm_modules/acme/": ""}
	for _, name := range []string{"x", "y"} {
		dir := "apm_modules/acme/" + name + "/"
		for _, rel := range []string{"", ".apm/", ".apm/agents/", ".apm/agents/" + name + ".agent.md", ".git/", "apm.yml"} {
			before[dir+rel] = ""
		}
	}
	uninstalled := withoutPaths(before, []string{".claude/agents/x.md"})
	uninstalled["apm.yml"] = "dependencies:\n  apm:\n    - acme/y\n"
	uninstalled["apm.lock.yaml"] = lock + entry("y")
	without := func(gone func(rel string) bool) map[string]string {
		after := maps.Clone(uninstalled)
		maps.DeleteFunc(after, func(rel, _ string) bool { return strings.HasPrefix(rel, "apm_modules/acme/") && gone(rel) })
		return after
	}
	for _, tc := range []struct {
		name  string
		after map[string]string
		known bool
	}{
		{"the whole acme directory", without(func(string) bool { return true }), true},
		{"the manifests alone", without(func(rel string) bool { return strings.HasSuffix(rel, "/apm.yml") }), false},
		{"all but the acme directory", without(func(rel string) bool { return rel != "apm_modules/acme/" }), false},
		{"the package it was given", without(func(rel string) bool { return strings.HasPrefix(rel, "apm_modules/acme/x/") }), false},
	} {
		if verdict := knownVerdict(uninstallState(t, 0, before, tc.after), "exit 1", &lostSiblings); (verdict == "") != tc.known {
			t.Errorf("an uninstall that removes %s: verdict %q, want the known loss %v", tc.name, verdict, tc.known)
		}
	}
}

func TestPathRules_ChangedLockRemovesNoOtherPackage(t *testing.T) {
	t.Parallel()
	repos := pathRuleRepos(t)
	for _, repoURL := range []string{"acme/.", "acme/./", "./acme", "acme"} {
		t.Run(repoURL, func(t *testing.T) {
			t.Parallel()
			project, home := writePathRuleProject(t, repos, "    - acme/x\n    - acme/y\n")
			if res := mustRunChild(t, project, home, nil, "install"); res.code != 0 {
				t.Fatal(res.text())
			}
			lock := filepath.Join(project, "apm.lock.yaml")
			entry := "dependencies:\n- repo_url: " + repoURL + "\n  resolved_commit: " + strings.Repeat("a", 40) + "\n  depth: 2\n  resolved_by: acme/x\n"
			changed := strings.Replace(readTestFile(t, lock), "dependencies:\n", entry, 1)
			if err := os.WriteFile(lock, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := readTree(project, ".")
			if err != nil {
				t.Fatal(err)
			}
			res := mustRunChild(t, project, home, nil, "uninstall", "acme/x")
			after, err := readTree(project, ".")
			if err != nil {
				t.Fatal(err)
			}
			checkKnown(t, "undecided: uninstall acme/x with repo_url "+repoURL+" in the lock", uninstallState(t, res.code, before, after), "exit 1", &lostSiblings)
			if t.Failed() {
				t.Log(res.text())
			}
		})
	}
}
