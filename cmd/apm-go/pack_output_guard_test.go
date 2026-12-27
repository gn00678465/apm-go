package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const bundleOnlyManifest = "name: demo\nversion: 1.0.0\ndependencies:\n  apm: []\n"

type packBox struct {
	t         *testing.T
	dir, home string
}

func newPackBox(t *testing.T, files map[string]string) packBox {
	t.Helper()
	root := t.TempDir()
	b := packBox{t: t, dir: filepath.Join(root, "work"), home: filepath.Join(root, "home")}
	if err := os.MkdirAll(b.home, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		b.write(name, content)
	}
	return b
}

func newBundlePackBox(t *testing.T) packBox {
	t.Helper()
	return newPackBox(t, map[string]string{
		"apm.yml":                  bundleOnlyManifest,
		".apm/agents/a.agent.md":   "agent a\n",
		".apm/skills/s/SKILL.md":   "---\nname: s\ndescription: d\n---\nskill\n",
		".apm/skills/s/scripts/go": "run\n",
	})
}

func (b packBox) path(rel string) string { return filepath.Join(b.dir, filepath.FromSlash(rel)) }

func (b packBox) write(rel, content string) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(b.path(rel)), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(b.path(rel), []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b packBox) read(rel string) string {
	b.t.Helper()
	data, err := os.ReadFile(b.path(rel))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b packBox) remove(rel string) {
	b.t.Helper()
	if err := os.RemoveAll(b.path(rel)); err != nil {
		b.t.Fatal(err)
	}
}

func (b packBox) exists(rel string) bool {
	_, err := os.Lstat(b.path(rel))
	return err == nil
}

func (b packBox) run(args ...string) childResult {
	b.t.Helper()
	return mustRunChild(b.t, b.dir, b.home, nil, args...)
}

func (b packBox) succeeds(args ...string) childResult {
	b.t.Helper()
	res := b.run(args...)
	if res.code != 0 {
		b.t.Fatalf("%v: exit %d, want 0\n%s", args, res.code, res.text())
	}
	return res
}

func (b packBox) stops(names []string, args ...string) {
	b.t.Helper()
	before := b.tree()
	res := b.run(args...)
	if res.code != 1 {
		b.t.Errorf("%v: exit %d, want 1\n%s", args, res.code, res.text())
	}
	if after := b.tree(); !maps.Equal(after, before) {
		b.t.Errorf("%v changed the project:\nbefore %v\nafter  %v", args, before, after)
	}
	for _, want := range append([]string{"--force"}, names...) {
		if !strings.Contains(res.text(), want) {
			b.t.Errorf("%v: the output does not name %q:\n%s", args, want, res.text())
		}
	}
}

func (b packBox) tree() map[string]string {
	b.t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := filepath.ToSlash(strings.TrimPrefix(p, b.dir))
		switch {
		case d.IsDir():
			tree[name] = "directory"
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			tree[name] = "link to " + target
			return err
		default:
			data, err := os.ReadFile(p)
			tree[name] = "file " + string(data)
			return err
		}
		return nil
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return tree
}

func (b packBox) noScratch() {
	b.t.Helper()
	for name := range b.tree() {
		if strings.Contains(name, ".tmp") {
			b.t.Errorf("temporary file left: %s", name)
		}
	}
}

func TestPackStopsBeforeItReplacesFilesItDidNotWrite(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		args  []string
		out   string
		setup func(b packBox, out string)
		names []string
	}{
		"added file":            {out: "build", setup: func(b packBox, out string) { b.write(out+"/demo-1.0.0/NOTES.md", "mine") }, names: []string{"NOTES.md"}},
		"added file, -o":        {args: []string{"-o", "out"}, out: "out", setup: func(b packBox, out string) { b.write(out+"/demo-1.0.0/NOTES.md", "mine") }, names: []string{"NOTES.md"}},
		"added file, --archive": {args: []string{"--archive"}, out: "build", setup: func(b packBox, out string) { b.write(out+"/demo-1.0.0/NOTES.md", "mine") }, names: []string{"NOTES.md"}},
		"changed file":          {out: "build", setup: func(b packBox, out string) { b.write(out+"/demo-1.0.0/agents/a.agent.md", "edited") }, names: []string{"agents/a.agent.md"}},
		"file in a new directory": {out: "build", setup: func(b packBox, out string) {
			b.write(out+"/demo-1.0.0/skills/s/notes/deep.txt", "mine")
		}, names: []string{"skills/s/notes/deep.txt"}},
		"lock without the bundle's files": {out: "build", setup: func(b packBox, out string) {
			b.write(out+"/demo-1.0.0/apm.lock.yaml", "lockfile_version: '1'\n")
		}, names: []string{"apm.lock.yaml"}},
		"no lock, other content": {out: "build", setup: func(b packBox, out string) {
			b.remove(out + "/demo-1.0.0/apm.lock.yaml")
			b.write(out+"/demo-1.0.0/agents/a.agent.md", "edited")
		}, names: []string{"agents/a.agent.md"}},
		"no lock, a file missing": {out: "build", setup: func(b packBox, out string) {
			b.remove(out + "/demo-1.0.0/apm.lock.yaml")
			b.remove(out + "/demo-1.0.0/agents")
		}, names: []string{"plugin.json"}},
		"a file in the directory's place": {out: "build", setup: func(b packBox, out string) {
			b.remove(out + "/demo-1.0.0")
			b.write(out+"/demo-1.0.0", "mine")
		}, names: []string{"demo-1.0.0"}},
		"a link in the directory's place": {out: "build", setup: func(b packBox, out string) {
			b.remove(out + "/demo-1.0.0")
			b.write(out+"/mine/NOTES.md", "mine")
			linkDirectory(b.t, b.path(out+"/mine"), b.path(out+"/demo-1.0.0"))
		}, names: []string{"demo-1.0.0"}},
		"a link in the directory": {out: "build", setup: func(b packBox, out string) {
			b.write(out+"/mine/NOTES.md", "mine")
			linkDirectory(b.t, b.path(out+"/mine"), b.path(out+"/demo-1.0.0/linked"))
		}, names: []string{"linked"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			b.succeeds(append([]string{"pack"}, tc.args...)...)
			b.succeeds("pack", "-o", tc.out)
			tc.setup(b, tc.out)
			args := append([]string{"pack"}, tc.args...)
			b.stops(tc.names, args...)
			b.stops(tc.names, append(args, "--json")...)

			b.succeeds(append(args, "--force")...)
			b.noScratch()
			if b.exists(tc.out + "/demo-1.0.0/NOTES.md") {
				t.Error("--force left NOTES.md in the bundle")
			}
			if strings.HasPrefix(name, "a link") && b.read(tc.out+"/mine/NOTES.md") != "mine" {
				t.Error("--force changed what the link points at")
			}
		})
	}
}

func TestPackReplacesItsOwnBundle(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(b packBox){
		"unchanged":     func(b packBox) {},
		"source edited": func(b packBox) { b.write(".apm/agents/a.agent.md", "new text\n") },
		"source gone":   func(b packBox) { b.remove(".apm/skills") },
		"a file of the bundle deleted": func(b packBox) {
			b.remove("build/demo-1.0.0/agents")
		},
		"files of the desktop": func(b packBox) {
			for _, junk := range []string{".DS_Store", "skills/.DS_Store", "Thumbs.db", "skills/s/desktop.ini"} {
				b.write("build/demo-1.0.0/"+junk, "junk")
			}
		},
		"checked out with CRLF": func(b packBox) {
			b.write("build/demo-1.0.0/agents/a.agent.md", "agent a\r\n")
		},
		"no lock, the same content": func(b packBox) { b.remove("build/demo-1.0.0/apm.lock.yaml") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, fresh := newBundlePackBox(t), newBundlePackBox(t)
			b.succeeds("pack")
			setup(b)
			if name == "source edited" || name == "source gone" {
				setup(fresh)
			}
			b.succeeds("pack")
			fresh.succeeds("pack")
			got, want := treeSnapshot(t, b.path("build")), treeSnapshot(t, fresh.path("build"))
			delete(got, "demo-1.0.0/apm.lock.yaml")
			delete(want, "demo-1.0.0/apm.lock.yaml")
			if len(got) != len(want) {
				t.Errorf("bundle = %v, want the files of a first pack %v", got, want)
			}
			for f, sum := range want {
				if got[f] != sum {
					t.Errorf("%s differs from that of a first pack", f)
				}
			}
			b.noScratch()
		})
	}
}

func writeZip(t *testing.T, path string, entries [][2]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for _, e := range entries {
		part, err := w.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, e[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTarGz(t *testing.T, path string, entries [][2]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	w := tar.NewWriter(gz)
	for _, e := range entries {
		if err := w.WriteHeader(&tar.Header{Name: e[0], Mode: 0o644, Size: int64(len(e[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func readZip(t *testing.T, path string) [][2]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out [][2]string
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, [2]string{f.Name, string(data)})
	}
	return out
}

func TestPackStopsBeforeItReplacesAnArchiveItDidNotWrite(t *testing.T) {
	t.Parallel()
	without := func(entries [][2]string, name string) [][2]string {
		return slices.DeleteFunc(slices.Clone(entries), func(e [2]string) bool { return e[0] == name })
	}
	for format, write := range map[string]func(*testing.T, string, [][2]string){"zip": writeZip, "tar.gz": writeTarGz} {
		for name, tc := range map[string]struct {
			edit func(own [][2]string) [][2]string
			raw  string
			want string
		}{
			"no archive": {raw: "my file\n"},
			"no lock":    {edit: func(own [][2]string) [][2]string { return without(own, "demo-1.0.0/apm.lock.yaml") }, want: "apm.lock.yaml"},
			"another root": {edit: func(own [][2]string) [][2]string {
				for i := range own {
					own[i][0] = strings.Replace(own[i][0], "demo-1.0.0/", "mine/", 1)
				}
				return own
			}, want: "mine/plugin.json"},
			"added entry": {edit: func(own [][2]string) [][2]string {
				return append(own, [2]string{"demo-1.0.0/NOTES.md", "mine"})
			}, want: "NOTES.md"},
			"changed entry": {edit: func(own [][2]string) [][2]string {
				return append(without(own, "demo-1.0.0/plugin.json"), [2]string{"demo-1.0.0/plugin.json", "{}"})
			}, want: "plugin.json"},
		} {
			t.Run(format+"/"+name, func(t *testing.T) {
				t.Parallel()
				b := newBundlePackBox(t)
				b.succeeds("pack", "--archive")
				own := readZip(t, b.path("build/demo-1.0.0.zip"))
				b.remove("build")
				archive := "build/demo-1.0.0." + format
				b.write(archive, tc.raw)
				if tc.edit != nil {
					write(t, b.path(archive), tc.edit(slices.Clone(own)))
				}
				names := []string{"demo-1.0.0." + format}
				if tc.want != "" {
					names = append(names, tc.want)
				}
				args := []string{"pack", "--archive", "--archive-format", format}
				b.stops(names, args...)
				b.succeeds("pack")
				b.succeeds(append(args, "--force")...)
				b.succeeds(args...)
				b.noScratch()
			})
		}
	}
}

func TestPackArchiveReplacesItsOwnOutput(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"zip", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			args := []string{"pack", "--archive", "--archive-format", format}
			b.succeeds(args...)
			b.write(".apm/agents/a.agent.md", "new text\n")
			b.succeeds("pack")
			b.succeeds(args...)
			if b.exists("build/demo-1.0.0") {
				t.Error("pack --archive left the directory a pack before it wrote")
			}
			b.noScratch()
		})
	}
}

func TestPackKeepsTheOldOutputWhenASourceCannotBeRead(t *testing.T) {
	for _, args := range [][]string{{"pack"}, {"pack", "--archive"}, {"pack", "--force"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			b := newBundlePackBox(t)
			b.succeeds(args...)
			before := treeSnapshot(t, b.path("build"))
			b.write(".apm/agents/a.agent.md", "new text\n")
			b.write(".apm/agents/z.agent.md", "cannot be read")
			release := holdUnreadable(t, b.path(".apm/agents/z.agent.md"))
			res := b.run(args...)
			release()
			if res.code != 1 || !strings.Contains(res.text(), "z.agent.md") {
				t.Errorf("exit %d, want 1 and the file named\n%s", res.code, res.text())
			}
			assertTreeUnchanged(t, b.path("build"), before)
			b.noScratch()
		})
	}
}

func TestPackDryRunSaysItWouldStop(t *testing.T) {
	t.Parallel()
	b := newBundlePackBox(t)
	b.succeeds("pack")
	b.write("build/demo-1.0.0/NOTES.md", "mine")
	before := treeSnapshot(t, b.dir)

	res := b.succeeds("pack", "--dry-run")
	for _, want := range []string{" ! ", "NOTES.md", "--force"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("--dry-run does not say %q:\n%s", want, res.text())
		}
	}
	if res := b.succeeds("pack", "--dry-run", "--force"); strings.Contains(res.text(), "NOTES.md") {
		t.Errorf("--dry-run --force says it would stop:\n%s", res.text())
	}

	res = b.succeeds("pack", "--dry-run", "--json")
	var report struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
		t.Fatalf("%v\n%s", err, res.stdout)
	}
	if !report.OK || len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "NOTES.md") {
		t.Errorf("report = %+v, want ok and one warning that names NOTES.md", report)
	}
	assertTreeUnchanged(t, b.dir, before)
}

func TestPackJSONReportsTheStopAsABuildError(t *testing.T) {
	t.Parallel()
	b := newBundlePackBox(t)
	b.succeeds("pack")
	b.write("build/demo-1.0.0/NOTES.md", "mine")
	res := b.run("pack", "--json")
	var report struct {
		OK     bool            `json:"ok"`
		Errors []packJSONError `json:"errors"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
		t.Fatalf("%v\n%s", err, res.text())
	}
	if res.code != 1 || report.OK || len(report.Errors) != 1 || report.Errors[0].Code != "build_error" || !strings.Contains(report.Errors[0].Message, "NOTES.md") {
		t.Errorf("exit %d, report %+v, want exit 1 and one build_error that names NOTES.md", res.code, report)
	}
}
