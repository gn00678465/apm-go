package main

import (
	"os"
	"path/filepath"
	"testing"
)

const actionsUpgradeUnset = "APM_GO_ACTIONS_UPGRADE_UNSET"

func actionsUpgradeManifest(targets, value string) string {
	return "name: proj\nversion: 1.0.0\ntargets: [" + targets + "]\ndependencies:\n  mcp:\n  - name: demo\n    registry: false\n    transport: stdio\n    command: echo\n    env:\n      MSG: \"" + value + "\"\n"
}

func actionsUpgradeLock(value string, targets ...string) string {
	s := "lockfile_version: '1'\napm_version: dev\ndependencies: []\ndeployments:\n"
	for _, t := range targets {
		s += "- kind: uri\n  target: mcp\n  value: demo\n  runtime: " + t + "\n  scope: project\n  owners:\n  - .\n  active_owner: .\n  content_hash: null\n"
	}
	s += "mcp_servers:\n- demo\nmcp_configs:\n  demo:\n    name: demo\n    transport: stdio\n    env:\n      MSG: " + value + "\n    registry: false\n    command: echo\nmcp_target_servers:\n"
	for _, t := range targets {
		s += "  " + t + ":\n  - demo\n"
	}
	return s
}

func actionsUpgradeClaude(value string) string {
	return "{\n  \"mcpServers\": {\n    \"demo\": {\n      \"type\": \"stdio\",\n      \"command\": \"echo\",\n      \"env\": {\n        \"MSG\": \"" + value + "\"\n      },\n      \"args\": []\n    }\n  }\n}\n"
}

func actionsUpgradeCopilot(value string) string {
	return "{\n  \"mcpServers\": {\n    \"demo\": {\n      \"command\": \"echo\",\n      \"env\": {\n        \"MSG\": \"" + value + "\"\n      },\n      \"type\": \"local\"\n    }\n  }\n}"
}

const actionsUpgradeNoClaude = "{\n  \"mcpServers\": {}\n}\n"

const actionsUpgradeNoServerLock = "lockfile_version: '1'\napm_version: dev\ndependencies: []\ndeployments: []\n"

func TestInstall_ActionsExpressionUpgradeFromEarlierRelease(t *testing.T) {
	quotedInput := "${{ '}} ${input:x}' }}"
	unclosedInput := "${{ '${input:x}}}"
	quotedUnset := "${{ '}} ${env:" + actionsUpgradeUnset + "}' }}"
	refused := " ! ${input:x} cannot be resolved at non-interactive install; server refused\n ! mcp \"demo\": refused (unresolved placeholder)\n"
	noChange := func(target string) string {
		return "+- MCP Servers (1)\n i Targeting declared target from apm.yml: " + target + "\n|   + demo (already configured)\n + All servers up to date\n\n i No changes -- install state already up to date in <DUR>.\n"
	}

	cases := []struct {
		name    string
		cmd     string
		targets string
		value   string
		before  map[string]string
		wantOut string
		after   map[string]string
	}{
		{
			name:    "a server an earlier release refused for claude is configured for it",
			cmd:     "install",
			targets: "claude, copilot",
			value:   quotedInput,
			before: map[string]string{
				"apm.lock.yaml":           actionsUpgradeLock(quotedInput, "copilot"),
				".mcp.json":               actionsUpgradeNoClaude,
				".github/mcp-config.json": actionsUpgradeCopilot(quotedInput),
			},
			wantOut: " > Installing dependencies from apm.yml...\n+- MCP Servers (1)\n i Targeting declared targets from apm.yml: claude, copilot\n|   >  demo (self-defined, stdio)\n|     +- Configuring for Claude, Copilot...\nSuccessfully configured MCP server 'demo' for Claude Code\n  + demo\n  + demo\n|   +  demo -> Claude, Copilot (configured)\n + Configured 1 server\n\n + Installed 1 MCP server in <DUR>.\n",
			after: map[string]string{
				"apm.lock.yaml":           actionsUpgradeLock(quotedInput, "claude", "copilot"),
				".mcp.json":               actionsUpgradeClaude(quotedInput),
				".github/mcp-config.json": actionsUpgradeCopilot(quotedInput),
			},
		},
		{
			name:    "a server whose only }} is in an unclosed string literal is refused for claude",
			cmd:     "install",
			targets: "claude, copilot",
			value:   unclosedInput,
			before: map[string]string{
				"apm.lock.yaml":           actionsUpgradeLock(unclosedInput, "claude", "copilot"),
				".mcp.json":               actionsUpgradeClaude(unclosedInput),
				".github/mcp-config.json": actionsUpgradeCopilot(unclosedInput),
			},
			wantOut: " > Installing dependencies from apm.yml...\n" + refused + noChange("copilot"),
			after: map[string]string{
				"apm.lock.yaml":           actionsUpgradeLock(unclosedInput, "copilot"),
				".mcp.json":               actionsUpgradeNoClaude,
				".github/mcp-config.json": actionsUpgradeCopilot(unclosedInput),
			},
		},
		{
			name:    "an env key an earlier release left out is written and the lock stays",
			cmd:     "install",
			targets: "codex",
			value:   quotedUnset,
			before: map[string]string{
				"apm.lock.yaml":      actionsUpgradeLock(quotedUnset, "codex"),
				".codex/config.toml": "[mcp_servers.demo]\ncommand = \"echo\"\nargs = []\n\n[mcp_servers.demo.env]\n",
			},
			wantOut: " > Installing dependencies from apm.yml...\n+- MCP Servers (1)\n i Targeting declared target from apm.yml: codex\n|   >  demo (self-defined, stdio)\n|     +- Configuring for Codex...\n + Configured MCP server 'demo' for Codex CLI\n  + demo\n|   +  demo -> Codex (configured)\n + Configured 1 server\n\n + Installed 1 MCP server in <DUR>.\n",
			after: map[string]string{
				"apm.lock.yaml":      actionsUpgradeLock(quotedUnset, "codex"),
				".codex/config.toml": "[mcp_servers.demo]\ncommand = \"echo\"\nargs = []\n\n[mcp_servers.demo.env]\nMSG = \"" + quotedUnset + "\"\n",
			},
		},
		{
			name:    "install over a server an earlier release wrote for claude alone, which refuses it now, drops it from the lock",
			cmd:     "install",
			targets: "claude",
			value:   unclosedInput,
			before: map[string]string{
				"apm.lock.yaml": actionsUpgradeLock(unclosedInput, "claude"),
				".mcp.json":     actionsUpgradeClaude(unclosedInput),
			},
			wantOut: " > Installing dependencies from apm.yml...\n" + refused + "\n i No changes -- install state already up to date in <DUR>.\n",
			after: map[string]string{
				"apm.lock.yaml": actionsUpgradeNoServerLock,
				".mcp.json":     actionsUpgradeNoClaude,
			},
		},
		{
			name:    "update over a server an earlier release wrote for claude alone, which refuses it now, drops it from the lock",
			cmd:     "update",
			targets: "claude",
			value:   unclosedInput,
			before: map[string]string{
				"apm.lock.yaml": actionsUpgradeLock(unclosedInput, "claude"),
				".mcp.json":     actionsUpgradeClaude(unclosedInput),
			},
			wantOut: refused + " + MCP/LSP configuration reconciled. No APM dependencies to update.\n",
			after: map[string]string{
				"apm.lock.yaml": actionsUpgradeNoServerLock,
				".mcp.json":     actionsUpgradeNoClaude,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := chdirTemp(t)
			setTestHome(t, t.TempDir())
			t.Setenv(actionsUpgradeUnset, "")
			os.Unsetenv(actionsUpgradeUnset)
			writeCompileFile(t, dir, "apm.yml", actionsUpgradeManifest(tc.targets, tc.value))
			for rel, content := range tc.before {
				writeCompileFile(t, dir, rel, content)
			}

			if out := mustRunCLI(t, tc.cmd); out != tc.wantOut {
				t.Errorf("%s output:\n%s\nwant:\n%s", tc.cmd, out, tc.wantOut)
			}
			for rel, want := range tc.after {
				if got := readText(t, filepath.Join(dir, rel)); got != want {
					t.Errorf("%s:\n%s\nwant:\n%s", rel, got, want)
				}
			}
		})
	}
}
