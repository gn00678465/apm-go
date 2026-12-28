package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

const emptyDepsHead = "name: p\nversion: 1.0.0\ntargets: [claude]\n"

var elapsedTime = regexp.MustCompile(`\d+(\.\d+)?m?s\b`)

func emptyDepsProject(t *testing.T, sections string) *dryRunProject {
	t.Helper()
	return newDryRunProject(t, map[string]string{
		"apm.yml":                               emptyDepsHead + sections,
		"lib/apm.yml":                           "name: lib\nversion: 1.0.0\n",
		"lib/.apm/agents/ag.agent.md":           "---\nname: ag\ndescription: d\n---\nagent\n",
		".apm/agents/own.agent.md":              "---\nname: own\ndescription: d\n---\nown\n",
		".apm/instructions/own.instructions.md": "own rule\n",
	})
}

func TestEmptyDependencyKeys_CountAsNoDependencies(t *testing.T) {
	t.Parallel()
	commands := [][]string{
		{"install"}, {"install", "--frozen"}, {"update", "--dry-run"}, {"update"}, {"compile"},
		{"deps", "list"}, {"deps", "tree"}, {"audit"}, {"uninstall", "./lib"}, {"pack", "--dry-run"},
	}
	for name, tc := range map[string]struct{ section, same string }{
		"dependencies":             {"dependencies:\n", ""},
		"dependencies null":        {"dependencies: null\n", ""},
		"dependencies.apm":         {"dependencies:\n  apm:\n", "dependencies:\n  apm: []\n"},
		"dependencies.mcp":         {"dependencies:\n  apm: []\n  mcp: ~\n", "dependencies:\n  apm: []\n  mcp: []\n"},
		"devDependencies":          {"devDependencies:\n", ""},
		"devDependencies.apm":      {"devDependencies:\n  apm:\n", "devDependencies:\n  apm: []\n"},
		"devDependencies.mcp":      {"devDependencies:\n  mcp:\n", "devDependencies:\n  mcp: []\n"},
		"both lists of a section":  {"dependencies:\n  apm:\n  mcp:\n", "dependencies:\n  apm: []\n  mcp: []\n"},
		"both sections":            {"dependencies:\ndevDependencies:\n", ""},
		"a list beside a full one": {"dependencies:\n  apm: [./lib]\n  mcp:\n", "dependencies:\n  apm: [./lib]\n  mcp: []\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			empty, same := emptyDepsProject(t, tc.section), emptyDepsProject(t, tc.same)
			for _, args := range commands {
				got, want := empty.run(args...), same.run(args...)
				if got.code != want.code {
					t.Errorf("%s: exit = %d, want %d\n%s", strings.Join(args, " "), got.code, want.code, got.text())
				}
				clean := func(p *dryRunProject, r childResult) string {
					return elapsedTime.ReplaceAllString(strings.NewReplacer(p.dir, "<dir>", strings.ReplaceAll(p.dir, "\\", "/"), "<dir>").Replace(r.text()), "<t>")
				}
				if g, w := clean(empty, got), clean(same, want); g != w {
					t.Errorf("%s printed\n%s\nwant\n%s", strings.Join(args, " "), g, w)
				}
			}
			if got, want := empty.file("apm.lock.yaml"), same.file("apm.lock.yaml"); got != want {
				t.Errorf("apm.lock.yaml =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestEmptyDependencyKeys_OfADependencyCountAsNoDependencies(t *testing.T) {
	t.Parallel()
	for _, section := range []string{"dependencies:\n", "dependencies:\n  apm:\n  mcp:\n", "devDependencies:\n", "devDependencies:\n  apm:\n"} {
		p := emptyDepsProject(t, "dependencies:\n  apm:\n    - ./lib\n")
		p.write(map[string]string{"lib/apm.yml": "name: lib\nversion: 1.0.0\n" + section})
		for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"deps", "list"}, {"compile"}, {"uninstall", "./lib"}} {
			if res := p.run(args...); res.code != 0 {
				t.Errorf("%q: %s: exit = %d\n%s", section, strings.Join(args, " "), res.code, res.text())
			}
		}
	}
}

func TestEmptyDependencyKeys_AreFilledInPlace(t *testing.T) {
	t.Parallel()
	pkg, dev := []string{"install", "./lib"}, []string{"install", "./lib", "--dev"}
	mcp := []string{"install", "--mcp", "srv", "--url", "https://example.com/mcp"}
	mcpDev := append(append([]string{}, mcp...), "--dev")
	server := func(indent string) string {
		return strings.ReplaceAll("- name: srv\n  registry: false\n  transport: http\n  url: https://example.com/mcp\n", "\n", "\n"+indent)
	}
	entry := func(indent string) string { return strings.TrimRight(indent+server(indent), " ") }
	const tail = "\n# the scripts\nscripts:   {}  # none\n\n# the end\n"
	for name, tc := range map[string]struct {
		args          []string
		before, after string
	}{
		"package into dependencies":                 {pkg, "dependencies: # none yet\n", "dependencies: # none yet\n  apm:\n    - ./lib\n"},
		"package into a null":                       {pkg, "dependencies: null # none yet\n", "dependencies: # none yet\n  apm:\n    - ./lib\n"},
		"package into dependencies.apm":             {pkg, "dependencies:\n  # packages\n  apm: # none\n  # servers\n  mcp:\n", "dependencies:\n  # packages\n  apm: # none\n    - ./lib\n  # servers\n  mcp:\n"},
		"package into devDependencies":              {dev, "devDependencies:\n", "devDependencies:\n  apm:\n    - ./lib\n"},
		"package into devDependencies.apm":          {dev, "dependencies:\ndevDependencies:\n  apm:\n", "dependencies:\ndevDependencies:\n  apm:\n    - ./lib\n"},
		"server into dependencies":                  {mcp, "dependencies: # none yet\n", "dependencies: # none yet\n  mcp:\n" + entry("  ")},
		"server into a null":                        {mcp, "dependencies: ~ # none yet\n", "dependencies: # none yet\n  mcp:\n" + entry("  ")},
		"server into dependencies.mcp":              {mcp, "dependencies:\n  apm:\n  # servers\n  mcp: # none\n", "dependencies:\n  apm:\n  # servers\n  mcp: # none\n" + entry("  ")},
		"server into devDependencies":               {mcpDev, "devDependencies:\n", "devDependencies:\n  mcp:\n" + entry("  ")},
		"server into devDependencies.mcp":           {mcpDev, "devDependencies:\n  mcp:\n", "devDependencies:\n  mcp:\n" + entry("  ")},
		"server into an inline section":             {mcp, "dependencies: {}\n", "dependencies: {mcp: [{name: srv, registry: false, transport: http, url: 'https://example.com/mcp'}]}\n"},
		"server into an inline section with a list": {mcp, "dependencies: {apm: [], mcp: []}\n", "dependencies: {apm: [], mcp: [{name: srv, registry: false, transport: http, url: 'https://example.com/mcp'}]}\n"},
	} {
		for _, crlf := range []bool{false, true} {
			t.Run(name+map[bool]string{true: "/CRLF"}[crlf], func(t *testing.T) {
				t.Parallel()
				before, after := emptyDepsHead+tc.before+tail, emptyDepsHead+tc.after+tail
				if crlf {
					before, after = strings.ReplaceAll(before, "\n", "\r\n"), strings.ReplaceAll(after, "\n", "\r\n")
				}
				p := emptyDepsProject(t, "")
				p.write(map[string]string{"apm.yml": before})
				if res := p.run(tc.args...); res.code != 0 {
					t.Fatalf("exit = %d\n%s", res.code, res.text())
				}
				if got := p.file("apm.yml"); got != after {
					t.Errorf("apm.yml =\n%q\nwant\n%q", got, after)
				}
			})
		}
	}
}

func TestEmptyDependencyKeys_UninstallLeavesThemAsTheyAre(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ arg, before, after string }{
		"a dev package": {"./lib", "dependencies: # none\ndevDependencies:\n  apm:\n    - ./lib\n  mcp:\n", "dependencies: # none\ndevDependencies:\n  mcp:\n"},
		"a package":     {"./lib", "dependencies:\n  apm:\n    - ./lib\n  mcp: # none\ndevDependencies:\n", "dependencies:\n  apm: []\n  mcp: # none\ndevDependencies:\n"},
		"an MCP server": {"srv", "dependencies:\n  apm: # none\n  mcp:\n    - name: srv\n      registry: false\n      transport: http\n      url: https://example.com/mcp\ndevDependencies:\n", "dependencies:\n  apm: # none\n  mcp: []\ndevDependencies:\n"},
	} {
		p := emptyDepsProject(t, tc.before)
		p.install()
		if res := p.run("uninstall", tc.arg); res.code != 0 {
			t.Errorf("%s: exit = %d\n%s", name, res.code, res.text())
		}
		if got, want := p.file("apm.yml"), emptyDepsHead+tc.after; got != want {
			t.Errorf("%s: apm.yml =\n%s\nwant\n%s", name, got, want)
		}
	}
}

func TestEmptyDependencyKeys_InBracesAreFilledInPlace(t *testing.T) {
	t.Parallel()
	mcp := []string{"install", "--mcp", "srv", "--url", "https://example.com/mcp"}
	const server = "[{name: srv, registry: false, transport: http, url: 'https://example.com/mcp'}]"
	for _, tc := range []struct {
		args               []string
		section, key, item string
	}{
		{[]string{"install", "./lib"}, "dependencies", "apm", "[./lib]"},
		{[]string{"install", "./lib", "--dev"}, "devDependencies", "apm", "[./lib]"},
		{mcp, "dependencies", "mcp", server},
		{append(append([]string{}, mcp...), "--dev"), "devDependencies", "mcp", server},
	} {
		tagged := func(prefix, note string) string { return prefix + "[" + strings.TrimSuffix(tc.item[1:], "]") + note }
		for empty, filled := range map[string]string{
			"~": tc.item, "null": tc.item, "Null": tc.item, "": tc.item, "[ ]": tc.item, "!!null ~": tc.item,
			"!!seq []":                     tagged("!!seq ", "]"),
			"[ # why [x]\n  ]":             tagged("", " # why [x]\n  ]"),
			"!!seq [ # why\n  ]":           tagged("!!seq ", " # why\n  ]"),
			"!!seq # why [x]\n    [ ]":     tagged("!!seq # why [x]\n    ", "]"),
			"!!null # why [x]\n    ~":      tagged("# why [x]\n    ", "]"),
			"!<tag:yaml.org,2002:seq> [ ]": tagged("!<tag:yaml.org,2002:seq> ", "]"),
		} {
			for _, tag := range []string{"", "!!map "} {
				t.Run(strings.Join(tc.args[:2], " ")+"/"+tc.section+"/"+tag+empty, func(t *testing.T) {
					t.Parallel()
					other := map[string]string{"apm": "mcp", "mcp": "apm"}[tc.key]
					layout := func(value string) string {
						return emptyDepsHead + tc.section + ": " + tag + "{\n  # packages\n  " + tc.key + ":" + strings.TrimRight(" "+value, " ") + ", # keep this\n\n     " + other + ": null\n  } # hi\n\n# the end\nscripts:   {}\n"
					}
					p := emptyDepsProject(t, "")
					p.write(map[string]string{"apm.yml": layout(empty)})
					if res := p.run(tc.args...); res.code != 0 {
						t.Fatalf("exit = %d\n%s", res.code, res.text())
					}
					if got, want := p.file("apm.yml"), layout(filled); got != want {
						t.Errorf("apm.yml =\n%s\nwant\n%s", got, want)
					}
				})
			}
		}
	}
}

func TestUninstall_RemovesTheWholeEntryAndNothingElse(t *testing.T) {
	t.Parallel()
	stdio := func(name string) string {
		return "    - name: " + name + "\n      registry: false\n      transport: stdio\n      command: " + name + "\n"
	}
	inline := func(name string) string {
		return "{name: " + name + ", registry: false, transport: stdio, command: " + name + "}"
	}
	for name, tc := range map[string]struct{ arg, before, after string }{
		"a comment between the fields of the last server": {"a",
			"dependencies:\n  mcp:\n" + stdio("b") + stdio("a") + "    # args for a\n      args: [only-a]\n",
			"dependencies:\n  mcp:\n" + stdio("b")},
		"a deep comment after a blank line": {"a",
			"dependencies:\n  mcp:\n" + stdio("a") + "\n      # list note\n\n" + stdio("c"),
			"dependencies:\n  mcp:\n\n      # list note\n\n" + stdio("c")},
		"a comma on the next line": {"a",
			"dependencies:\n  mcp: [\n    " + inline("b") + ", # keep b\n    " + inline("a") + " # about a\n    , " + inline("c") + "]\n",
			"dependencies:\n  mcp: [\n    " + inline("b") + ", # keep b\n    " + inline("c") + "]\n"},
		"a list with a tag": {"./lib",
			"dependencies:\n  apm: !!seq # tagged\n    # about lib\n    - ./lib\n    # about it\n    - ./other\n",
			"dependencies:\n  apm: !!seq # tagged\n    # about it\n    - ./other\n"},
		"the last development package of a list with a tag": {"./lib",
			"devDependencies: !!map\n  # packages\n  apm: !!seq\n    - ./lib\n  mcp: !!seq\n" + stdio("b"),
			"devDependencies: !!map\n  mcp: !!seq\n" + stdio("b")},
		"keys with a question mark": {"a",
			"? dependencies\n:\n  ? mcp\n  :\n    - ? name # b\n      : b\n      registry: false\n      transport: stdio\n      command: b\n" + stdio("a"),
			"? dependencies\n:\n  ? mcp\n  :\n    - ? name # b\n      : b\n      registry: false\n      transport: stdio\n      command: b\n"},
		"the last package of a section in braces": {"./lib",
			"dependencies: {\n  apm: [ ./lib ], # keep this\n  mcp: null\n  } # hi\n",
			"dependencies: {\n  apm: [], # keep this\n  mcp: null\n  } # hi\n"},
		"the last development package beside a server in braces": {"./lib",
			"devDependencies: {mcp: [" + inline("b") + "], apm: [./lib]} # hi\n",
			"devDependencies: {mcp: [" + inline("b") + "]} # hi\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := emptyDepsProject(t, tc.before)
			p.write(map[string]string{"other/apm.yml": "name: other\nversion: 1.0.0\n"})
			p.install()
			if res := p.run("uninstall", tc.arg); res.code != 0 {
				t.Fatalf("exit = %d\n%s", res.code, res.text())
			}
			if got, want := p.file("apm.yml"), emptyDepsHead+tc.after; got != want {
				t.Errorf("apm.yml =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestInstall_AnUnusualLayoutGetsTheNewEntryAlone(t *testing.T) {
	t.Parallel()
	mcp := []string{"install", "--mcp", "srv", "--url", "https://example.com/mcp"}
	const server = "- name: srv\n      registry: false\n      transport: http\n      url: https://example.com/mcp\n"
	for name, tc := range map[string]struct {
		args        []string
		before, new string
	}{
		"a package into a list with a tag":          {[]string{"install", "./lib"}, "dependencies: !!map\n  apm: !!seq # list\n    # about other\n    - !!str ./other\n", "    - ./lib\n"},
		"a server into a list with a tag":           {mcp, "dependencies: !!map # section\n  mcp: !!seq # list\n    - !!map # b\n      name: b\n      registry: false\n      transport: stdio\n      command: b\n      args: !!seq\n        - x\n", "    " + server},
		"a server into a list with a question mark": {mcp, "dependencies:\n  ? mcp # list\n  :\n    - ? name\n      : b\n      registry: false\n      transport: stdio\n      command: b\n", "    " + server},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := emptyDepsProject(t, tc.before+"...\n# after\n")
			p.write(map[string]string{"other/apm.yml": "name: other\nversion: 1.0.0\n"})
			if res := p.run(tc.args...); res.code != 0 {
				t.Fatalf("exit = %d\n%s", res.code, res.text())
			}
			got, want := p.file("apm.yml"), emptyDepsHead+tc.before+tc.new+"...\n# after\n"
			gotNode, err := yamlcore.SafeLoad([]byte(got))
			if err != nil {
				t.Fatalf("%v\n%s", err, got)
			}
			wantNode, err := yamlcore.SafeLoad([]byte(want))
			if err != nil {
				t.Fatal(err)
			}
			if !yamlcore.SameValue(gotNode, wantNode) || !strings.HasSuffix(got, "...\n# after\n") || tc.args[1] == "./lib" && got != want {
				t.Errorf("apm.yml =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestDumpManifest_RefusesTextThatReadsBackAsAnotherManifest(t *testing.T) {
	node := &yamllib.Node{Kind: yamllib.MappingNode, Tag: "!!map", Content: []*yamllib.Node{
		{Kind: yamllib.ScalarNode, Tag: "!!str", Value: "name"},
		{Kind: yamllib.ScalarNode, Tag: "!!str", Value: "p", HeadComment: "# note\nversion: 1.0.0"},
	}}
	if out, err := dumpManifest(node); err == nil || out != nil {
		t.Errorf("err = %v, got\n%s", err, out)
	}
}

func TestDependencyBlocks_AWrongTypeNamesItsField(t *testing.T) {
	t.Parallel()
	for section, want := range map[string]string{
		"dependencies: []\n":              "dependencies must be a mapping",
		"dependencies: text\n":            "dependencies must be a mapping",
		"dependencies: ''\n":              "dependencies must be a mapping",
		"dependencies:\n  apm: text\n":    "dependencies.apm must be a list",
		"dependencies:\n  mcp: {}\n":      "dependencies.mcp must be a list",
		"devDependencies: []\n":           "devDependencies must be a mapping",
		"devDependencies:\n  apm: {}\n":   "devDependencies.apm must be a list",
		"devDependencies:\n  mcp: text\n": "devDependencies.mcp must be a list",
	} {
		p := emptyDepsProject(t, section)
		res := p.run("install")
		if res.code != 1 || !strings.Contains(res.text(), " "+want) {
			t.Errorf("%q: exit = %d, want 1 and %q\n%s", section, res.code, want, res.text())
		}
	}
}

func TestInstall_ATagEndsAtAnyLineBreak(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, after string }{
		"section": {"dependencies: !!map@  apm: []\n", "dependencies: !!map@  apm:\n    - ./lib\n"},
		"list":    {"dependencies:\n  apm: !!seq@    - ./own\n", "dependencies:\n  apm: !!seq@    - ./own\n    - ./lib\n"},
	} {
		for _, lineBreak := range []string{"\n", "\r", "\u0085", "\u2028", "\u2029"} {
			t.Run(fmt.Sprintf("%s %+q", name, lineBreak), func(t *testing.T) {
				t.Parallel()
				p := emptyDepsProject(t, strings.Replace(tc.before, "@", lineBreak, 1))
				p.write(map[string]string{"own/apm.yml": "name: own\nversion: 1.0.0\n"})
				if res := p.run("install", "./lib"); res.code != 0 {
					t.Fatalf("exit = %d\n%s", res.code, res.text())
				}
				want := emptyDepsHead + strings.Replace(tc.after, "@", lineBreak, 1)
				if got := p.file("apm.yml"); got != want {
					t.Errorf("apm.yml = %q\nwant %q", got, want)
				}
			})
		}
	}
}

func TestInstall_AListWithATagChangesOnlyTheEntry(t *testing.T) {
	t.Parallel()
	const old = "{name: old, registry: false, transport: stdio, command: old}"
	server := func(indent string) string {
		return indent + "- name: srv\n" + indent + "  registry: false\n" + indent + "  transport: http\n" + indent + "  url: https://example.com/mcp\n"
	}
	inline := "{name: srv, registry: false, transport: http, url: 'https://example.com/mcp'}"
	mcp := []string{"install", "--mcp", "srv", "--url", "https://example.com/mcp"}
	pkg := []string{"install", "./lib"}
	for name, tc := range map[string]struct {
		args          []string
		before, after string
	}{
		"server into a list": {mcp,
			"!!map # section\n  # servers\n  mcp: !!seq # why\n      # about old\n      - " + old + " # old\n\n      # note\n\n  # packages\n  apm: !!seq []\n",
			"!!map # section\n  # servers\n  mcp: !!seq # why\n      # about old\n      - " + old + " # old\n" + server("      ") + "\n      # note\n\n  # packages\n  apm: !!seq []\n"},
		"server into a list in brackets": {mcp,
			"!!map # section\n  # servers\n  mcp: !!seq [" + old + "] # why\n  apm: []\n",
			"!!map # section\n  # servers\n  mcp: !!seq # why\n  - " + old + "\n" + server("  ") + "  apm: []\n"},
		"server into braces": {mcp,
			"!!map { # section\n  mcp: !!seq [ # why\n    " + old + " # old\n  ], # after\n  apm: ~}\n",
			"!!map { # section\n  mcp: !!seq [ # why\n    " + old + ", " + inline + " # old\n  ], # after\n  apm: ~}\n"},
		"server in place of another": {append(append([]string{}, mcp...), "--force"),
			"!!map # section\n  mcp: !!seq # why\n    # about srv\n    - {name: srv, registry: false, transport: stdio, command: srv}\n    # about old\n    - " + old + "\n",
			"!!map # section\n  mcp: !!seq # why\n    # about srv\n" + server("    ") + "    # about old\n    - " + old + "\n"},
		"server into a list at the indentation of its key": {append(append([]string{}, mcp[:3]...), "--", "node", "a b", "123"),
			"\n  mcp: # why\n  - name: old\n    registry: false\n    transport: stdio\n    command: \"old\" # quoted\n    args:   [ x ]\n\n  # note\n",
			"\n  mcp: # why\n  - name: old\n    registry: false\n    transport: stdio\n    command: \"old\" # quoted\n    args:   [ x ]\n  - name: srv\n    registry: false\n    transport: stdio\n    command: node\n    args:\n    - a b\n    - '123'\n\n  # note\n"},
		"server below a text that keeps its blank lines": {mcp,
			"\n  mcp:\n    - name: old\n      registry: false\n      transport: stdio\n      command: |+\n        old\n\n    # note\n",
			"\n  mcp:\n    - name: old\n      registry: false\n      transport: stdio\n      command: |+\n        old\n\n" + server("    ") + "\n    # note\n"},
		"package into a list": {pkg,
			"!!map # section\n  # packages\n  apm: !!seq # why\n    # about own\n    - ./own # own\n\n    # note\n",
			"!!map # section\n  # packages\n  apm: !!seq # why\n    # about own\n    - ./own # own\n    - ./lib\n\n    # note\n"},
		"package into braces": {pkg,
			"!!map { # section\n  apm: !!seq [ # why\n    ./own # own\n  ], # after\n  mcp: ~}\n",
			"!!map { # section\n  apm: !!seq [ # why\n    ./own, ./lib # own\n  ], # after\n  mcp: ~}\n"},
	} {
		for _, section := range []string{"dependencies", "devDependencies"} {
			for _, crlf := range []bool{false, true} {
				t.Run(section+"/"+name+map[bool]string{true: "/CRLF"}[crlf], func(t *testing.T) {
					t.Parallel()
					const tail = "\n# the scripts\nscripts:   {}  # none\n"
					before, after := emptyDepsHead+section+": "+tc.before+tail, emptyDepsHead+section+": "+tc.after+tail
					if crlf {
						before, after = strings.ReplaceAll(before, "\n", "\r\n"), strings.ReplaceAll(after, "\n", "\r\n")
					}
					args := append([]string{}, tc.args...)
					if section == "devDependencies" {
						args = append([]string{args[0], "--dev"}, args[1:]...)
					}
					p := emptyDepsProject(t, "")
					p.write(map[string]string{"apm.yml": before, "own/apm.yml": "name: own\nversion: 1.0.0\n"})
					if res := p.run(args...); res.code != 0 {
						t.Fatalf("exit = %d\n%s", res.code, res.text())
					}
					if got := p.file("apm.yml"); got != after {
						t.Errorf("apm.yml =\n%s\nwant\n%s", got, after)
					}
				})
			}
		}
	}
}
