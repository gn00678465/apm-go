package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

type usageCase struct {
	argv  []string
	path  string
	line  string
	names string
	help  string
}

func usageCases() map[string]usageCase {
	root := buildUsageRoot()
	out := map[string]usageCase{
		"help/unknown-topic": {argv: args("help", "nope"), path: root.CommandPath(), line: root.UseLine(), names: "nope"},
	}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		c.InitDefaultHelpFlag()
		c.InitDefaultVersionFlag()
		words := strings.Fields(c.CommandPath())[1:]
		name := strings.Join(append(args("apm-go"), words...), "-")
		add := func(kind, names, help string, extra ...string) {
			out[name+"/"+kind] = usageCase{
				argv: append(slices.Clone(words), extra...), path: c.CommandPath(), line: c.UseLine(), names: names, help: help,
			}
		}
		add("unknown-flag", "--bogus", "", "--bogus")
		subs := slices.DeleteFunc(slices.Clone(c.Commands()), func(s *cobra.Command) bool { return s.Name() == "help" })
		switch {
		case len(subs) > 0:
			add("unknown-subcommand", "nope", "", "nope")
			if c.HasParent() {
				add("no-subcommand", "", c.UsageString())
			}
		case c.Name() != "help":
			if n := maxArgs(c); n >= 0 {
				extra := make([]string, n+1)
				for i := range extra {
					extra[i] = "x" + strconv.Itoa(i)
				}
				add("extra-argument", "", "", extra...)
			}
		}
		for _, s := range subs {
			walk(s)
		}
	}
	walk(root)
	return out
}

func maxArgs(c *cobra.Command) int {
	if strings.Contains(c.Use, "...") {
		return -1
	}
	n := len(strings.Fields(c.Use)) - 1
	if strings.Contains(c.Use, "|") {
		n = 1
	}
	return n
}

func (u usageCase) matches(r contractResult) error {
	if r.exit != 2 {
		return fmt.Errorf("結束碼 %d，用法錯誤應該是 2", r.exit)
	}
	if r.stdout != "" {
		return fmt.Errorf("stdout 應該沒有內容：%q", r.stdout)
	}
	if u.help != "" {
		if r.stderr != u.help {
			return errors.New("群組指令沒帶子指令時，stderr 應該是它的 help\n" + diffLines(u.help, r.stderr))
		}
		return nil
	}
	head := fmt.Sprintf("Usage: %s\nTry '%s --help' for help.\n\nError: ", u.line, u.path)
	message, ok := strings.CutPrefix(r.stderr, head)
	if !ok || strings.Count(message, "\n") != 1 || !strings.HasSuffix(message, "\n") || message == "\n" {
		return fmt.Errorf("stderr 應該是 %q 加一行訊息，這次是 %q", head, r.stderr)
	}
	if !strings.Contains(message, u.names) {
		return fmt.Errorf("錯誤行沒有指出 %q：%q", u.names, message)
	}
	return nil
}

func (r contractResult) got(help string) string {
	short := func(s string) string { return strings.ReplaceAll(s, help, "{help}") }
	return fmt.Sprintf("%d\t%q\t%q", r.exit, short(r.stdout), short(r.stderr))
}

func readKnownUsage(t *testing.T) map[string]*knownIssue {
	t.Helper()
	f, err := os.Open(filepath.Join(contractDir, "usage-known.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]*knownIssue{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		name, rest, _ := strings.Cut(sc.Text(), "\t")
		id, got, ok := strings.Cut(rest, "\t")
		if !ok {
			t.Fatalf("usage-known.tsv: %q", sc.Text())
		}
		out[name] = &knownIssue{id: id, got: got}
	}
	return out
}

func (u usageCase) verdict(r contractResult, known *knownIssue, got string) string {
	detail := ""
	err := u.matches(r)
	if err != nil {
		detail = fmt.Sprintf("%v\ngot: %s", err, got)
	}
	return known.verdict(err == nil, known != nil && got == known.got, detail)
}

func TestContractUsageErrors(t *testing.T) {
	t.Parallel()
	cases := usageCases()
	known := readKnownUsage(t)
	for name := range known {
		if _, ok := cases[name]; !ok {
			t.Errorf("usage-known.tsv lists %s, which the command tree does not give", name)
		}
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, err := buildUsageRoot().Find(strings.Fields(u.path)[1:])
			if err != nil {
				t.Fatal(err)
			}
			c.InitDefaultHelpFlag()
			c.InitDefaultVersionFlag()
			b := newContractBox(t)
			before := b.tree()
			r := b.pipe(contractRun{argv: u.argv})
			got := r.got(c.UsageString())
			if dir := os.Getenv("APM_CONTRACT_DUMP"); dir != "" && u.matches(r) != nil {
				if err := os.WriteFile(filepath.Join(dir, "usage-"+strings.ReplaceAll(name, "/", "+")+".tsv"), []byte(name+"\t"+got+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if v := u.verdict(r, known[name], got); v != "" {
				t.Errorf("%s (usage-known.tsv)", v)
			}
			if after := b.tree(); after != before {
				t.Errorf("a usage error changed files\n%s", diffLines(before, after))
			}
		})
	}
}

func TestContractFlagUsageErrors(t *testing.T) {
	t.Parallel()
	project := file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n")
	market := file("p/apm.yml", "name: p\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: o\n  packages: []\n")
	instruction := steps(project, file("p/.apm/instructions/a.instructions.md", "a\n"))
	executables := "name: p\nversion: 1.0.0\ntargets: [claude]\nallowExecutables: {}\n"
	declared := "dependencies:\n  mcp:\n    - name: a\n      registry: false\n      transport: stdio\n      command: node\n"
	named := file("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n"+declared)
	for _, tc := range []struct {
		argv    []string
		setup   func(*contractBox)
		message string
		env     []string
	}{
		{args("install", "--target", "nope"), project, `--target "nope": `, nil},
		{args("install", "--transport", "http"), project, "--transport, --url, --env, --header, --mcp-version, --registry, and a stdio '--' command all require --mcp", nil},
		{args("install", "--mcp", "a", "--transport", "foo"), project, `unknown MCP transport "foo"`, nil},
		{args("install", "--mcp", "a", "--transport", ""), project, "--transport cannot be empty", nil},
		{args("install", "--mcp", "a", "--url", ""), project, "--url cannot be empty", nil},
		{args("install", "--mcp", "a", "--url", "https://e.test/mcp", "--header", "X"), project, "invalid KEY=VALUE pair", nil},
		{args("install", "--mcp", "a", "--registry", ""), project, "--registry cannot be empty", nil},
		{args("install", "--mcp", "a", "--registry", "ftp://localhost"), project, "--registry: ", nil},
		{args("install", "--mcp", "a", "--mcp-version", ""), project, "--mcp-version cannot be empty", nil},
		{args("install", "--mcp", "a", "--"), project, "'--' must be followed by a stdio command", nil},
		{args("install", "--mcp", ""), project, "--mcp requires a server name", nil},
		{args("install", "--mcp", "a", "--skill", "s"), project, "--skill cannot be combined with --mcp", nil},
		{args("install", "--mcp", "a", "--header", "k=v"), project, "--header requires --url", nil},
		{args("install", "--mcp", "a", "--env", "X", "--", "cmd"), project, "invalid KEY=VALUE pair", nil},
		{args("install", "./x", "--mcp", "a"), project, "cannot mix --mcp with positional packages", nil},
		{args("install", "--max-entries", "abc"), project, `invalid argument "abc" for "--max-entries" flag`, nil},
		{args("install", "--allow-insecure-host", "a b"), project, "Invalid value for '--allow-insecure-host'", nil},
		{args("install", "--skill", "s"), project, "--skill requires at least one positional package", nil},
		{args("install", "./x", "--skill", " "), project, "--skill: skill name must be a non-empty string", nil},
		{args("install", "--dev"), project, "--dev requires at least one positional package", nil},
		{args("install", "./x", "--frozen", "--dev"), project, "--dev is not supported with a frozen install", nil},
		{args("install", "./x", "--frozen", "--skill", "s"), project, "--skill is not supported with a frozen install", nil},
		{args("update", "--frozen", "--no-frozen"), project, "[frozen no-frozen]", nil},
		{args("update", "x", "--frozen"), project, "cannot update in frozen install mode", nil},
		{args("compile", "--target", "nope"), instruction, `--target "nope": unknown target "nope"; compile takes antigravity, claude, codex, copilot, opencode`, nil},
		{args("init", "y", "--yes", "--target", "claude,nope"), nil, `target "nope" is not supported by init`, nil},
		{args("plugin", "init", "y", "--yes", "--format"), nil, "Option '--format' requires an argument.", nil},
		{args("pack", "--format"), project, "Option '--format' requires an argument.", nil},
		{args("pack", "-m", "nope"), market, `unknown marketplace format "nope" in --marketplace;`, nil},
		{args("pack", "--marketplace-path", "bad"), market, "--marketplace-path must be FORMAT=PATH", nil},
		{args("marketplace", "add", "o/r", "--host", "bad host"), nil, `invalid host "bad host"`, nil},
		{args("marketplace", "add", "o/r", "--name", "bad name"), nil, `invalid marketplace name "bad name"`, nil},
		{args("marketplace", "add", "https://a.test/o/r", "--host", "b.test"), nil, `--host "b.test" conflicts`, nil},
		{args("marketplace", "add", "https://a.test/o/r#v1", "--ref", "v2"), nil, "cannot be combined with --ref/--branch", nil},
		{args("marketplace", "add", "o/r", "--scope", "global"), nil, `invalid scope "global": --scope takes user or project`, nil},
		{args("marketplace", "add", "o/r", "--scope", ""), nil, `invalid scope "": --scope takes user or project`, nil},
		{args("marketplace", "add", "./x", "--scope", "project", "--name", "bad name"), nil, `invalid marketplace name "bad name"`, nil},
		{args("marketplace", "add", "https://github.com/acme/mk/tree/dev", "--scope", "project", "--host", "bad host"), nil, `invalid host "bad host"`, nil},
		{args("marketplace", "package", "add", "./x", "--version", "1.0.0", "--ref", "v1"), market, "--version and --ref are mutually exclusive", nil},
		{args("marketplace", "package", "set", "x", "--version", "1.0.0", "--ref", "v1"), market, "--version and --ref are mutually exclusive", nil},
		{args("instal"), nil, `unknown command "instal" for "apm-go"; did you mean 'install'?`, nil},
		{args("marketplace", "ad"), nil, `unknown command "ad" for "apm-go marketplace"; did you mean 'add'?`, nil},
		{args("help", "marketplace", "nope"), nil, `unknown command "nope" for "apm-go marketplace"`, nil},
		{args("global", "doctor", "--json", "x"), nil, `unknown command "x" for "apm-go global doctor"`, nil},
		{args("install", "--mcp", "a", "--registry", "http://127.0.0.1:1"), named, "MCP server 'a' already exists in ", nil},
		{args("install", "--mcp", "a"), named, "MCP server 'a' already exists in ", args("MCP_REGISTRY_URL=http://127.0.0.1:1", "MCP_REGISTRY_ALLOW_HTTP=1")},
		{args("install", "--mcp", "a", "--", "cmd"), file("p/apm.yml", executables+declared), "MCP server 'a' already exists in ", nil},
		{args("install", "--mcp", "a", "--registry", "http://127.0.0.1:1", "--header", "X"), named, "--header requires --url", nil},
		{args("install", "--mcp", "-a"), project, "--mcp name cannot start with '-'", nil},
		{args("install", "--mcp", "a", "--url", "https://e.test/mcp", "--", "cmd"), project, "cannot specify both --url and a stdio command", nil},
		{args("install", "--mcp", "a", "--transport", "stdio", "--url", "https://e.test/mcp"), project, "stdio transport doesn't accept --url", nil},
		{args("install", "--mcp", "a", "--transport", "stdio"), project, "stdio transport requires a stdio command", nil},
		{args("install", "--mcp", "a", "--transport", "http", "--", "cmd"), project, "remote transports don't accept a stdio command", nil},
		{args("install", "--mcp", "a", "--registry", "http://127.0.0.1:1", "--", "cmd"), project, "--registry only applies to registry-resolved MCP servers", nil},
		{args("install", "--mcp", "a", "--mcp-version", "1", "--", "cmd"), project, "--mcp-version only applies to registry-resolved MCP servers", nil},
		{args("install", "--mcp", "a", "--env", "K=v"), project, "--env applies to stdio MCP servers", nil},
		{args("compile", "--target", "nope"), steps(instruction, file("p/apm.yml", executables)), `--target "nope": unknown target "nope"; compile takes antigravity, claude, codex, copilot, opencode`, nil},
		{args("pack", "--claude-source-style", "nope"), project, "'nope' is not one of", nil},
		{args("pack", "--archive-format", "nope"), project, `nope`, nil},
		{args("pack", "--archive-format", "zip"), project, "--archive-format has no effect without --archive", nil},
		{args("marketplace", "add", "https://a.test/o/r", "--host", "a.test", "--name", "bad name"), nil, `invalid marketplace name "bad name"`, nil},
		{args("marketplace", "add", "./x", "--host", "bad host"), nil, `invalid host "bad host"`, nil},
		{args("marketplace", "add", "git@a.test:o/r", "--host", "b.test", "--name", "bad name"), nil, `invalid marketplace name "bad name"`, nil},
		{args("global", "install", "./x", "--target", "nope"), nil, "--target: ", nil},
		{args("global", "install", "./x", "--group", "g", "--target", "claude"), nil, "--group and --target cannot be used together", nil},
		{args("global", "install", "./x", "--group", ""), nil, "", nil},
		{args("global", "install", "./x", "--version", "1.0.0"), nil, "--version needs --registry", nil},
		{args("global", "install", "https://a.test/o/r", "--registry", "--version", ""), nil, "--version cannot be empty", nil},
		{args("global", "install", "./x", "--registry"), nil, "--registry takes https://", nil},
		{args("global", "install", "./x", "--registry", "--link"), nil, "--link and --registry cannot be used together", nil},
		{args("global", "install", "o/r", "--link"), nil, "--link takes a local directory", nil},
		{args("global", "install", " "), nil, "name a source", nil},
		{args("global", "install", "./x", "--skill", ""), nil, "--skill: skill name must be a non-empty string", nil},
		{args("global", "install", "./x", "--skill", "a", "--skill", "b", "--name", "c"), nil, "--name cannot be used when installing more than one --skill", nil},
		{args("global", "install", "./x", "--name", "a/b"), nil, "a/b", nil},
		{args("global", "enable", "x"), nil, "--target is required", nil},
		{args("global", "enable", "x", "--target", ""), nil, "--target: name at least one target", nil},
		{args("global", "enable", "x", "--group", "g", "--target", "claude"), nil, "name a skill or --group, not both", nil},
		{args("global", "disable", "--target", "claude"), nil, "name a skill or use --group", nil},
		{args("global", "gc", "--keep", "-1"), nil, "--keep must not be negative", nil},
		{args("global", "list", "--target", "nope"), nil, "--target: ", nil},
		{args("global", "rollback", "x", "--rev", "nope"), nil, "nope", nil},
		{args("global", "upgrade"), nil, "name a skill or use --all", nil},
		{args("global", "upgrade", "x", "--all"), nil, "--all takes no skill names", nil},
		{args("install", "-g", "./x", "--mcp", "a"), nil, "--mcp cannot be used with --global", nil},
		{args("install", "-g", "./x", "--group", "g"), nil, "--group cannot be used with --global", nil},
		{args("install", "-g", "./x", "--skill", "a"), nil, "--skill cannot be used with --global", nil},
		{args("install", "-g", "./x", "--dev"), nil, "--dev cannot be used with --global", nil},
		{args("install", "-g", "./x", "--target", "nope"), nil, "--target: ", nil},
		{args("install", "-g", " "), nil, "name a source", nil},
		{args("update", "-g", "--dry-run"), nil, "--dry-run cannot be used with --global", nil},
		{args("uninstall", "-g"), nil, "", nil},
		{args("audit", "--bad\nflag"), project, `--bad\nflag`, nil},
		{args("audit", "a\r\nb"), project, `a\r\nb`, nil},
		{args("pack", "--format", "a\nb"), project, `a\nb`, nil},
		{args("pack", "--format", "a\x1b[31mb"), project, `a\x1b[31mb`, nil},
		{args("deps", "a\nb"), nil, `a\nb`, nil},
		{args("help", "a\nb"), nil, `a\nb`, nil},
		{args("install", "--max-entries", "a\nb"), project, `a\nb`, nil},
		{args("install", "--target", "a\u2028b\u202ec"), project, `a\u2028b\u202ec`, nil},
		{args("deps", "lst"), nil, `unknown command "lst" for "apm-go deps"; did you mean 'list'?`, nil},
	} {
		t.Run(strings.Join(append(slices.Clone(tc.argv), tc.env...), " "), func(t *testing.T) {
			t.Parallel()
			b := newContractBox(t)
			b.write("p/.keep", "")
			if tc.setup != nil {
				tc.setup(b)
			}
			words := tc.argv
			if words[0] == "help" {
				words = words[1:]
			}
			c := buildUsageRoot()
			for _, w := range words {
				i := slices.IndexFunc(c.Commands(), func(s *cobra.Command) bool { return s.Name() == w })
				if i < 0 {
					break
				}
				c = c.Commands()[i]
			}
			c.InitDefaultHelpFlag()
			c.InitDefaultVersionFlag()
			before := b.tree()
			r := b.pipe(contractRun{argv: tc.argv, cd: "p", env: tc.env})
			if err := (usageCase{path: c.CommandPath(), line: c.UseLine(), names: tc.message}).matches(r); err != nil {
				t.Error(err)
			}
			if after := b.tree(); after != before {
				t.Errorf("a usage error changed files\n%s", diffLines(before, after))
			}
		})
	}
}

func TestUsageErrorNamesTheSameThingWithHelp(t *testing.T) {
	t.Parallel()
	reason := func(words []string) string {
		b := newContractBox(t)
		r := b.pipe(contractRun{argv: words})
		_, message, _ := strings.Cut(r.stderr, "\nError: ")
		if r.exit != 2 || message == "" {
			t.Errorf("%q: exit %d, stderr %q; want a usage error", words, r.exit, r.stderr)
		}
		return message
	}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		subs := slices.DeleteFunc(slices.Clone(c.Commands()), func(s *cobra.Command) bool { return s.Name() == "help" || s.Hidden })
		if len(subs) == 0 {
			return
		}
		words := strings.Fields(c.CommandPath())[1:]
		near := subs[0].Name()[:len(subs[0].Name())-1]
		for _, bad := range []string{"nope", near} {
			direct := reason(append(slices.Clone(words), bad))
			if help := reason(append(append(args("help"), words...), bad)); direct != help {
				t.Errorf("%s %s: %q, with help: %q", c.CommandPath(), bad, direct, help)
			}
			if hinted := strings.Contains(direct, "did you mean"); bad == near && !hinted {
				t.Errorf("%s %s has no hint: %q", c.CommandPath(), bad, direct)
			}
		}
		for _, s := range subs {
			walk(s)
		}
	}
	walk(buildUsageRoot())
}

func TestContractFrozenByCIIsNoUsageError(t *testing.T) {
	t.Parallel()
	for _, argv := range [][]string{{"install", "./x", "--dev"}, {"install", "./x", "--skill", "s"}, {"update", "x"}} {
		b := newContractBox(t)
		b.write("p/apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n")
		r := b.pipe(contractRun{argv: argv, cd: "p", env: args("CI=1")})
		if r.exit != 1 || r.stderr != "" || !strings.Contains(r.stdout, "frozen install") {
			t.Errorf("%q under CI: exit %d, stdout %q, stderr %q; want exit 1 and the reason on stdout", argv, r.exit, r.stdout, r.stderr)
		}
	}
}

func buildUsageRoot() *cobra.Command {
	root := buildRootCmd()
	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()
	return root
}
