package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const unknownPart = "\x00"

type sourceText struct{ file, text string }

func productSourceTexts(t *testing.T) []sourceText {
	t.Helper()
	root := filepath.Join("..", "..")
	var texts []sourceText
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if err == nil && d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return err
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				expr, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				text, isText := literalText(expr)
				if !isText {
					return true
				}
				texts = append(texts, sourceText{filepath.ToSlash(rel), text})
				return false
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return texts
}

func literalText(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(e.Value)
		return text, err == nil
	case *ast.ParenExpr:
		return literalText(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, leftOK := literalText(e.X)
		right, rightOK := literalText(e.Y)
		if !leftOK && !rightOK {
			return "", false
		}
		if !leftOK {
			left = unknownPart
		}
		if !rightOK {
			right = unknownPart
		}
		return left + right, true
	}
	return "", false
}

func checkFindings(t *testing.T, what string, got []string, known map[string]string) {
	t.Helper()
	slices.Sort(got)
	got = slices.Compact(got)
	for _, finding := range got {
		if known[finding] == "" {
			t.Errorf("%s: %q", what, finding)
		}
	}
	for _, finding := range slices.Sorted(maps.Keys(known)) {
		if !slices.Contains(got, finding) {
			t.Errorf("%s: %s looks fixed; remove the known marker of %q", what, known[finding], finding)
		}
	}
}

var (
	bareAPMCommandRe = regexp.MustCompile("(?:^|[^A-Za-z0-9_./-])(apm (?:approve|audit|auth|cache|compile|config|deny|deps|doctor|experimental|find|global|init|install|lifecycle|list|lock|marketplace|mcp|normalize|outdated|pack|plugin|policy|preview|prune|publish|run|runtime|search|self-update|targets|uninstall|unpack|update|validate|view)(?: [a-z]+)?)")
	oracleDocsRe     = regexp.MustCompile(`https?://(?:microsoft\.github\.io/apm|github\.com/microsoft/apm|raw\.githubusercontent\.com/microsoft/apm)[^\s"')]*`)
)

func bareAPMCommands(text string) []string {
	var found []string
	for _, m := range bareAPMCommandRe.FindAllStringSubmatch(text, -1) {
		found = append(found, m[1])
	}
	return found
}

func TestBareAPMCommands(t *testing.T) {
	for text, want := range map[string][]string{
		"run apm install to resolve":              {"apm install to"},
		"Run 'apm experimental list' to see":      {"apm experimental list"},
		"apm pack":                                {"apm pack"},
		"run 'apm-go pack'":                       nil,
		"dependencies.apm install":                nil,
		"agent-plugin and apm are accepted":       nil,
		"~/.apm/apm.yml":                          nil,
		"(apm compile), then `apm marketplace x`": {"apm compile", "apm marketplace x"},
	} {
		if got := bareAPMCommands(text); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestDocs_HintsNameTheProgramAndNoOracleURL(t *testing.T) {
	describesTheOracle := map[string]string{
		"cmd/apm-go/audit.go: apm audit":  "audit --help states the difference from the Python version (owner's decision on P24)",
		"cmd/apm-go/pack.go: apm publish": "pack --help compares its layout with the output of the Oracle's publish, a command apm-go does not have",
	}
	var commands, urls []string
	used := map[string]bool{}
	for _, s := range productSourceTexts(t) {
		for _, command := range bareAPMCommands(s.text) {
			finding := s.file + ": " + command
			allowed := ""
			for prefix := range describesTheOracle {
				if strings.HasPrefix(finding, prefix) {
					allowed = prefix
				}
			}
			if allowed != "" {
				used[allowed] = true
				continue
			}
			commands = append(commands, finding)
		}
		for _, url := range oracleDocsRe.FindAllString(s.text, -1) {
			urls = append(urls, s.file+": "+url)
		}
	}
	for allowed := range describesTheOracle {
		if !used[allowed] {
			t.Errorf("DOC-1: %q is no longer in the source; remove it from the allowed texts", allowed)
		}
	}
	checkFindings(t, "DOC-1: a hint names apm, not apm-go", commands, map[string]string{
		"cmd/apm-go/deps_tree.go: apm install to":           "P29",
		"cmd/apm-go/experimental.go: apm experimental list": "P24",
		"cmd/apm-go/pack.go: apm pack":                      "P24",
		"internal/localbundle/integrate.go: apm compile":    "P24",
	})
	checkFindings(t, "DOC-1: output sends the user to an Oracle page", urls, map[string]string{
		"cmd/apm-go/marketplace_authoring_audit.go: https://microsoft.github.io/apm/reference/cli/marketplace/#apm-marketplace-audit-name": "P25",
		"cmd/apm-go/pack.go: https://microsoft.github.io/apm/producer/publish-to-a-marketplace/#consume-from-any-assistant":                "P25",
		"internal/experimental/experimental.go: https://microsoft.github.io/apm/guides/registries/":                                        "P25",
		"internal/manifest/depref.go: https://microsoft.github.io/apm/consumer/manage-dependencies/#reference-formats":                     "P25",
		"internal/manifest/depref.go: https://microsoft.github.io/apm/guides/dependencies/":                                                "P25",
	})
}

type textCommand struct {
	file, text string
	words      []string
}

var hintStartRe = regexp.MustCompile(`apm-go `)

func commandsInText(s sourceText) []textCommand {
	var found []textCommand
	for _, at := range hintStartRe.FindAllStringIndex(s.text, -1) {
		before, rest := s.text[:at[0]], s.text[at[1]:]
		if before != "" && strings.ContainsAny(before[len(before)-1:], "-_./"+unknownPart) {
			continue
		}
		end := len(rest)
		explicit := before == "" || strings.HasSuffix(before, "  ") || strings.HasSuffix(before, "\n")
		for _, lead := range []string{"run ", "Run ", "with ", "with: ", "rerun ", "use ", "or "} {
			explicit = explicit || strings.HasSuffix(before, lead)
		}
		stop := "\n;(),"
		if before != "" && strings.ContainsRune("'`", rune(before[len(before)-1])) {
			explicit = true
			stop = before[len(before)-1:]
		}
		if i := strings.IndexAny(rest, stop); i >= 0 {
			end = i
		}
		if i := strings.Index(rest[:end], "  "); i >= 0 {
			end = i
		}
		words := strings.Fields(strings.TrimRight(rest[:end], ".:"))
		if len(words) > 0 {
			words[0] = strings.TrimSuffix(words[0], "'s")
		}
		if len(words) == 0 {
			continue
		}
		if !explicit && !regexp.MustCompile(`^[a-z][a-z-]*$`).MatchString(words[0]) {
			continue
		}
		if !explicit {
			if cmd, _, err := buildRootCmd().Find(words[:1]); err != nil || cmd.Parent() == nil {
				continue
			}
		}
		found = append(found, textCommand{s.file, "apm-go " + strings.Join(words, " "), words})
	}
	return found
}

func (h textCommand) check(root *cobra.Command) (kind, problem string) {
	cmd := root
	words := h.words
	for len(words) > 0 {
		next := (*cobra.Command)(nil)
		for _, sub := range cmd.Commands() {
			if sub.Name() == words[0] || sub.HasAlias(words[0]) {
				next = sub
			}
		}
		if next == nil {
			break
		}
		cmd, words = next, words[1:]
	}
	if cmd.HasSubCommands() && len(words) > 0 && !strings.HasPrefix(words[0], "-") {
		return cmd.CommandPath(), "no such command"
	}
	kind = cmd.CommandPath()
	for i, w := range words {
		if w == "--" {
			break
		}
		if !strings.HasPrefix(w, "-") {
			continue
		}
		name, value, hasValue := strings.Cut(strings.Trim(w, "[]"), "=")
		kind += " " + name
		if name == "--format" {
			if !hasValue && i+1 < len(words) {
				value = words[i+1]
			}
			kind += " " + value
		}
		long, isLong := strings.CutPrefix(name, "--")
		switch {
		case isLong && (long == "help" || cmd.Flags().Lookup(long) != nil || cmd.InheritedFlags().Lookup(long) != nil):
		case !isLong && len(name) == 2 && (name == "-h" || cmd.Flags().ShorthandLookup(name[1:]) != nil):
		default:
			return kind, "no flag " + name
		}
	}
	return kind, ""
}

var hintKindsNotRun = map[string]string{
	"apm-go audit":                                "printed for a package with a finding of the content scan; read-only",
	"apm-go doctor":                               "connects to github.com",
	"apm-go global":                               "help text that names the command group",
	"apm-go global disable":                       "help text with a placeholder",
	"apm-go global doctor":                        "printed after a failed projection",
	"apm-go global doctor --fix":                  "printed after a failed cleanup",
	"apm-go global enable":                        "help text with a placeholder",
	"apm-go global enable --group":                "help text with a placeholder",
	"apm-go global install --force":               "a note about a leftover of the earlier --global",
	"apm-go global install --group":               "the generic form for arguments with no spelling to paste",
	"apm-go global install --skill":               "the generic form for arguments with no spelling to paste",
	"apm-go global upgrade":                       "the generic form for an id that is not installed",
	"apm-go global upgrade --check":               "the generic form for an id that is not installed",
	"apm-go marketplace audit --strict --verbose": "printed only when a plugin of a remote source was skipped",
	"apm-go marketplace migrate --force":          "printed by doctor, which connects to github.com",
	"apm-go marketplace package set --ref":        "printed only for a HEAD ref of a remote package",
	"apm-go pack --marketplace":                   "a comment of the marketplace template",
	"apm-go uninstall":                            "printed only for a remote marketplace plugin",
}

func TestDocs_HintedCommandsExist(t *testing.T) {
	root := buildRootCmd()
	root.InitDefaultCompletionCmd()
	root.InitDefaultHelpCmd()
	prose := map[string]bool{
		"internal/globalskill/projector/driver.go: apm-go projector staging directory: no such command":                       true,
		"internal/globalskill/reconciler.go: apm-go was putting this projection in place and did not finish: no such command": true,
	}
	judged := maps.Clone(hintKindsNotRun)
	for _, r := range hintRuns() {
		for _, h := range commandsInText(sourceText{text: "'" + r.hint + "'"}) {
			kind, _ := h.check(root)
			judged[kind] = "run by TestDocs_HintedCommandsWork"
		}
	}
	seen := map[string]bool{}
	var problems []string
	for _, s := range productSourceTexts(t) {
		for _, h := range commandsInText(s) {
			kind, problem := h.check(root)
			if problem != "" {
				if finding := fmt.Sprintf("%s: %s: %s", h.file, h.text, problem); !prose[finding] {
					problems = append(problems, finding)
				}
				continue
			}
			seen[kind] = true
			if judged[kind] == "" {
				t.Errorf("DOC-2b: %s suggests %q, a kind of hint nobody has judged; run it in hintRuns or say in hintKindsNotRun why not", h.file, h.text)
			}
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(hintKindsNotRun)) {
		if !seen[kind] {
			t.Errorf("DOC-2b: nothing suggests %q any more; remove it from hintKindsNotRun", kind)
		}
	}
	checkFindings(t, "DOC-2a: a hint names a command or flag that does not exist", problems, map[string]string{
		"cmd/apm-go/init.go: apm-go run <script>: no such command": "P23",
	})
}

func TestCommandsInText(t *testing.T) {
	root := buildRootCmd()
	for text, want := range map[string]string{
		"Run 'apm-go marketplace list' to see":     "apm-go marketplace list",
		"Run a script:    apm-go run <script>":     "no such command",
		"run `apm-go install --nope x` first":      "no flag --nope",
		"use 'apm-go marketplace lisst'":           "no such command",
		"a path apm-go cannot prove it made":       "",
		"see apm-go install --frozen (reads only)": "apm-go install --frozen",
		"'apm-go pack --format agent-plugin'":      "apm-go pack --format agent-plugin",
	} {
		got := ""
		for _, h := range commandsInText(sourceText{text: text}) {
			kind, problem := h.check(root)
			got = kind
			if problem != "" {
				got = problem
			}
		}
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func findingKinds(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "internal", "globalskill", "doctor.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	ast.Inspect(file, func(n ast.Node) bool {
		if spec, ok := n.(*ast.ValueSpec); ok {
			if typ, ok := spec.Type.(*ast.Ident); ok && typ.Name == "FindingKind" {
				for _, v := range spec.Values {
					if text, ok := literalText(v); ok {
						kinds = append(kinds, text)
					}
				}
			}
		}
		return true
	})
	return kinds
}

func TestDocs_GlobalDoctorHelpNamesEveryFindingKind(t *testing.T) {
	described := map[string]string{
		"dangling-link":        `dangling links`,
		"missing-projection":   `missing (and orphan )?projections`,
		"orphan-projection":    `orphan projections`,
		"cross-tool-shadow":    `~/\.agents/skills shadows`,
		"degraded-copy":        `copy deploys`,
		"unproven-copy":        `copies apm-go cannot prove it made`,
		"discovered-unmanaged": `skills in a target's directory that apm-go does not manage`,
		"version-mismatch":     `version`,
		"missing-object":       `stored content that is missing`,
		"modified-object":      `that was modified since it was stored`,
		"unreadable-object":    `or that it cannot read`,
	}
	help := strings.Join(strings.Fields(globalDoctorCmd(defaultGlobalDeps()).Long), " ")
	kinds := findingKinds(t)
	if len(kinds) == 0 {
		t.Fatal("no FindingKind constant found in internal/globalskill/doctor.go")
	}
	var missing []string
	for _, kind := range kinds {
		pattern, ok := described[kind]
		if !ok {
			t.Errorf("DOC-3: global doctor reports %q, which this test does not know; describe it in the help and here", kind)
			continue
		}
		if !regexp.MustCompile(pattern).MatchString(help) {
			missing = append(missing, kind)
		}
	}
	for kind := range described {
		if !slices.Contains(kinds, kind) {
			t.Errorf("DOC-3: global doctor no longer reports %q; remove it from the help and from here", kind)
		}
	}
	checkFindings(t, "DOC-3: global doctor --help does not describe", missing, map[string]string{"version-mismatch": "P30"})
}

func subcommandNames(cmd *cobra.Command) []string {
	var names []string
	for _, sub := range cmd.Commands() {
		if sub.Name() != "help" && !sub.Hidden {
			names = append(names, sub.Name())
		}
	}
	slices.Sort(names)
	return names
}

func listDifference(listed, actual []string) string {
	var parts []string
	for _, name := range actual {
		if !slices.Contains(listed, name) {
			parts = append(parts, "missing "+name)
		}
	}
	for _, name := range listed {
		if !slices.Contains(actual, name) {
			parts = append(parts, "no such command "+name)
		}
	}
	return strings.Join(parts, ", ")
}

func TestDocs_GroupSummariesListTheirCommands(t *testing.T) {
	root := buildRootCmd()
	listRe := regexp.MustCompile(`\(([a-z-]+(?:/[a-z-]+)+)\)`)
	var problems []string
	groups := 0
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
		if !cmd.HasSubCommands() {
			return
		}
		groups++
		if m := listRe.FindStringSubmatch(cmd.Short); m != nil {
			if diff := listDifference(strings.Split(m[1], "/"), subcommandNames(cmd)); diff != "" {
				problems = append(problems, cmd.CommandPath()+": "+diff)
			}
		}
	}
	walk(root)
	if groups < 6 {
		t.Fatalf("the command tree has %d groups", groups)
	}
	checkFindings(t, "DOC-4: a group's one-line summary differs from its commands", problems, map[string]string{
		"apm-go marketplace: missing audit, missing build, missing check, missing init, missing migrate, missing outdated, missing package": "P39",
	})
}

func TestDocs_ProductListsTheCommandSurface(t *testing.T) {
	root := buildRootCmd()
	root.InitDefaultCompletionCmd()
	_, line, found := strings.Cut(readTestFile(t, filepath.Join("..", "..", "PRODUCT.md")), "Command surface (`apm-go --help`): ")
	if !found {
		t.Fatal("PRODUCT.md has no command surface line")
	}
	line, _, _ = strings.Cut(line, "\n")
	entries := regexp.MustCompile("`([a-z-]+)`(?: \\(([a-z/-]+)\\))?").FindAllStringSubmatch(line, -1)
	var listed []string
	groups := map[string][]string{}
	for _, e := range entries {
		listed = append(listed, e[1])
		if e[2] != "" {
			groups[e[1]] = strings.Split(e[2], "/")
		}
	}
	if diff := listDifference(listed, subcommandNames(root)); diff != "" {
		t.Errorf("DOC-4: PRODUCT.md's command surface: %s", diff)
	}
	for _, cmd := range root.Commands() {
		if cmd.Name() == "completion" || !cmd.HasSubCommands() && groups[cmd.Name()] == nil {
			continue
		}
		if diff := listDifference(groups[cmd.Name()], subcommandNames(cmd)); diff != "" {
			t.Errorf("DOC-4: PRODUCT.md's list of %s: %s", cmd.CommandPath(), diff)
		}
	}
}
