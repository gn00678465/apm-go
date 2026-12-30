package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func remotesOn(t *testing.T, prefixes ...string) string {
	t.Helper()
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	setTestHome(t, t.TempDir())
	chdirTemp(t)
	root := filepath.ToSlash(t.TempDir())
	config := "[core]\n\tautocrlf = false\n[http]\n\tproxy = http://127.0.0.1:1\n"
	for i, prefix := range prefixes {
		config += "[url \"ssh://remotes/" + string(rune('a'+i)) + "/\"]\n\tinsteadOf = " + prefix + "\n"
	}
	path := filepath.Join(t.TempDir(), "gitconfig")
	writeTestFile(t, path, config)
	t.Setenv("GIT_CONFIG_GLOBAL", path)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	t.Setenv("GIT_SSH_COMMAND", `serve() { for last; do :; done; eval "$(printf %s "$last" | sed "s#'/#'`+root+`/#")"; }; serve`)
	return root
}

func remoteRepo(t *testing.T, root, repo, text string) {
	t.Helper()
	files := demoPackage(text)
	for rel, content := range demoPackage(text + " sub") {
		files["plugins/x.y/"+rel] = content
	}
	dir := filepath.Join(root, filepath.FromSlash(repo+".git"))
	subdirGitRepo(t, dir, files)
	gitCmd(t, dir, "tag", "v1.0.0")
	for rel, content := range demoPackage(text + " v2") {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
	}
	gitCmd(t, dir, "commit", "-am", "v2")
}

func registerPlugin(t *testing.T, source string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "catalog")
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":`+source+`}]}`)
	wantRun(t, 0, "marketplace", "add", dir, "--name", "shop")
}

func removeInstalled(t *testing.T) {
	t.Helper()
	for _, dir := range []string{"apm_modules", ".claude"} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginIsInstalledFromTheHostOfItsSource(t *testing.T) {
	const selfHosted, ported, plain = "https://git.example.com/", "https://git.example.com:8443/", "http://git.example.com/"
	for _, tt := range []struct {
		name, prefix, source string
		entry                string
		host                 string
		port                 int
		text                 string
		flags                []string
	}{
		{name: "url", prefix: selfHosted, source: `{"source":"url","url":"https://git.example.com/acme/demo.git"}`,
			entry: "    - git: https://git.example.com/acme/demo\n", host: "git.example.com", text: "right v2"},
		{name: "url with a port and a path", prefix: ported, source: `{"source":"url","url":"https://git.example.com:8443/acme/demo.git","path":"plugins/x.y"}`,
			entry: "    - git: https://git.example.com:8443/acme/demo\n      path: plugins/x.y\n", host: "git.example.com", port: 8443, text: "right sub"},
		{name: "http", prefix: plain, source: `{"source":"url","url":"http://git.example.com/acme/demo"}`, flags: []string{"--allow-insecure"},
			entry: "    - git: http://git.example.com/acme/demo\n      allow_insecure: true\n", host: "git.example.com", text: "right v2"},
		{name: "ssh", prefix: "ssh://git@git.example.com:2222/", source: `{"source":"url","url":"ssh://git@git.example.com:2222/acme/demo.git"}`,
			entry: "    - git: ssh://git@git.example.com:2222/acme/demo.git\n", host: "git.example.com", port: 2222, text: "right v2"},
		{name: "scp", prefix: "git@git.example.com:", source: `{"source":"url","url":"git@git.example.com:acme/demo.git"}`,
			entry: "    - git: git@git.example.com:acme/demo.git\n", host: "git.example.com", text: "right v2"},
		{name: "github type with a host", prefix: selfHosted, source: `{"source":"github","repo":"git.example.com/acme/demo","ref":"v1.0.0"}`,
			entry: "    - git: https://git.example.com/acme/demo\n      ref: v1.0.0\n", host: "git.example.com", text: "right"},
		{name: "gitlab type with a group", prefix: "https://gitlab.com/", source: `{"source":"gitlab","repo":"gitlab.com/acme/team/demo","path":"plugins/x.y"}`,
			entry: "    - git: https://gitlab.com/acme/team/demo\n      path: plugins/x.y\n", host: "gitlab.com", text: "right sub"},
		{name: "github.com", prefix: "https://github.com/", source: `{"source":"url","url":"https://github.com/acme/demo.git"}`,
			entry: "    - github.com/acme/demo\n", host: "github.com", text: "right v2"},
		{name: "git-subdir with a URL", prefix: selfHosted, source: `{"source":"git-subdir","url":"https://git.example.com/acme/demo.git","path":"plugins/x.y","ref":"v1.0.0"}`,
			entry: "    - git: https://git.example.com/acme/demo\n      path: plugins/x.y\n      ref: v1.0.0\n", host: "git.example.com", text: "right sub"},
		{name: "github.com with a path", prefix: "https://github.com/", source: `{"source":"url","url":"https://github.com/acme/demo.git","path":"plugins/x.y"}`,
			entry: "    - git: https://github.com/acme/demo\n      path: plugins/x.y\n", host: "github.com", text: "right sub"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := remotesOn(t, tt.prefix, "https://github.com/")
			repo := "acme/demo"
			if strings.Contains(tt.source, "team") {
				repo = "acme/team/demo"
			}
			remoteRepo(t, root+"/a", repo, "right")
			if tt.host != "github.com" {
				remoteRepo(t, root+"/b", repo, "wrong")
			}
			registerPlugin(t, tt.source)

			forms := map[string]string{"argument": ""}
			if tt.port != 0 {
				forms["object"] = demoObjectEntry
			}
			for form, deps := range forms {
				install := append([]string{"install"}, tt.flags...)
				writeDeclaring(t, "", deps)
				if form == "argument" {
					if tt.flags != nil {
						wantRefusalOutput(t, "HTTP dependency", "install", "demo@shop")
					}
					wantRun(t, 0, append(install, "demo@shop")...)
					if got := readTestFile(t, "apm.yml"); !strings.Contains(got, "  apm:\n"+tt.entry) {
						t.Errorf("apm.yml:\n%s\nwant the entry\n%s", got, tt.entry)
					}
				} else {
					wantRun(t, 0, install...)
				}
				wantDemoText(t, tt.text)
				if row := readLock(t).Dependencies[0]; row.Host != tt.host || row.Port != tt.port || row.RepoURL != repo {
					t.Errorf("%s: the lock records %s:%d %s, want %s:%d %s", form, row.Host, row.Port, row.RepoURL, tt.host, tt.port, repo)
				}
				installed := projectState(t)
				wantRun(t, 0, install...)
				removeInstalled(t)
				wantRun(t, 0, append(install, "--frozen")...)
				wantDemoText(t, tt.text)
				removeInstalled(t)
				wantRun(t, 0, install...)
				wantDemoText(t, tt.text)
				if tt.flags == nil {
					wantRun(t, 0, "update")
				}
				if got := projectState(t); got["apm.lock.yaml"] != installed["apm.lock.yaml"] || got["apm.yml"] != installed["apm.yml"] {
					t.Errorf("%s: later commands changed the project:\n%s", form, diffTrees(got, installed))
				}
				wantRun(t, 0, "uninstall", "demo@shop")
				mustNotExist(t, "apm.lock.yaml", ".claude/agents/demo.md", "apm_modules/"+repo)
				if got := readTestFile(t, "apm.yml"); strings.Contains(got, "demo") {
					t.Errorf("%s: apm.yml after uninstall:\n%s", form, got)
				}
			}
		})
	}
}

func wantRefusalOutput(t *testing.T, want string, argv ...string) {
	t.Helper()
	before := projectState(t)
	if out := wantRun(t, 1, argv...); !strings.Contains(out, want) {
		t.Errorf("apm-go %s printed\n%s\nwant %q", strings.Join(argv, " "), out, want)
	}
	if after := projectState(t); len(diffTrees(after, before)) != 0 {
		t.Errorf("apm-go %s changed the project:\n%s", strings.Join(argv, " "), diffTrees(after, before))
	}
}

func TestPluginOfAnotherHostDoesNotTakeOverADeclaredPackage(t *testing.T) {
	root := remotesOn(t, "https://git.example.com/", "https://github.com/")
	remoteRepo(t, root+"/a", "acme/demo", "right")
	remoteRepo(t, root+"/b", "acme/demo", "wrong")
	registerPlugin(t, `{"source":"url","url":"https://git.example.com/acme/demo"}`)
	writeDeclaring(t, "", "    - github.com/acme/demo\n")
	wantRun(t, 0, "install")
	wantDemoText(t, "wrong v2")

	wantRefusalOutput(t, " x demo@shop is git.example.com/acme/demo, but apm.yml declares acme/demo from github.com, and a project can have only one of them; run 'apm-go uninstall acme/demo', then run this command again. Nothing was changed", "install", "demo@shop")

	wantRun(t, 0, "uninstall", "acme/demo")
	wantRun(t, 0, "install", "demo@shop")
	wantDemoText(t, "right v2")
}

func TestPluginIsInstalledAtThePinOfItsSource(t *testing.T) {
	root := remotesOn(t, "https://github.com/", "https://git.example.com/")
	remoteRepo(t, root+"/a", "acme/demo", "right")
	remoteRepo(t, root+"/b", "acme/demo", "right")
	repo := filepath.Join(root, "a", "acme", "demo.git")
	sha := gitCmd(t, repo, "rev-parse", "v1.0.0")
	gitCmd(t, repo, "tag", "v2.0.0")

	for _, tt := range []struct{ source, argument, entry, ref, text string }{
		{`{"source":"url","url":"https://github.com/acme/demo.git","ref":"v1.0.0"}`, "demo@shop", "    - github.com/acme/demo#v1.0.0\n", "v1.0.0", "right"},
		{`{"source":"github","repo":"acme/demo","ref":"v2.0.0","sha":"` + sha + `"}`, "demo@shop", "    - github.com/acme/demo#" + sha + "\n", sha, "right"},
		{`{"source":"github","repo":"acme/demo","ref":"v1.0.0","sha":"` + sha + `"}`, "demo@shop#v2.0.0", "    - github.com/acme/demo#v2.0.0\n", "v2.0.0", "right v2"},
		{`{"source":"url","url":"https://git.example.com/acme/demo","ref":"v1.0.0"}`, "demo@shop", "    - git: https://git.example.com/acme/demo\n      ref: v1.0.0\n", "v1.0.0", "right"},
	} {
		t.Run(tt.source+" "+tt.argument, func(t *testing.T) {
			registerPlugin(t, tt.source)
			writeDeclaring(t, "", "")
			wantRun(t, 0, "install", tt.argument)
			if got := readTestFile(t, "apm.yml"); !strings.Contains(got, "  apm:\n"+tt.entry) {
				t.Errorf("apm.yml:\n%s\nwant the entry\n%s", got, tt.entry)
			}
			if row := readLock(t).Dependencies[0]; row.ResolvedRef != tt.ref {
				t.Errorf("the lock records the ref %q, want %q", row.ResolvedRef, tt.ref)
			}
			wantDemoText(t, tt.text)
			installed := projectState(t)
			wantRun(t, 0, "update")
			removeInstalled(t)
			wantRun(t, 0, "install", "--frozen")
			if got := projectState(t); len(diffTrees(got, installed)) != 0 {
				t.Errorf("update and a frozen install changed the project:\n%s", diffTrees(got, installed))
			}
			wantRun(t, 0, "uninstall", "demo@shop")
			wantRun(t, 0, "marketplace", "remove", "shop", "--yes")
		})
	}

	registerPlugin(t, `{"source":"github","repo":"acme/demo","sha":"`+sha[:12]+`"}`)
	writeDeclaring(t, "", "")
	wantRefusalOutput(t, `plugin "demo" has the source sha "`+sha[:12]+`": expected a full 40-character commit SHA`, "install", "demo@shop")
	writeDeclaring(t, "", demoObjectEntry)
	wantRefusalOutput(t, "expected a full 40-character commit SHA", "install")
}

func TestPluginInASelfHostedMarketplaceIsInstalledEveryTime(t *testing.T) {
	root := remotesOn(t, "https://git.example.com/", "https://git.example.com:8443/", "git@ssh.example.com:", "ssh://git@ssh.example.com/")
	files := map[string]string{".claude-plugin/marketplace.json": `{"name":"shop","owner":{"name":"o"},"metadata":{"pluginRoot":"./plugins"},"plugins":[{"name":"demo","source":"demo"}]}`}
	for rel, content := range demoPackage("right") {
		files["plugins/demo/"+rel] = content
	}
	for _, side := range []string{"a", "b", "c"} {
		dir := filepath.Join(root, side, "acme", "shop.git")
		subdirGitRepo(t, dir, files)
		gitCmd(t, dir, "branch", "-M", "main")
		gitCmd(t, dir, "tag", "v1.0.0")
	}
	gitCmd(t, root, "clone", "--quiet", "--bare", root+"/c/acme/shop.git", root+"/d/acme/shop.git")

	const selfHosted, ported, overSSH = "https://git.example.com/acme/shop", "https://git.example.com:8443/acme/shop", "git@ssh.example.com:acme/shop"
	for _, tt := range []struct{ source, git, ref, form string }{
		{selfHosted + ".git", selfHosted, "", "argument"},
		{selfHosted + ".git", selfHosted, "v1.0.0", "declared"},
		{ported, ported, "", "entry"},
		{overSSH + ".git", overSSH + ".git", "v1.0.0", "argument"},
		{overSSH + ".git", overSSH + ".git", "", "entry"},
	} {
		t.Run(tt.source+" "+tt.form, func(t *testing.T) {
			declared, deps, install := "", "", []string{"install", "demo@shop"}
			ref := ""
			if tt.ref != "" {
				ref = "    ref: " + tt.ref + "\n"
			}
			if tt.form == "declared" {
				declared = "marketplaces:\n  - name: shop\n    source: " + tt.source + "\n" + ref
			} else {
				add := []string{"marketplace", "add", tt.source, "--name", "shop"}
				if tt.ref != "" {
					add = append(add, "--ref", tt.ref)
				}
				wantRun(t, 0, add...)
			}
			if tt.form == "entry" {
				deps, install = demoObjectEntry, []string{"install"}
			}
			writeDeclaring(t, declared, deps)
			wantRun(t, 0, install...)
			wantDemoText(t, "right")
			if tt.form != "entry" {
				entry := "    - git: " + tt.git + "\n      path: plugins/demo\n" + strings.ReplaceAll(ref, "    ref", "      ref")
				if got := readTestFile(t, "apm.yml"); !strings.HasSuffix(got, "  apm:\n"+entry) {
					t.Errorf("apm.yml:\n%s\nwant it to end with\n%s", got, entry)
				}
			}
			installed := projectState(t)
			wantRun(t, 0, "install")
			wantRun(t, 0, "update")
			removeInstalled(t)
			wantRun(t, 0, "install", "--frozen")
			removeInstalled(t)
			wantRun(t, 0, "install")
			if got := projectState(t); len(diffTrees(got, installed)) != 0 {
				t.Errorf("later commands changed the project:\n%s", diffTrees(got, installed))
			}
			wantRun(t, 0, "uninstall", "demo@shop")
			mustNotExist(t, "apm.lock.yaml", ".claude/agents/demo.md", "apm_modules/acme/shop/plugins")
			if tt.form != "declared" {
				wantRun(t, 0, "marketplace", "remove", "shop", "--yes")
			}
		})
	}
}

func TestEntryWithAPathInTheRepositoryNameSaysHowToWriteIt(t *testing.T) {
	remotesOn(t, "https://git.example.com/")
	writeDeclaring(t, "", "    - git.example.com/acme/shop/plugins/demo\n")
	const hint = "\nif acme/shop/plugins/demo is a directory of a repository and not a repository, name both in apm.yml, for example 'git: https://git.example.com/acme/shop' with 'path: plugins/demo'"
	written := readTestFile(t, "apm.yml")
	for _, command := range []string{"install", "update"} {
		if out := wantRun(t, 1, command); !strings.Contains(out, hint) || readTestFile(t, "apm.yml") != written {
			t.Errorf("%s printed\n%s\nwant %q and the same apm.yml, now\n%s", command, out, hint, readTestFile(t, "apm.yml"))
		}
	}
	wantRun(t, 0, "uninstall", "git.example.com/acme/shop/plugins/demo")
}
