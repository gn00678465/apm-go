package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	urlSecret     = "ZQsecretQZ"
	urlSecretTail = "ZRtailRZ"
)

func inYAML(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

type secretURLCase struct {
	argv     []string
	manifest string
	lock     string
	home     map[string]string
	reaches  bool
	asks     bool
}

func secretURLCases(t *testing.T, url string) []secretURLCase {
	dep := func(more string) string {
		return "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - git: " + inYAML(url) + "\n" + more
	}
	market := func(source string) string {
		return "name: p\nversion: 1.0.0\nmarketplace:\n  owner: {name: o}\n  packages:\n    - name: a\n      description: d\n      source: " + inYAML(source) + "\n      ref: v1.0.0\n"
	}
	declared := func(source string) string {
		return "name: p\nversion: 1.0.0\ntargets: [claude]\nmarketplaces:\n  - name: demo\n    source: " + inYAML(source) + "\n"
	}
	lock := "lockfile_version: '1'\ndependencies:\n- repo_url: foo/bar\n  host: 127.0.0.1\n  port: 2\n  resolved_commit: " + strings.Repeat("a", 40) + "\n  resolved_ref: main\n  deployed_files: []\n"
	registered, err := json.Marshal(map[string]any{"marketplaces": []map[string]string{{"name": "demo", "url": url, "ref": "main", "path": "marketplace.json", "host": "127.0.0.1:2"}}})
	if err != nil {
		t.Fatal(err)
	}
	markets := map[string]string{".apm/marketplaces.json": string(registered)}
	skills := map[string]string{".apm/global/config.yaml": "schema_version: 1\nskills:\n  bar:\n    source:\n      type: git\n      ref: " + inYAML(url) + "\ntargets:\n  claude:\n    enabled: true\n    skills: [bar]\n"}
	plain := func(entry string) string {
		return "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - " + entry + "\n"
	}
	deployed := strings.Replace(lock, "foo/bar", inYAML(url), 1)
	deployed = strings.Replace(deployed, "deployed_files: []", "deployed_files: [.claude/agents/a.md]\n  deployed_file_hashes: {.claude/agents/a.md: 'sha256:"+strings.Repeat("0", 64)+"'}", 1)
	plugins, err := json.Marshal(map[string]any{"name": "local", "owner": map[string]string{"name": "o"}, "plugins": []map[string]any{
		{"name": "q", "source": url},
		{"name": "u", "source": map[string]string{"source": "url", "url": url}},
		{"name": "d", "source": map[string]string{"source": "git-subdir", "url": url, "path": "x"}},
		{"name": "s", "source": map[string]string{"source": "github", "repo": url}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	local := map[string]string{
		"m/.claude-plugin/marketplace.json": string(plugins),
		".apm/marketplaces.json":            `{"marketplaces": [{"name": "local", "url": "HOME/m"}]}`,
	}
	aliased := map[string]string{
		".apm/apm.yml":                "name: g\nversion: 1.0.0\n",
		".apm/apm.lock.yaml":          strings.Replace(lock, "foo/bar", inYAML(url)+"\n  alias: al\n  is_insecure: true", 1),
		".apm/apm_modules/al/apm.yml": "name: al\nversion: 1.0.0\n",
	}
	checkedOut := strings.Replace(lock, strings.Repeat("a", 40), secretURLCheckout(t)["HEAD"], 1)
	return []secretURLCase{
		{argv: args("update"), manifest: dep("      ref: main\n"), lock: checkedOut, reaches: true, asks: true},
		{argv: args("update", "--dry-run"), manifest: dep("      ref: main\n"), lock: checkedOut, reaches: true, asks: true},
		{argv: args("install"), manifest: plain(inYAML(url))},
		{argv: args("install"), manifest: plain("path: " + inYAML(url))},
		{argv: args("install"), manifest: plain("git: o/r\n      ref: " + inYAML(url))},
		{argv: args("install"), manifest: plain("git: o/r\n      alias: " + inYAML(url))},
		{argv: args("install"), manifest: "name: p\nversion: 1.0.0\ntargets: [" + inYAML(url) + "]\n"},
		{argv: args("install"), manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  mcp:\n    - name: m\n      registry: false\n      transport: http\n      url: " + inYAML(url) + "\n"},
		{argv: args("install"), manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  mcp:\n    - name: m\n      registry: " + inYAML(url) + "\n"},
		{argv: args("install", "--frozen"), manifest: dep(""), lock: strings.Replace(lock, "foo/bar", inYAML(url), 1)},
		{argv: args("install"), manifest: plain("git: o/r\n      targets: [" + inYAML(url) + "]")},
		{argv: args("install"), manifest: plain("git: o/r\n      skills: [" + inYAML(url) + "]")},
		{argv: args("install"), manifest: "name: p\nversion: 1.0.0\ntargets: " + inYAML(url) + "\n"},
		{argv: args("deps", "list"), lock: deployed},
		{argv: args("deps", "list", "-g"), home: aliased},
		{argv: args("deps", "list", "-g", "--insecure"), home: aliased},
		{argv: args("deps", "tree", "-g"), home: aliased},
		{argv: args("audit"), lock: deployed, manifest: market("./x")},
		{argv: args("compile"), lock: deployed, manifest: market("./x")},
		{argv: args("install"), lock: deployed, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("update"), lock: deployed, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("update", "--dry-run"), lock: deployed, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("uninstall", url), lock: deployed, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("install", "--frozen"), lock: deployed, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("marketplace", "browse", "local"), home: local},
		{argv: args("marketplace", "validate", "local"), home: local},
		{argv: args("marketplace", "audit", "local"), home: local},
		{argv: args("install", "u@local"), home: local, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("install", "d@local"), home: local, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("install", "s@local"), home: local, manifest: "name: p\nversion: 1.0.0\ntargets: [claude]\n"},
		{argv: args("deps", "tree"), lock: strings.Replace(lock, "foo/bar", inYAML(url), 1)},
		{argv: args("install", "--mcp", "m", "--url", url), manifest: market("./x")},
		{argv: args("install", "--mcp", "m", "--env", "K="+url, "--", "node"), manifest: market("./x")},
		{argv: args("marketplace", "add", url, "-n", "demo"), reaches: true},
		{argv: args("marketplace", "add", url, "extra")},
		{argv: args("marketplace", "add", url, "-n", "demo", "--scope", "project"), manifest: declared("acme/mk")},
		{argv: args("marketplace", "add", url, "-v", "--scope", "project"), manifest: declared(url)},
		{argv: args("marketplace", "add", "acme/mk", "--scope", "project"), manifest: declared(url)},
		{argv: args("marketplace", "add", "acme/mk", "--scope", url), manifest: declared("acme/mk")},
		{argv: args("marketplace", "add", strings.Replace(url, "foo/bar", "foo/bar/tree/dev", 1), "--scope", "project"), manifest: declared("acme/mk")},
		{argv: args("marketplace", "add", url, "--ref", "main")},
		{argv: args("marketplace", "add", strings.Replace(url, "foo/bar", "foo/bar/tree/dev", 1))},
		{argv: args("install", "x@demo"), manifest: declared(url), reaches: true},
		{argv: args("install", "x@demo"), manifest: declared(strings.Replace(url, "foo/bar", "foo/bar/tree/dev", 1))},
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

var secretURLCheckout = func() func(*testing.T) map[string]string {
	var once sync.Once
	files := map[string]string{}
	return func(t *testing.T) map[string]string {
		once.Do(func() {
			dir := t.TempDir()
			head := subdirGitRepo(t, dir, map[string]string{"apm.yml": "name: bar\nversion: 1.0.0\n"})
			gitCmd(t, dir, "branch", "-M", "main")
			gitCmd(t, dir, "config", "core.autocrlf", "false")
			for path := range snapshotTree(t, dir) {
				files[path] = readTestFile(t, filepath.Join(dir, path))
			}
			files["HEAD"] = head
		})
		return files
	}
}()

func TestNoCommandPrintsASecretOfAURL(t *testing.T) {
	t.Parallel()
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
	type secretForm struct {
		name, url string
		env       []string
		reaches   bool
	}
	forms := []secretForm{
		{"query of a rewritten URL", plain, rewrite("https://127.0.0.1:1/x?token=" + urlSecret + "&p="), true},
		{"credentials of a rewritten URL", plain, rewrite("https://u:" + urlSecret + "@127.0.0.1:1/"), false},
		{"credentials", "https://u:" + urlSecret + "@127.0.0.1:2/foo/bar.git", nil, false},
		{"query", plain + "?token=" + urlSecret, nil, false},
		{"password with a hash", "https://u:" + urlSecret + "#x@127.0.0.1:2/foo/bar.git", nil, false},
		{"password with a slash", "https://u:" + urlSecret + "/x@127.0.0.1:2/foo/bar.git", nil, false},
		{"password with no scheme and a colon", "bob:" + urlSecret + "@127.0.0.1:foo/bar.git", nil, false},
		{"password with no scheme and a slash", "bob:" + urlSecret + "@127.0.0.1/foo/bar", nil, false},
		{"ssh password", "ssh://u:" + urlSecret + "@127.0.0.1:1/foo/bar.git", nil, false},
	}
	for name, between := range awkwardPasswords {
		forms = append(forms, secretForm{name: name, url: "bob:" + urlSecret + between + urlSecretTail + "@127.0.0.1/foo/bar"})
	}
	for _, path := range []string{"/foo/bar", "/foo/bar", ":foo/bar.git", ":foo/bar.git"} {
		between := randomPrintable()
		forms = append(forms, secretForm{name: fmt.Sprintf("random %q", between), url: "bob:" + urlSecret + between + urlSecretTail + "@127.0.0.1" + path})
	}
	for _, form := range forms {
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
				if c.asks {
					for path, text := range secretURLCheckout(t) {
						if path != "HEAD" {
							files[filepath.Join(dir, "apm_modules", "foo", "bar", path)] = text
						}
					}
				}
				for name, text := range c.home {
					files[filepath.Join(home, name)] = strings.Replace(text, "HOME", filepath.ToSlash(home), 1)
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
				noSecretIn(t, c.argv, res.text())
				if c.asks && strings.HasPrefix(form.url, "https://") && !strings.Contains(res.text(), "invalid port") && !strings.Contains(res.text(), "url-form requires host/owner/repo") && !strings.Contains(res.text(), "cannot check "+plain+" for a newer commit: ") {
					t.Errorf("%q does not ask the remote, so it proves nothing:\n%s", c.argv, res.text())
				}
				if form.reaches && c.reaches && !strings.Contains(res.text(), "127.0.0.1:1") {
					t.Errorf("%q does not show where git connected, so it proves nothing:\n%s", c.argv, res.text())
				}
			})
		})
	}
}

var awkwardPasswords = map[string]string{
	"single quote": "'2", "double quote": `"2`, "backtick": "`2", "space": " ", "parenthesis": "(", "at sign": "@", "colon": ":",
	"slash": "/", "percent": "%2", "not ASCII": "\u5bc6", "backslash": `\`, "hash": "#", "question mark": "?", "comma": ",", "equals": "=",
	"both quotes": `'"`, "angle brackets": "<&>",
}

func randomPrintable() string {
	var b strings.Builder
	for range 6 {
		if rand.Intn(6) == 0 {
			b.WriteRune([]rune("\u5bc6\u78bc\u00e9\U0001f600")[rand.Intn(4)])
			continue
		}
		b.WriteByte(byte(' ' + rand.Intn(0x7f-' ')))
	}
	return b.String()
}

func noSecretIn(t *testing.T, argv []string, text string) {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if lower := strings.ToLower(line); strings.Contains(lower, strings.ToLower(urlSecret)) || strings.Contains(lower, strings.ToLower(urlSecretTail)) {
			t.Errorf("%q prints the secret: %s", argv, line)
		}
	}
}

func TestNoArgumentPrintsAPasswordWithoutAScheme(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		path := strings.Fields(cmd.CommandPath())[1:]
		calls = append(calls, append(slices.Clone(path), "URL"), append(slices.Clone(path), "x", "URL"), append(slices.Clone(path), "--URL"))
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			calls = append(calls, append(slices.Clone(path), "--"+f.Name+"=URL"), append(slices.Clone(path), "x", "--"+f.Name+"=URL"))
			if f.Shorthand != "" {
				calls = append(calls, append(slices.Clone(path), "-"+f.Shorthand+"URL"))
			}
		})
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(buildRootCmd())
	random := randomPrintable()
	for name, between := range map[string]string{
		"single quote and space": "'2 ", "double quote and line break": "\"2\n", "backtick, comma, hash and slash": "`,2#/", "equals": "=",
		fmt.Sprintf("random %q", random): random,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := "bob:" + urlSecret + between + urlSecretTail + "@127.0.0.1/foo/bar"
			root := t.TempDir()
			eachConcurrently(len(calls), func(i int) {
				dir, home := filepath.Join(root, strconv.Itoa(i), "p"), filepath.Join(root, strconv.Itoa(i), "h")
				for path, text := range map[string]string{
					filepath.Join(home, ".keep"):  "",
					filepath.Join(dir, "apm.yml"): "name: p\nversion: 1.0.0\ntargets: [claude]\nmarketplace:\n  owner: {name: o}\n  packages:\n    - name: a\n      description: d\n      source: ./x\n",
				} {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Error(err)
						return
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Error(err)
						return
					}
				}
				argv := slices.Clone(calls[i])
				for j := range argv {
					argv[j] = strings.Replace(argv[j], "URL", url, 1)
				}
				res, err := runTestExe(exe, dir, isolatedEnv(home, childProcessEnv+"="+childAsShipped, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1"), argv...)
				if err != nil {
					t.Error(err)
					return
				}
				noSecretIn(t, argv, res.text())
			})
		})
	}
}

func TestTextThatIsNoSourceStaysAsItIs(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	words := []string{"see", "https://127.0.0.1:1/docs", "https://127.0.0.1:1/acme/tools.git", "https://127.0.0.1:1/a?tab=2", "https://127.0.0.1:1/a?a=b&c=d", "https://127.0.0.1:1/a#faq", "me@example.com", "Contact:", "@scope/pkg", "npm:@scope/pkg", "3:4", "a/b", "x:", "it's", `"quoted"`, "@h/x", "bob:", "10:30", "\u5bc6\u78bc"}
	texts := []string{
		"See https://127.0.0.1:1/docs for details. Contact me@example.com.",
		"x:" + strings.Repeat("a/b ", 2500) + "@h/x",
		"Use: npm i @scope/pkg",
		"Docs: https://127.0.0.1:1/a?tab=2",
		"https://127.0.0.1:1/a?a=b&c=d or https://127.0.0.1:1/a#faq",
	}
	for range 3 {
		var text []string
		for range 2 + rand.Intn(8) {
			text = append(text, words[rand.Intn(len(words))])
		}
		texts = append(texts, strings.Join(text, " "))
	}
	outputs := func(dir, home, text string) []string {
		plugins, err := json.Marshal(map[string]any{"name": "local", "description": text, "owner": map[string]string{"name": text}, "plugins": []map[string]string{{"name": "q", "source": "./q", "description": text}}})
		if err != nil {
			t.Fatal(err)
		}
		for path, content := range map[string]string{
			filepath.Join(home, "m", ".claude-plugin", "marketplace.json"): string(plugins),
			filepath.Join(home, ".apm", "marketplaces.json"):               `{"marketplaces": [{"name": "local", "url": "` + filepath.ToSlash(home) + `/m"}]}`,
			filepath.Join(dir, "apm.yml"):                                  "name: p\nversion: 1.0.0\ndescription: " + inYAML(text) + "\ntargets: [claude]\ndependencies:\n  apm:\n    - git: https://127.0.0.1:1/acme/tools.git\n",
			filepath.Join(dir, "apm.lock.yaml"):                            "lockfile_version: '1'\nx-note: " + inYAML(text) + "\ndependencies:\n- repo_url: acme/tools\n  host: 127.0.0.1\n  port: 1\n  name: " + inYAML(text) + "\n  resolved_commit: " + strings.Repeat("a", 40) + "\n  deployed_files: []\n",
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var all []string
		for _, argv := range [][]string{
			args("install", "-v"), args("install", "--frozen"), args("update", "acme/tools"), args("deps", "tree"), args("audit", "-v"), args("search", "zz@local"),
			args("marketplace", "add", filepath.ToSlash(home)+"/m", "-n", "again"), args("marketplace", "update", "local"), args("marketplace", "validate", "local"),
			args("marketplace", "browse", "local"), args("search", "q@local"), args("marketplace", "add", filepath.ToSlash(home)+"/m", "-n", "more", "-v"),
		} {
			res, err := runTestExe(exe, dir, isolatedEnv(home, childProcessEnv+"="+childAsShipped), argv...)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, fmt.Sprintf("%q: %s", argv[:2], strings.ReplaceAll(res.text(), filepath.ToSlash(home), "HOME")))
		}
		shown := strings.Join(strings.Fields(text), "")
		for _, printed := range all[len(all)-3:] {
			want := shown
			if strings.Contains(printed, "Search Results") && len([]rune(text)) > searchDescriptionMaxLen {
				want = strings.Join(strings.Fields(string([]rune(text)[:searchDescriptionMaxLen-3])), "")
			}
			if !strings.Contains(descriptionOf(printed), want) {
				t.Errorf("the description %.300q is not printed whole:\n%.2000s", text, printed)
			}
		}
		return all[:len(all)-3]
	}
	plain := outputs(filepath.Join(t.TempDir(), "p"), filepath.Join(t.TempDir(), "h"), "plain")
	if !strings.Contains(plain[0], "https://127.0.0.1:1/acme/tools.git") {
		t.Errorf("install does not name the URL it clones: %s", plain[0])
	}
	eachConcurrently(len(texts), func(i int) {
		root := t.TempDir()
		for n, got := range outputs(filepath.Join(root, "p"), filepath.Join(root, "h"), texts[i]) {
			if anyDuration.ReplaceAllString(got, "") != anyDuration.ReplaceAllString(plain[n], "") {
				t.Errorf("with the text %.300q:\n%.2000s\nwant:\n%s", texts[i], got, plain[n])
			}
		}
	})
}

func descriptionOf(printed string) string {
	var cells []string
	for _, line := range strings.Split(printed, "\n") {
		if cols := strings.Split(line, "\u2502"); len(cols) > 3 {
			cells = append(cells, cols[2])
		} else if _, text, ok := strings.Cut(line, "- description:"); ok {
			cells = append(cells, text)
		}
	}
	return strings.Join(strings.Fields(strings.Join(cells, "")), "")
}

func TestMarketplaceMigrate_DiffHoldsTheDescriptionAndNoPassword(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, home := t.TempDir(), t.TempDir()
	secret := func(before, after string) string { return before + "bob:" + urlSecret + "@127.0.0.1/foo/bar" + after }
	kept := []string{
		"  description: \"Docs: https://ex.com/a?tab=2#faq\"",
		"  - {name: a, description: 'It''s at https://ex.com/a?a=b&c=d', source: ./a}",
		"  - name: b", "    description: >-", "      More at", "      https://ex.com/b?tab=2",
	}
	for name, text := range map[string]string{
		"apm.yml": "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  - git: " + secret("https://", "?token="+urlSecretTail) + " # was " + secret("https://", "") +
			"\n  - \"" + secret("", "") + "\"\n  - 'bob:it''s " + urlSecret + "@127.0.0.1/foo/bar'\n",
		"marketplace.yml": "name: m\nowner: {name: o, url: \"" + secret("https://", "") + "\"}\n" + strings.ReplaceAll("  description: \"Docs: https://ex.com/a?tab=2#faq\"", "  description", "description") +
			"\npackages:\n" + strings.Join(kept[1:], "\n") + "\n    source: ./b\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	argv := args("marketplace", "migrate", "--dry-run")
	res, err := runTestExe(exe, dir, isolatedEnv(home, childProcessEnv+"="+childAsShipped), argv...)
	if err != nil {
		t.Fatal(err)
	}
	noSecretIn(t, argv, res.text())
	want := []string{"git: https://127.0.0.1/foo/bar # was https://127.0.0.1/foo/bar", "- \"127.0.0.1/foo/bar\"", "- '127.0.0.1/foo/bar'", "url: \"https://127.0.0.1/foo/bar\"}"}
	for _, line := range kept {
		want = append(want, strings.TrimSpace(line))
	}
	for _, text := range want {
		if !strings.Contains(res.text(), text) {
			t.Errorf("exit %d, the diff does not hold %s", res.code, text)
		}
	}
	if t.Failed() {
		t.Log(res.text())
	}
}

var anyDuration = regexp.MustCompile(`[0-9.]+(ms|s)\b|(after|for) [0-9]+ ms|[ \t]+(\n|$)`)

func TestLargeInputEndsAtOnce(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, home := t.TempDir(), t.TempDir()
	var plugins []map[string]string
	for i := range 1500 {
		plugins = append(plugins, map[string]string{"name": fmt.Sprintf("q%d", i), "source": "./q", "description": "See https://h/docs. Contact me@example.com, use x: @scope/pkg"})
	}
	content, err := json.Marshal(map[string]any{"name": "local", "plugins": plugins})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "m", ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "m", ".claude-plugin", "marketplace.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		argv []string
		code int
	}{
		{args("marketplace", "add", filepath.ToSlash(home)+"/m", "-n", "local"), 0},
		{args("marketplace", "browse", "local"), 0},
		{args("marketplace", "add", "x:"+strings.Repeat("a/b ", 2500)+"@h/x"), 1},
		{args("marketplace", "add", "https://u:"+strings.Repeat("a'b ", 2500)+"@h/x", "extra"), 2},
	} {
		start := time.Now()
		res, err := runTestExe(exe, dir, isolatedEnv(home, childProcessEnv+"="+childAsShipped), tc.argv...)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); res.code != tc.code || took > 30*time.Second || strings.Contains(res.text(), "goroutine") {
			t.Errorf("%.80q: exit %d after %s, want exit %d within 30s:\n%.2000s", tc.argv, res.code, took, tc.code, res.text())
		}
	}
}

func TestFrozenInstall_ErrorHoldsNoPasswordOfTheLock(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, home := t.TempDir(), t.TempDir()
	url := "bob:" + urlSecret + "'2 " + urlSecretTail + "@127.0.0.1/foo/bar"
	for name, text := range map[string]string{
		"apm.yml":       "name: p\nversion: 1.0.0\ntargets: [claude]\n",
		"apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n- repo_url: " + inYAML(url) + "\n  resolved_ref: bbbbbbb\n  resolved_commit: " + strings.Repeat("a", 40) + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	argv := args("install", "--frozen")
	res, err := runTestExe(exe, dir, isolatedEnv(home, childProcessEnv+"="+childAsShipped), argv...)
	if err != nil {
		t.Fatal(err)
	}
	noSecretIn(t, argv, res.text())
	if want := "Cannot resolve 127.0.0.1/foo/bar: incompatible immutable requirements."; res.code != 1 || !strings.Contains(res.text(), want) {
		t.Errorf("exit %d, want 1 and %q:\n%s", res.code, want, res.text())
	}
}

type catalogAtAnyURL struct{ catalog string }

func (s *catalogAtAnyURL) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := http.StatusNotFound, "{}"
	if strings.Contains(req.URL.Path, "marketplace.json") {
		status, body = http.StatusOK, s.catalog
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func TestQueryOfAMarketplaceURLIsWrittenWithTheWholeURLAlone(t *testing.T) {
	const query = "?token=" + urlSecret
	for name, tt := range map[string]struct{ url, prefix, plugin string }{
		"github":          {"https://github.com/acme/shop", "https://github.com/", "in"},
		"gitlab":          {"https://gitlab.com/acme/shop", "https://gitlab.com/", "in"},
		"git":             {"https://git.example.com/acme/shop.git", "https://git.example.com/", "in"},
		"marketplacefile": {"https://cdn.example.com/acme/marketplace.json", "https://cdn.example.com/", "demo"},
	} {
		t.Run(name, func(t *testing.T) {
			root := remotesOn(t, tt.prefix, "https://github.com/")
			demo := "/b"
			if name == "github" {
				demo = "/a"
			}
			remoteRepo(t, root+demo, "acme/demo", "right")
			shop := filepath.Join(root, "a", "acme", "shop.git")
			catalog := func(ref string) string {
				return `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":{"source":"github","repo":"acme/demo","ref":"` + ref + `"}},{"name":"in","source":"./plugins/in"}]}`
			}
			files := map[string]string{"marketplace.json": catalog("v1.0.0")}
			for rel, content := range demoPackage("in") {
				files["plugins/in/"+rel] = content
			}
			subdirGitRepo(t, shop, files)
			gitCmd(t, shop, "branch", "-M", "main")
			config := os.Getenv("GIT_CONFIG_GLOBAL")
			writeTestFile(t, config, readTestFile(t, config)+"[url \"ssh://remotes/a/acme/shop.git\"]\n\tinsteadOf = "+tt.url+query+"\n")
			server := &catalogAtAnyURL{catalog("v1.0.0")}
			before := http.DefaultTransport
			http.DefaultTransport = server
			t.Cleanup(func() { http.DefaultTransport = before })

			run := func(code int, argv ...string) string {
				t.Helper()
				out := wantRun(t, code, argv...)
				noSecretIn(t, argv, out)
				for _, dir := range []string{os.Getenv("APM_CONFIG_DIR"), "."} {
					tree, err := readTree(dir, ".")
					if err != nil {
						t.Fatal(err)
					}
					for rel, content := range tree {
						if rel == "marketplaces.json" || rel == "apm.lock.yaml" && name == "marketplacefile" {
							content = strings.ReplaceAll(content, tt.url+query, "")
						}
						if strings.Contains(rel+content, urlSecret) {
							t.Errorf("after %q, %s holds the query:\n%s", argv, rel, content)
						}
					}
				}
				return out
			}
			run(0, "marketplace", "add", tt.url+query, "--name", "shop")
			run(0, "marketplace", "list", "-v")
			writeDeclaring(t, "", "")
			run(0, "install", "demo@shop")
			if len(recordedRefs(t)) != 1 {
				t.Fatalf("recorded refs %v, want one", recordedRefs(t))
			}
			server.catalog = catalog("v2.0.0")
			writeTestFile(t, filepath.Join(shop, "marketplace.json"), server.catalog)
			gitCmd(t, shop, "commit", "-am", "v2")
			gitCmd(t, filepath.Join(root, demo, "acme", "demo.git"), "tag", "v2.0.0")
			if out := run(0, "install", "demo@shop"); !strings.Contains(out, refChanged) {
				t.Errorf("the changed ref is not found again:\n%s", out)
			}
			run(0, "install", "--frozen")
			if tt.plugin == "in" {
				run(0, "install", "in@shop")
				wantDemoText(t, "in")
			} else {
				run(1, "install", "in@shop")
			}
			run(0, "update")
			run(0, "uninstall", "demo@shop")
		})
	}
}
