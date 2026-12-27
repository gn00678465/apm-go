package lockfile_test

import (
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/yamlcore"
)

var topFieldsInABundle = map[string]struct {
	yaml string
	kept bool
}{
	"lockfile_version":           {"lockfile_version: '1'\n", true},
	"generated_at":               {"generated_at: '2026-01-02T03:04:05Z'\n", true},
	"apm_version":                {"apm_version: 1.2.3\n", true},
	"dependencies":               {"dependencies:\n- repo_url: acme/foo\n  deployed_files:\n  - .claude/rules/a.md\n", true},
	"deployments":                {"deployments: []\n", true},
	"mcp_servers":                {"mcp_servers:\n- s\n", true},
	"mcp_configs":                {"mcp_configs:\n  s:\n    name: s\n", true},
	"mcp_target_servers":         {"mcp_target_servers:\n  claude:\n  - s\n", true},
	"mcp_config_provenance":      {"mcp_config_provenance:\n  s: acme/foo\n", true},
	"lsp_servers":                {"lsp_servers:\n- l\n", true},
	"lsp_configs":                {"lsp_configs:\n  l:\n    name: l\n", true},
	"lsp_target_servers":         {"lsp_target_servers:\n  claude:\n  - l\n", true},
	"lsp_config_provenance":      {"lsp_config_provenance:\n  l: acme/foo\n", true},
	"local_deployed_files":       {"local_deployed_files:\n- .claude/rules/own.md\n", false},
	"local_deployed_file_hashes": {"local_deployed_file_hashes:\n  .claude/rules/own.md: sha256:aa\n", false},
	"local_staged_files":         {"local_staged_files:\n- apm_modules/kit/.apm/instructions/k.instructions.md\n", false},
	"local_staged_file_hashes":   {"local_staged_file_hashes:\n  apm_modules/kit/.apm/instructions/k.instructions.md: sha256:bb\n", false},
	"hook_configs":               {"hook_configs:\n  .claude/settings.json:\n    local-bundle::kit: sha256:cc\n", false},
}

func topKeys(t *testing.T, src []byte) []string {
	t.Helper()
	doc, err := yamlcore.SafeLoad(src)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	var keys []string
	for i := 0; i < len(doc.Content[0].Content); i += 2 {
		keys = append(keys, doc.Content[0].Content[i].Value)
	}
	return keys
}

func bundleLock(t *testing.T, src string) []byte {
	t.Helper()
	doc, err := yamlcore.SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.ParseLockfile(doc)
	if err != nil {
		t.Fatal(err)
	}
	hooks := len(lock.HookConfigs)
	out, err := bundle.EnrichLockfileForPack(lock, bundle.PackMetadata{}, doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.HookConfigs) != hooks {
		t.Errorf("the lock of the project lost its hook_configs")
	}
	return out
}

func TestEveryTopFieldOfTheLockIsKeptInABundleOrLeftOut(t *testing.T) {
	src := "x-note: mine\n"
	for _, key := range lockfile.TopFieldOrder {
		field, decided := topFieldsInABundle[key]
		if !decided {
			t.Errorf("%s is new: decide whether the lock in a bundle has it, leave it out in EnrichLockfileForPack if it only describes the project that packs, and add it here", key)
		}
		src += field.yaml
	}
	if got := topKeys(t, []byte(src)); len(got) != len(topFieldsInABundle)+1 {
		t.Fatalf("the lock of the test has the keys %v, want x-note and the %d of the table", got, len(topFieldsInABundle))
	}
	out := bundleLock(t, src)
	got := topKeys(t, out)
	if !slices.Contains(got, "x-note") {
		t.Errorf("x-note is not in the bundle's lock:\n%s", out)
	}
	for key, field := range topFieldsInABundle {
		if slices.Contains(got, key) != field.kept {
			t.Errorf("%s in the bundle's lock: %v, want %v\n%s", key, !field.kept, field.kept, out)
		}
	}
}

func TestABundleHasNoHookConfigsHoweverTheLockWritesThem(t *testing.T) {
	for name, hooks := range map[string]string{
		"two files": "hook_configs:\n  .claude/settings.json:\n    _local/app: sha256:aa\n    local-bundle::kit: sha256:bb\n  .codex/hooks.json:\n    acme/foo: sha256:cc\n",
		"empty":     "hook_configs: {}\n",
		"a list":    "hook_configs:\n- .claude/settings.json\n",
		"a text":    "hook_configs: .claude/settings.json\n",
		"no hashes": "hook_configs:\n  .claude/settings.json: []\n",
	} {
		t.Run(name, func(t *testing.T) {
			out := bundleLock(t, "lockfile_version: '1'\ndependencies: []\n"+hooks)
			if slices.Contains(topKeys(t, out), "hook_configs") {
				t.Errorf("hook_configs is in the bundle's lock:\n%s", out)
			}
		})
	}
}
