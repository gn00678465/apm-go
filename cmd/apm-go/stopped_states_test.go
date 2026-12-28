package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

type stoppedPackage struct {
	dir, before, after string
	uninstall          bool
	declared           *manifest.Manifest
	lock               *lockfile.Lockfile
}

func (s stoppedPackage) path() string {
	return filepath.Join("apm_modules", filepath.FromSlash(s.dir))
}

func stopAfter(n int, run func()) (stopped bool) {
	defer func() {
		afterModuleStep = func() {}
		if r := recover(); r != nil {
			if r != "stopped" {
				panic(r)
			}
			stopped = true
		}
	}()
	afterModuleStep = func() {
		if n--; n == 0 {
			panic("stopped")
		}
	}
	run()
	return false
}

func copyDirectory(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

func removeDirectory(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
}

func notesBelow(t *testing.T, root string) []string {
	t.Helper()
	var notes []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), "NOTE") {
			notes = append(notes, filepath.ToSlash(path))
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

func digestOf(t *testing.T, dir string) string {
	t.Helper()
	if there, err := present(dir); !there || err != nil {
		return ""
	}
	digest, err := treeDigest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func cloneForTest(t *testing.T, repo, to string) {
	t.Helper()
	gitCmd(t, ".", "clone", "-q", "-c", "core.autocrlf=false", "--template=", pathRemote(repo), to)
}

func stoppedPackages(t *testing.T) map[string]stoppedPackage {
	t.Helper()
	first := subdirGitRepo(t, "acme/remote", map[string]string{"apm.yml": "name: remote\nversion: 1.0.0\n"})
	cloneForTest(t, "acme/remote", "git-before")
	commitChange(t, "acme/remote", "apm.yml", "name: remote\nversion: 2.0.0\n")
	cloneForTest(t, "acme/remote", "git-after")
	copyDirectory(t, "git-after", "unpushed")
	commitChange(t, "unpushed", "NOTE", "mine")
	subdirGitRepo(t, "mine", map[string]string{"NOTE": "mine"})
	cloneForTest(t, "mine", "another")
	for path, text := range map[string]string{"plain-before/apm.yml": "name: p\nversion: 1.0.0\n", "plain-after/apm.yml": "name: p\nversion: 2.0.0\n", "dep/apm.yml": "name: dep\nversion: 3.0.0\n"} {
		writeTestFile(t, filepath.FromSlash(path), text)
	}
	hash, err := lockfile.ComputePackageHash("plain-before")
	if err != nil {
		t.Fatal(err)
	}
	node, err := yamlcore.SafeLoad([]byte("name: p\nversion: 1.0.0\nregistries:\n  r:\n    url: https://registry.example\n  default: r\ndependencies:\n  apm:\n    - acme/remote#main\n    - ./dep\n    - id: acme/demo\n      version: 1.0.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := manifest.ParseManifest(node)
	if err != nil {
		t.Fatal(err)
	}
	locked := func(d lockfile.LockedDep) *lockfile.Lockfile {
		return &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{d}}
	}
	return map[string]stoppedPackage{
		"git":          {dir: "acme/remote", before: "git-before", after: "git-after", declared: m, lock: locked(lockfile.LockedDep{RepoURL: "acme/remote", ResolvedRef: "main", ResolvedCommit: first})},
		"new git":      {dir: "acme/remote", after: "git-after", declared: m},
		"registry":     {dir: "acme/demo", before: "plain-before", after: "plain-after", declared: m, lock: locked(lockfile.LockedDep{RepoURL: "acme/demo", Source: "registry", ContentHash: hash})},
		"new registry": {dir: "acme/demo", after: "plain-after", declared: m},
		"local":        {dir: "_local/dep", before: "plain-before", after: "plain-after", uninstall: true, declared: m},
		"new local":    {dir: "_local/dep", after: "plain-after", uninstall: true, declared: m},
	}
}

func (s stoppedPackage) stop(t *testing.T, n int) (stopped bool, entry string) {
	t.Helper()
	removeDirectory(t, "apm_modules")
	if s.before != "" {
		copyDirectory(t, s.before, s.path())
	}
	r := replacedModules{}
	if s.uninstall {
		r.prefix = uninstallBackupPrefix
		var err error
		if r.lock, err = lockFingerprint(); err != nil {
			t.Fatal(err)
		}
	}
	stopped = stopAfter(n, func() {
		if err := r.place(s.path(), func(into string) error { return os.CopyFS(into, os.DirFS(s.after)) }); err != nil {
			t.Fatal(err)
		}
	})
	return stopped, filepath.Join(r.store, "0")
}

func (s stoppedPackage) recover(t *testing.T, n int) (stopped bool, text string, err error) {
	t.Helper()
	text = captureStdout(t, func() {
		stopped = stopAfter(n, func() { err = recoverStopped(s.declared, s.lock) })
	})
	if err != nil {
		text += err.Error()
	}
	return stopped, text, err
}

func cutFile(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
}

var stoppedFormats = map[string]func(t *testing.T, entry string){
	"as written": func(*testing.T, string) {},
	"before digests": func(t *testing.T, entry string) {
		removeDirectory(t, filepath.Join(entry, "written"))
		for _, kind := range []string{"replaced", "created"} {
			if path := filepath.Join(entry, kind); isFile(path) {
				first, _, _ := strings.Cut(readTestFile(t, path), "\n")
				writeTestFile(t, path, first+"\n")
			}
		}
	},
	"record cut short": func(t *testing.T, entry string) {
		cutFile(t, filepath.Join(entry, "replaced"))
		cutFile(t, filepath.Join(entry, "created"))
	},
	"digest cut short": func(t *testing.T, entry string) { cutFile(t, filepath.Join(entry, "written")) },
}

var stoppedContents = map[string]func(t *testing.T, dir string){
	"what is there": func(*testing.T, string) {},
	"a file added":  func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, "NOTE"), "mine") },
	"files of the user": func(t *testing.T, dir string) {
		putInPlace(t, "", dir)
		writeTestFile(t, filepath.Join(dir, "NOTE"), "mine")
	},
	"another repository":  func(t *testing.T, dir string) { putInPlace(t, "another", dir) },
	"a commit not pushed": func(t *testing.T, dir string) { putInPlace(t, "unpushed", dir) },
	"an empty directory": func(t *testing.T, dir string) {
		putInPlace(t, "", dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	},
	"nothing": func(t *testing.T, dir string) { putInPlace(t, "", dir) },
}

func putInPlace(t *testing.T, from, dir string) {
	t.Helper()
	removeDirectory(t, dir)
	if from != "" {
		copyDirectory(t, from, dir)
	}
}

func (s stoppedPackage) check(t *testing.T, format string, notes int, want, text string, err error) {
	t.Helper()
	left := notesBelow(t, "apm_modules")
	if len(left) != notes {
		t.Errorf("notes of the user = %q, want %d\n%s", left, notes, text)
	}
	stores, globErr := filepath.Glob(filepath.Join("apm_modules", ".apm-*"))
	if globErr != nil {
		t.Fatal(globErr)
	}
	for _, note := range left {
		if at := strings.Index(note, "/aside/"); at >= 0 && !strings.Contains(text, note[:at]+"/aside") {
			t.Errorf("nothing says that %s is there:\n%s", note, text)
		} else if at < 0 && !strings.HasPrefix(note, filepath.ToSlash(s.path())+"/") {
			t.Errorf("a note of the user is at %s", note)
		}
	}
	explained := strings.Contains(text, "Move what you need") || strings.Contains(text, "Copy what you need")
	switch {
	case len(stores) > 0 && !explained:
		t.Errorf("%q is left and nothing says what to do:\n%s", stores, text)
	case err != nil && !explained:
		t.Errorf("the error does not say what to do: %v", err)
	case format == "as written" && notes == 0 && (err != nil || len(stores) > 0):
		t.Errorf("%q is left: %s", stores, text)
	case err == nil && len(stores) == 0 && notes == 0 && digestOf(t, s.path()) != want:
		t.Errorf("%s is not what it was before the command that was stopped\n%s", s.path(), text)
	}
}

func eachStoppedState(t *testing.T, s stoppedPackage, format string, run func(t *testing.T, format string, notes int, want string)) {
	const saved = "saved"
	seen := map[string]bool{}
	for n := 1; ; n++ {
		stopped, entry := s.stop(t, n)
		removeDirectory(t, saved)
		copyDirectory(t, "apm_modules", saved)
		for _, content := range slices.Sorted(maps.Keys(stoppedContents)) {
			removeDirectory(t, "apm_modules")
			copyDirectory(t, saved, "apm_modules")
			stoppedFormats[format](t, entry)
			stoppedContents[content](t, s.path())
			state := digestOf(t, "apm_modules")
			if seen[state] {
				continue
			}
			seen[state] = true
			t.Run(strconv.Itoa(n)+"/"+content, func(t *testing.T) {
				want := digestOf(t, s.path())
				if pathExists(filepath.Join(entry, "content")) {
					want = digestOf(t, s.before)
				} else if isFile(filepath.Join(entry, "created")) {
					want = ""
				}
				run(t, format, len(notesBelow(t, "apm_modules")), want)
			})
		}
		if !stopped {
			return
		}
	}
}

const stoppedStatesEnv = "APM_GO_TEST_STOPPED_STATES"

var stoppedPackageNames = []string{"git", "new git", "registry", "new registry", "local", "new local"}

func TestStopped_EveryStateKeepsWhatIsNotApmGos(t *testing.T) {
	if part := os.Getenv(stoppedStatesEnv); part != "" {
		name, format, _ := strings.Cut(part, "/")
		runStoppedStates(t, name, format)
		return
	}
	t.Parallel()
	for _, name := range stoppedPackageNames {
		for format := range stoppedFormats {
			if format == "before digests" && strings.HasSuffix(name, "local") {
				continue
			}
			t.Run(name+"/"+format, func(t *testing.T) {
				t.Parallel()
				cmd := exec.Command(os.Args[0], "-test.run", "^TestStopped_EveryStateKeepsWhatIsNotApmGos$", "-test.v", "-test.timeout", "8m")
				cmd.Env = append(os.Environ(), stoppedStatesEnv+"="+name+"/"+format)
				out, err := cmd.CombinedOutput()
				if states := strings.Count(string(out), "=== RUN "); err != nil || states < 15 {
					t.Fatalf("%d states: %v\n%s", states, err, out)
				}
			})
		}
	}
}

func runStoppedStates(t *testing.T, name, format string) {
	chdirTemp(t)
	useLocalGitRemotes(t)
	s := stoppedPackages(t)[name]
	checked := map[string]bool{}
	eachStoppedState(t, s, format, func(t *testing.T, format string, notes int, want string) {
		const kept = "kept"
		removeDirectory(t, kept)
		copyDirectory(t, "apm_modules", kept)
		for n := 1; ; n++ {
			stopped, _, _ := s.recover(t, n)
			for range 2 {
				state := strconv.Itoa(notes) + want + digestOf(t, "apm_modules")
				if checked[state] {
					break
				}
				checked[state] = true
				_, text, err := s.recover(t, 0)
				s.check(t, format, notes, want, text, err)
			}
			if t.Failed() {
				t.Logf("the restore was stopped at %d", n)
				return
			}
			if !stopped {
				return
			}
			removeDirectory(t, "apm_modules")
			copyDirectory(t, kept, "apm_modules")
		}
	})
}
