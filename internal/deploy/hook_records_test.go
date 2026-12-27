package deploy

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func stopAfter(disk memoryHooks, writes int) stoppingHooks { return stoppingHooks{disk, &writes} }

func codexHook(t *testing.T, source, command string) HookEntry {
	t.Helper()
	return hookOf(t, codexHooksPath, source, "Stop", commandHook(command))
}

func removeAll(string, string) bool { return false }

func count(t *testing.T, disk memoryHooks, text string, want int) {
	t.Helper()
	if got := strings.Count(string(disk[codexHooksPath]), text); got != want {
		t.Errorf("%d of %q, want %d:\n%s", got, text, want, disk[codexHooksPath])
	}
}

func TestReconcileHooks_StoppedAnywhereThenRemoved(t *testing.T) {
	for _, user := range []string{"", "{}", `{"env":{"X":"mine"}}`, `{"hooks":{}}`, "{\n  \"hooks\": {\n    \"Stop\": []\n  }\n}\n", `{"hooks":{"Stop":[` + commandHook("echo user") + `]}}`} {
		for installed := range 4 {
			for removed := range 4 {
				disk := memoryHooks{}
				if user != "" {
					disk[codexHooksPath] = []byte(user)
				}
				entries := []HookEntry{codexHook(t, "acme/a", "echo a")}
				var lock map[string]map[string]string
				if out := reconcileHooks(stopAfter(disk, installed), HookRequest{Entries: entries, Keep: removeAll}); out.Err == nil {
					lock = out.Recorded
				} else if !errors.Is(out.Err, errStopped) {
					t.Fatal(out.Err)
				}
				reconcileHooks(stopAfter(disk, removed), HookRequest{Recorded: lock, Keep: removeAll})
				out := reconcileHooks(disk, HookRequest{Recorded: lock, Keep: removeAll})
				if got := string(disk[codexHooksPath]); got != user || disk[codexSidecarPath] != nil || len(out.Recorded) > 0 {
					t.Errorf("%q, install stopped after %d writes, uninstall after %d: left %q and %q, records %v", user, installed, removed, got, disk[codexSidecarPath], out.Recorded)
				}
			}
		}
	}
}

func TestReconcileHooks_AnEditedRecordRemovesNothing(t *testing.T) {
	user := `{"hooks":{"Stop":[` + commandHook("echo user") + `]}}`
	disk := memoryHooks{codexHooksPath: []byte(user)}
	lock := reconcileHooks(disk, HookRequest{Entries: []HookEntry{codexHook(t, "acme/a", "echo a")}}).Recorded
	disk[codexSidecarPath] = []byte(strings.Replace(string(disk[codexSidecarPath]), "echo a", "echo user", 1))
	out := reconcileHooks(disk, HookRequest{Recorded: lock, Keep: removeAll})
	count(t, disk, "echo user", 1)
	count(t, disk, "echo a", 1)
	if text := strings.Join(out.Diags, "\n"); !strings.Contains(text, "acme/a") || !strings.Contains(text, codexHooksPath) || !strings.Contains(text, "by hand") {
		t.Errorf("diags %q", out.Diags)
	}
}

func TestReconcileHooks_AnEditedRecordTakesNoHookOfAnother(t *testing.T) {
	disk := memoryHooks{}
	entries := []HookEntry{codexHook(t, "acme/a", "echo a"), codexHook(t, "acme/b", "echo b")}
	lock := reconcileHooks(disk, HookRequest{Entries: entries}).Recorded
	disk[codexSidecarPath] = []byte(strings.Replace(string(disk[codexSidecarPath]), "echo b", "echo a", 1))
	reconcileHooks(disk, HookRequest{Recorded: lock, Keep: func(_, source string) bool { return source == "acme/b" }})
	count(t, disk, "echo a", 0)
	count(t, disk, "echo b", 1)
}

func TestReconcileHooks_AMissingRecordIsMadeAgain(t *testing.T) {
	entries := []HookEntry{codexHook(t, "acme/a", "echo a"), codexHook(t, "acme/b", "echo b")}
	for name, lose := range map[string]func(disk memoryHooks){
		"the whole file": func(disk memoryHooks) { delete(disk, codexSidecarPath) },
		"one source": func(disk memoryHooks) {
			top := objectOf(t, string(disk[codexSidecarPath])).(*orderedObject)
			top.set("Stop", slices.DeleteFunc(top.vals["Stop"].([]any), func(item any) bool { return item.(*orderedObject).vals[hookSourceKey] == "acme/a" }))
			disk[codexSidecarPath], _ = encodeHookFile(top)
		},
	} {
		for _, scoped := range []bool{false, true} {
			disk := memoryHooks{codexHooksPath: []byte(`{"env":1}`)}
			lock := reconcileHooks(disk, HookRequest{Entries: entries}).Recorded
			lose(disk)
			if scoped {
				lock = reconcileHooks(disk, HookRequest{Entries: entries[:1], Recorded: lock, Keep: func(_, source string) bool { return source != "acme/a" }}).Recorded
			}
			out := reconcileHooks(disk, HookRequest{Entries: entries, Recorded: lock})
			count(t, disk, "echo a", 1)
			count(t, disk, "echo b", 1)
			if len(out.Diags) > 0 {
				t.Errorf("%s: %q", name, out.Diags)
			}
			if v := checkHooks(disk, out.Recorded); len(v) > 0 {
				t.Errorf("%s: %+v", name, v)
			}
			reconcileHooks(disk, HookRequest{Recorded: out.Recorded, Keep: removeAll})
			count(t, disk, "echo", 0)
		}
	}
}

func TestReconcileHooks_SaysWhenItTakesAHookOnItsContentAlone(t *testing.T) {
	disk := memoryHooks{codexHooksPath: []byte(`{"hooks":{"Stop":[` + commandHook("echo b") + `]}}`)}
	lock := reconcileHooks(disk, HookRequest{Entries: []HookEntry{codexHook(t, "acme/a", "echo a")}}).Recorded
	delete(disk, codexSidecarPath)
	out := reconcileHooks(disk, HookRequest{Entries: []HookEntry{codexHook(t, "acme/a", "echo b")}, Recorded: lock})
	count(t, disk, "echo b", 1)
	if !strings.Contains(strings.Join(out.Diags, "\n"), "as the package's") {
		t.Errorf("diags %q", out.Diags)
	}
}

func TestCheckHooks_AMissingSourceIsNotOnDisk(t *testing.T) {
	disk := memoryHooks{}
	lock := reconcileHooks(disk, HookRequest{Entries: []HookEntry{codexHook(t, "acme/a", "echo a")}}).Recorded
	disk[codexSidecarPath] = []byte(`{"Stop":[]}`)
	if v := checkHooks(disk, lock); len(v) != 1 || !v[0].Missing {
		t.Errorf("violations %+v", v)
	}
}

func TestReconcileHooks_AKeyGivenTwice(t *testing.T) {
	entries := []HookEntry{codexHook(t, "acme/a", "echo a")}
	for _, text := range []string{
		`{"hooks":{},"hooks":{}}`, `{"hooks":{"Stop":[],"Stop":[]}}`, `{"env":{"a":1,"\u0061":2}}`,
		`{"hooks":{"Stop":[{"hooks":[{"command":"x","command":"y"}]}]}}`,
	} {
		for _, rel := range []string{codexHooksPath, codexSidecarPath} {
			disk := memoryHooks{}
			lock := reconcileHooks(disk, HookRequest{Entries: entries}).Recorded
			disk[rel] = []byte(text)
			before := [2]string{string(disk[codexHooksPath]), string(disk[codexSidecarPath])}
			for _, req := range []HookRequest{{Entries: entries, Recorded: lock}, {Recorded: lock, Keep: removeAll}} {
				out := reconcileHooks(disk, req)
				if after := [2]string{string(disk[codexHooksPath]), string(disk[codexSidecarPath])}; after != before {
					t.Errorf("%s = %s: became %q", rel, text, after)
				}
				if out.Err != nil || len(out.Blocked) != 1 || out.Recorded[codexHooksPath]["acme/a"] != lock[codexHooksPath]["acme/a"] || !strings.Contains(strings.Join(out.Diags, "\n"), "twice") {
					t.Errorf("%s = %s: %+v", rel, text, out)
				}
			}
		}
	}
}

func TestReconcileHooks_SettingsRecordedWholeKeepTheRest(t *testing.T) {
	const config = ".claude/settings.json"
	for _, command := range []string{"echo a", "echo new"} {
		text := `{"env":{"X":"mine"},"hooks":{"Stop":[{"matcher":"*","hooks":[{"type":"command","command":"echo a"}]}]},"permissions":{"allow":["Bash"]}}`
		disk := memoryHooks{config: []byte(text)}
		entry := hookOf(t, config, "acme/a", "Stop", `{"matcher":"*","hooks":[{"type":"command","command":"`+command+`"}]}`)
		whole := map[string][]WrittenHookFile{config: {{Source: "acme/a", Hash: lockfile.HashBytes([]byte(text))}}}
		out := reconcileHooks(disk, HookRequest{Entries: []HookEntry{entry}, Whole: whole})
		got := string(disk[config])
		if strings.Count(got, "echo") != 1 || !strings.Contains(got, command) || !strings.Contains(got, `"env":{"X":"mine"}`) || !strings.Contains(got, `"permissions":{"allow":["Bash"]}`) {
			t.Errorf("%s", got)
		}
		reconcileHooks(disk, HookRequest{Recorded: out.Recorded, Keep: removeAll})
		if got := string(disk[config]); got != `{"env":{"X":"mine"},"permissions":{"allow":["Bash"]}}` {
			t.Errorf("after uninstall: %s", got)
		}
	}
}

func TestHookEntries_ReservedEventIsNotInstalled(t *testing.T) {
	c, _ := hookConfigOf("claude")
	entries, warnings, err := c.entriesOf(Primitive{Name: "h", DepKey: "acme/a"}, "acme/a",
		[]byte(`{"hooks":{"_apm_created":[`+commandHook("echo a")+`],"_apm_written":[`+commandHook("echo b")+`],"Stop":[`+commandHook("echo c")+`]}}`), nil)
	if err != nil || len(entries) != 1 || entries[0].Event != "Stop" {
		t.Fatalf("%v %v", entries, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "_apm_created, _apm_written") {
		t.Errorf("warnings %q", warnings)
	}
}

func TestReconcileHooks_AnEarlierRecordWithTheHooksInAnotherOrder(t *testing.T) {
	config := func(commands ...string) []byte {
		items := make([]string, len(commands))
		for i, command := range commands {
			items[i] = commandHook("echo " + command)
		}
		return []byte(`{"hooks":{"Stop":[` + strings.Join(items, ",") + `]}}`)
	}
	install := func(disk memoryHooks, lock map[string]map[string]string, command string) map[string]map[string]string {
		entries := []HookEntry{codexHook(t, "acme/one", "echo "+command), codexHook(t, "acme/two", "echo two")}
		return reconcileHooks(disk, HookRequest{Entries: entries, Recorded: lock}).Recorded
	}
	ofThisProject := func() (memoryHooks, map[string]map[string]string) {
		disk := memoryHooks{codexHooksPath: config("a")}
		lock := install(disk, install(disk, nil, "a"), "b")
		earlier := disk[codexSidecarPath]
		lock = install(disk, lock, "a")
		disk[codexHooksPath], disk[codexSidecarPath] = config("b", "a", "two"), earlier
		return disk, lock
	}
	ofAnotherProject := func() (memoryHooks, map[string]map[string]string) {
		other, disk := memoryHooks{codexHooksPath: config("a")}, memoryHooks{codexHooksPath: config("b")}
		install(other, install(other, nil, "a"), "b")
		lock := install(disk, nil, "a")
		disk[codexSidecarPath] = other[codexSidecarPath]
		return disk, lock
	}
	for name, start := range map[string]func() (memoryHooks, map[string]map[string]string){"an earlier one": ofThisProject, "another project's": ofAnotherProject} {
		for _, installed := range []bool{false, true} {
			disk, lock := start()
			req := HookRequest{Recorded: lock, Keep: func(_, source string) bool { return source == "acme/two" }}
			if installed {
				req = HookRequest{Recorded: lock, Entries: []HookEntry{codexHook(t, "acme/one", "echo a"), codexHook(t, "acme/two", "echo two")}}
			}
			out := reconcileHooks(disk, req)
			for _, command := range []string{"echo b", "echo a", "echo two"} {
				count(t, disk, command, 1)
			}
			if text := strings.Join(out.Diags, "\n"); !installed && !strings.Contains(text, "cannot tell which hooks") {
				t.Errorf("%s: diags %q", name, out.Diags)
			}
		}
	}
}

func TestReconcileHooks_AnEarlierRecordAfterTheLockMovedOn(t *testing.T) {
	disk := memoryHooks{}
	b, c := codexHook(t, "acme/b", "echo b"), codexHook(t, "acme/c", "echo c")
	lock := reconcileHooks(disk, HookRequest{Entries: []HookEntry{b, c}}).Recorded
	installed, earlier := disk[codexHooksPath], disk[codexSidecarPath]
	keepsB := func(_, source string) bool { return source == "acme/b" }
	lock = reconcileHooks(disk, HookRequest{Recorded: lock, Keep: keepsB}).Recorded
	count(t, disk, "echo c", 0)
	disk[codexHooksPath], disk[codexSidecarPath] = installed, earlier
	out := reconcileHooks(disk, HookRequest{Entries: []HookEntry{b}, Recorded: lock, Keep: removeAll})
	count(t, disk, "echo b", 1)
	count(t, disk, "echo c", 1)
	if !strings.Contains(strings.Join(out.Diags, "\n"), "came from acme/c and left them there") {
		t.Errorf("diags %q", out.Diags)
	}
}
