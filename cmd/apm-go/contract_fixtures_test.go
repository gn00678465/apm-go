package main

import (
	"fmt"
	"os/exec"
	"strings"
)

var helloFiles = map[string]string{
	"apm.yml":                       "name: hello\nversion: 1.2.0\ndescription: Hello package\n",
	".apm/agents/reviewer.agent.md": "---\nname: reviewer\ndescription: Reviews code\n---\nReview the diff.\n",
	".apm/instructions/go-style.instructions.md": "---\napplyTo: \"**/*.go\"\n---\nUse gofmt.\n",
	".apm/prompts/fix.prompt.md":                 "---\ndescription: Fix a bug\n---\nFix it.\n",
	".apm/skills/greet/SKILL.md":                 "---\nname: greet\ndescription: Greets the user\n---\nSay hello.\n",
}

func files(at string, content map[string]string) func(*contractBox) {
	return func(b *contractBox) {
		for rel, c := range content {
			b.write(at+"/"+rel, c)
		}
	}
}

func file(rel, content string) func(*contractBox) {
	return func(b *contractBox) { b.write(rel, content) }
}

func steps(fns ...func(*contractBox)) func(*contractBox) {
	return func(b *contractBox) {
		for _, fn := range fns {
			fn(b)
		}
	}
}

func apmStep(argv ...string) func(*contractBox) {
	return func(b *contractBox) { b.apm(argv...) }
}

func demoProject(targets, deps string) func(*contractBox) {
	y := "name: demo\nversion: 1.0.0\n"
	if targets != "" {
		y += "targets: [" + targets + "]\n"
	}
	if deps != "" {
		y += "dependencies:\n  apm:\n    - " + deps + "\n"
	}
	return steps(files("pkgs/hello", helloFiles), file("demo/apm.yml", y),
		file("demo/.apm/instructions/tests.instructions.md", "---\napplyTo: \"**/*_test.go\"\n---\nWrite table tests.\n"))
}

func installedDemo(targets string) func(*contractBox) {
	return steps(demoProject(targets, "../pkgs/hello"), func(b *contractBox) { b.apmIn("demo", "install") })
}

var (
	demo          = demoProject("claude", "../pkgs/hello")
	demoInstalled = installedDemo("claude")
)

func editedReviewer(new string) func(*contractBox) {
	return steps(demoInstalled, func(b *contractBox) { b.edit("demo/.claude/agents/reviewer.md", "Review the diff.", new) })
}

var badInstruction = steps(demoProject("codex", ""),
	file("demo/.apm/instructions/broken.instructions.md", "---\napplyTo: **/*.go\n---\nBroken.\n"))

var orphanPackage = steps(demoInstalled, file("demo/apm_modules/acme/stray/apm.yml", "name: stray\nversion: 0.1.0\n"))

var mcpProject = file("mcp/apm.yml", "name: mcp\nversion: 1.0.0\ntargets: [claude]\n")

var mcpExisting = steps(mcpProject, func(b *contractBox) {
	b.apmIn("mcp", "install", "--mcp", "fs", "--", "npx", "-y", "server-fs")
})

func demoSkill(at string) func(*contractBox) {
	return file(at+"/packages/demo/.apm/skills/demo-skill/SKILL.md", "---\nname: demo-skill\ndescription: Demo skill\n---\nDemo.\n")
}

var localMarketplace = steps(
	file("mk/.claude-plugin/marketplace.json", `{
  "name": "mk",
  "owner": {
    "name": "me"
  },
  "plugins": [
    {
      "name": "demo",
      "source": "./packages/demo",
      "description": "Demo plugin",
      "version": "1.0.0"
    }
  ]
}
`),
	file("mk/packages/demo/apm.yml", "name: demo\nversion: 1.0.0\ndescription: Demo plugin\n"),
	file("mk/packages/demo/plugin.json", "{\n  \"name\": \"demo\",\n  \"version\": \"1.0.0\",\n  \"description\": \"Demo plugin\"\n}\n"),
	demoSkill("mk"),
)

var registeredMarketplace = steps(localMarketplace, apmStep("marketplace", "add", "./mk", "--name", "mk"))

var authorExample = steps(
	file("author/apm.yml", "name: author\nversion: 1.0.0\ndescription: Author project\nlicense: MIT\n"),
	file("author/packages/demo/apm.yml", "name: demo\nversion: 1.0.0\ndescription: Demo package\n"),
	demoSkill("author"),
	func(b *contractBox) {
		b.apmIn("author", "marketplace", "init", "--name", "authormk", "--owner", "me")
		b.apmIn("author", "marketplace", "package", "add", "./packages/demo", "--name", "demo", "--no-verify")
	},
)

var author = steps(authorExample, func(b *contractBox) {
	b.apmIn("author", "marketplace", "package", "remove", "example-package", "--yes")
})

var authorLegacy = steps(
	file("legacy/apm.yml", "name: legacy\nversion: 1.0.0\n"),
	file("legacy/marketplace.yml", "name: legacymk\ndescription: Legacy marketplace\nversion: 1.0.0\nowner:\n  name: me\npackages:\n  - name: demo\n    source: ./packages/demo\n    version: 1.0.0\n"),
	file("legacy/packages/demo/apm.yml", "name: demo\nversion: 1.0.0\n"),
)

func skillText(name string) string {
	return fmt.Sprintf("---\nname: %[1]s\ndescription: %[1]s skill\n---\n# %[1]s\n\nUse %[1]s.\n", name)
}

func globalSources(detected ...string) func(*contractBox) {
	return steps(
		file("single/SKILL.md", skillText("single")),
		file("skills/notes/SKILL.md", skillText("notes")),
		file("skills/review/SKILL.md", skillText("review")),
		func(b *contractBox) {
			for _, d := range detected {
				b.mkdir("~/" + d)
			}
		},
	)
}

const globalSingleObject = "~/.apm/global/objects/single/sha256-03ee91a48ae587fc894ce2a9a89370148a10cdb0f49c3712f52f84726ef07939"

var (
	globalClaude    = globalSources(".claude")
	globalBase      = globalSources(".claude", ".codex")
	globalSingle    = steps(globalClaude, apmStep("global", "install", "./single"))
	globalInstalled = steps(globalBase, apmStep("global", "install", "./single"),
		apmStep("global", "install", "./skills", "--skill", "notes", "--skill", "review"))
	globalChanged = steps(globalSingle, func(b *contractBox) {
		b.edit("single/SKILL.md", "Use single.", "Use single, v2.")
	})
	globalUpgraded = steps(globalChanged, apmStep("global", "upgrade", "single"))
	globalThird    = steps(globalUpgraded, func(b *contractBox) {
		b.edit("single/SKILL.md", "Use single, v2.", "Use single, v3.")
	}, apmStep("global", "upgrade", "single"))
	globalLink         = steps(globalClaude, apmStep("global", "install", "./skills/review", "--link", "--name", "revlink"))
	globalGroup        = steps(globalInstalled, apmStep("global", "group", "create", "writing", "notes"))
	globalGroupEnabled = steps(globalGroup, apmStep("global", "group", "add", "writing", "review"),
		apmStep("global", "enable", "--group", "writing", "--target", "codex"))
	globalMissing   = steps(globalInstalled, func(b *contractBox) { b.remove("~/.claude/skills/single") })
	globalModified  = steps(globalInstalled, func(b *contractBox) { b.edit(globalSingleObject+"/SKILL.md", "Use single.", "Use mine.") })
	globalNoObject  = steps(globalInstalled, func(b *contractBox) { b.remove(globalSingleObject) })
	globalUnmanaged = steps(globalInstalled, file("~/.claude/skills/handmade/SKILL.md", "---\nname: handmade\ndescription: x\n---\n"))
)

var pluginProject = apmStep("plugin", "init", "plug", "--yes", "--target", "claude")

var licensedPlugin = steps(pluginProject, func(b *contractBox) { b.write("plug/apm.yml", b.read("plug/apm.yml")+"license: MIT\n") })

var unlicensedPlugin = steps(pluginProject, func(b *contractBox) {
	var kept strings.Builder
	for line := range strings.Lines(b.read("plug/apm.yml")) {
		if !strings.HasPrefix(line, "license:") {
			kept.WriteString(line)
		}
	}
	b.write("plug/apm.yml", kept.String())
})

func modules(declared string, content map[string]string) func(*contractBox) {
	return steps(file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n"+declared), files("p/apm_modules", content))
}

func manifestOf(name string) string { return "name: " + name + "\nversion: 1.0.0\n" }

var missingSecond = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./ok\n    - ./pkg\n"),
	file("p/ok/apm.yml", manifestOf("ok")),
)

var missingSecondLock = steps(missingSecond, file("p/apm.lock.yaml",
	"lockfile_version: '1'\ndependencies:\n  - repo_url: _local/ok\n    source: local\n    local_path: ./ok\n  - repo_url: _local/pkg\n    source: local\n    local_path: ./pkg\n"))

var movedBranch = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - acme/remote#main\n"),
	file("p/acme/remote/apm.yml", manifestOf("remote")),
	file("p/acme/remote/.apm/agents/a.agent.md", "---\nname: a\ndescription: d\n---\none\n"),
	fixedGit("init", "-q", "-b", "main"),
	fixedGit("add", "."),
	fixedGit("commit", "-q", "-m", "one"),
	func(b *contractBox) { b.apmIn("p", "install") },
	file("p/acme/remote/.apm/agents/a.agent.md", "---\nname: a\ndescription: d\n---\ntwo\n"),
	fixedGit("commit", "-q", "-a", "-m", "two"),
)

func fixedGit(argv ...string) func(*contractBox) {
	return func(b *contractBox) {
		b.t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "core.autocrlf=false"}, argv...)...)
		cmd.Dir = b.path("p/acme/remote")
		cmd.Env = b.env(contractRun{env: []string{
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
		}})
		if out, err := cmd.CombinedOutput(); err != nil {
			b.t.Fatalf("git %v: %v\n%s", argv, err, out)
		}
	}
}

var goneMarketplace = steps(registeredMarketplace, func(b *contractBox) { b.remove("mk") })

var brokenGlobalState = file("~/.apm/global/state.json", "{bad")

var brokenBundle = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n"),
	file("b/plugin.json", "{\"name\": \"b\", \"version\": \"1.0.0\"}\n"),
	file("b/skills/a/SKILL.md", "---\nname: a\ndescription: a\n---\nA.\n"),
	file("b/apm.lock.yaml", "lockfile_version: '1'\npack:\n  format: plugin\n  target: all\n  bundle_files:\n    skills/a/SKILL.md: "+strings.Repeat("0", 64)+"\n    skills/gone/SKILL.md: "+strings.Repeat("1", 64)+"\ndependencies: []\n"),
)

var bundleBesideUserFiles = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n"),
	file("p/.claude/agents/rev.md", "MINE.\n"),
	file("p/.claude/skills/a/SKILL.md", "MINE.\n"),
	file("b/plugin.json", "{\"name\": \"b\", \"version\": \"1.0.0\"}\n"),
	file("b/agents/rev.agent.md", "REV.\n"),
	file("b/commands/do.md", "DO.\n"),
	file("b/skills/a/SKILL.md", "---\nname: a\ndescription: a\n---\nA.\n"),
)

var bundleBesideUserMCP = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n"),
	file("p/.mcp.json", "{\"mcpServers\": {\"db\": {\"type\": \"stdio\", \"command\": \"mine\", \"args\": [\"-m\"]}}}\n"),
	file("b/plugin.json", "{\"name\": \"b\", \"version\": \"1.0.0\"}\n"),
	file("b/commands/do.md", "DO.\n"),
	file("b/.mcp.json", "{\"mcpServers\": {\"db\": {\"type\": \"stdio\", \"command\": \"theirs\"}}}\n"),
)

var bundledProject = steps(
	file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n"),
	file("b/plugin.json", "{\"name\": \"b\", \"version\": \"1.0.0\"}\n"),
	file("b/agents/rev.agent.md", "REV.\n"),
	file("b/skills/a/SKILL.md", "---\nname: a\ndescription: a\n---\nA.\n"),
	func(b *contractBox) { b.apmIn("p", "install", "../b") },
	file("p/.apm/instructions/own.instructions.md", "OWN.\n"),
	func(b *contractBox) { b.apmIn("p", "install") },
)

func selfUpdateBinary(b *contractBox) { b.write("~/bin/apm-go", "apm-go 0.1.0\n") }

func ruleProject(targets string) func(*contractBox) {
	return steps(file("p/apm.yml", "name: p\nversion: 1.0.0\n"+targets), file("p/.apm/instructions/a.instructions.md", "Rule.\n"))
}

func declaring(marketplaces, deps string) func(*contractBox) {
	return file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\nmarketplaces:\n"+marketplaces+"dependencies:\n  apm:\n"+deps)
}

const (
	declaredAtHome = "  - name: shop\n    source: ~/mk\n"
	oneFromShop    = "    - name: one\n      marketplace: shop\n"
)

var bareProject = file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm: []\n")

var homeMarketplace = steps(
	file("~/mk/marketplace.json", "{\"name\": \"mk\", \"owner\": {\"name\": \"me\"}, \"plugins\": [{\"name\": \"one\", \"source\": \"./one\"}]}\n"),
	file("~/mk/one/apm.yml", manifestOf("one")),
	file("~/mk/one/.apm/agents/a.agent.md", "---\nname: a\ndescription: d\n---\nhome\n"),
)

var declaredSourceChanged = steps(
	homeMarketplace,
	file("p/apm.lock.yaml", `lockfile_version: '1'
dependencies:
- repo_url: github/awesome-copilot
  host: github.com
  resolved_commit: `+strings.Repeat("a", 40)+`
  resolved_ref: main
  virtual_path: one
  is_virtual: true
  depth: 1
  discovered_via: shop
  marketplace_plugin_name: one
  source_url: https://github.com/github/awesome-copilot
`),
	declaring(declaredAtHome, oneFromShop),
)
