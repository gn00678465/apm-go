package deploy

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type memoryHooks map[string][]byte

func (m memoryHooks) read(rel string) ([]byte, bool, error) {
	data, ok := m[rel]
	return data, ok, nil
}

func (m memoryHooks) write(rel string, data []byte) error {
	m[rel] = slices.Clone(data)
	return nil
}

func (m memoryHooks) remove(rel string) error {
	delete(m, rel)
	return nil
}

var errStopped = errors.New("stopped")

type stoppingHooks struct {
	memoryHooks
	left *int
}

func (s stoppingHooks) step(do func() error) error {
	if *s.left == 0 {
		return errStopped
	}
	*s.left--
	return do()
}

func (s stoppingHooks) write(rel string, data []byte) error {
	return s.step(func() error { return s.memoryHooks.write(rel, data) })
}

func (s stoppingHooks) remove(rel string) error {
	return s.step(func() error { return s.memoryHooks.remove(rel) })
}

const codexSidecarPath = ".codex/apm-hooks.json"

type hookWorld struct {
	t        *testing.T
	r        *rand.Rand
	disk     memoryHooks
	lock     map[string]map[string]string
	packages map[string][]HookEntry
	user     map[string]int
	original string
	exact    bool
	stopped  bool
	edited   bool
	unsure   bool
	had      map[string]map[string]bool
	adopted  map[string]int
	serial   int
	history  []string
}

func (w *hookWorld) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nhistory:\n  %s\nconfig: %s\nsidecar: %s\nlock: %v", fmt.Sprintf(format, args...),
		strings.Join(w.history, "\n  "), w.disk[codexHooksPath], w.disk[codexSidecarPath], w.lock)
}

func (w *hookWorld) version() []HookEntry {
	var out []HookEntry
	for range w.r.IntN(4) {
		event := []string{"Stop", "PreToolUse", "New"}[w.r.IntN(3)]
		command := []string{"echo a", "echo b", "echo 你", "echo c"}[w.r.IntN(4)]
		out = append(out, hookOf(w.t, codexHooksPath, "", event, commandHook(command)))
	}
	return out
}

func (w *hookWorld) entries(sources ...string) []HookEntry {
	var out []HookEntry
	for _, source := range sources {
		for _, h := range w.packages[source] {
			h.Source, h.DepKey = source, source
			out = append(out, h)
		}
	}
	return uniqueHookEntries(out)
}

func (w *hookWorld) counts() map[string]int {
	edit, err := newJSONEdit(orEmptyFile(w.disk[codexHooksPath]))
	if err != nil {
		w.fail("%v", err)
	}
	out := map[string]int{}
	if events := edit.find("hooks"); events != nil {
		for _, event := range events.parts {
			for _, item := range canonicalItems(edit, event.value) {
				out[event.name+" "+item]++
			}
		}
	}
	return out
}

func orEmptyFile(data []byte) []byte {
	if data == nil {
		return []byte(emptyHookFile)
	}
	return data
}

func hookKey(h HookEntry) string { return h.Event + " " + canonicalJSON(h.entry) }

func (w *hookWorld) reconcile(name string, entries []HookEntry, keep func(source string) bool, installed []string) {
	for _, h := range entries {
		name += "; " + h.Source + " " + h.Event + " " + h.Commands()[0]
	}
	w.history = append(w.history, name)
	if os.Getenv("APM_HOOK_SEED") != "" {
		w.history = append(w.history, fmt.Sprintf("  user %v\n  had %v\n  have %v", w.user, w.had, w.counts()))
	}
	before := w.counts()
	w.remember(entries)
	left := -1
	if w.r.IntN(4) == 0 {
		left = w.r.IntN(4)
		w.history = append(w.history, fmt.Sprintf("stopped after %d writes", left))
	}
	out := reconcileHooks(stoppingHooks{w.disk, &left}, HookRequest{Entries: entries, Recorded: w.lock,
		Keep: func(_, source string) bool { return keep(source) }})
	w.noteTaken(out.Diags, entries)
	have := w.counts()
	for key, n := range w.user {
		if have[key] < n {
			w.fail("%s: a hook of the user is gone: %s", name, key)
		}
	}
	w.history = append(w.history, out.Diags...)
	if out.Err != nil {
		if !errors.Is(out.Err, errStopped) {
			w.fail("%s: %v", name, out.Err)
		}
		w.stopped = true
		return
	}
	if len(out.Blocked) > 0 {
		w.fail("%s: %q", name, out.Diags)
	}
	w.lock = out.Recorded
	least, most := maps.Clone(w.user), maps.Clone(w.user)
	for _, h := range entries {
		least[hookKey(h)]++
	}
	for _, h := range w.entries(installed...) {
		most[hookKey(h)]++
	}
	if !w.edited {
		least = most
	}
	for key := range least {
		short := least[key] - have[key]
		if short <= 0 {
			continue
		}
		if !w.unsure || have[key] != before[key] {
			w.fail("%s: %d of %s, want %d", name, have[key], key, least[key])
		}
		w.adopted[key] += short
		w.user[key] = max(0, w.user[key]-short)
		w.exact = false
	}
	for key, n := range have {
		extra := n - most[key]
		if extra <= 0 {
			continue
		}
		if allowed := w.adopted[key] + w.leftovers(key); extra > allowed || n > most[key]+before[key] {
			w.fail("%s: %d of %s, want %d and at most %d left behind", name, n, key, most[key], allowed)
		}
		w.adopted[key] = max(0, w.adopted[key]-extra)
		w.user[key] += extra
		w.exact = false
	}
	if len(entries) == len(w.entries(installed...)) {
		w.edited, w.unsure = false, false
		clear(w.had)
		clear(w.adopted)
	}
	w.remember(w.entries(installed...))
	w.stopped = false
}

func (w *hookWorld) noteTaken(diags []string, entries []HookEntry) {
	for _, d := range diags {
		w.unsure = w.unsure || strings.Contains(d, "cannot tell which hooks")
		for _, h := range entries {
			key := hookKey(h)
			if w.user[key] > 0 && strings.Contains(d, "came from "+h.Source+", so apm-go cannot tell which hooks are yours") {
				w.user[key]--
				w.adopted[key]++
				w.exact = false
			}
		}
	}
}

func (w *hookWorld) remember(entries []HookEntry) {
	for _, h := range entries {
		if w.had[h.Source] == nil {
			w.had[h.Source] = map[string]bool{}
		}
		w.had[h.Source][hookKey(h)] = true
	}
}

func (w *hookWorld) leftovers(key string) int {
	if !w.unsure {
		return 0
	}
	n := 0
	for source, keys := range w.had {
		if keys[key] && !slices.ContainsFunc(w.entries(source), func(h HookEntry) bool { return hookKey(h) == key }) {
			n++
		}
	}
	return n
}

func (w *hookWorld) installAll() {
	all := slices.Sorted(maps.Keys(w.packages))
	w.reconcile("install", w.entries(all...), func(string) bool { return false }, all)
}

func (w *hookWorld) editConfig(edit func(e *jsonEdit) error) {
	e, err := newJSONEdit(orEmptyFile(w.disk[codexHooksPath]))
	if err == nil {
		err = edit(e)
	}
	if err != nil {
		w.fail("%v", err)
	}
	w.disk[codexHooksPath], w.exact, w.edited = e.data, false, true
}

func (w *hookWorld) userAdds() {
	w.serial++
	command := "echo mine " + strconv.Itoa(w.serial)
	if !w.edited && !w.stopped && w.r.IntN(2) == 0 {
		command = "echo a"
	}
	event := []string{"Stop", "Mine"}[w.r.IntN(2)]
	w.history = append(w.history, "user adds "+command+" to "+event)
	h := hookOf(w.t, codexHooksPath, "", event, commandHook(command))
	w.editConfig(func(e *jsonEdit) error {
		if e.find("hooks") == nil {
			if err := e.insert(e.root, new("hooks"), newOrderedObject()); err != nil {
				return err
			}
		}
		if e.find("hooks", event) == nil {
			if err := e.insert(e.find("hooks"), &event, []any{}); err != nil {
				return err
			}
		}
		return e.insert(e.find("hooks", event), nil, h.entry)
	})
	w.user[hookKey(h)]++
}

func (w *hookWorld) userChangesAPackagesHook() {
	have := w.counts()
	for _, key := range slices.Sorted(maps.Keys(have)) {
		event, item, _ := strings.Cut(key, " ")
		if have[key] == 0 || w.user[key] > 0 {
			continue
		}
		w.serial++
		mine := hookOf(w.t, codexHooksPath, "", event, commandHook("echo edited "+strconv.Itoa(w.serial)))
		w.history = append(w.history, "user changes "+key)
		w.editConfig(func(e *jsonEdit) error {
			list := e.find("hooks", event)
			i := lastIndex(canonicalItems(e, list), item)
			return e.replace(list.parts[i].start, list.parts[i].value.end, canonicalJSON(mine.entry))
		})
		w.user[hookKey(mine)]++
		return
	}
}

func (w *hookWorld) userDeletesTheConfig() {
	w.history = append(w.history, "user deletes the config")
	delete(w.disk, codexHooksPath)
	w.user, w.original, w.edited = map[string]int{}, "", true
}

func (w *hookWorld) userTouchesTheSidecar() {
	data, ok := w.disk[codexSidecarPath]
	if !ok {
		return
	}
	if w.stopped {
		return
	}
	s, err := parseHookSidecar(data)
	if err != nil {
		w.fail("%v", err)
	}
	doc, err := decodeOrderedJSON(data)
	if err != nil {
		w.fail("%v", err)
	}
	top := doc.(*orderedObject)
	sources := slices.Sorted(maps.Keys(s.hashes()))
	switch pick := w.r.IntN(4); {
	case pick == 0:
		w.history = append(w.history, "user deletes the sidecar")
		delete(w.disk, codexSidecarPath)
		w.exact = false
		return
	case pick == 1:
		w.history = append(w.history, "user deletes "+hookWrittenKey)
		top.remove(hookWrittenKey)
	case len(sources) == 0:
		return
	case pick == 2:
		source := sources[w.r.IntN(len(sources))]
		w.history = append(w.history, "user deletes "+source+" from the sidecar")
		for _, event := range s.order {
			top.set(event, slices.DeleteFunc(top.vals[event].([]any), func(item any) bool { return item.(*orderedObject).vals[hookSourceKey] == source }))
		}
	default:
		event := s.order[w.r.IntN(len(s.order))]
		items := top.vals[event].([]any)
		if len(items) == 0 {
			return
		}
		i := w.r.IntN(len(items))
		to := []string{"echo a", "echo b", "echo mine 1"}[w.r.IntN(3)]
		w.history = append(w.history, "user makes an entry of the sidecar "+to)
		entry := objectOf(w.t, commandHook(to)).(*orderedObject)
		entry.set(hookSourceKey, items[i].(*orderedObject).vals[hookSourceKey])
		items[i] = entry
	}
	if w.disk[codexSidecarPath], err = encodeHookFile(top); err != nil {
		w.fail("%v", err)
	}
}

func (w *hookWorld) step() {
	names := []string{"acme/a", "acme/b", "acme/c"}
	name := names[w.r.IntN(len(names))]
	others := func(source string) bool { return source != name }
	switch w.r.IntN(10) {
	case 0, 1, 2:
		w.packages[name] = w.version()
		w.installAll()
	case 3:
		w.installAll()
	case 4, 5:
		if w.stopped {
			w.installAll()
			return
		}
		if w.r.IntN(2) == 0 {
			w.packages[name] = w.version()
		}
		w.reconcile("install "+name, w.entries(name), others, slices.Sorted(maps.Keys(w.packages)))
		if w.packages[name] == nil {
			delete(w.packages, name)
		}
	case 6:
		if w.stopped {
			w.installAll()
			return
		}
		delete(w.packages, name)
		w.reconcile("uninstall "+name, nil, others, slices.Sorted(maps.Keys(w.packages)))
	case 7:
		w.userAdds()
	case 8:
		if w.r.IntN(4) == 0 {
			w.userDeletesTheConfig()
		} else {
			w.userChangesAPackagesHook()
		}
	case 9:
		w.userTouchesTheSidecar()
	}
}

func (w *hookWorld) uninstallAll() {
	clear(w.packages)
	for range 20 {
		w.reconcile("uninstall all", nil, func(string) bool { return false }, nil)
		if len(w.lock) == 0 && !w.stopped {
			break
		}
	}
	if len(w.lock) != 0 || w.disk[codexSidecarPath] != nil {
		w.fail("something is left")
	}
	if w.exact && string(w.disk[codexHooksPath]) != w.original {
		w.fail("the file is not as it was before the first install:\n%q\nwant\n%q", w.disk[codexHooksPath], w.original)
	}
}

func hookHistories(t *testing.T) int {
	n := 1600
	if text := os.Getenv("APM_HOOK_HISTORIES"); text != "" {
		var err error
		if n, err = strconv.Atoi(text); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

func TestReconcileHooks_AnyHistory(t *testing.T) {
	const shards = 8
	n := hookHistories(t) / shards
	first, last := 0, n
	if text := os.Getenv("APM_HOOK_SEED"); text != "" {
		first, _ = strconv.Atoi(text)
		last = first + 1
	}
	for shard := range shards {
		t.Run(strconv.Itoa(shard), func(t *testing.T) {
			t.Parallel()
			exact := 0
			for seed := first; seed < last; seed++ {
				r := rand.New(rand.NewPCG(uint64(shard), uint64(seed)))
				w := &hookWorld{t: t, r: r, disk: memoryHooks{}, packages: map[string][]HookEntry{}, had: map[string]map[string]bool{}, adopted: map[string]int{}, exact: true}
				w.history = append(w.history, fmt.Sprintf("shard %d seed %d", shard, seed))
				if r.IntN(4) > 0 {
					w.original = randomHookFile(r)
					w.disk[codexHooksPath] = []byte(w.original)
				}
				w.user = w.counts()
				for range 1 + r.IntN(12) {
					w.step()
				}
				w.uninstallAll()
				if w.exact {
					exact++
				}
			}
			t.Logf("%d histories, %d of them compared byte for byte", n, exact)
		})
	}
}
