package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallAndUpdate_RuntimeErrorPrintedOnce: a runtime failure of install
// or update is one error line on stdout and nothing on stderr (issue #50
// ruling R15; cobra printed the usage text after it). A usage error still
// gets the usage text.
func TestInstallAndUpdate_RuntimeErrorPrintedOnce(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		lock     string
		args     []string
		wantLine string
	}{
		{
			name:     "install: local source missing",
			manifest: "name: p\nversion: 1.0.0\ntarget: claude\ndependencies:\n  apm:\n    - ./nope\n",
			args:     []string{"install"},
			wantLine: " x resolve: loading package _local/nope: Local package path does not exist: ./nope\n",
		},
		{
			name:     "update: lockfile that does not parse",
			manifest: "name: p\nversion: 1.0.0\n",
			lock:     "dependencies: [\n",
			args:     []string{"update"},
			wantLine: " x parse apm.lock.yaml: ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := chdirTemp(t)
			writeCompileFile(t, dir, "apm.yml", tt.manifest)
			if tt.lock != "" {
				writeCompileFile(t, dir, "apm.lock.yaml", tt.lock)
			}

			stdout, stderr, exitCode := runCompileCLI(t, tt.args...)

			if exitCode != 1 {
				t.Errorf("exit code = %d, want 1", exitCode)
			}
			if got := strings.Count(stdout, " x "); got != 1 || !strings.Contains(stdout, tt.wantLine) {
				t.Errorf("stdout: %d error lines, want exactly one starting %q:\n%s", got, tt.wantLine, stdout)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
		})
	}

	t.Run("install: unknown flag keeps the usage text", func(t *testing.T) {
		chdirTemp(t)
		_, stderr, exitCode := runCompileCLI(t, "install", "--no-such-flag")
		if exitCode == 0 || !strings.Contains(stderr, "Usage:") {
			t.Errorf("exit = %d, stderr = %q; want a usage error with the usage text", exitCode, stderr)
		}
	})
}

func TestInstallUpdateFrozen_LocalSourceMissingIsTheOracleReason(t *testing.T) {
	const onlyMissing = "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./pkg\n"
	const okFirst = "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./ok\n    - ./pkg\n"
	const lock = "lockfile_version: '1'\ndependencies:\n  - repo_url: _local/pkg\n    source: local\n    local_path: ./pkg\n"
	const okFirstLock = "lockfile_version: '1'\ndependencies:\n  - repo_url: _local/ok\n    source: local\n    local_path: ./ok\n  - repo_url: _local/pkg\n    source: local\n    local_path: ./pkg\n"
	const installLine = " x resolve: loading package _local/pkg: Local package path does not exist: ./pkg"
	const updateLine = " x update: loading package _local/pkg: Local package path does not exist: ./pkg"
	const frozenLine = " x frozen install: copy local package ./pkg: Local package path does not exist: ./pkg"
	tests := []struct {
		name        string
		manifest    string
		lock        string
		args        []string
		wantLast    string
		wantModules []string
	}{
		{name: "install", manifest: onlyMissing, args: []string{"install"}, wantLast: installLine},
		{name: "install of another package", manifest: onlyMissing, args: []string{"install", "./other"}, wantLast: installLine},
		{name: "update", manifest: onlyMissing, args: []string{"update"}, wantLast: updateLine},
		{name: "frozen install with no copy in apm_modules", manifest: onlyMissing, lock: lock, args: []string{"install", "--frozen"}, wantLast: frozenLine},
		{name: "install after a package that copies", manifest: okFirst, args: []string{"install"}, wantLast: installLine},
		{name: "update after a package that copies", manifest: okFirst, args: []string{"update"}, wantLast: updateLine, wantModules: []string{"_local/ok/apm.yml"}},
		{name: "frozen install after a package that copies", manifest: okFirst, lock: okFirstLock, args: []string{"install", "--frozen"}, wantLast: frozenLine, wantModules: []string{"_local/ok/apm.yml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := chdirTemp(t)
			writeCompileFile(t, dir, "apm.yml", tt.manifest)
			if tt.lock != "" {
				writeCompileFile(t, dir, "apm.lock.yaml", tt.lock)
			}
			writeCompileFile(t, dir, "other/apm.yml", "name: other\nversion: 1.0.0\n")
			writeCompileFile(t, dir, "ok/apm.yml", "name: ok\nversion: 1.0.0\n")

			stdout, stderr, exitCode := runCompileCLI(t, tt.args...)

			if exitCode != 1 {
				t.Errorf("exit code = %d, want 1", exitCode)
			}
			lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
			if last := lines[len(lines)-1]; last != tt.wantLast {
				t.Errorf("last line = %q, want %q\nstdout:\n%s", last, tt.wantLast, stdout)
			}
			for _, raw := range []string{"GetFileAttributesEx", "lstat", "stat ", "no such file", "cannot find"} {
				if strings.Contains(stdout+stderr, raw) {
					t.Errorf("output holds the system error %q:\n%s%s", raw, stdout, stderr)
				}
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "apm.yml")); err != nil || string(got) != tt.manifest {
				t.Errorf("apm.yml = %q, %v; want it unchanged", got, err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml"))
			if tt.lock == "" && !os.IsNotExist(err) {
				t.Errorf("apm.lock.yaml = %q, %v; want none written", got, err)
			}
			if tt.lock != "" && (err != nil || string(got) != tt.lock) {
				t.Errorf("apm.lock.yaml = %q, %v; want it unchanged", got, err)
			}
			var modules []string
			_ = filepath.WalkDir(filepath.Join(dir, "apm_modules"), func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					rel, _ := filepath.Rel(filepath.Join(dir, "apm_modules"), path)
					modules = append(modules, filepath.ToSlash(rel))
				}
				return nil
			})
			if strings.Join(modules, ",") != strings.Join(tt.wantModules, ",") {
				t.Errorf("apm_modules holds %q, want %q, as before issue #202", modules, tt.wantModules)
			}
		})
	}
}
