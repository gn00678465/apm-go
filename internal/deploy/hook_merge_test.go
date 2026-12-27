package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hookOf(t *testing.T, config, source, event, entry string) HookEntry {
	t.Helper()
	target, ok := HookConfigTarget(config)
	if !ok {
		t.Fatalf("%s is no hook config", config)
	}
	return HookEntry{Target: target, Config: config, DepKey: source, Source: source, Event: event, File: "h.json", entry: objectOf(t, entry).(*orderedObject)}
}

const codexHooksPath = ".codex/hooks.json"

func commandHook(command string) string {
	return `{"hooks":[{"type":"command","command":"` + command + `"}]}`
}

func fileText(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return "<none>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReconcileHooks_KeepsTheUsersHooks(t *testing.T) {
	root := t.TempDir()
	user := "{\n    \"hooks\": {\n        \"PreToolUse\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"echo 我的\"}]}]\n    },\n    \"other\": 1.50\n}"
	mkFile(t, root, codexHooksPath, user)
	entries := []HookEntry{
		hookOf(t, codexHooksPath, "acme/a", "PreToolUse", commandHook("echo a")),
		hookOf(t, codexHooksPath, "acme/b", "Stop", commandHook("echo b")),
	}
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	if out.Err != nil || len(out.Diags) != 0 || len(out.Added) != 2 {
		t.Fatalf("%+v", out)
	}
	got := fileText(t, root, codexHooksPath)
	for _, want := range []string{"echo 我的", "echo a", "echo b", "\"other\": 1.50"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %q", got, want)
		}
	}
	if strings.Contains(got, hookSourceKey) {
		t.Errorf("%s holds a marker", got)
	}
	recorded := out.Recorded
	if len(recorded[codexHooksPath]) != 2 {
		t.Errorf("recorded %v, want both packages", recorded)
	}

	again := ReconcileHooks(root, HookRequest{Entries: entries, Recorded: recorded})
	if len(again.Added) != 0 || len(again.Written) != 0 || len(again.Diags) != 0 || fileText(t, root, codexHooksPath) != got {
		t.Errorf("second run %+v, want nothing written", again)
	}

	one := ReconcileHooks(root, HookRequest{Entries: entries[:1], Recorded: recorded})
	if text := fileText(t, root, codexHooksPath); strings.Contains(text, "echo b") || !strings.Contains(text, "echo a") || strings.Contains(text, "Stop") {
		t.Errorf("without acme/b: %s", text)
	}
	if !slices.Equal(one.Removed[codexHooksPath], []string{"acme/b"}) {
		t.Errorf("removed %v", one.Removed)
	}

	ReconcileHooks(root, HookRequest{Recorded: one.Recorded})
	if text := fileText(t, root, codexHooksPath); text != user {
		t.Errorf("after the last removal:\n%q\nwant the user's bytes\n%q", text, user)
	}
	if text := fileText(t, root, ".codex/apm-hooks.json"); text != "<none>" {
		t.Errorf("sidecar left: %s", text)
	}
}

func TestReconcileHooks_RemovesOnlyAFileItMade(t *testing.T) {
	entry := func(t *testing.T) []HookEntry {
		return []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	}
	root := t.TempDir()
	out := ReconcileHooks(root, HookRequest{Entries: entry(t)})
	want := "{\n  \"hooks\": {\n    \"Stop\": [\n      {\n        \"hooks\": [\n          {\n            \"type\": \"command\",\n            \"command\": \"echo a\"\n          }\n        ]\n      }\n    ]\n  }\n}\n"
	if got := fileText(t, root, codexHooksPath); got != want {
		t.Errorf("new file %q", got)
	}
	ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
	if _, err := os.Stat(filepath.Join(root, ".codex")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".codex: %v, want it removed", err)
	}
	for _, user := range []string{"{}", "{ }\n", "{\"hooks\": {}}\n", "{\"hooks\": {\"Stop\": []}}"} {
		mkFile(t, root, codexHooksPath, user)
		out := ReconcileHooks(root, HookRequest{Entries: entry(t)})
		ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
		if got := fileText(t, root, codexHooksPath); got != user {
			t.Errorf("got %q, want the user's file %q", got, user)
		}
	}
}

func TestReconcileHooks_AnEqualHookOfTheUserStays(t *testing.T) {
	root := t.TempDir()
	user := `{"hooks":{"Stop":[` + commandHook("echo a") + `]}}`
	mkFile(t, root, codexHooksPath, user)
	entries := []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
	if got := fileText(t, root, codexHooksPath); got != user {
		t.Errorf("got %q, want %q", got, user)
	}
}

func TestReconcileHooks_AHookTheUserEditedIsTheirs(t *testing.T) {
	root := t.TempDir()
	entries := []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	mkFile(t, root, codexHooksPath, strings.ReplaceAll(fileText(t, root, codexHooksPath), "echo a", "echo mine"))
	out = ReconcileHooks(root, HookRequest{Entries: entries, Recorded: out.Recorded})
	if len(out.Diags) != 1 || !strings.Contains(out.Diags[0], "a hook of acme/a in .codex/hooks.json was changed or removed since install") {
		t.Errorf("diags %q", out.Diags)
	}
	out = ReconcileHooks(root, HookRequest{Entries: entries, Recorded: out.Recorded})
	if len(out.Diags) != 0 {
		t.Errorf("second run: %q, want no warning", out.Diags)
	}
	ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
	if got := fileText(t, root, codexHooksPath); !strings.Contains(got, "echo mine") || strings.Contains(got, "echo a") {
		t.Errorf("after removal: %s", got)
	}
}

func TestReconcileHooks_LeavesAFileItCannotRead(t *testing.T) {
	entries := []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	for name, content := range map[string]string{
		".codex/hooks.json is not valid JSON (line 1 column 3: ": "{ bad",
		".codex/hooks.json holds no JSON object":                 "[]",
		"'hooks' in .codex/hooks.json is not an object":          `{"hooks": []}`,
		"'hooks.Stop' in .codex/hooks.json is not a list":        `{"hooks": {"Stop": {}}}`,
	} {
		root := t.TempDir()
		mkFile(t, root, codexHooksPath, content)
		recorded := map[string]map[string]string{codexHooksPath: {"acme/old": "sha256:00"}}
		out := ReconcileHooks(root, HookRequest{Entries: entries, Recorded: recorded})
		if out.Err != nil || len(out.Diags) != 1 || !strings.HasPrefix(out.Diags[0], name) || !strings.Contains(out.Diags[0], "hooks of acme/a are not installed") || !strings.Contains(out.Diags[0], "The hooks of acme/old may still be in it") {
			t.Errorf("%q: %q, %v", content, out.Diags, out.Err)
		}
		if out.Recorded[codexHooksPath]["acme/old"] != "sha256:00" || out.Blocked[codexHooksPath] == "" {
			t.Errorf("%q: recorded %v, blocked %v", content, out.Recorded, out.Blocked)
		}
		if got := fileText(t, root, codexHooksPath); got != content {
			t.Errorf("%q became %q", content, got)
		}
	}
	root := t.TempDir()
	mkFile(t, root, ".codex/apm-hooks.json", "nope")
	if out := ReconcileHooks(root, HookRequest{Entries: entries}); len(out.Diags) != 1 || !strings.HasPrefix(out.Diags[0], ".codex/apm-hooks.json is not valid JSON") || fileText(t, root, codexHooksPath) != "<none>" {
		t.Errorf("bad sidecar: %q", out.Diags)
	}
}

func TestReconcileHooks_AdoptsWithoutTheSidecar(t *testing.T) {
	root := t.TempDir()
	mkFile(t, root, codexHooksPath, `{"hooks":{"Stop":[`+commandHook("echo user")+`]}}`)
	entries := []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	want := fileText(t, root, codexHooksPath)
	if err := os.Remove(filepath.Join(root, ".codex", "apm-hooks.json")); err != nil {
		t.Fatal(err)
	}
	out = ReconcileHooks(root, HookRequest{Entries: entries, Recorded: out.Recorded})
	if got := fileText(t, root, codexHooksPath); got != want || len(out.Added) != 0 || len(out.Diags) != 0 {
		t.Errorf("%+v\n%s\nwant the file as it was", out, got)
	}
	if fileText(t, root, ".codex/apm-hooks.json") == "<none>" {
		t.Error("the sidecar is not written again")
	}
}

func TestReconcileHooks_KeepsWhatIsOutsideTheRun(t *testing.T) {
	root := t.TempDir()
	a, b := hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a")), hookOf(t, codexHooksPath, "acme/b", "Stop", commandHook("echo b"))
	out := ReconcileHooks(root, HookRequest{Entries: []HookEntry{a, b}})
	b2 := hookOf(t, codexHooksPath, "acme/b", "Stop", commandHook("echo b2"))
	keep := func(_, source string) bool { return source == "acme/a" }
	next := ReconcileHooks(root, HookRequest{Entries: []HookEntry{b2}, Recorded: out.Recorded, Keep: keep})
	if got := fileText(t, root, codexHooksPath); !strings.Contains(got, `"echo a"`) || strings.Contains(got, `"echo b"`) || !strings.Contains(got, `"echo b2"`) {
		t.Errorf("%s", got)
	}
	if next.Recorded[codexHooksPath]["acme/a"] != out.Recorded[codexHooksPath]["acme/a"] {
		t.Errorf("acme/a's record changed: %v", next.Recorded)
	}
}

func TestReconcileHooks_AStoppedWriteIsFinished(t *testing.T) {
	entries := []HookEntry{hookOf(t, codexHooksPath, "acme/a", "Stop", commandHook("echo a"))}
	root := t.TempDir()
	user := `{"hooks":{"Stop":[` + commandHook("echo user") + `]}}`
	mkFile(t, root, codexHooksPath, user)
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	mkFile(t, root, codexHooksPath, user)
	out = ReconcileHooks(root, HookRequest{Entries: entries, Recorded: out.Recorded})
	if got := strings.Count(fileText(t, root, codexHooksPath), "echo a"); got != 1 {
		t.Errorf("%d hooks of acme/a, want 1", got)
	}
	ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
	if got := fileText(t, root, codexHooksPath); got != user {
		t.Errorf("got %q", got)
	}
}

func TestReconcileHooks_TheSidecarOfAProjectWithFewerPackages(t *testing.T) {
	hook := func(source, command string) HookEntry {
		return hookOf(t, codexHooksPath, source, "Stop", commandHook(command))
	}
	other := t.TempDir()
	out := ReconcileHooks(other, HookRequest{Entries: []HookEntry{hook("acme/a", "echo a")}})
	ReconcileHooks(other, HookRequest{Entries: []HookEntry{hook("acme/a", "echo mine")}, Recorded: out.Recorded})

	root := t.TempDir()
	out = ReconcileHooks(root, HookRequest{Entries: []HookEntry{hook("acme/a", "echo a"), hook("acme/b", "echo b")}})
	user := `{"hooks":{"Stop":[` + commandHook("echo mine") + `]}}`
	mkFile(t, root, codexHooksPath, user)
	mkFile(t, root, codexSidecarPath, fileText(t, other, codexSidecarPath))
	ReconcileHooks(root, HookRequest{Recorded: out.Recorded})
	if got := fileText(t, root, codexHooksPath); got != user {
		t.Errorf("got %q, want the user's file %q", got, user)
	}
}

type hookDisk interface {
	reconcile(entries []HookEntry, recorded map[string]map[string]string) *HookOutcome
	text() string
	violations(recorded map[string]map[string]string) []HookViolation
}

type realHookDisk struct {
	t    *testing.T
	root string
}

func (d realHookDisk) reconcile(entries []HookEntry, recorded map[string]map[string]string) *HookOutcome {
	return ReconcileHooks(d.root, HookRequest{Entries: entries, Recorded: recorded})
}

func (d realHookDisk) text() string { return fileText(d.t, d.root, codexHooksPath) }

func (d realHookDisk) violations(recorded map[string]map[string]string) []HookViolation {
	return CheckHooks(d.root, recorded)
}

type memoryHookDisk struct{ memoryHooks }

func (d memoryHookDisk) reconcile(entries []HookEntry, recorded map[string]map[string]string) *HookOutcome {
	return reconcileHooks(d.memoryHooks, HookRequest{Entries: entries, Recorded: recorded})
}

func (d memoryHookDisk) text() string { return string(d.memoryHooks[codexHooksPath]) }

func (d memoryHookDisk) violations(recorded map[string]map[string]string) []HookViolation {
	return checkHooks(d.memoryHooks, recorded)
}

func TestReconcileHooks_AnyUserFileIsTheSameAfterwards(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	for range 5000 {
		user := randomHookFile(r)
		installThenUninstall(t, r, user, memoryHookDisk{memoryHooks{codexHooksPath: []byte(user)}})
	}
	for shard := range 8 {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(7, uint64(shard)))
			for range 3 {
				user, root := randomHookFile(r), t.TempDir()
				mkFile(t, root, codexHooksPath, user)
				installThenUninstall(t, r, user, realHookDisk{t, root})
			}
		})
	}
}

func randomHookFile(r *rand.Rand) string {
	nl := []string{"\n", "\r\n", "", " "}[r.IntN(4)]
	pad := []string{"", "  ", "\t"}[r.IntN(3)]
	var members []string
	if r.IntN(4) > 0 {
		var lists []string
		for _, event := range []string{"Stop", "PreToolUse", "x\\\"y"} {
			if r.IntN(2) == 0 {
				continue
			}
			var items []string
			for range r.IntN(3) {
				item := []string{"1", "null", `"s"`, "[]", "{}"}[r.IntN(5)]
				if r.IntN(4) > 0 {
					item = commandHook([]string{"echo a", "echo b", "echo 你", "a\\\\b"}[r.IntN(4)])
				}
				items = append(items, nl+pad+pad+pad+item)
			}
			lists = append(lists, nl+pad+pad+`"`+event+`": [`+strings.Join(items, ",")+nl+pad+pad+"]")
		}
		members = append(members, nl+pad+`"hooks": {`+strings.Join(lists, ",")+nl+pad+"}")
	}
	if r.IntN(2) == 0 {
		members = append(members, nl+pad+`"z": [1.50,"é"]`)
	}
	return "{" + strings.Join(members, ",") + nl + "}" + nl
}

func installThenUninstall(t *testing.T, r *rand.Rand, user string, disk hookDisk) {
	t.Helper()
	recorded := map[string]map[string]string{}
	for range 1 + r.IntN(4) {
		var entries []HookEntry
		for _, source := range []string{"acme/a", "acme/b"} {
			for range r.IntN(3) {
				entries = append(entries, hookOf(t, codexHooksPath, source, []string{"Stop", "PreToolUse", "New"}[r.IntN(3)], commandHook([]string{"echo a", "echo b", "echo 你"}[r.IntN(3)])))
			}
		}
		out := disk.reconcile(entries, recorded)
		if out.Err != nil || len(out.Diags) != 0 {
			t.Fatalf("%q %v\nuser file %q", out.Diags, out.Err, user)
		}
		recorded = out.Recorded
		if got, want := fmt.Sprint(recorded[codexHooksPath]), fmt.Sprint(HookHashes(entries)[codexHooksPath]); got != want {
			t.Fatalf("recorded %s, want %s\nuser file %q", got, want, user)
		}
		if bad := disk.violations(recorded); len(bad) != 0 {
			t.Fatalf("%v\nuser file %q", bad, user)
		}
	}
	if out := disk.reconcile(nil, recorded); out.Err != nil || len(out.Diags) != 0 {
		t.Fatalf("%+v\nuser file %q", out, user)
	}
	if got := disk.text(); got != user {
		t.Fatalf("got\n%q\nwant\n%q", got, user)
	}
}

func linkedHookDirectory(t *testing.T, link func(t *testing.T, link, target string)) {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	user := `{"hooks":{"Stop":[` + commandHook("echo user") + `]}}`
	writeDeployFile(t, filepath.Join(outside, "hooks.json"), user)
	link(t, filepath.Join(root, ".codex"), outside)
	entries := []HookEntry{hookOf(t, codexHooksPath, "_local/a", "Stop", commandHook("echo a"))}
	out := ReconcileHooks(root, HookRequest{Entries: entries})
	if out.Err != nil || len(out.Diags) != 0 || !strings.Contains(fileText(t, outside, "hooks.json"), "echo a") {
		t.Fatalf("%v %v: %s", out.Err, out.Diags, fileText(t, outside, "hooks.json"))
	}
	if out = ReconcileHooks(root, HookRequest{Recorded: out.Recorded}); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := fileText(t, outside, "hooks.json"); got != user {
		t.Errorf("hooks.json = %s, want the user's %s", got, user)
	}
	if _, err := os.Lstat(filepath.Join(root, ".codex")); err != nil {
		t.Errorf("the link of the user: %v", err)
	}
}

func TestReconcileHooks_LinkedTargetRoot(t *testing.T) {
	linkedHookDirectory(t, symlink)
}

func TestReconcileHooks_LinkedFilesAreLeftAlone(t *testing.T) {
	for _, tt := range []struct{ name, link, target string }{
		{"config to a file outside", ".codex/hooks.json", "../../outside.json"},
		{"config to a file beside it", ".codex/hooks.json", "other.json"},
		{"dangling config", ".codex/hooks.json", "../../nothing.json"},
		{"sidecar to a file outside", ".codex/apm-hooks.json", "../../outside.json"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "proj")
			writeDeployFile(t, filepath.Join(base, "outside.json"), "{}")
			writeDeployFile(t, filepath.Join(root, ".codex", "other.json"), "{}")
			symlink(t, filepath.Join(root, filepath.FromSlash(tt.link)), filepath.FromSlash(tt.target))
			out := ReconcileHooks(root, HookRequest{Entries: []HookEntry{hookOf(t, codexHooksPath, "_local/a", "Stop", commandHook("echo a"))}})
			if out.Err != nil || len(out.Diags) != 1 || !strings.Contains(out.Diags[0], "the hooks of _local/a are not installed") || len(out.Recorded) != 0 {
				t.Errorf("err %v, diags %q, recorded %v", out.Err, out.Diags, out.Recorded)
			}
			for dir, name := range map[string]string{base: "outside.json", filepath.Join(root, ".codex"): "other.json"} {
				if got := fileText(t, dir, name); got != "{}" {
					t.Errorf("%s = %s", name, got)
				}
			}
			if _, err := os.Lstat(filepath.Join(base, "nothing.json")); err == nil {
				t.Error("written through the dangling link")
			}
		})
	}
}
