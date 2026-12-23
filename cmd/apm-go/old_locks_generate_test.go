package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const oldLockStandin = `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	kind := filepath.Base(filepath.Dir(exe))
	switch os.Args[len(os.Args)-1] {
	case "dir":
		fmt.Println(filepath.Dir(exe))
	case "--version":
		if kind != "no-version" {
			fmt.Println("apm-go 1.2.3")
		}
		if kind == "version-fails" {
			os.Exit(1)
		}
	case "install":
		if kind != "no-lock" && kind != "fails" {
			if err := os.WriteFile("apm.lock.yaml", fmt.Appendf(nil, "generated_at: %d\nnew\n", time.Now().UnixNano()), 0o644); err != nil {
				panic(err)
			}
		}
		if kind == "fails" || kind == "fails-with-lock" {
			os.Exit(1)
		}
	default:
		os.Exit(3)
	}
}
`

func goBuild(t *testing.T, out, source string) {
	t.Helper()
	if b, err := exec.Command("go", "build", "-o", out, source).CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", source, err, b)
	}
}

func TestOldLockGenerator_FailedVersionKeepsItsFiles(t *testing.T) {
	t.Parallel()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	base := t.TempDir()
	generator, standin := filepath.Join(base, "generate"+suffix), filepath.Join(base, "standin"+suffix)
	writeTestFile(t, filepath.Join(base, "standin.go"), oldLockStandin)
	goBuild(t, generator, filepath.Join(oldLocksDir, "generate.go"))
	goBuild(t, standin, filepath.Join(base, "standin.go"))
	program, err := os.ReadFile(standin)
	if err != nil {
		t.Fatal(err)
	}
	install := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, program, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name            string
		oracle          string
		versions, fails []string
	}{
		{"every version works", "works", []string{"works", "works-too"}, nil},
		{"some versions fail", "works", []string{"fails", "fails-with-lock", "no-lock", "no-version", "version-fails", "works"},
			[]string{"apm-go-fails", "apm-go-fails-with-lock", "apm-go-no-lock", "apm-go-no-version", "apm-go-version-fails"}},
		{"the Oracle fails", "fails-with-lock", []string{"works"}, []string{"oracle-9.9.9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outer := newOuterRepo(t)
			dir := t.TempDir()
			bins, tools, out := filepath.Join(dir, "bins"), filepath.Join(dir, "tools", tc.oracle), filepath.Join(dir, "out")
			install(filepath.Join(tools, "uv"+suffix))
			install(filepath.Join(tools, "uvx"+suffix))
			groups := []string{"oracle-9.9.9"}
			for _, version := range tc.versions {
				install(filepath.Join(bins, version, "apm-go-"+runtime.GOOS+"-"+runtime.GOARCH+suffix))
				groups = append(groups, "apm-go-"+version)
			}
			writeTestFile(t, filepath.Join(out, "fixture.json"), `{"upstreams":{"acme/tools":{"tags":["v1.0.0"],"files":{"apm.yml":"name: tools\n"}}},"project":{"apm.yml":"name: proj\n"}}`)
			for _, group := range groups {
				for _, name := range []string{"apm.lock.yaml", "state.json", "left-by-an-earlier-run"} {
					writeTestFile(t, filepath.Join(out, group, name), "old\n")
				}
			}
			before, err := readTree(out, ".")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(generator, "-bins", bins, "-out", out, "-oracle", "9.9.9", "-work", filepath.Join(dir, "work"))
			cmd.Env = append(isolatedEnv(dir), "GIT_DIR="+outer.gitDir, "GIT_WORK_TREE="+outer.dir,
				"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			printed, err := cmd.CombinedOutput()
			if want := map[bool]int{true: 0, false: 1}[len(tc.fails) == 0]; cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
				t.Fatalf("%v, want exit %d\n%s", err, want, printed)
			}
			outer.checkUnchanged(t)
			after, err := readTree(out, ".")
			if err != nil {
				t.Fatal(err)
			}
			want := maps.Clone(before)
			for _, group := range groups {
				failed := slices.Contains(tc.fails, group)
				if named := strings.Contains(string(printed), group+" failed, so its files were not written: "); named != failed {
					t.Errorf("%s is named as failed: %v, want %v\n%s", group, named, failed, printed)
				}
				if failed {
					continue
				}
				delete(want, group+"/left-by-an-earlier-run")
				want[group+"/apm.lock.yaml"], want[group+"/state.json"] = after[group+"/apm.lock.yaml"], after[group+"/state.json"]
				if lock := after[group+"/apm.lock.yaml"]; !strings.HasPrefix(lock, "generated_at: ") || !strings.HasSuffix(lock, "\nnew\n") {
					t.Errorf("%s/apm.lock.yaml: %q", group, lock)
				}
				if !strings.Contains(after[group+"/state.json"], `"version": "1.2.3"`) {
					t.Errorf("%s/state.json: %q", group, after[group+"/state.json"])
				}
			}
			if diff := diffTrees(after, want); diff != "" {
				t.Errorf("the output directory:\n%s\n%s", diff, printed)
			}
			if len(tc.fails) > 0 {
				return
			}
			compare := func(work string) string {
				t.Helper()
				again := filepath.Join(dir, "again")
				writeTestFile(t, filepath.Join(again, "fixture.json"), after["fixture.json"])
				cmd := exec.Command(generator, "-bins", bins, "-out", again, "-oracle", "9.9.9", "-work", filepath.Join(dir, work), "-compare", out)
				cmd.Env = append(isolatedEnv(dir), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
				printed, _ := cmd.CombinedOutput()
				return fmt.Sprintf("exit %d\n%s", cmd.ProcessState.ExitCode(), printed)
			}
			if got := compare("work-2"); !strings.HasPrefix(got, "exit 0\n") || strings.Count(got, "differs in generated_at or lock_sha256 alone") != 2*len(groups) {
				t.Errorf("a second run compared with the first: %s", got)
			}
			writeTestFile(t, filepath.Join(out, groups[0], "apm.lock.yaml"), "generated_at: 1\nother\n")
			writeTestFile(t, filepath.Join(out, groups[1], "extra"), "")
			if got := compare("work-3"); !strings.HasPrefix(got, "exit 1\n") || !strings.Contains(got, groups[0]+"/apm.lock.yaml differs\n") || !strings.Contains(got, groups[1]+"/extra: ") {
				t.Errorf("a run compared with changed files: %s", got)
			}
		})
	}
}

func TestMain_DropsTheRepositoryOfTheParent(t *testing.T) {
	t.Parallel()
	outer := newOuterRepo(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const probe = "TestInvariant_VirtualFilePackageHoldsAndDeploysOnlyItsFile"
	cmd := exec.Command(exe, "-test.run", "^"+probe+"$", "-test.v")
	cmd.Env = append(isolatedEnv(t.TempDir()), "GIT_DIR="+outer.gitDir, "GIT_WORK_TREE="+outer.dir)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: "+probe) {
		t.Errorf("%s with GIT_DIR set by the parent: %v\n%s", probe, err, out)
	}
	outer.checkUnchanged(t)
}

func TestReadTree_OnlyAMissingRootIsEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "file"), "x")
	if tree, err := readTree(dir, "missing"); err != nil || len(tree) != 0 {
		t.Errorf("a missing root: %v, %v", tree, err)
	}
	if tree, err := readTree(dir, "bad\x00name"); err == nil {
		t.Errorf("a root that cannot be read: %v without an error", tree)
	}
}
