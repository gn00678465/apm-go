package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func handedOverHooks(t *testing.T, targets string, commands ...string) string {
	t.Helper()
	proj := hookProject(t, targets)
	source := func(commands ...string) string {
		items := make([]string, len(commands))
		for i, command := range commands {
			items[i] = `{"type":"command","command":"` + command + `"}`
		}
		return `{"hooks":{"Stop":[` + strings.Join(items, ",") + `]}}`
	}
	manifest := hookFile(t, "apm.yml") + "dependencies:\n  apm:\n"
	for _, dep := range []string{"a/dep", "b/dep"} {
		writeCompileFile(t, proj, dep+"/apm.yml", "name: dep\nversion: 1.0.0\n")
		writeCompileFile(t, proj, dep+"/.apm/hooks/h.json", source("echo same"))
	}
	writeCompileFile(t, proj, "apm.yml", manifest+"    - ./b/dep\n")
	run(t, 0, "install")
	writeCompileFile(t, proj, "apm.yml", manifest+"    - ./a/dep\n    - ./b/dep\n")
	writeCompileFile(t, proj, "b/dep/.apm/hooks/h.json", source(append([]string{"echo same"}, commands...)...))
	return proj
}

func TestUninstall_PrintsTheHooksItHandsOver(t *testing.T) {
	for targets, files := range map[string]map[string]string{
		"claude":                 {".claude/settings.json": "Stop"},
		"copilot":                {".github/hooks/dep-h.json": "agentStop"},
		"antigravity":            {".agents/plugins/dep/hooks.json": "Stop"},
		"claude, codex, copilot": {".claude/settings.json": "Stop", ".codex/hooks.json": "Stop", ".github/hooks/dep-h.json": "agentStop"},
	} {
		t.Run(targets, func(t *testing.T) {
			handedOverHooks(t, targets, `echo a\\nb`, `echo a\nb`)
			out := run(t, 0, "uninstall", "./a/dep")
			for file, event := range files {
				_, below, found := strings.Cut(out, "Hooks of _local/dep written to "+file+":\n")
				if !found {
					t.Errorf("no line for %s:\n%s", file, out)
					continue
				}
				below, _, _ = strings.Cut(below, " i ")
				wantIn(t, below, "- "+event+`: runs echo a\nb (h.json)`, "- "+event+`: runs, escaped: "echo a\nb" (h.json)`)
				if targets != "antigravity" {
					wantNotIn(t, below, "echo same")
				}
			}
			run(t, 0, "install", "--frozen")
			wantNotIn(t, run(t, 0, "install"), "runs")
		})
	}
}

func TestUninstall_HandsOverTheSameHooksInSilence(t *testing.T) {
	for _, targets := range []string{"claude", "codex", "copilot", "antigravity"} {
		t.Run(targets, func(t *testing.T) {
			handedOverHooks(t, targets)
			wantNotIn(t, run(t, 0, "uninstall", "./a/dep"), "runs", "Hooks of")
		})
	}
}

func TestUninstall_PrintsTheHooksItHandsOverWhenTheLockIsNotWritten(t *testing.T) {
	handedOverHooks(t, "claude, copilot", "echo new")
	failProjectWriteAt(t, "apm.lock.yaml")
	out := run(t, 1, "uninstall", "./a/dep")
	wantIn(t, out, "Hooks of _local/dep written to .claude/settings.json:", "Hooks of _local/dep written to .github/hooks/dep-h.json:")
	if strings.Count(out, "runs echo new") != 2 {
		t.Errorf("%s", out)
	}
}

func TestWriteFailure_UninstallPrintsTheHooksItHandedOver(t *testing.T) {
	proj := handedOverHooks(t, "claude, copilot", "echo new")
	run(t, 0, "install", "--mcp", "s", "--", "run")
	writeCompileFile(t, proj, "b/dep/.apm/hooks/h.json", `{"hooks":{"Stop":[{"type":"command","command":"echo same"},{"type":"command","command":"echo newer"}]}}`)
	release := holdUnwritable(t, filepath.Join(proj, ".github", "mcp-config.json"), true)
	out := run(t, 1, "uninstall", "./a/dep", "s")
	wantIn(t, out, "Hooks of _local/dep written to .claude/settings.json:", "Hooks of _local/dep written to .github/hooks/dep-h.json:")
	if strings.Count(out, "runs echo newer") != 2 || strings.Count(out, "write .github/mcp-config.json: ") != 1 {
		t.Errorf("%s", out)
	}
	release()
	run(t, 0, "uninstall", "./a/dep", "s")
	wantNotIn(t, hookFile(t, ".github/mcp-config.json"), `"s"`)
}
