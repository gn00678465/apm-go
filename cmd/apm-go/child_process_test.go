package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/rootfs"
	"github.com/apm-go/apm/internal/selfupdate"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/version"
	"github.com/spf13/cobra"
)

const (
	childProcessEnv   = "APM_GO_TEST_CHILD"
	childLocalRemotes = "local-remotes"
	childContract     = "contract"
	childStopEnv      = "APM_GO_TEST_STOP_AT"
	childInterruptEnv = "APM_GO_TEST_INTERRUPT_AT"
	childReleasesEnv  = "APM_GO_TEST_RELEASES"
	childAsShipped    = "as-shipped"
	childModuleStep   = "module step "
	childIntrudeEnv   = "APM_GO_TEST_INTRUDE"
	childWatchEnv     = "APM_GO_TEST_WATCH"
	interruptedHere   = "--- interrupted here ---\n"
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
		if step, ok := strings.CutPrefix(stopAt, childModuleStep); ok {
			left, err := strconv.Atoi(step)
			if err != nil {
				panic(err)
			}
			afterModuleStep = func() {
				if left--; left == 0 {
					os.Exit(9)
				}
			}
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
			var hooks []func(step, path string)
			for one := range strings.SplitSeq(at, "\x1f") {
				hooks = append(hooks, intruder(strings.SplitN(one, "|", 4)))
			}
			rootfs.SetReplaceHookForTest(func(step, path string) {
				for _, hook := range hooks {
					hook(step, path)
				}
			})
		}
	case childContract:
		setUpContractChild()
	case childAsShipped:
	default:
		panic(childProcessEnv + "=" + mode)
	}
	setUpInterrupt(os.Getenv(childInterruptEnv))
	if report := os.Getenv(childWatchEnv); report != "" {
		gitops.SetBeginWriteHookForTest(func() { reportReadsBeforeAChange(report) })
	}
	if api := os.Getenv(childReleasesEnv); api != "" {
		version.Version = "0.1.0"
		selfupdate.SetReleasesForTest(api, filepath.Join(os.Getenv("HOME"), "bin", "apm-go"))
	}
	main()
	os.Exit(0)
}

func interruptSelf() {
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		panic(err)
	}
	how, inConsole := strings.CutSuffix(os.Getenv(childInterruptEnv+"_HOW"), " in a console")
	if inConsole {
		self = consoleGroup(self)
	}
	if err := interruptions[how](&exec.Cmd{Process: self}); err != nil {
		panic(err)
	}
}

func setUpInterrupt(at string) {
	interrupt := func() {
		interruptSelf()
		for gitops.Interrupted() == nil {
			time.Sleep(time.Millisecond)
		}
	}
	switch at {
	case "":
	case "start":
		ux.Init()
		os.Exit(runUntilInterrupted(func() (*cobra.Command, error) {
			interrupt()
			return executeRoot(buildRootCmd(), os.Args[1:])
		}))
	case "file":
		go func() {
			for {
				if _, err := os.Stat(os.Getenv(childInterruptEnv + "_FILE")); err == nil {
					interruptSelf()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	case "read":
		files := filepath.SplitList(os.Getenv(childInterruptEnv + "_FILES"))
		watch := mustWatchOpens(files[0])
		go func() {
			for _, next := range files[1:] {
				for !watch.opened() {
				}
				opened := watch
				watch = mustWatchOpens(next)
				opened.release()
			}
			for !watch.opened() {
			}
			interrupt()
			if _, err := os.Stderr.WriteString(interruptedHere); err != nil {
				panic(err)
			}
			watch.release()
		}()
	case "write":
		gitops.SetBeginWriteHookForTest(interrupt)
	case "write twice":
		gitops.SetBeginWriteHookForTest(func() {
			interrupt()
			interruptSelf()
			time.Sleep(time.Minute)
		})
	default:
		panic(childInterruptEnv + "=" + at)
	}
}

func intruder(at []string) func(step, path string) {
	step, place, file, content := at[0], at[1], at[2], at[3]
	return func(now, path string) {
		if now != step || !strings.HasSuffix("/"+filepath.ToSlash(path), "/"+place) {
			return
		}
		log, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), childIntrudeEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			panic(err)
		}
		defer log.Close()
		if _, err := log.WriteString(step + " " + place + "\n"); err != nil {
			panic(err)
		}
		step = ""
		data := []byte(content)
		if from, ok := strings.CutPrefix(content, "@"); ok {
			if data, err = os.ReadFile(from); err != nil {
				panic(err)
			}
		}
		if inside, ok := strings.CutPrefix(file, "@"); ok {
			file = path + inside
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			panic(err)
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
