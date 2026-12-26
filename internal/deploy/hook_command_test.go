package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var scriptTargets = []string{"claude", "codex", "copilot", "antigravity"}

type hookRun struct {
	t       *testing.T
	target  string
	kit     Primitive
	project string
}

func newHookRun(t *testing.T, target string, files map[string]string) hookRun {
	t.Helper()
	dir := t.TempDir()
	r := hookRun{t: t, target: target, project: filepath.Join(dir, "my proj")}
	kit := filepath.Join(dir, "kit")
	for rel, text := range files {
		mkFile(t, kit, rel, text)
	}
	r.kit = Primitive{Type: TypeHooks, Name: "h", DepKey: "acme/kit", PackageDir: kit, Origin: filepath.Join(kit, ".apm", "hooks", "h.json")}
	return r
}

func (r hookRun) rewrite(handler *orderedObject) (*orderedObject, rewrittenHook) {
	r.t.Helper()
	var out *orderedObject
	hook := rewriteHook(r.target, r.kit, nil, func(scripts *hookRewriter) error {
		out = scripts.commands(handler)
		return nil
	})
	if hook.skipped != nil || hook.err != nil {
		r.t.Fatalf("%v %v", hook.skipped, hook.err)
	}
	for _, f := range hook.files {
		if err := writeHookFile(filepath.Join(r.project, filepath.FromSlash(f.Rel)), f); err != nil {
			r.t.Fatal(err)
		}
	}
	return out, hook
}

func (r hookRun) command(key, command string) (string, rewrittenHook) {
	r.t.Helper()
	handler := newOrderedObject()
	handler.set(key, command)
	out, hook := r.rewrite(handler)
	return out.vals[key].(string), hook
}

func (r hookRun) run(program string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command(program, args...)
	cmd.Dir = r.project
	switch r.target {
	case "claude":
		cmd.Dir = r.t.TempDir()
	case "antigravity":
		cmd.Dir = filepath.Join(r.project, filepath.FromSlash(antigravityBundleDir(r.kit.DepKey)))
	}
	if err := os.MkdirAll(cmd.Dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "CLAUDE_PROJECT_DIR="+r.project)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Errorf("%s: %q: %v\n%s", r.target, args[len(args)-1], err, out)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func shellFor(t *testing.T, names ...string) string {
	t.Helper()
	for _, name := range names {
		if found, err := exec.LookPath(name); err == nil {
			return found
		}
	}
	t.Skipf("none of %v is installed", names)
	return ""
}

func TestHookCommand_RunsInSh(t *testing.T) {
	sh := shellFor(t, "sh")
	files := map[string]string{
		".apm/hooks/ok.sh":         "echo ok \"$@\"\n",
		".apm/hooks/with space.sh": "echo spaced \"$@\"\n",
		".apm/hooks/it's.sh":       "echo its \"$@\"\n",
		"scripts/run.sh":           "echo root \"$@\"\n",
	}
	for _, target := range scriptTargets {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			r := newHookRun(t, target, files)
			for source, want := range map[string]string{
				`sh ./ok.sh v1`:                                "ok v1",
				`sh './ok.sh' && sh "./with space.sh"`:         "ok spaced",
				`sh ./with\ space.sh a\ b`:                     "spaced a b",
				`sh "./"'with space.sh'`:                       "spaced",
				`sh ${PLUGIN_ROOT}/scripts/run.sh v1`:          "root v1",
				`sh "${CLAUDE_PLUGIN_ROOT}/scripts/run.sh" v1`: "root v1",
				`sh '${PLUGIN_ROOT}/scripts/run.sh' v1`:        "root v1",
				`sh "${PLUGIN_ROOT}"/scripts/run.sh v1`:        "root v1",
				`sh '${PLUGIN_ROOT}'/'scripts/run.sh' v1`:      "root v1",
				`sh "${PLUGIN_ROOT}/.apm/hooks/with space.sh"`: "spaced",
				`F=./ok.sh; sh "$F" v1`:                        "ok v1",
				`echo $(sh ./ok.sh); (sh ./ok.sh)`:             "ok ok",
				`sh -c "sh ./ok.sh; echo done"`:                "ok done",
				`sh -c 'sh "./with space.sh"; echo done'`:      "spaced done",
				`sh -c 'sh ./with\ space.sh'`:                  "spaced",
			} {
				got, hook := r.command("command", source)
				if len(hook.scripts.notes) > 0 || got == source && target != "antigravity" {
					t.Errorf("%s became %s with the notes %q", source, got, hook.scripts.notes)
				}
				if out := r.run(sh, "-c", got); out != want {
					t.Errorf("%s became %s, which prints %q, want %q", source, got, out, want)
				}
			}
			if target == "claude" {
				return
			}
			got, _ := r.command("command", `sh "./it's.sh"`)
			if out := r.run(sh, "-c", got); out != "its" {
				t.Errorf("it's.sh: %s prints %q", got, out)
			}
		})
	}
}

func TestHookCommand_RunsInPowerShell(t *testing.T) {
	shell := shellFor(t, "pwsh", "powershell")
	files := map[string]string{
		".apm/hooks/ok.ps1":         "\"ok $args\"\n",
		".apm/hooks/with space.ps1": "\"spaced $args\"\n",
		"scripts/run.ps1":           "\"root $args\"\n",
	}
	sources := []string{
		`./ok.ps1 v1`, `& './with space.ps1' v2`, `& "./with space.ps1" v3`, `& ./ok.ps1 v4`, `. ./ok.ps1 v5`,
		`& "${PLUGIN_ROOT}/scripts/run.ps1" v6`, `& '${PLUGIN_ROOT}/scripts/run.ps1' v7`, "& ./with` space.ps1 v8", `$f = './ok.ps1'; & $f v9`,
	}
	const want = "ok v1 spaced v2 spaced v3 ok v4 ok v5 root v6 root v7 spaced v8 ok v9"
	for _, target := range scriptTargets {
		t.Run(target, func(t *testing.T) {
			r := newHookRun(t, target, files)
			var commands []string
			for _, source := range sources {
				got, hook := r.command("powershell", source)
				if len(hook.scripts.notes) > 0 {
					t.Errorf("%s became %s with the notes %q", source, got, hook.scripts.notes)
				}
				commands = append(commands, got)
			}
			script := strings.Join(commands, "; ")
			if out := r.run(shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script); out != want {
				t.Errorf("%s\nprints %q, want %q", script, out, want)
			}
		})
	}
}

func TestHookCommand_PowerShellStartedFromSh(t *testing.T) {
	sh := shellFor(t, "sh")
	shell := filepath.Base(shellFor(t, "pwsh", "powershell"))
	r := newHookRun(t, "claude", map[string]string{".apm/hooks/ok.ps1": "\"ok $args\"\n"})
	for _, source := range []string{
		shell + ` -NoProfile -ExecutionPolicy Bypass -File ./ok.ps1 v1`,
		shell + ` -NoProfile -ExecutionPolicy Bypass -Command "& './ok.ps1' v1"`,
	} {
		got, _ := r.command("command", source)
		if out := r.run(sh, "-c", got); out != "ok v1" {
			t.Errorf("%s became %s, which prints %q", source, got, out)
		}
	}
}

func TestHookCommand_UnsafeFormsStayAsWritten(t *testing.T) {
	for _, target := range scriptTargets {
		r := newHookRun(t, target, map[string]string{".apm/hooks/ok.sh": "echo ok\n"})
		for _, source := range []string{`echo "$(sh ./ok.sh)"`, `python -c "import os; os.system('sh ./ok.sh')"`, `sh "./ok.sh`, `sh $'./ok.sh'`} {
			got, hook := r.command("command", source)
			if got != source {
				t.Errorf("%s: %s became %s", target, source, got)
			}
			if len(hook.scripts.notes) != 1 {
				t.Errorf("%s: %s: notes %q, want one", target, source, hook.scripts.notes)
			}
			if len(hook.files) > 0 {
				t.Errorf("%s: %s: %d files are copied for a command that does not name them", target, source, len(hook.files))
			}
		}
	}
}

func TestHookCommand_ArgsAreNoShellText(t *testing.T) {
	want := map[string]string{
		"claude":      "${CLAUDE_PROJECT_DIR}/.claude/hooks/kit/with space.sh",
		"codex":       ".codex/hooks/kit/with space.sh",
		"copilot":     ".github/hooks/scripts/kit/with space.sh",
		"antigravity": "./hooks/with space.sh",
	}
	for _, target := range scriptTargets {
		r := newHookRun(t, target, map[string]string{".apm/hooks/with space.sh": "echo ok\n"})
		handler := objectOf(t, `{"command":"sh","args":["./with space.sh","a b"]}`).(*orderedObject)
		out, _ := r.rewrite(handler)
		if got := out.vals["args"].([]any); !slices.Equal(got, []any{want[target], "a b"}) || out.vals["command"] != "sh" {
			t.Errorf("%s: %v %v", target, out.vals["command"], got)
		}
	}
}

func TestHookCommand_ARewrittenPathIsNotReadAgain(t *testing.T) {
	for _, target := range scriptTargets {
		for _, args := range []string{"", " v1"} {
			r := newHookRun(t, target, map[string]string{"run.sh": "echo ok\n"})
			got, hook := r.command("command", "sh ${CLAUDE_PLUGIN_ROOT}/run.sh"+args)
			if len(hook.scripts.notes) != 0 || len(hook.files) != 1 {
				t.Errorf("%s: %s: %d files, notes %q", target, got, len(hook.files), hook.scripts.notes)
			}
			_, hook = r.command("command", "sh ${CLAUDE_PLUGIN_ROOT}/gone.sh"+args)
			if want := []string{"Hook script not found in the package: gone.sh"}; !slices.Equal(hook.scripts.notes, want) {
				t.Errorf("%s: notes %q, want %q", target, hook.scripts.notes, want)
			}
		}
	}
}

func TestHookCommand_TwoFilesOfOneNameStayApart(t *testing.T) {
	sh := shellFor(t, "sh")
	for _, target := range scriptTargets {
		r := newHookRun(t, target, map[string]string{
			"scripts/run.sh": ". \"$(dirname \"$0\")/lib.sh\"; echo root $LIB\n", "scripts/lib.sh": "LIB=1\n",
			".apm/hooks/scripts/run.sh": ". \"$(dirname \"$0\")/lib.sh\"; echo own $LIB\n", ".apm/hooks/scripts/lib.sh": "LIB=2\n",
		})
		got, hook := r.command("command", "sh ${PLUGIN_ROOT}/scripts/run.sh && sh ./scripts/run.sh")
		if out := r.run(sh, "-c", got); out != "root 1 own 2" {
			t.Errorf("%s: %s prints %q", target, got, out)
		}
		if len(hook.files) != 4 {
			t.Errorf("%s: %d files, want 4", target, len(hook.files))
		}
	}
}
