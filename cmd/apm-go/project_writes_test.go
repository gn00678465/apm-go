package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/marketplace/authoring"
)

func stopManifestWriteHalfway(t *testing.T) (heal func()) {
	t.Helper()
	broken := true
	restore := authoring.SetTempWriteForTest(func(f *os.File, data []byte) error {
		if !broken {
			_, err := f.Write(data)
			return err
		}
		if _, err := f.Write(data[:len(data)/2]); err != nil {
			t.Error(err)
		}
		return errors.New("no space left on device")
	})
	t.Cleanup(restore)
	return func() { broken = false }
}

func assertNoManifestTemp(t *testing.T) {
	t.Helper()
	left, err := filepath.Glob("apm.yml?*")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("temporary files left: %q", left)
	}
}

func TestManifestWriteThatStopsHalfway_KeepsTheOldFileAndTheRerunFinishes(t *testing.T) {
	for name, args := range map[string][]string{
		"install a package":       {"install", "./third"},
		"install a server":        {"install", "--mcp", "new", "--", "node"},
		"uninstall a package":     {"uninstall", "./dep"},
		"uninstall a server":      {"uninstall", "own"},
		"add a marketplace block": {"marketplace", "init"},
		"init over the file":      {"init", "--yes"},
	} {
		t.Run(name, func(t *testing.T) {
			setup := func() {
				uninstallOrderProject(t)
				writeTestFile(t, "third/apm.yml", "name: third\nversion: 1.0.0\n")
				writeTestFile(t, "third/.apm/agents/third.agent.md", summaryAgentFile("third", "from third"))
			}
			setup()
			mustRunCLI(t, args...)
			want := readFileT(t, "apm.yml")
			setup()
			before := readFileT(t, "apm.yml")
			if before == want {
				t.Fatal("the command does not change apm.yml")
			}
			heal := stopManifestWriteHalfway(t)
			stdout, stderr, code := runCompileCLI(t, args...)
			if code != 1 || !strings.Contains(stdout+stderr, "no space left on device") {
				t.Fatalf("exit %d, want 1 and the reason\n%s%s", code, stdout, stderr)
			}
			if got := readFileT(t, "apm.yml"); got != before {
				t.Errorf("apm.yml after the failed write:\n%s\nwant\n%s", got, before)
			}
			assertNoManifestTemp(t)
			heal()
			mustRunCLI(t, args...)
			if got := readFileT(t, "apm.yml"); got != want {
				t.Errorf("apm.yml after the rerun:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestRestoreManifest_ThatStopsHalfwayKeepsTheFile(t *testing.T) {
	chdirTemp(t)
	writeTestFile(t, "apm.yml", "name: changed\n")
	stopManifestWriteHalfway(t)
	stdout := captureStdout(t, func() { restoreManifest([]byte("name: before\n")) })
	if got := readFileT(t, "apm.yml"); got != "name: changed\n" || !strings.Contains(stdout, "Failed to restore apm.yml") {
		t.Errorf("apm.yml is %q, stdout %q", got, stdout)
	}
	assertNoManifestTemp(t)
}

func TestWriteProjectManifest_LinksAndModes(t *testing.T) {
	const before, after = "name: before\n", "name: after\n"
	t.Run("a symlink stays and its file is written", func(t *testing.T) {
		chdirTemp(t)
		writeTestFile(t, "shared/real.yml", before)
		if err := os.Symlink(filepath.Join("shared", "real.yml"), "apm.yml"); err != nil {
			t.Skip(err)
		}
		if err := writeProjectManifest([]byte(after)); err != nil {
			t.Fatal(err)
		}
		if target, err := os.Readlink("apm.yml"); err != nil || target != filepath.Join("shared", "real.yml") {
			t.Errorf("apm.yml links to %q (%v)", target, err)
		}
		if got := readFileT(t, "shared/real.yml"); got != after {
			t.Errorf("the linked file is %q", got)
		}
		if entries, _ := os.ReadDir("shared"); len(entries) != 1 {
			t.Errorf("shared holds %v", entries)
		}
	})
	t.Run("another hard link keeps the old content", func(t *testing.T) {
		chdirTemp(t)
		writeTestFile(t, "apm.yml", before)
		if err := os.Link("apm.yml", "other.yml"); err != nil {
			t.Skip(err)
		}
		if err := writeProjectManifest([]byte(after)); err != nil {
			t.Fatal(err)
		}
		if got, other := readFileT(t, "apm.yml"), readFileT(t, "other.yml"); got != after || other != before {
			t.Errorf("apm.yml %q, other.yml %q", got, other)
		}
	})
	t.Run("a read-only file is refused", func(t *testing.T) {
		if runtime.GOOS != "windows" && os.Geteuid() == 0 {
			t.Skip("root writes read-only files")
		}
		chdirTemp(t)
		writeTestFile(t, "apm.yml", before)
		if err := os.Chmod("apm.yml", 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod("apm.yml", 0o644) })
		if err := writeProjectManifest([]byte(after)); err == nil || !strings.HasPrefix(err.Error(), "write apm.yml: ") {
			t.Errorf("error %v", err)
		}
		if got := readFileT(t, "apm.yml"); got != before {
			t.Errorf("apm.yml is %q", got)
		}
		assertNoManifestTemp(t)
	})
	t.Run("the mode stays", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no permission bits but the read-only one")
		}
		chdirTemp(t)
		writeTestFile(t, "apm.yml", before)
		if err := os.Chmod("apm.yml", 0o660); err != nil {
			t.Fatal(err)
		}
		if err := writeProjectManifest([]byte(after)); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat("apm.yml"); err != nil || info.Mode().Perm() != 0o660 {
			t.Errorf("mode %v (%v)", info.Mode(), err)
		}
	})
}
