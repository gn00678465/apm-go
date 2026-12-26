package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/rootfs"
)

const (
	childProcessEnv   = "APM_GO_TEST_CHILD"
	childLocalRemotes = "local-remotes"
	childContract     = "contract"
	childStopEnv      = "APM_GO_TEST_STOP_AT"
	childAsShipped    = "as-shipped"
	childIntrudeEnv   = "APM_GO_TEST_INTRUDE"
)

func isChildProcess() bool { return os.Getenv(childProcessEnv) != "" }

func runAsAPM() {
	gitops.SetConfigProbeForTest(gitops.EmptyGitConfigProbe)
	switch mode := os.Getenv(childProcessEnv); mode {
	case childLocalRemotes:
		stopAt := os.Getenv(childStopEnv)
		beforeWrite := beforeProjectWrite
		beforeProjectWrite = func(step string) error {
			if step == stopAt {
				os.Exit(9)
			}
			return beforeWrite(step)
		}
		newGitPackageLoader = func(modulesDir string) resolver.PackageLoader {
			loader := subdirPathLoader{&gitops.RealPackageLoader{ModulesDir: modulesDir}}
			if stopAt == "fetch" {
				return stoppingLoader{loader}
			}
			return loader
		}
		newTagLister = func() resolver.TagLister { return subdirPathTagLister{} }
		if at := os.Getenv(childIntrudeEnv); at != "" {
			rootfs.SetReplaceHookForTest(intruder(strings.SplitN(at, "|", 4)))
		}
	case childContract:
		setUpContractChild()
	case childAsShipped:
	default:
		panic(childProcessEnv + "=" + mode)
	}
	main()
	os.Exit(0)
}

func intruder(at []string) func(step, path string) {
	step, place, file, content := at[0], at[1], at[2], at[3]
	return func(now, path string) {
		if now != step || !strings.HasSuffix("/"+filepath.ToSlash(path), "/"+place) {
			return
		}
		step = ""
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			panic(err)
		}
		for _, name := range []string{file, filepath.Join(os.Getenv("HOME"), childIntrudeEnv)} {
			if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
				panic(err)
			}
		}
	}
}

type stoppingLoader struct{ subdirPathLoader }

func (l stoppingLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	if ref.RepoURL == "acme/stop" {
		os.Exit(9)
	}
	return l.subdirPathLoader.LoadPackage(ref, resolvedRef)
}

type childResult struct {
	stdout, stderr string
	code           int
}

func (r childResult) text() string { return r.stdout + r.stderr }

func isolatedEnv(home string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(key)
		if slices.Contains(ciDetectionEnv, upper) || strings.HasPrefix(upper, "GIT_") || strings.HasPrefix(upper, "MCP_REGISTRY") || strings.HasPrefix(upper, "APM_") || upper == "NO_COLOR" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, append([]string{
		"HOME=" + home, "USERPROFILE=" + home, "APM_CONFIG_DIR=" + filepath.Join(home, ".apm"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never",
	}, extra...)...)
}

func runChild(dir, home string, env []string, args ...string) (childResult, error) {
	exe, err := os.Executable()
	if err != nil {
		return childResult{}, err
	}
	return runTestExe(exe, dir, append(isolatedEnv(home, env...), childProcessEnv+"="+childLocalRemotes), args...)
}

func runTestExe(exe, dir string, env []string, args ...string) (childResult, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Env = dir, env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return childResult{}, err
	}
	return childResult{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}, nil
}

func mustRunChild(t *testing.T, dir, home string, env []string, args ...string) childResult {
	t.Helper()
	res, err := runChild(dir, home, env, args...)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func eachConcurrently(n int, run func(i int)) {
	slots := make(chan struct{}, min(8, max(2, runtime.GOMAXPROCS(0))))
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			run(i)
		})
	}
	wg.Wait()
}
