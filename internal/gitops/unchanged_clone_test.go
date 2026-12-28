package gitops

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestUnchangedClone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "user.name=test", "-c", "user.email=test@test.com", "-c", "core.autocrlf=false"}, args...)...)
		cmd.Dir = filepath.Join(root, dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "remote"), 0o755); err != nil {
		t.Fatal(err)
	}
	git("remote", "init", "-q", "-b", "main")
	for _, text := range []string{"one", "two", "three"} {
		write("remote/file", text)
		write("remote/.gitignore", "ignored\n")
		git("remote", "add", "-A")
		git("remote", "commit", "-q", "-m", text)
		if text == "two" {
			git("remote", "tag", "v2")
		}
	}
	origin := "file://" + filepath.ToSlash(filepath.Join(root, "remote"))
	commit := func(dir string) {
		write(dir+"/mine", "mine")
		git(dir, "add", "mine")
		git(dir, "commit", "-q", "-m", "mine")
	}
	for name, tc := range map[string]struct {
		clone  []string
		change func(dir string)
		want   bool
	}{
		"a clone":                     {want: true},
		"a shallow clone":             {clone: []string{"--depth", "1"}, want: true},
		"a shallow clone of a tag":    {clone: []string{"--depth", "1", "--branch", "v2"}, want: true},
		"a detached commit":           {change: func(d string) { git(d, "checkout", "-q", "--detach", "HEAD~1") }, want: true},
		"another origin":              {change: func(d string) { git(d, "remote", "set-url", "origin", origin+"2") }},
		"a second origin":             {change: func(d string) { git(d, "remote", "set-url", "--add", "origin", origin+"2") }},
		"no origin":                   {change: func(d string) { git(d, "remote", "remove", "origin") }},
		"a changed file":              {change: func(d string) { write(d+"/file", "mine") }},
		"a hidden change":             {change: func(d string) { git(d, "update-index", "--assume-unchanged", "file"); write(d+"/file", "mine") }},
		"a new file":                  {change: func(d string) { write(d+"/new", "mine") }},
		"an ignored file":             {change: func(d string) { write(d+"/ignored", "mine") }},
		"a stash":                     {change: func(d string) { write(d+"/file", "mine"); git(d, "stash", "-q") }},
		"a commit":                    {change: commit},
		"a commit on a shallow clone": {clone: []string{"--depth", "1"}, change: commit},
		"a commit with a tag alone": {change: func(d string) {
			commit(d)
			git(d, "tag", "mine")
			git(d, "reset", "-q", "--hard", "HEAD~1")
		}},
		"a commit of another remote": {change: func(d string) {
			commit(d)
			git(d, "update-ref", "refs/remotes/mine/main", "HEAD")
			git(d, "reset", "-q", "--hard", "HEAD~1")
		}},
	} {
		dir := "clone of " + name
		git("", append(append([]string{"clone", "-q"}, tc.clone...), origin, dir)...)
		if tc.change != nil {
			tc.change(dir)
		}
		if got := UnchangedClone(filepath.Join(root, dir), []string{"https://example.com/x", origin}); got != tc.want {
			t.Errorf("%s: UnchangedClone = %v, want %v", name, got, tc.want)
		}
	}
	if UnchangedClone(filepath.Join(root, "missing"), []string{origin}) || UnchangedClone(filepath.Join(root, "clone of a clone"), nil) {
		t.Error("a missing directory or a package with no declared remote is taken for a clone")
	}
}
