package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func skillSource(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeTree(t, src, files)
	return src
}

func stagingLeftovers(t *testing.T, p Paths) []string {
	t.Helper()
	entries, err := os.ReadDir(p.StagingDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestObjectStore_IngestStoresTheTree(t *testing.T) {
	p := testPaths(t)
	files := map[string]string{"SKILL.md": "# demo\n", "scripts/run.sh": "echo hi\r\n", "ref/a.md": "a"}
	src := skillSource(t, files)
	rev, _, err := NewObjectStore(p).Ingest("demo", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projector.ParseDigest(string(rev)); err != nil {
		t.Fatalf("Ingest returned %q: %v", rev, err)
	}
	want := map[string]string{"SKILL.md": "# demo\n", "scripts/": "", "scripts/run.sh": "echo hi\r\n", "ref/": "", "ref/a.md": "a"}
	if got := readTree(t, p.ObjectDir("demo", rev)); !reflect.DeepEqual(got, want) {
		t.Errorf("objects/demo/%s holds %v, want %v", rev, got, want)
	}
	if src, err := projector.HashTree(src); err != nil || src != rev {
		t.Errorf("projector.HashTree(source) = %s, %v, want the stored rev %s", src, err, rev)
	}
	if left := stagingLeftovers(t, p); len(left) != 0 {
		t.Errorf("staging/ still holds %v", left)
	}
	if ok, err := NewObjectStore(p).Has("demo", rev); !ok || err != nil {
		t.Errorf("Has(demo, %s) = %v, %v", rev, ok, err)
	}
}

func TestObjectStore_SameContentReusesTheObject(t *testing.T) {
	p := testPaths(t)
	s := NewObjectStore(p)
	first, _, err := s.Ingest("demo", skillSource(t, map[string]string{"SKILL.md": "x", "b.txt": "b"}))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(p.ObjectDir("demo", first), "SKILL.md")
	before, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.Ingest("demo", skillSource(t, map[string]string{"b.txt": "b", "SKILL.md": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("the same content got rev %s, then %s", first, second)
	}
	after, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the second Ingest rewrote the existing object")
	}
	entries, err := os.ReadDir(p.SkillObjectsDir("demo"))
	if err != nil || len(entries) != 1 {
		t.Errorf("objects/demo holds %d entries, %v; want 1", len(entries), err)
	}
}

func TestObjectStore_IngestRefusals(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, p Paths) string
		want  string
	}{
		{"no SKILL.md", func(t *testing.T, p Paths) string {
			return skillSource(t, map[string]string{"README.md": "x"})
		}, "SKILL.md"},
		{"SKILL.md is a directory", func(t *testing.T, p Paths) string {
			return skillSource(t, map[string]string{"SKILL.md/x": "x"})
		}, "SKILL.md"},
		{"relative source", func(t *testing.T, p Paths) string {
			return filepath.Join("rel", "src")
		}, "absolute"},
		{"source is a file", func(t *testing.T, p Paths) string {
			return filepath.Join(skillSource(t, map[string]string{"SKILL.md": "x"}), "SKILL.md")
		}, "not a directory"},
		{"symlink escapes the source", func(t *testing.T, p Paths) string {
			src := skillSource(t, map[string]string{"SKILL.md": "x"})
			writeTree(t, filepath.Dir(src), map[string]string{"secret.txt": "s"})
			symlink(t, filepath.Join(filepath.Dir(src), "secret.txt"), filepath.Join(src, "leak.txt"))
			return src
		}, "outside the package"},
		{"dangling symlink", func(t *testing.T, p Paths) string {
			src := skillSource(t, map[string]string{"SKILL.md": "x"})
			symlink(t, filepath.Join(src, "missing"), filepath.Join(src, "dangling"))
			return src
		}, "does not resolve"},
		{"symlink loop", func(t *testing.T, p Paths) string {
			src := skillSource(t, map[string]string{"SKILL.md": "x", "d/f": "f"})
			symlink(t, filepath.Join(src, "d"), filepath.Join(src, "d", "back"))
			return src
		}, "loop"},
		{"SKILL.md links outside", func(t *testing.T, p Paths) string {
			src := skillSource(t, map[string]string{"x": "x"})
			writeTree(t, filepath.Dir(src), map[string]string{"SKILL.md": "s"})
			symlink(t, filepath.Join(filepath.Dir(src), "SKILL.md"), filepath.Join(src, "SKILL.md"))
			return src
		}, "outside the package"},
		{"source holds the root", func(t *testing.T, p Paths) string {
			home := filepath.Dir(filepath.Dir(p.Root()))
			writeTree(t, home, map[string]string{"SKILL.md": "x"})
			return home
		}, "holds the global skill root"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := testPaths(t)
			src := tt.setup(t, p)
			rev, _, err := NewObjectStore(p).Ingest("demo", src)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Ingest = %s, %v; want an error with %q", rev, err, tt.want)
			}
			if _, err := os.Stat(p.SkillObjectsDir("demo")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused Ingest made objects/demo: %v", err)
			}
			if left := stagingLeftovers(t, p); len(left) != 0 {
				t.Errorf("staging/ still holds %v", left)
			}
		})
	}
}

func TestObjectStore_InternalSymlinksAreStoredAsWhatTheyPointAt(t *testing.T) {
	p := testPaths(t)
	src := skillSource(t, map[string]string{"SKILL.md": "x", "docs/a.md": "a"})
	symlink(t, filepath.Join(src, "docs", "a.md"), filepath.Join(src, "alias.md"))
	symlink(t, filepath.Join(src, "docs"), filepath.Join(src, "more"))
	rev, _, err := NewObjectStore(p).Ingest("demo", src)
	if err != nil {
		t.Fatal(err)
	}
	obj := p.ObjectDir("demo", rev)
	want := map[string]string{"SKILL.md": "x", "docs/": "", "docs/a.md": "a", "alias.md": "a", "more/": "", "more/a.md": "a"}
	if got := readTree(t, obj); !reflect.DeepEqual(got, want) {
		t.Errorf("object holds %v, want %v", got, want)
	}
	for _, rel := range []string{"alias.md", "more"} {
		info, err := os.Lstat(filepath.Join(obj, rel))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s in the object is a symlink or missing: %v", rel, err)
		}
	}
}

func TestObjectStore_SourceInsideStagingIsIngested(t *testing.T) {
	p := testPaths(t)
	s := NewObjectStore(p)
	stage, err := s.CreateStaging()
	if err != nil {
		t.Fatal(err)
	}
	if err := archive.CheckWithin(p.StagingDir(), stage); err != nil {
		t.Fatalf("CreateStaging returned %s: %v", stage, err)
	}
	writeTree(t, stage, map[string]string{"SKILL.md": "x"})
	rev, _, err := s.Ingest("demo", stage)
	if err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, p.ObjectDir("demo", rev)); !reflect.DeepEqual(got, map[string]string{"SKILL.md": "x"}) {
		t.Errorf("object holds %v", got)
	}
}

func TestObjectStore_ObjectPathThatIsNotADirectoryIsAnError(t *testing.T) {
	p := testPaths(t)
	s := NewObjectStore(p)
	src := skillSource(t, map[string]string{"SKILL.md": "x"})
	rev, err := projector.HashTree(src)
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, p.SkillObjectsDir("demo"), map[string]string{string(rev): "not a dir"})
	if _, _, err := s.Ingest("demo", src); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("Ingest over a file at the object path = %v", err)
	}
	data, err := os.ReadFile(p.ObjectDir("demo", rev))
	if err != nil || string(data) != "not a dir" {
		t.Errorf("Ingest changed the file at the object path: %q, %v", data, err)
	}
}

func TestObjectStore_SkillObjectsDirLinkedOutsideIsRefused(t *testing.T) {
	p := testPaths(t)
	outside := filepath.Join(filepath.Dir(p.Root()), "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, outside, p.SkillObjectsDir("demo"))
	_, _, err := NewObjectStore(p).Ingest("demo", skillSource(t, map[string]string{"SKILL.md": "x"}))
	wantStoreDirError(t, err, p.SkillObjectsDir("demo"))
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("Ingest wrote %d entries outside the root", len(entries))
	}
}

func TestObjectStore_IngestRejectsBadID(t *testing.T) {
	p := testPaths(t)
	if _, _, err := NewObjectStore(p).Ingest("../x", skillSource(t, map[string]string{"SKILL.md": "x"})); err == nil {
		t.Fatal("Ingest accepted the id ../x")
	}
	if _, err := os.Stat(p.ObjectsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Ingest with a bad id made objects/: %v", err)
	}
}

func TestObjectStore_ResolveLink(t *testing.T) {
	p := testPaths(t)
	s := NewObjectStore(p)
	src := skillSource(t, map[string]string{"SKILL.md": "x"})
	got, err := s.ResolveLink(t.TempDir(), src+string(filepath.Separator))
	if err != nil || got != src {
		t.Fatalf("ResolveLink(%s) = %s, %v; want %s", src, got, err, src)
	}
	home := filepath.Dir(src)
	got, err = s.ResolveLink(home, "~/src")
	if err != nil || got != src {
		t.Errorf("ResolveLink(~/src) = %s, %v; want %s", got, err, src)
	}
	if _, err := os.Stat(p.ObjectsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ResolveLink wrote into the store: %v", err)
	}
	if left := stagingLeftovers(t, p); len(left) != 0 {
		t.Errorf("ResolveLink left %v in staging/", left)
	}
}

func TestObjectStore_ResolveLinkRefusals(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, p Paths) (home, ref string)
		want  string
	}{
		{"relative", func(t *testing.T, p Paths) (string, string) { return t.TempDir(), "skills/x" }, "not an absolute path"},
		{"tilde with relative home", func(t *testing.T, p Paths) (string, string) { return "home", "~/x" }, "not absolute"},
		{"missing", func(t *testing.T, p Paths) (string, string) {
			return t.TempDir(), filepath.Join(t.TempDir(), "nope")
		}, "skill source"},
		{"no SKILL.md", func(t *testing.T, p Paths) (string, string) {
			return t.TempDir(), skillSource(t, map[string]string{"x": "x"})
		}, "SKILL.md"},
		{"escaping symlink", func(t *testing.T, p Paths) (string, string) {
			src := skillSource(t, map[string]string{"SKILL.md": "x"})
			symlink(t, filepath.Dir(src), filepath.Join(src, "up"))
			return t.TempDir(), src
		}, "outside the package"},
		{"inside the store", func(t *testing.T, p Paths) (string, string) {
			dir := filepath.Join(p.ObjectsDir(), "x", "y")
			writeTree(t, dir, map[string]string{"SKILL.md": "x"})
			return t.TempDir(), dir
		}, "inside the global skill root"},
		{"holds the store", func(t *testing.T, p Paths) (string, string) {
			home := filepath.Dir(filepath.Dir(p.Root()))
			writeTree(t, home, map[string]string{"SKILL.md": "x"})
			return home, "~"
		}, "holds the global skill root"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := testPaths(t)
			home, ref := tt.setup(t, p)
			got, err := NewObjectStore(p).ResolveLink(home, ref)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ResolveLink(%q) = %s, %v; want an error with %q", ref, got, err, tt.want)
			}
		})
	}
}

func TestHashTree_RefusesASymlinkLoopAndAnEscape(t *testing.T) {
	loop := skillSource(t, map[string]string{"SKILL.md": "x", "d/f": "f"})
	symlink(t, filepath.Join(loop, "d"), filepath.Join(loop, "d", "back"))
	if _, err := projector.HashTree(loop); err == nil || !strings.Contains(err.Error(), "loop") {
		t.Errorf("HashTree of a tree with a symlink loop = %v", err)
	}
	out := skillSource(t, map[string]string{"SKILL.md": "x"})
	symlink(t, filepath.Dir(out), filepath.Join(out, "up"))
	if _, err := projector.HashTree(out); err == nil || !strings.Contains(err.Error(), "outside the package") {
		t.Errorf("HashTree of a tree with a symlink out of it = %v", err)
	}
}

func TestConfigStore_NewFileLayout(t *testing.T) {
	p := testPaths(t)
	cfg := NewConfig()
	cfg.Skills["anti-slop"] = SkillConfig{Kind: KindSkill, Name: "anti-slop", Enabled: true, Tags: []string{"writing"}, Source: Source{Type: SourceGit, Ref: "https://github.com/org/repo", Subpath: "skills/anti-slop"}}
	cfg.Targets[projector.TargetCodex] = TargetConfig{Enabled: true, Skills: []SkillID{"anti-slop"}}
	cfg.Targets[projector.TargetClaude] = TargetConfig{Enabled: false}
	if err := NewConfigStore(p).Save(cfg); err != nil {
		t.Fatal(err)
	}
	want := `schema_version: 1
skills:
  anti-slop:
    kind: skill
    name: anti-slop
    enabled: true
    tags: [writing]
    source:
      type: git
      ref: https://github.com/org/repo
      subpath: skills/anti-slop
targets:
  claude:
    enabled: false
    skills: []
  codex:
    enabled: true
    skills: [anti-slop]
`
	if got := readConfigFile(t, p); got != want {
		t.Errorf("new config.yaml =\n%s\nwant\n%s", got, want)
	}
}
