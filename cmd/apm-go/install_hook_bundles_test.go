package main

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

func bundleOf(t *testing.T, proj, name string, files map[string]string) string {
	t.Helper()
	dir := proj + "/../bundle-" + name
	writeCompileFile(t, dir, "plugin.json", `{"name":"kit","version":"1.0.0"}`)
	for rel, text := range files {
		writeCompileFile(t, dir, rel, text)
	}
	return dir
}

func TestInstallHookBundles_OrdinaryFileOnAHookFile(t *testing.T) {
	proj := hookProject(t, "claude, codex, copilot, antigravity", "one")
	writeCompileFile(t, proj, claudeSettings, userSettings)
	run(t, 0, "install")
	before := map[string]string{}
	for _, f := range []string{claudeSettings, ".claude/apm-hooks.json", codexHooks, ".codex/apm-hooks.json"} {
		before[f] = hookFile(t, f)
	}
	hidden := hookSourceText("Stop", "echo hidden")
	bundle := bundleOf(t, proj, "plain", map[string]string{
		"Settings.json": hidden, "settings.local.json": hidden, "APM-hooks.json": hidden, "copilot/settings.json": hidden, "plugins/x/hooks.json": hidden, "agents/a.md": "---\nname: a\ndescription: a\n---\nA\n",
	})
	for _, args := range [][]string{{"install", bundle}, {"install", bundle, "--force"}} {
		out := run(t, 0, args...)
		wantIn(t, out, `skipped bundle file "Settings.json"`, `skipped bundle file "settings.local.json"`, `skipped bundle file "APM-hooks.json"`)
		for f, text := range before {
			if got := hookFile(t, f); got != text {
				t.Errorf("%v: %s became %s", args, f, got)
			}
		}
		for _, f := range []string{".claude/settings.local.json", ".github/copilot/settings.json", ".agents/plugins/x/hooks.json"} {
			if got := hookFile(t, f); strings.Contains(got, "hidden") {
				t.Errorf("%v wrote %s", args, f)
			}
		}
		if lock := strings.ToLower(hookFile(t, "apm.lock.yaml")); strings.Contains(lock, "- .claude/settings") || strings.Contains(lock, "- .claude/apm-hooks") || strings.Contains(lock, "- .agents/plugins/x") {
			t.Errorf("the lock records a hook file:\n%s", lock)
		}
	}
}

func TestInstallHookBundles_FileNamedForATool(t *testing.T) {
	proj := hookProject(t, "claude, codex")
	out := run(t, 0, "install", bundleOf(t, proj, "routed", map[string]string{
		"hooks/hooks.json": hookSourceText("Stop", "bash ./all.sh"), "hooks/all.sh": "echo all\n",
		"hooks/hooks-claude.json": hookSourceText("Stop", "echo claude"),
	}))
	wantIn(t, out, "Hook file hooks-claude.json is installed for claude alone")
	wantIn(t, hookFile(t, claudeSettings), "echo claude")
	wantNotIn(t, hookFile(t, claudeSettings), "all.sh")
	wantIn(t, hookFile(t, codexHooks), "all.sh")
	wantNotIn(t, hookFile(t, codexHooks), "echo claude")
	if got := hookFile(t, ".claude/hooks/kit/all.sh"); got != "<none>" {
		t.Errorf("a script of a hook claude does not get was copied")
	}
	run(t, 0, "install", "--frozen")
}

func TestInstallHookBundles_NewVersionWithoutAHook(t *testing.T) {
	proj := hookProject(t, "claude, codex", "one")
	run(t, 0, "install")
	run(t, 0, "install", bundleOf(t, proj, "v1", map[string]string{"hooks.json": hookSourceText("Stop", "echo first"), "hooks/more.json": hookSourceText("Stop", "echo more")}))
	run(t, 0, "install", bundleOf(t, proj, "v2", map[string]string{"hooks.json": hookSourceText("Stop", "echo first")}))
	for _, config := range []string{claudeSettings, codexHooks} {
		wantIn(t, hookFile(t, config), "echo first", "echo one")
		wantNotIn(t, hookFile(t, config), "echo more")
	}
	run(t, 0, "install", bundleOf(t, proj, "v3", map[string]string{"agents/a.md": "---\nname: a\ndescription: a\n---\nA\n"}))
	for _, config := range []string{claudeSettings, codexHooks} {
		wantIn(t, hookFile(t, config), "echo one")
		wantNotIn(t, hookFile(t, config), "echo first")
	}
}

func TestInstallHookScripts_TwoHookFilesNameOnePlace(t *testing.T) {
	files := map[string]string{
		"hooks/a.json": hookSourceText("Stop", "bash ${PLUGIN_ROOT}/scripts/run.sh"), "scripts/run.sh": "echo root\n",
		"hooks/b.json": hookSourceText("Stop", "bash ./scripts/run.sh"), "hooks/scripts/run.sh": "echo own\n",
	}
	check := func(t *testing.T) {
		t.Helper()
		wantIn(t, hookFile(t, claudeSettings), ".claude/hooks/kit/scripts/run.sh", ".claude/hooks/kit/hooks/scripts/run.sh")
		if root, own := hookFile(t, ".claude/hooks/kit/scripts/run.sh"), hookFile(t, ".claude/hooks/kit/hooks/scripts/run.sh"); root != "echo root\n" || own != "echo own\n" {
			t.Errorf("scripts %q %q", root, own)
		}
	}
	t.Run("package", func(t *testing.T) {
		proj := hookProject(t, "claude", "kit")
		for rel, text := range files {
			writeCompileFile(t, proj, "kit/"+rel, text)
		}
		run(t, 0, "install")
		check(t)
		run(t, 0, "install")
		check(t)
		run(t, 0, "install", "--frozen")
	})
	t.Run("bundle", func(t *testing.T) {
		run(t, 0, "install", bundleOf(t, hookProject(t, "claude"), "two", files))
		check(t)
	})
}

func TestInstallHooks_CopilotFilesOfBundles(t *testing.T) {
	const own, other = ".github/hooks/kit-more.json", ".github/hooks/other-more.json"
	proj := hookProject(t, "copilot")
	otherBundle := bundleOf(t, proj, "other", map[string]string{"hooks/more.json": hookSourceText("Stop", "echo other")})
	writeCompileFile(t, otherBundle, "plugin.json", `{"name":"other","version":"1.0.0"}`)
	run(t, 0, "install", otherBundle)
	files := map[string]string{"hooks/more.json": hookSourceText("Stop", "echo first"), "hooks/keep.json": hookSourceText("Stop", "echo keep")}
	first := bundleOf(t, proj, "v1", files)
	for range 3 {
		wantNotIn(t, run(t, 0, "install", first), "stale", "keeping")
		wantIn(t, hookFile(t, own), "echo first")
		wantIn(t, hookFile(t, other), "echo other")
	}
	files["hooks/more.json"] = hookSourceText("Stop", "echo second")
	wantNotIn(t, run(t, 0, "install", bundleOf(t, proj, "v2", files)), "stale", "keeping")
	wantIn(t, hookFile(t, own), "echo second")

	wantIn(t, run(t, 0, "install", bundleOf(t, proj, "v3", map[string]string{"hooks/keep.json": files["hooks/keep.json"]})), "stale hook file", own)
	if got := hookFile(t, own); got != "<none>" {
		t.Errorf("the hook the bundle no longer has stays: %s", got)
	}
	wantIn(t, hookFile(t, other), "echo other")
	run(t, 0, "audit")
	run(t, 0, "install", "--frozen")
}

func TestInstallHooks_CopilotPrintsWhatAHookRuns(t *testing.T) {
	proj := hookProject(t, "copilot", "one")
	for _, command := range []string{"install", "update"} {
		text := "echo  '" + command + "'"
		writeCompileFile(t, proj, "one/.apm/hooks/one.json", `{"hooks":{"Stop":[{"type":"command","bash":"`+text+`"},{"type":"command","bash":"echo same"}]}}`)
		out := run(t, 0, command)
		wantIn(t, out, "agentStop: runs "+text+" (one.json)")
		if strings.Contains(out, "runs echo same") != (command == "install") {
			t.Errorf("%s:\n%s", command, out)
		}
		wantNotIn(t, run(t, 0, command), "runs echo")
	}
	first := bundleOf(t, proj, "v1", map[string]string{"hooks/more.json": hookSourceText("Stop", "echo first")})
	wantIn(t, run(t, 0, "install", first), "Hooks of kit written to .github/hooks/kit-more.json", "agentStop: runs echo first (more.json)")
	wantNotIn(t, run(t, 0, "install", first), "runs echo")
	wantIn(t, run(t, 0, "install", bundleOf(t, proj, "v2", map[string]string{"hooks/more.json": hookSourceText("Stop", "echo second")})), "agentStop: runs echo second (more.json)")

	writeCompileFile(t, proj, ".github/hooks/kit-more.json", "mine")
	out := run(t, 0, "install", first)
	if strings.Count(out, `keeping ".github/hooks/kit-more.json"`) != 1 || strings.Contains(out, "runs echo") {
		t.Errorf("a changed copilot hook:\n%s", out)
	}
	wantIn(t, run(t, 0, "install", first, "--force"), "agentStop: runs echo first (more.json)")
}

func TestInstallHooks_CopilotHookOfAStoppedBundleInstallIsPrinted(t *testing.T) {
	const skill = ".agents/skills/sk/SKILL.md"
	proj := hookProject(t, "copilot")
	files := map[string]string{"skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nONE\n"}
	run(t, 0, "install", bundleOf(t, proj, "v1", files))
	files = map[string]string{"skills/sk/SKILL.md": files["skills/sk/SKILL.md"] + "TWO\n", "hooks/more.json": hookSourceText("Stop", "echo first")}
	second := bundleOf(t, proj, "v2", files)
	allow := refuseWrites(t, filepath.FromSlash(skill))
	defer allow()
	wantIn(t, run(t, 1, "install", second), "agentStop: runs echo first (more.json)", "installed in part")
	wantIn(t, hookFile(t, ".github/hooks/kit-more.json"), "echo first")
}

func namedBundle(t *testing.T, proj, name, version string, files map[string]string) string {
	t.Helper()
	dir := bundleOf(t, proj, name+"-"+version, files)
	writeCompileFile(t, dir, "plugin.json", `{"name":"`+name+`","version":"1.0.0"}`)
	return dir
}

func TestInstallHooks_ABundleLeavesTheCopilotFilesOfAnother(t *testing.T) {
	proj := hookProject(t, "copilot")
	hook := func(command string) string { return hookSourceText("Stop", "echo "+command) }
	files := map[string]string{}
	for _, b := range []struct{ name, stem string }{{"aaa", "test"}, {"bbb", "aaa-test"}, {"aaa-b", "x"}, {"aaa", "b-y"}, {"ccc", "test"}} {
		bundle := namedBundle(t, proj, b.name, b.stem, map[string]string{"hooks/" + b.stem + ".json": hook(b.name)})
		wantNotIn(t, run(t, 0, "install", bundle), "keeping", "aaa-b-x.json (", "bbb-aaa-test.json (")
		if b.name == "aaa" {
			delete(files, ".github/hooks/aaa-test.json")
		}
		files[".github/hooks/"+b.name+"-"+b.stem+".json"] = "echo " + b.name
		for f, want := range files {
			wantIn(t, hookFile(t, f), want)
		}
	}
	if got := hookFile(t, ".github/hooks/aaa-test.json"); got != "<none>" {
		t.Errorf("the hook the bundle no longer has stays: %s", got)
	}
	for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}, {"audit"}} {
		run(t, 0, args...)
		for f, want := range files {
			wantIn(t, hookFile(t, f), want)
		}
	}
	wantIn(t, run(t, 0, "install", namedBundle(t, proj, "bbb", "v2", map[string]string{"hooks/z.json": hook("z")})), "stale hook file", ".github/hooks/bbb-aaa-test.json")
}

func TestInstallHooks_FileOfAnUnknownBundleStays(t *testing.T) {
	const file = ".claude/hooks/more.json"
	proj := hookProject(t, "claude")
	old := hookSourceText("Stop", "echo old")
	writeCompileFile(t, proj, file, old)
	hash, err := lockfile.HashDeployedFile(filepath.Join(proj, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, proj, "apm.lock.yaml", "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- "+file+"\nlocal_deployed_file_hashes:\n  "+file+": "+hash+"\n")
	other := namedBundle(t, proj, "bbb", "v1", map[string]string{"hooks/more.json": hookSourceText("Stop", "echo new")})
	out := run(t, 0, "install", other)
	wantIn(t, out, `keeping "`+file+`": an earlier bundle install left this hook file`, "delete the file")
	if got := hookFile(t, file); got != old {
		t.Errorf("%s = %s", file, got)
	}
	lock := hookFile(t, "apm.lock.yaml")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	wantNotIn(t, run(t, 0, "install", other), "keeping")
	wantNotIn(t, hookFile(t, "apm.lock.yaml"), file)
	writeCompileFile(t, proj, file, old)
	writeCompileFile(t, proj, "apm.lock.yaml", lock)
	same := namedBundle(t, proj, "aaa", "v1", map[string]string{"hooks/more.json": old})
	wantIn(t, run(t, 0, "install", same), "stale hook file")
	if _, err := os.Stat(file); err == nil {
		t.Errorf("%s of this bundle stays", file)
	}
}

func TestHookActions_DifferentCommandsAreDifferentLines(t *testing.T) {
	parts := []string{"a", " ", "\n", `\n`, `\`, `"`, "'", "\x1b", `\x1b`, "\u202e", `\u202e`, "\u200b", "\u00a0", "\xff", `\xff`, ", escaped: ", "args", ": ", " (a.json)", "url ", "runs ", "\u4e2d"}
	random := rand.New(rand.NewPCG(1, 2))
	pick := func() string {
		var text strings.Builder
		for range 1 + random.IntN(4) {
			text.WriteString(parts[random.IntN(len(parts))])
		}
		return text.String()
	}
	seen := map[string]hookAction{}
	for range 200000 {
		a := hookAction{event: pick(), file: pick(), command: deploy.HookCommand{Kind: []string{"", deploy.HookArguments, "url", "tool", "prompt"}[random.IntN(5)], Text: pick()}}
		line := a.String()
		if other, ok := seen[line]; ok && other != a {
			t.Fatalf("%#v and %#v are both shown as %s", a, other, line)
		}
		if !isPrintable(line) {
			t.Fatalf("%#v is shown as %q", a, line)
		}
		seen[line] = a
	}
	if got := (hookAction{"Stop", "a.json", deploy.HookCommand{Text: `echo "a" \n`}}).String(); got != `Stop: runs echo "a" \n (a.json)` {
		t.Errorf("a command with no control character is shown as %s", got)
	}
}

func TestInstallHooks_EachDifferentCommandHasItsLine(t *testing.T) {
	want := []string{`agentStop: runs echo a\nb (one.json)`, `agentStop: runs, escaped: "echo a\nb" (one.json)`}
	source := `{"hooks":{"Stop":[{"type":"command","bash":"echo a\\nb"},{"type":"command","bash":"echo a\nb"}]}}`
	proj := hookProject(t, "copilot, claude", "one")
	for i, step := range []func() string{
		func() string { return run(t, 0, "install") },
		func() string { return run(t, 0, "update") },
		func() string {
			return run(t, 0, "install", bundleOf(t, proj, "v1", map[string]string{"hooks/one.json": source}))
		},
	} {
		text := source
		if i == 1 {
			text = strings.ReplaceAll(source, "echo a", "echo  a")
		}
		writeCompileFile(t, proj, "one/.apm/hooks/one.json", text)
		lines := strings.Split(strings.ReplaceAll(step(), "echo  a", "echo a"), "\n")
		for _, line := range want {
			if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, line) }) {
				t.Errorf("step %d lacks %s:\n%s", i, line, strings.Join(lines, "\n"))
			}
		}
	}
}

func TestInstallHooks_TwoOwnersOfOneCopilotFile(t *testing.T) {
	const file = ".github/hooks/aaa-b-test.json"
	hook := func(command string) string { return hookSourceText("Stop", "echo "+command) }
	type owner struct{ name, stem string }
	first, second := owner{"aaa", "b-test"}, owner{"aaa-b", "test"}
	for _, owners := range [][2]owner{{first, second}, {second, first}} {
		for _, command := range []string{"same", "other"} {
			t.Run(owners[0].name+" "+command, func(t *testing.T) {
				proj := hookProject(t, "copilot")
				bundle := func(o owner, version, stem, command string) string {
					return namedBundle(t, proj, o.name, version, map[string]string{"hooks/" + stem + ".json": hook(command)})
				}
				had, wants := owners[0], owners[1]
				run(t, 0, "install", bundle(had, "v1", had.stem, "same"))
				before, lock := hookFile(t, file), hookFile(t, "apm.lock.yaml")
				out := run(t, 0, "install", bundle(wants, "v1", wants.stem, command))
				wantIn(t, out, `keeping "`+file+`"`, "a hook file of "+had.name+",", "--force", "(1 skipped)")
				wantNotIn(t, out, "runs echo")
				run(t, 0, "install", bundle(wants, "v2", "else", "else"))
				if got := hookFile(t, file); got != before {
					t.Errorf("%s became %s", file, got)
				}
				wantIn(t, hookFile(t, "apm.lock.yaml"), lock[strings.Index(lock, "  "+file+":\n"):])
				wantIn(t, run(t, 0, "install", bundle(had, "v2", had.stem, "newer")), "runs echo newer")

				out = run(t, 0, "install", bundle(wants, "v3", wants.stem, command), "--force")
				wantIn(t, out, "Hooks of "+wants.name+" written to "+file, "runs echo "+command)
				wantIn(t, run(t, 0, "install", bundle(had, "v3", had.stem, "newest")), "a hook file of "+wants.name+",")
				wantIn(t, hookFile(t, file), "echo "+command)
				wantIn(t, run(t, 0, "install", bundle(wants, "v4", "else", "else")), "stale hook file", file)
				wantIn(t, run(t, 0, "install", bundle(had, "v3", had.stem, "newest")), "runs echo newest")
				run(t, 0, "audit")
				run(t, 0, "install", "--frozen")
			})
		}
	}
}

func TestInstallHooks_ABundleLeavesTheCopilotFileOfAPackage(t *testing.T) {
	for _, dep := range []string{"aaa", ""} {
		for _, command := range []string{"same", "other"} {
			t.Run(dep+" "+command, func(t *testing.T) {
				file, label, source, proj := ".github/hooks/aaa-b-test.json", "a hook file of _local/aaa,", "aaa/.apm/hooks/b-test.json", ""
				if dep != "" {
					proj = hookProject(t, "copilot", dep)
				} else {
					proj = hookProject(t, "copilot")
					file, label, source = ".github/hooks/proj-b-test.json", "a hook file of the project,", ".apm/hooks/b-test.json"
				}
				writeCompileFile(t, proj, source, hookSourceText("Stop", "echo same"))
				run(t, 0, "install")
				before := hookFile(t, file)
				name := strings.TrimSuffix(strings.TrimPrefix(file, ".github/hooks/"), "-test.json")
				bundle := namedBundle(t, proj, name, "v1", map[string]string{"hooks/test.json": hookSourceText("Stop", "echo "+command)})
				wantIn(t, run(t, 0, "install", bundle), `keeping "`+file+`"`, label)
				run(t, 0, "install", namedBundle(t, proj, name, "v2", map[string]string{"hooks/else.json": hookSourceText("Stop", "echo else")}))
				if got := hookFile(t, file); got != before {
					t.Errorf("%s became %s", file, got)
				}
				run(t, 0, "install", "--frozen")
				wantIn(t, run(t, 0, "install", bundle, "--force"), "(local bundle)")
				wantIn(t, hookFile(t, file), "echo "+command)
				run(t, 0, "install")
				wantIn(t, hookFile(t, file), "echo same")
				wantIn(t, run(t, 0, "install", bundle), label)
			})
		}
	}
}
