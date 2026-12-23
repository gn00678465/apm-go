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
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

const childProcessEnv = "APM_GO_TEST_CHILD"

func init() {
	if os.Getenv(childProcessEnv) == "" {
		return
	}
	gitops.SetConfigProbeForTest(gitops.EmptyGitConfigProbe)
	newGitPackageLoader = func(modulesDir string) resolver.PackageLoader {
		return subdirPathLoader{&gitops.RealPackageLoader{ModulesDir: modulesDir}}
	}
	ux.Init()
	cmd, err := executeRoot(buildRootCmd(), os.Args[1:])
	if err != nil {
		os.Exit(renderRootError(cmd, err))
	}
	os.Exit(0)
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
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = append(isolatedEnv(home, env...), childProcessEnv+"=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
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
