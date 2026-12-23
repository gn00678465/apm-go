//go:build ignore

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/apm-go/apm/internal/gitops"
)

type upstream struct {
	Tags  []string          `json:"tags"`
	Files map[string]string `json:"files"`
}

type fixture struct {
	Upstreams map[string]upstream `json:"upstreams"`
	Project   map[string]string   `json:"project"`
}

type producer struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Version string            `json:"version"`
	SHA256  string            `json:"executable_sha256,omitempty"`
	LockSHA string            `json:"lock_sha256"`
	Files   map[string]string `json:"files"`
}

func main() {
	if strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe") == "git" {
		os.Exit(gitShim(os.Args[1:]))
	}
	bins := flag.String("bins", "", "directory holding <version>/apm-go-<os>-<arch>")
	oracle := flag.String("oracle", "0.33.0", "apm-cli version run through uvx")
	out := flag.String("out", ".", "the oldlocks directory")
	work := flag.String("work", "", "an empty working directory; v0.3.0 puts a hash of its absolute path into the lock")
	compare := flag.String("compare", "", "an oldlocks directory the new files have to equal, generated_at and lock_sha256 aside")
	flag.Parse()
	for _, kv := range os.Environ() {
		if key, _, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			check(os.Unsetenv(key))
		}
	}
	var fx fixture
	check(json.Unmarshal(must(os.ReadFile(filepath.Join(*out, "fixture.json"))), &fx))
	workDir := must(filepath.Abs(*work))
	if entries, err := os.ReadDir(workDir); len(entries) > 0 {
		check(fmt.Errorf("%s is not empty", workDir))
	} else if !errors.Is(err, fs.ErrNotExist) {
		check(err)
	}
	shimDir := filepath.Join(workDir, "shim")
	check(os.MkdirAll(shimDir, 0o755))
	shim := filepath.Join(shimDir, "git")
	if runtime.GOOS == "windows" {
		shim += ".exe"
	}
	check(os.WriteFile(shim, must(os.ReadFile(must(os.Executable()))), 0o755))
	realGit := must(exec.LookPath("git"))
	emptyConfig := filepath.Join(workDir, "gitconfig")
	check(os.WriteFile(emptyConfig, nil, 0o644))
	gitEnv := []string{
		"GIT_CONFIG_GLOBAL=" + emptyConfig, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "GCM_INTERACTIVE=never",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com", "GIT_AUTHOR_DATE=2026-01-02T03:04:05Z",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com", "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z",
	}
	remotes := filepath.Join(workDir, "remotes")
	for name, up := range fx.Upstreams {
		dir := filepath.Join(remotes, filepath.FromSlash(name))
		writeFiles(dir, up.Files)
		steps := [][]string{{"init", "-q", "-b", "main"}, {"config", "uploadpack.allowAnySHA1InWant", "true"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}}
		for _, tag := range up.Tags {
			steps = append(steps, []string{"tag", tag})
		}
		for _, args := range steps {
			cmd := exec.Command(realGit, append([]string{"-c", "maintenance.auto=false"}, args...)...)
			gitops.ApplySecureGitEnv(cmd)
			cmd.Dir, cmd.Env = dir, append(cmd.Env, gitEnv...)
			if b, err := cmd.CombinedOutput(); err != nil {
				check(fmt.Errorf("git %v: %w\n%s", args, err, b))
			}
		}
	}

	type job struct {
		name string
		argv []string
	}
	var jobs []job
	for _, e := range must(os.ReadDir(*bins)) {
		exe := must(filepath.Abs(filepath.Join(*bins, e.Name(), "apm-go-"+runtime.GOOS+"-"+runtime.GOARCH)))
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		jobs = append(jobs, job{"apm-go-" + e.Name(), []string{exe}})
	}
	jobs = append(jobs, job{"oracle-" + *oracle, []string{must(exec.LookPath("uvx")), "--offline", "--from", "apm-cli==" + *oracle, "apm"}})

	uvCache := strings.TrimSpace(string(must(exec.Command("uv", "cache", "dir").Output())))
	uvPython := strings.TrimSpace(string(must(exec.Command("uv", "python", "dir").Output())))
	produce := func(j job) (err error) {
		defer func() {
			if failure := recover(); failure != nil {
				err = fmt.Errorf("%v", failure)
			}
		}()
		base := filepath.Join(workDir, "runs", j.name)
		project, home := filepath.Join(base, "proj"), filepath.Join(base, "home")
		tmp := filepath.Join(base, "tmp")
		for _, d := range []string{project, home, tmp} {
			check(os.MkdirAll(d, 0o755))
		}
		writeFiles(project, fx.Project)
		env := []string{
			"PATH=" + shimDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"REAL_GIT=" + realGit, "SHIM_REMOTES=" + remotes,
			"HOME=" + home, "USERPROFILE=" + home, "APM_CONFIG_DIR=" + filepath.Join(home, ".apm"),
			"TMP=" + tmp, "TEMP=" + tmp, "TMPDIR=" + tmp,
			"SystemRoot=" + os.Getenv("SystemRoot"), "PATHEXT=" + os.Getenv("PATHEXT"), "ComSpec=" + os.Getenv("ComSpec"),
			"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_COLOR=1", "PYTHONUTF8=1",
			"UV_CACHE_DIR=" + uvCache, "UV_PYTHON_INSTALL_DIR=" + uvPython,
		}
		env = append(env, gitEnv...)
		run := func(args ...string) string {
			cmd := exec.Command(j.argv[0], append(slices.Clone(j.argv[1:]), args...)...)
			cmd.Dir, cmd.Env = project, env
			b, err := cmd.CombinedOutput()
			check(os.WriteFile(filepath.Join(base, args[0]+".txt"), b, 0o644))
			if err != nil {
				check(fmt.Errorf("%v: %w\n%s", args, err, b))
			}
			return strings.TrimSpace(string(b))
		}
		p := producer{Name: j.name, Command: "install"}
		printed := run("--version")
		p.Version = regexp.MustCompile(`\d+\.\d+\.\d+`).FindString(printed)
		if p.Version == "" {
			check(fmt.Errorf("--version names no version: %q", printed))
		}
		run("install")
		if len(j.argv) == 1 {
			p.SHA256 = sha(must(os.ReadFile(j.argv[0])))
		}
		lock := must(os.ReadFile(filepath.Join(project, "apm.lock.yaml")))
		p.LockSHA = sha(lock)
		p.Files = map[string]string{}
		check(filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(must(filepath.Rel(project, path)))
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			content := string(must(os.ReadFile(path)))
			if rel == "apm.lock.yaml" || fx.Project[rel] == content {
				return nil
			}
			p.Files[rel] = content
			return nil
		}))
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		check(enc.Encode(p))
		check(replaceDir(*out, j.name, map[string]string{"apm.lock.yaml": string(lock), "state.json": buf.String()}))
		fmt.Printf("%s version=%s lock=%s files=%d\n", j.name, p.Version, p.LockSHA[:12], len(p.Files))
		return nil
	}
	failures := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() { failures[i] = produce(j) })
	}
	wg.Wait()
	failed := 0
	for i, err := range failures {
		if err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "%s failed, so its files were not written: %v\n", jobs[i].name, err)
		}
	}
	if *compare != "" {
		for _, j := range jobs {
			for _, diff := range compareDirs(filepath.Join(*out, j.name), filepath.Join(*compare, j.name)) {
				failed++
				fmt.Fprintf(os.Stderr, "%s/%s\n", j.name, diff)
			}
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

var perRun = map[string]*regexp.Regexp{
	"apm.lock.yaml": regexp.MustCompile(`(?m)^(generated_at: )"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z"$`),
	"state.json":    regexp.MustCompile(`(?m)^(  "lock_sha256": )"[0-9a-f]{64}"(,)$`),
}

func withoutPerRun(name string, content []byte) []byte {
	if field := perRun[name]; field != nil {
		return field.ReplaceAll(content, []byte("$1$2"))
	}
	return content
}

func compareDirs(got, want string) (diffs []string) {
	names := map[string]bool{}
	for _, dir := range []string{got, want} {
		for _, e := range must(os.ReadDir(dir)) {
			names[e.Name()] = true
		}
	}
	for name := range names {
		g, gErr := os.ReadFile(filepath.Join(got, name))
		w, wErr := os.ReadFile(filepath.Join(want, name))
		switch {
		case gErr != nil || wErr != nil:
			diffs = append(diffs, fmt.Sprintf("%s: %v", name, errors.Join(gErr, wErr)))
		case bytes.Equal(g, w):
		case bytes.Equal(withoutPerRun(name, g), withoutPerRun(name, w)):
			fmt.Printf("%s differs in generated_at or lock_sha256 alone\n", filepath.Join(filepath.Base(got), name))
		default:
			diffs = append(diffs, name+" differs")
		}
	}
	slices.Sort(diffs)
	return diffs
}

func replaceDir(out, name string, files map[string]string) error {
	stage := must(os.MkdirTemp(out, ".stage-*"))
	next, old, dir := filepath.Join(stage, "new"), filepath.Join(stage, "old"), filepath.Join(out, name)
	writeFiles(next, files)
	err := os.Rename(dir, old)
	replaced := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(err, os.RemoveAll(stage))
	}
	if err := os.Rename(next, dir); err != nil {
		if replaced {
			if back := os.Rename(old, dir); back != nil {
				return errors.Join(err, back)
			}
		}
		return errors.Join(err, os.RemoveAll(stage))
	}
	return os.RemoveAll(stage)
}

func gitShim(args []string) int {
	const host = "https://github.com/"
	remotes := "file:///" + strings.TrimPrefix(filepath.ToSlash(os.Getenv("SHIM_REMOTES")), "/") + "/"
	for i, a := range args {
		if at := strings.Index(a, "github.com/"); at >= 0 && strings.HasPrefix(a, "https://") {
			args[i] = remotes + strings.TrimSuffix(a[at+len("github.com/"):], ".git")
		}
	}
	cmd := exec.Command(os.Getenv("REAL_GIT"), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	gitops.ApplySecureGitEnv(cmd)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=file")
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil {
			return cmd.ProcessState.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func writeFiles(dir string, files map[string]string) {
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		check(os.MkdirAll(filepath.Dir(full), 0o755))
		check(os.WriteFile(full, []byte(content), 0o644))
	}
}

func sha(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must[T any](v T, err error) T {
	check(err)
	return v
}
