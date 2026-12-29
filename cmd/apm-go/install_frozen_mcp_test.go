package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallFrozen_MissingMCPConfig_RestoresIt(t *testing.T) {
	t.Parallel()
	for target, f := range mcpUserFiles {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [" + target + "]\n" + mcpDeclare("srv"),
			})
			b.run(t, "install")
			want := b.read(t, f.path)
			if err := os.Remove(b.path(f.path)); err != nil {
				t.Fatal(err)
			}

			code, out := b.try(t, "install", "--frozen")
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if !strings.Contains(out, frozenRootSuccess) {
				t.Errorf("missing frozen success line:\n%s", out)
			}
			if got := b.read(t, f.path); got != want {
				t.Errorf("%s after frozen install:\n%s\nwant:\n%s", f.path, got, want)
			}
		})
	}
}

func TestInstallFrozen_SkillPresentMissingMCPConfig_RestoresIt(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":                  "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("srv"),
		"proj/.apm/skills/one/SKILL.md": "---\nname: one\ndescription: d\n---\nb\n",
	})
	b.run(t, "install")
	want := b.read(t, ".mcp.json")
	if err := os.Remove(b.path(".mcp.json")); err != nil {
		t.Fatal(err)
	}

	b.run(t, "install", "--frozen")
	if got := b.read(t, ".mcp.json"); got != want {
		t.Errorf(".mcp.json after frozen install:\n%s\nwant:\n%s", got, want)
	}
}

func TestInstallFrozen_MissingMCPServer_PreservesManuallyEditedServer(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("keep", "miss"),
	})
	b.run(t, "install")
	b.write(t, map[string]string{
		"proj/.mcp.json": "{\n  \"mcpServers\": {\n    \"keep\": {\n      \"type\": \"stdio\",\n      \"command\": \"user-edited\",\n      \"args\": []\n    }\n  }\n}\n",
	})

	code, out := b.try(t, "install", "--frozen")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, `keeping MCP server "keep" in .mcp.json`) {
		t.Errorf("expected keeping warning:\n%s", out)
	}
	servers := b.mcpServers(t, "claude")
	keep, _ := servers["keep"].(map[string]any)
	if keep["command"] != "user-edited" {
		t.Errorf("keep server overwritten: %v", keep)
	}
	miss, _ := servers["miss"].(map[string]any)
	if miss["command"] != "declared" {
		t.Errorf("miss server not restored: %v", miss)
	}
}

func TestInstallFrozen_SkillMissing_PreservesManuallyEditedMCPServer(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":                  "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("keep"),
		"proj/.apm/skills/one/SKILL.md": "---\nname: one\ndescription: d\n---\nb\n",
	})
	b.run(t, "install")
	b.write(t, map[string]string{
		"proj/.mcp.json": "{\n  \"mcpServers\": {\n    \"keep\": {\n      \"type\": \"stdio\",\n      \"command\": \"user-edited\",\n      \"args\": []\n    }\n  }\n}\n",
	})
	if err := os.Remove(b.path(".claude/skills/one/SKILL.md")); err != nil {
		t.Fatal(err)
	}

	b.run(t, "install", "--frozen")
	keep, _ := b.mcpServers(t, "claude")["keep"].(map[string]any)
	if keep["command"] != "user-edited" {
		t.Errorf("keep server overwritten: %v", keep)
	}
	if _, err := os.Stat(b.path(".claude/skills/one/SKILL.md")); err != nil {
		t.Errorf("skill not restored: %v", err)
	}
}

func TestInstallFrozen_MissingMCPConfig_NoManifest_Fails(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("srv"),
	})
	b.run(t, "install")
	if err := os.Remove(b.path("apm.yml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.path(".mcp.json")); err != nil {
		t.Fatal(err)
	}

	code, out := b.try(t, "install", "--frozen")
	if code == 0 || !strings.Contains(out, "srv") || !strings.Contains(out, ".mcp.json") {
		t.Fatalf("exit %d, want failure naming missing server and file:\n%s", code, out)
	}
}

func TestInstallFrozen_MissingMCPConfig_TargetNotActive_Fails(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude, codex]\n" + mcpDeclare("srv"),
	})
	b.run(t, "install")
	if err := os.Remove(b.path(".codex/config.toml")); err != nil {
		t.Fatal(err)
	}

	code, out := b.try(t, "install", "--frozen", "--target", "claude")
	if code == 0 || !strings.Contains(out, "srv") {
		t.Fatalf("exit %d, want failure naming missing server:\n%s", code, out)
	}
}

func TestInstallFrozen_MissingMCPConfig_ServerRemovedFromManifest_Fails(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("srv"),
	})
	b.run(t, "install")
	b.write(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n",
	})
	if err := os.Remove(b.path(".mcp.json")); err != nil {
		t.Fatal(err)
	}

	code, out := b.try(t, "install", "--frozen")
	if code == 0 || !strings.Contains(out, "srv") {
		t.Fatalf("exit %d, want failure naming missing server:\n%s", code, out)
	}
	if _, err := os.Stat(b.path(".mcp.json")); !os.IsNotExist(err) {
		t.Errorf(".mcp.json should remain absent on failed trial, err=%v", err)
	}
}

func TestInstallFrozen_MissingMCPConfig_CorruptOrDirectory_Fails(t *testing.T) {
	t.Parallel()
	t.Run("corrupt json", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("srv"),
		})
		b.run(t, "install")
		b.write(t, map[string]string{"proj/.mcp.json": "{bad"})

		code, out := b.try(t, "install", "--frozen")
		if code == 0 {
			t.Fatalf("expected non-zero exit for corrupt .mcp.json:\n%s", out)
		}
		if got := b.read(t, ".mcp.json"); got != "{bad" {
			t.Errorf("corrupt .mcp.json overwritten: %q", got)
		}
	})
	t.Run("directory in way", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("srv"),
		})
		b.run(t, "install")
		if err := os.Remove(b.path(".mcp.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(b.root, "proj", ".mcp.json"), 0o755); err != nil {
			t.Fatal(err)
		}

		code, out := b.try(t, "install", "--frozen")
		if code == 0 {
			t.Fatalf("expected non-zero exit when .mcp.json is a directory:\n%s", out)
		}
	})
}

func TestInstallFrozen_OracleCopilotLegacyMCPConfig_NoRedeploy(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":                  "name: app\nversion: 1.0.0\ntargets: [copilot]\n" + mcpDeclare("srv"),
		"proj/.apm/skills/one/SKILL.md": "---\nname: one\ndescription: d\n---\nb\n",
	})
	b.run(t, "install")
	legacy := "{\r\n  \"mcpServers\": {\r\n    \"srv\": {\r\n      \"type\": \"local\",\r\n      \"command\": \"declared\",\r\n      \"args\": []\r\n    }\r\n  }\r\n}"
	if err := os.Remove(b.path(".github/mcp-config.json")); err != nil {
		t.Fatal(err)
	}
	b.write(t, map[string]string{"proj/.github/mcp.json": legacy})

	code, out := b.try(t, "install", "--frozen")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(b.path(".github/mcp-config.json")); !os.IsNotExist(err) {
		t.Errorf(".github/mcp-config.json should not be created when .github/mcp.json already has the server, err=%v", err)
	}
	if got := b.read(t, ".github/mcp.json"); got != legacy {
		t.Errorf(".github/mcp.json modified:\n%q\nwant:\n%q", got, legacy)
	}
}
