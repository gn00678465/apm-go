package main

import (
	"maps"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func checkRejectedEdit(t *testing.T, dir, command string, code int, reasons ...string) {
	t.Helper()
	before := treeSnapshot(t, dir)
	out, stderr, got := runCompileCLI(t, strings.Fields(command)...)
	if got != code || !maps.Equal(before, treeSnapshot(t, dir)) {
		t.Errorf("%s: exit %d, want %d and unchanged files\n%s%s", command, got, code, out, stderr)
	}
	for _, reason := range reasons {
		if !strings.Contains(out+stderr, reason) {
			t.Errorf("%s: missing %q in %s%s", command, reason, out, stderr)
		}
	}
}

func TestInstallMCPReadOnlyRerun(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	var hits atomic.Int32
	srv := countingMCPRegistry(t, &hits)
	for _, args := range []string{"--registry " + srv.URL, "--no-provenance -- npx foo"} {
		t.Run(args, func(t *testing.T) {
			dir := chdirTemp(t)
			writeCompileFile(t, dir, "apm.yml", "name: app\nversion: 1.0.0\ntargets: [claude]\n")
			command := "install --mcp acme/server " + args
			if out, stderr, code := runCompileCLI(t, strings.Fields(command)...); code != 0 {
				t.Fatalf("setup: %s%s", out, stderr)
			}
			if strings.Contains(args, "npx") {
				writeCompileFile(t, dir, "apm.lock.yaml", "lockfile_version: '1'\n")
				writeCompileFile(t, dir, ".mcp.json", `{"mcpServers":{"acme/server":{"command":"other"}}}`)
			}
			if err := os.Chmod("apm.lock.yaml", 0444); err != nil {
				t.Fatal(err)
			}
			checkRejectedEdit(t, dir, command, 0)
			if strings.HasPrefix(args, "--registry") {
				checkRejectedEdit(t, dir, command+" --no-provenance", 1, "permissions")
			}
		})
	}
}

func TestManifestEditNUL(t *testing.T) {
	dir := chdirTemp(t)
	for _, data := range []string{"name: a\x00b\n", "n\x00a\x00m\x00e\x00:\x00 \x00x\x00"} {
		writeCompileFile(t, dir, "apm.yml", data)
		checkRejectedEdit(t, dir, "install --mcp srv -- npx", 1, "NUL", "remove", "UTF-8")
	}
}

func TestInstallMCPLockBeforeEdits(t *testing.T) {
	for _, lock := range []string{"dependencies: [", "[]", "lockfile_version: '1'\n"} {
		t.Run(lock, func(t *testing.T) {
			dir := chdirTemp(t)
			writeCompileFile(t, dir, "apm.yml", "name: app\nversion: 1.0.0\ntargets: [claude, codex]\n")
			writeCompileFile(t, dir, ".mcp.json", "{}\n")
			writeCompileFile(t, dir, "apm.lock.yaml", lock)
			if strings.HasPrefix(lock, "lockfile_version") {
				if os.Getuid() == 0 {
					t.Skip("root ignores file permissions")
				}
				if err := os.Chmod("apm.lock.yaml", 0444); err != nil {
					t.Fatal(err)
				}
			}
			checkRejectedEdit(t, dir, "install --mcp srv -- npx foo", 1, "apm.lock.yaml", "retry")
		})
	}
}

func TestManifestEditEncoding(t *testing.T) {
	const manifest = "name: app\nversion: 1.0.0\ntargets: [claude]\n"
	var le strings.Builder
	le.WriteString("\xff\xfe")
	for _, c := range manifest {
		le.WriteByte(byte(c))
		le.WriteByte(0)
	}
	for _, command := range []string{
		"install --mcp srv -- npx foo", "install ./dep", "uninstall ./dep",
		"init --yes", "plugin init --yes", "marketplace init --force",
		"marketplace add ~/dep --scope project", "marketplace migrate",
		"marketplace package add owner/repo --no-verify", "marketplace package set demo --version 1.0.0",
		"marketplace package remove demo --yes", "marketplace package update",
	} {
		t.Run(command, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			writeCompileFile(t, home, "app/apm.yml", le.String())
			t.Chdir(home + "/app")
			dir := "."
			writeCompileFile(t, dir, "dep/apm.yml", manifest)
			code := 1
			if strings.HasPrefix(command, "marketplace package") {
				code = 2
			}
			if command == "marketplace migrate" {
				writeCompileFile(t, dir, "marketplace.yml", "name: demo\nowner: someone\npackages: []\n")
			}
			checkRejectedEdit(t, dir, command, code, "apm.yml", "UTF-16 LE", "save", "UTF-8")
		})
	}
	dir := chdirTemp(t)
	writeCompileFile(t, dir, "apm.yml", "\xef\xbb\xbf"+manifest)
	writeCompileFile(t, dir, "marketplace.yml", "\xfe\xff\x00x")
	checkRejectedEdit(t, dir, "marketplace package update", 2, "marketplace.yml", "UTF-16 BE", "UTF-8")
	checkRejectedEdit(t, dir, "marketplace migrate", 1, "marketplace.yml", "UTF-16 BE", "UTF-8")
	writeCompileFile(t, dir, "marketplace.yml", "name: \x80")
	checkRejectedEdit(t, dir, "marketplace package remove demo --yes", 2, "marketplace.yml", "not UTF-8")
	if out, stderr, code := runCompileCLI(t, "install", "--mcp", "srv", "--", "npx"); code != 0 {
		t.Fatalf("UTF-8 BOM: exit %d\n%s%s", code, out, stderr)
	}
}
