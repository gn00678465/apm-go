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
	const manifest = "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./pkg\n"
	const lock = "lockfile_version: '1'\ndependencies:\n  - repo_url: _local/pkg\n    source: local\n    local_path: ./pkg\n"
	tests := []struct {
		name     string
		lock     string
		args     []string
		other    bool
		wantLast string
	}{
		{
			name:     "install",
			args:     []string{"install"},
			wantLast: " x resolve: loading package _local/pkg: Local package path does not exist: ./pkg",
		},
		{
			name:     "install of another package",
			args:     []string{"install", "./other"},
			other:    true,
			wantLast: " x resolve: loading package _local/pkg: Local package path does not exist: ./pkg",
		},
		{
			name:     "update",
			args:     []string{"update"},
			wantLast: " x update: loading package _local/pkg: Local package path does not exist: ./pkg",
		},
		{
			name:     "frozen install with no copy in apm_modules",
			lock:     lock,
			args:     []string{"install", "--frozen"},
			wantLast: " x frozen install: copy local package ./pkg: Local package path does not exist: ./pkg",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := chdirTemp(t)
			writeCompileFile(t, dir, "apm.yml", manifest)
			if tt.lock != "" {
				writeCompileFile(t, dir, "apm.lock.yaml", tt.lock)
			}
			if tt.other {
				writeCompileFile(t, dir, "other/apm.yml", "name: other\nversion: 1.0.0\n")
			}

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
			if got, err := os.ReadFile(filepath.Join(dir, "apm.yml")); err != nil || string(got) != manifest {
				t.Errorf("apm.yml = %q, %v; want it unchanged", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml")); tt.lock != "" && (err != nil || string(got) != tt.lock) {
				t.Errorf("apm.lock.yaml = %q, %v; want it unchanged", got, err)
			}
		})
	}
}
