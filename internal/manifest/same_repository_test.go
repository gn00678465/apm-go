package manifest

import (
	"fmt"
	"math/rand"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func declarerAt(virtualPath string) *DependencyReference {
	return &DependencyReference{
		RepoURL: "org/project/mono", Owner: "org/project", Repo: "mono", Host: "dev.azure.com", Port: 8443, Scheme: "ssh", SSHUser: "deploy",
		ArtifactoryPrefix: "artifactory/github", AllowInsecure: true, Source: "git", Reference: "v1", Alias: "parent",
		VirtualPath: virtualPath, VirtualType: VirtualTypeOf(virtualPath), SkillSubset: []string{"s"}, TargetSubset: []string{"claude"},
		MarketplaceName: "shop", MarketplacePluginName: "plugin", OfferedSkills: []string{"o"},
	}
}

func parsedEntry(t *testing.T, src string) (*DependencyReference, error) {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Content[0].Kind == yaml.ScalarNode {
		return ParseDepString(doc.Content[0].Value)
	}
	return ParseDepDict(doc.Content[0], 0)
}

func TestInRepositoryOf_TakesTheRepositoryAndNothingElseOfTheDeclarer(t *testing.T) {
	for _, tc := range []struct{ entry, path, ref, alias string }{
		{"git: parent\npath: tools/b\n", "tools/b", "", ""},
		{"git: parent\npath: /tools/b/\nref: v2\nalias: other\n", "tools/b", "v2", "other"},
		{"git: parent\npath: tools\\b\nref: null\n", "tools/b", "", ""},
		{"git: parent\npath: '\\tools/b'\n", "tools/b", "", ""},
		{"git: parent\npath: ' /tools/b '\n", "tools/b", "", ""},
		{"path: ' ../b '\n", "pkgs/b", "", ""},
		{"path: ../b\n", "pkgs/b", "", ""},
		{"path: ../b\nalias: other\n", "pkgs/b", "", "other"},
		{"path: ./b\n", "pkgs/a/b", "", ""},
		{"../../top\n", "top", "", ""},
		{"..\\b\n", "pkgs/b", "", ""},
		{"../b/./c/../d.prompt.md\n", "pkgs/b/d.prompt.md", "", ""},
	} {
		dep, err := parsedEntry(t, tc.entry)
		if err != nil {
			t.Errorf("%q: %v", tc.entry, err)
			continue
		}
		got, err := dep.InRepositoryOf(declarerAt("pkgs/a"))
		if err != nil {
			t.Errorf("%q: %v", tc.entry, err)
			continue
		}
		want := DependencyReference{
			RepoURL: "org/project/mono", Owner: "org/project", Repo: "mono", Host: "dev.azure.com", Port: 8443, Scheme: "ssh", SSHUser: "deploy",
			ArtifactoryPrefix: "artifactory/github", AllowInsecure: true, Source: "git",
			Reference: tc.ref, Alias: tc.alias, VirtualPath: tc.path, VirtualType: VirtualTypeOf(tc.path),
		}
		if fmt.Sprintf("%#v", *got) != fmt.Sprintf("%#v", want) {
			t.Errorf("%q:\n got %#v\nwant %#v", tc.entry, *got, want)
		}
	}
}

func TestInRepositoryOf_Refusals(t *testing.T) {
	registry := &DependencyReference{RepoURL: "acme/lib", Source: "registry"}
	local := &DependencyReference{RepoURL: "_local/lib", Source: "git", LocalSourcePath: "/src/lib"}
	git := declarerAt("a")
	for _, tc := range []struct {
		declarer *DependencyReference
		entry    string
		want     []string
	}{
		{registry, "git: parent\npath: b\n", []string{`"acme/lib"`, `"b"`, "registry package"}},
		{registry, "path: ./b\n", []string{`"acme/lib"`, `"./b"`, "registry package"}},
		{local, "git: parent\npath: b\n", []string{`"_local/lib"`, `"b"`, "local package"}},
		{git, "path: ../../b\n", []string{`"org/project/mono/a"`, `"../../b"`, "outside its repository"}},
		{git, "path: ../../a/b\n", []string{`"../../a/b"`, "outside its repository"}},
		{git, "path: ..\\..\\b\n", []string{`"..\\..\\b"`, "outside its repository"}},
		{git, "path: './%2e%2e/b'\n", []string{"outside its repository"}},
		{git, "path: './.. /b'\n", []string{"outside its repository"}},
		{git, "path: './.../b'\n", []string{"outside its repository"}},
		{git, "path: /etc/b\n", []string{`"/etc/b"`, "absolute path"}},
		{git, "path: 'C:\\b'\n", []string{"absolute path"}},
		{git, "path: ~/b\n", []string{`"~/b"`, "absolute path"}},
		{git, "path: './b:c'\n", []string{"not a directory name"}},
		{git, "path: './b./c'\n", []string{"not a directory name"}},
		{git, "path: ./.GIT/hooks\n", []string{".git directory"}},
		{git, "git: ../b\nref: v2\n", []string{`"../b"`, `"v2"`, "git: parent"}},
	} {
		dep, err := parsedEntry(t, tc.entry)
		if err != nil {
			if !strings.Contains(tc.entry, "C:") {
				t.Errorf("%q does not parse: %v", tc.entry, err)
			}
			continue
		}
		got, err := dep.InRepositoryOf(tc.declarer)
		if err == nil {
			t.Errorf("%q was taken as %q", tc.entry, got.VirtualPath)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: %v\nlacks %q", tc.entry, err, want)
			}
		}
	}
}

func TestParseDepDict_PathFromTheRootOfAPackageIsRefused(t *testing.T) {
	for _, form := range []string{"git: parent", "id: acme/lib\nversion: 1.0.0"} {
		for value, want := range map[string]string{
			"../x": "outside", "a/../../x": "outside", `a\..\x`: "outside", "%2e%2e/x": "outside", ".. /x": "outside",
			"~/x": "home directory", "C:/x": "not a directory name", "./x": "'.' part", ".git": ".git directory", "/": "", "": "non-empty",
		} {
			_, err := parsedEntry(t, form+"\npath: '"+value+"'\n")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with path %q: %v, want %q", form, value, err, want)
			}
		}
	}
}

func TestParseDepDict_RegistryPath(t *testing.T) {
	parse := func(line string) (*DependencyReference, error) {
		return parsedEntry(t, "id: acme/lib\nversion: 1.0.0\n"+line)
	}
	if d, err := parse(""); err != nil || d.VirtualPath != "" || d.VirtualType != "" {
		t.Errorf("no path: %+v, %v", d, err)
	}
	for value, want := range map[string]string{
		"sub": "sub", "a/b": "a/b", "/sub": "sub", "//sub": "sub", "sub/": "sub", "/sub/": "sub", `\sub`: "sub", `\\sub`: "sub", `a\b`: "a/b",
		`/a\b/`: "a/b", "a//b": "a/b", " sub ": "sub", " /sub ": "sub", "x.prompt.md": "x.prompt.md", "a/x.agent.md": "a/x.agent.md",
		"x.instructions.md": "x.instructions.md", "é": "é", "null": "null",
	} {
		d, err := parse("path: '" + value + "'\n")
		if err != nil || d.VirtualPath != want || d.VirtualType != "subdirectory" || d.ModuleDir() != "acme/lib/"+want {
			t.Errorf("path %q: %+v, %v", value, d, err)
		}
	}
	for _, line := range []string{"path:\n", "path: null\n", "path: ~\n", "path: ''\n", "path: '  '\n", "path: \"\\t\"\n", "path: 3\n", "path: true\n", "path: [a]\n", "path: {a: b}\n"} {
		if d, err := parse(line); err == nil || !strings.Contains(err.Error(), "'path' field must be a non-empty string") {
			t.Errorf("%q: %+v, %v", line, d, err)
		}
	}
	for value, want := range map[string]string{
		"/": "root of the registry package", `\`: "root of the registry package", ".": "'.' part", "./sub": "'.' part", "..": "outside", "/../x": "outside", `a\..\..\x`: "outside",
		"~": "home directory", "/~/x": "home directory", `C:\x`: "not a directory name", "/C:/x": "not a directory name", "a. /b": "not a directory name", ".git": ".git directory",
	} {
		if d, err := parse("path: '" + value + "'\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("path %q: %+v, %v, want %q", value, d, err, want)
		}
	}
}

func TestInRepositoryOf_AbsoluteRelativePathsAreRefused(t *testing.T) {
	for _, value := range []string{"/b", `\b`, " /b", ` \b`, `C:\b`, "C:/b", "C:b", "~", "~/b", `~\b`, `\\host\b`, "//host/b"} {
		dep, err := parsedEntry(t, "path: '"+value+"'\n")
		if err == nil {
			dep, err = dep.InRepositoryOf(declarerAt("a"))
		}
		if err == nil {
			t.Errorf("%q was taken as %q", value, dep.VirtualPath)
		}
	}
}

func TestParseDepDict_ParentPathIsANonEmptyString(t *testing.T) {
	for _, value := range []string{"", "null", "~", "''", "' '", "3", "true", "[a]", "{a: b}"} {
		if d, err := parsedEntry(t, "git: parent\npath: "+value+"\n"); err == nil || !strings.Contains(err.Error(), "'path' field") {
			t.Errorf("path: %s: %+v, %v", value, d, err)
		}
	}
}

func TestRefuseRootParent(t *testing.T) {
	parent := []*DependencyReference{{IsParent: true, VirtualPath: "b"}}
	for name, m := range map[string]*Manifest{"dependencies": {ParsedDeps: parent}, "devDependencies": {ParsedDevDeps: parent}} {
		if err := m.RefuseRootParent(); err == nil || !strings.Contains(err.Error(), `"b"`) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (&Manifest{ParsedDeps: []*DependencyReference{{RepoURL: "a/b"}}}).RefuseRootParent(); err != nil {
		t.Error(err)
	}
}

func TestInRepositoryOf_NeverLeavesTheRepositoryProperty(t *testing.T) {
	const law = "a path a package declares names a directory strictly below the root of its repository, or is refused"
	r := rand.New(rand.NewSource(62))
	parts := []string{"..", "..", ".", "", "a", "b", "...", ".. ", " ..", "..x", "~", "C:", "%2e%2e", ".git", "é", "a b", "x."}
	seps := []string{"/", "/", "/", `\`}
	heads := []string{"./", "../", `..\`, "/", "~/", "//", `\\`, "C:/", ""}
	bases := []string{"", "a", "a/b", "a/b/c", "./a", "a/", `a\b`}
	root := filepath.Join(t.TempDir(), "repo")
	counts := map[string]int{}
	for i := 0; i < 60000; i++ {
		written := heads[r.Intn(len(heads))]
		for n := r.Intn(6); n > 0; n-- {
			written += parts[r.Intn(len(parts))] + seps[r.Intn(len(seps))]
		}
		written += parts[r.Intn(len(parts))]
		base := bases[r.Intn(len(bases))]
		dep := &DependencyReference{IsLocal: true, LocalPath: written, Source: "local"}
		if r.Intn(3) == 0 {
			var err error
			if dep, err = parsedEntry(t, "git: parent\npath: '"+written+"'\n"); err != nil {
				counts["refused"]++
				continue
			}
			base = ""
		}
		child, err := dep.InRepositoryOf(declarerAt(base))

		slashed := strings.ReplaceAll(strings.TrimSpace(written), `\`, "/")
		if dep.IsParent {
			slashed = strings.TrimLeft(slashed, "/ ")
		}
		depth, leaves := 0, false
		for _, seg := range strings.Split(strings.ReplaceAll(base, `\`, "/")+"/"+slashed, "/") {
			switch seg {
			case "", ".":
			case "..":
				depth--
			default:
				depth++
			}
			leaves = leaves || depth < 0
		}
		mustRefuse := leaves || depth == 0 || !dep.IsParent && (strings.HasPrefix(slashed, "/") || strings.HasPrefix(slashed, "C:")) || strings.HasPrefix(slashed, "~")
		if err != nil {
			counts["refused"]++
			plain := !strings.ContainsAny(slashed, "~:%") && !strings.Contains(slashed, "...") && !strings.Contains(slashed, ".. ") && !strings.Contains(slashed, " ..") && !strings.Contains(slashed, ".git") && !strings.Contains(slashed, "x.")
			if !mustRefuse && plain && !dep.IsParent {
				t.Fatalf("%q below %q stays in the repository and was refused: %v", written, base, err)
			}
			continue
		}
		counts["taken"]++
		if mustRefuse {
			t.Fatalf("%s: %q below %q was taken as %q", law, written, base, child.VirtualPath)
		}
		want := path.Clean("/" + strings.ReplaceAll(base, `\`, "/") + "/" + slashed)[1:]
		if child.VirtualPath != want {
			t.Fatalf("%q below %q is %q, want %q", written, base, child.VirtualPath, want)
		}
		rel, err := filepath.Rel(root, filepath.Join(root, filepath.FromSlash(child.VirtualPath)))
		if err != nil || rel == "." || !filepath.IsLocal(rel) || slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), "..") {
			t.Fatalf("%s: %q below %q is %q on disk", law, written, base, rel)
		}
	}
	if counts["taken"] < 2000 || counts["refused"] < 2000 {
		t.Fatalf("the generated paths are one-sided: %v", counts)
	}
}
