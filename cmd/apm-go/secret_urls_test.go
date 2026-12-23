package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const urlSecret = "ZQsecretQZ"

type secretURLCase struct {
	argv     []string
	manifest string
	lock     string
	home     map[string]string
	reaches  bool
}

func secretURLCases(t *testing.T, url string) []secretURLCase {
	dep := func(more string) string {
		return "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - git: '" + url + "'\n" + more
	}
	market := func(source string) string {
		return "name: p\nversion: 1.0.0\nmarketplace:\n  owner: {name: o}\n  packages:\n    - name: a\n      description: d\n      source: '" + source + "'\n      ref: v1.0.0\n"
	}
	lock := "lockfile_version: '1'\ndependencies:\n- repo_url: foo/bar\n  host: 127.0.0.1\n  port: 2\n  resolved_commit: " + strings.Repeat("a", 40) + "\n  resolved_ref: main\n  deployed_files: []\n"
	registered, err := json.Marshal(map[string]any{"marketplaces": []map[string]string{{"name": "demo", "url": url, "ref": "main", "path": "marketplace.json", "host": "127.0.0.1:2"}}})
	if err != nil {
		t.Fatal(err)
	}
	markets := map[string]string{".apm/marketplaces.json": string(registered)}
	skills := map[string]string{".apm/global/config.yaml": "schema_version: 1\nskills:\n  bar:\n    source:\n      type: git\n      ref: '" + url + "'\ntargets:\n  claude:\n    enabled: true\n    skills: [bar]\n"}
	return []secretURLCase{
		{argv: args("marketplace", "add", url, "-n", "demo"), reaches: true},
		{argv: args("marketplace", "add", url, "extra")},
		{argv: args("marketplace", "update"), home: markets, reaches: true},
		{argv: args("marketplace", "update", "demo"), home: markets, reaches: true},
		{argv: args("marketplace", "browse", "demo"), home: markets, reaches: true},
		{argv: args("marketplace", "validate", "demo"), home: markets, reaches: true},
		{argv: args("marketplace", "audit", "demo"), home: markets, reaches: true},
		{argv: args("marketplace", "list", "-v"), home: markets},
		{argv: args("marketplace", "remove", "demo"), home: markets},
		{argv: args("search", "x@demo"), home: markets, reaches: true},
		{argv: args("install", "x@demo"), home: markets, reaches: true},
		{argv: args("marketplace", "check", "-v"), manifest: market(url)},
		{argv: args("marketplace", "outdated"), manifest: market(url)},
		{argv: args("marketplace", "package", "update"), manifest: market(url)},
		{argv: args("marketplace", "package", "set", "a", "--ref", "main"), manifest: market(url)},
		{argv: args("marketplace", "package", "add", url, "--name", "b", "--ref", "main"), manifest: market("./x")},
		{argv: args("pack"), manifest: market(url)},
		{argv: args("pack", "--json"), manifest: market(url)},
		{argv: args("install", url)},
		{argv: args("install", "-v"), manifest: dep(""), reaches: true},
		{argv: args("install"), manifest: dep("      ref: '~1.0.0'\n"), reaches: true},
		{argv: args("install"), manifest: dep("      path: skills/x\n"), reaches: true},
		{argv: args("install"), manifest: dep("      path: a/x.prompt.md\n"), reaches: true},
		{argv: args("install", "--frozen"), manifest: dep(""), lock: lock},
		{argv: args("update"), manifest: dep(""), reaches: true},
		{argv: args("update", "--dry-run"), manifest: dep(""), reaches: true},
		{argv: args("uninstall", url), manifest: dep("")},
		{argv: args("global", "install", url), reaches: true},
		{argv: args("global", "install", url, "--group", "g")},
		{argv: args("global", "install", url, "--registry")},
		{argv: args("global", "upgrade", "bar"), home: skills, reaches: true},
		{argv: args("global", "upgrade", "--check", "--all"), home: skills, reaches: true},
		{argv: args("global", "list", "--json"), home: skills},
		{argv: args("global", "doctor"), home: skills},
		{argv: args("global", "install", "https://127.0.0.1:2/other/bar.git"), home: skills},
		{argv: args("install", "-g", url), reaches: true},
		{argv: args("install", "-g", url, "--skill", "x")},
		{argv: args("install", "-g", url, "--group", "g")},
		{argv: args("update", "-g", url), home: skills},
		{argv: args("uninstall", "-g", url), home: skills},
		{argv: args(url)},
		{argv: args("deps", url)},
		{argv: args("validate", url)},
		{argv: args("doctor")},
	}
}

func TestNoCommandPrintsASecretOfAURL(t *testing.T) {
	rewrite := func(base string) []string {
		return args("GIT_CONFIG_COUNT=2",
			"GIT_CONFIG_KEY_0=url."+base+".insteadOf", "GIT_CONFIG_VALUE_0=https://127.0.0.1:2/",
			"GIT_CONFIG_KEY_1=url."+base+".insteadOf", "GIT_CONFIG_VALUE_1=https://github.com/")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const plain = "https://127.0.0.1:2/foo/bar.git"
	for _, form := range []struct {
		name, url string
		env       []string
		reaches   bool
	}{
		{"query of a rewritten URL", plain, rewrite("https://127.0.0.1:1/x?token=" + urlSecret + "&p="), true},
		{"credentials of a rewritten URL", plain, rewrite("https://u:" + urlSecret + "@127.0.0.1:1/"), false},
		{"credentials", "https://u:" + urlSecret + "@127.0.0.1:2/foo/bar.git", nil, false},
		{"query", plain + "?token=" + urlSecret, nil, false},
		{"password with a slash", "https://u:" + urlSecret + "/x@127.0.0.1:2/foo/bar.git", nil, false},
		{"password with no scheme and a colon", "bob:" + urlSecret + "@127.0.0.1:foo/bar.git", nil, false},
		{"password with no scheme and a slash", "bob:" + urlSecret + "@127.0.0.1/foo/bar", nil, false},
		{"ssh password", "ssh://u:" + urlSecret + "@127.0.0.1:1/foo/bar.git", nil, false},
	} {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()
			cases := secretURLCases(t, form.url)
			root := t.TempDir()
			eachConcurrently(len(cases), func(i int) {
				c := cases[i]
				dir, home := filepath.Join(root, strconv.Itoa(i), "p"), filepath.Join(root, strconv.Itoa(i), "h")
				files := map[string]string{filepath.Join(home, ".keep"): "", filepath.Join(dir, ".keep"): ""}
				if c.manifest != "" {
					files[filepath.Join(dir, "apm.yml")] = c.manifest
				}
				if c.lock != "" {
					files[filepath.Join(dir, "apm.lock.yaml")] = c.lock
				}
				for name, text := range c.home {
					files[filepath.Join(home, name)] = text
				}
				for path, text := range files {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Error(err)
						return
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Error(err)
						return
					}
				}
				env := append(slices.Clone(form.env), "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=2", childProcessEnv+"="+childAsShipped)
				res, err := runTestExe(exe, dir, isolatedEnv(home, env...), c.argv...)
				if err != nil {
					t.Error(err)
					return
				}
				for _, line := range strings.Split(res.text(), "\n") {
					if strings.Contains(line, urlSecret) {
						t.Errorf("%q prints the secret: %s", c.argv, line)
					}
				}
				if form.reaches && c.reaches && !strings.Contains(res.text(), "127.0.0.1:1") {
					t.Errorf("%q does not show where git connected, so it proves nothing:\n%s", c.argv, res.text())
				}
			})
		})
	}
}
