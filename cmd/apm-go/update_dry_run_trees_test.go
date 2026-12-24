package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/gitops"
)

func TestTreesDiffer(t *testing.T) {
	type edit func(t *testing.T, dir string)
	file := func(rel, text string) edit {
		return func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, rel), text) }
	}
	link := func(target string) edit {
		return func(t *testing.T, dir string) {
			if err := os.Symlink(target, filepath.Join(dir, "l")); err != nil {
				t.Skipf("no symlink on this machine: %v", err)
			}
		}
	}
	folder := func(rel string) edit {
		return func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, rel), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	readOnly := func(t *testing.T, dir string) {
		if err := os.Chmod(filepath.Join(dir, "f"), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(t *testing.T, dir string) {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	none := func(*testing.T, string) {}
	for _, tt := range []struct {
		name    string
		a, b    edit
		skipGit bool
		want    bool
	}{
		{"the same", none, none, false, false},
		{"a file on one side", file("x", ""), none, false, true},
		{"two names", file("x", ""), file("y", ""), false, true},
		{"other bytes", file("f", "2"), none, false, true},
		{"other permission", readOnly, none, false, true},
		{"a file and a directory", file("x", ""), folder("x"), false, true},
		{"the same link", link("f"), link("f"), false, false},
		{"another link target", link("f"), link("g"), false, true},
		{"a link and what it points at", link("f"), file("l", "1"), false, true},
		{".git directory of a clone", file(".git/HEAD", ""), none, true, false},
		{".git file of a clone", file(".git", ""), none, true, false},
		{".git of another package", file(".git/HEAD", ""), none, false, true},
		{".git deeper in a clone", file("sub/.git/HEAD", ""), folder("sub"), true, true},
		{"no directory", gone, none, false, true},
		{"no directory on both sides", gone, gone, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
			for dir, change := range map[string]edit{a: tt.a, b: tt.b} {
				writeTestFile(t, filepath.Join(dir, "f"), "1")
				change(t, dir)
			}
			if got := treesDiffer(a, b, tt.skipGit); got != tt.want {
				t.Errorf("treesDiffer(a, b) = %v, want %v", got, tt.want)
			}
			if got := treesDiffer(b, a, tt.skipGit); got != tt.want {
				t.Errorf("treesDiffer(b, a) = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSameBytesAndMode(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	writeTestFile(t, path("a"), "1")
	writeTestFile(t, path("same"), "1")
	writeTestFile(t, path("text"), "2")
	writeTestFile(t, path("mode"), "1")
	writeTestFile(t, path("empty"), "")
	if err := os.Chmod(path("mode"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		a, b        string
		bytes, mode bool
	}{
		{"a", "same", true, true},
		{"a", "text", false, true},
		{"a", "mode", true, false},
		{"a", "absent", false, false},
		{"absent", "a", false, false},
		{"empty", "absent", false, false},
		{"absent", "empty", false, false},
		{"absent", "absent", false, false},
	} {
		if got := sameBytes(path(tt.a), path(tt.b)); got != tt.bytes {
			t.Errorf("sameBytes(%s, %s) = %v", tt.a, tt.b, got)
		}
		if got := sameMode(path(tt.a), path(tt.b)); got != tt.mode {
			t.Errorf("sameMode(%s, %s) = %v", tt.a, tt.b, got)
		}
	}
}

func TestCopyCheckout(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src, dst, outside := filepath.Join(base, "src"), filepath.Join(base, "deeper", "dst"), t.TempDir()
	writeTestFile(t, filepath.Join(src, "sub", "f"), "1")
	if err := os.Chmod(filepath.Join(src, "sub", "f"), 0o444); err != nil {
		t.Fatal(err)
	}
	links := map[string][2]string{
		"relative": {"sub", "sub"},
		"inside":   {filepath.Join(src, "sub"), filepath.Join(dst, "sub")},
		"outside":  {outside, outside},
	}
	for name, l := range links {
		if err := os.Symlink(l[0], filepath.Join(src, name)); err != nil {
			t.Skipf("no symlink on this machine: %v", err)
		}
	}
	if err := copyCheckout(src, dst); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dst, "sub", "f")
	if data, err := os.ReadFile(f); err != nil || string(data) != "1" {
		t.Errorf("sub/f = %q, %v", data, err)
	}
	if info, err := os.Stat(f); err != nil || info.Mode().Perm()&0o200 == 0 {
		t.Errorf("sub/f cannot be written: %v, %v", info, err)
	}
	for name, l := range links {
		if got, err := os.Readlink(filepath.Join(dst, name)); err != nil || got != l[1] {
			t.Errorf("link %s = %q, %v; want %q", name, got, err, l[1])
		}
	}
	if err := copyCheckout(filepath.Join(src, "absent"), dst); err == nil {
		t.Error("copyCheckout of a missing directory = nil error")
	}
}

func TestRemoveScratch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	writeTestFile(t, filepath.Join(dir, "f"), "1")
	held, err := os.Open(filepath.Join(dir, "f"))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(3*removeRetryWait, func() { held.Close() })
	if err := removeScratch(dir); err != nil {
		t.Errorf("removeScratch while a file is open for a moment: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory stays: %v", err)
	}
}

func TestOnOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"plain 中文 \ufffd é":      "plain 中文 \ufffd é",
		"a\nb\r\nc\td":           `a\nb\r\nc\td`,
		"\x1b[31m\x7f\u0085":     `\x1b[31m\x7f\u0085`,
		"a\u2028b\u2029c\u202ed": `a\u2028b\u2029c\u202ed`,
		"a\xffb":                 `a\xffb`,
		`a "quoted" \n`:          `a "quoted" \n`,
	} {
		if got := onOneLine(in); got != want {
			t.Errorf("onOneLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOfferCheckout(t *testing.T) {
	chdirTemp(t)
	installed := filepath.Join("apm_modules", "acme", "a")
	backup := filepath.Join("apm_modules", updateBackupPrefix+"1", "0")
	for _, tc := range []struct {
		name            string
		undone          []moduleStep
		cloned, offered bool
		copied          bool
		from            string
		reused          bool
	}{
		{name: "the installed checkout", offered: true, from: installed, reused: true},
		{name: "the one a stopped update set aside", undone: []moduleStep{{dir: installed, entry: backup, replaced: true}}, offered: true, from: filepath.Join(backup, "content")},
		{name: "one a stopped update made", undone: []moduleStep{{dir: installed, entry: backup}}},
		{name: "already cloned by this run", cloned: true},
		{name: "already copied by this run", cloned: true, copied: true, offered: true, from: installed, reused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modules := t.TempDir()
			writeTestFile(t, filepath.Join(installed, "from"), installed)
			writeTestFile(t, filepath.Join(backup, "content", "from"), filepath.Join(backup, "content"))
			if tc.cloned {
				writeTestFile(t, filepath.Join(modules, "acme", "a", "from"), installed)
			}
			run := &updateDryRun{modulesDir: modules, copied: map[string]bool{"acme/a": tc.copied}, reused: map[string]bool{}, left: leftModules{undone: tc.undone}}
			var pins []gitops.Pin
			l := checkoutCopyLoader{run: run, pins: map[string]gitops.Pin{"acme/a": {Commit: "c"}}, pin: func(dir string, pin gitops.Pin) { pins = append(pins, pin) }}
			if err := l.offerCheckout("acme/a", ""); err != nil {
				t.Fatal(err)
			}
			if !tc.offered {
				if len(pins) > 0 {
					t.Errorf("offered %q", pins[0].Checkout)
				}
				return
			}
			if len(pins) != 1 || pins[0].Checkout != tc.from || pins[0].Commit != "c" {
				t.Fatalf("pins = %+v, want one of %s", pins, tc.from)
			}
			if err := pins[0].Take(); err != nil {
				t.Fatal(err)
			}
			if got := readTestFile(t, filepath.Join(modules, "acme", "a", "from")); got != tc.from || !run.copied["acme/a"] || run.reused["acme/a"] != tc.reused {
				t.Errorf("took %s, copied %v, reused %v; want %s, reused %v", got, run.copied, run.reused, tc.from, tc.reused)
			}
		})
	}
}

func TestProjectPathsError_NamesNoScratchPathThroughALink(t *testing.T) {
	project := chdirTemp(t)
	base := t.TempDir()
	scratch := filepath.Join(base, "link")
	if err := os.MkdirAll(filepath.Join(base, "real", "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real"), scratch); err != nil {
		t.Skipf("no symlink on this machine: %v", err)
	}
	realScratch, err := archive.RealPath(scratch)
	if err != nil {
		t.Fatal(err)
	}
	realProject, err := archive.RealPath(project)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("open " + filepath.Join(realScratch, "project", "a.md") + ": outside '" + filepath.Join(realScratch, "project") + "'")
	got := projectPathsError(cause, scratch)
	if want := "open a.md: outside '" + realProject + "'"; got.Error() != want || !errors.Is(got, cause) {
		t.Errorf("error = %q, want %q", got, want)
	}
}
