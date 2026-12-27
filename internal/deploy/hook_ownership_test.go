package deploy

import (
	"bytes"
	"encoding/json"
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

	configs   []savedConfig
	sidecars  [][]byte
	locks     []savedLock
	listed    map[string][]string
	past      map[string][][]HookEntry
	ever      map[string]bool
	moments   map[string][]map[string]int
	changing  map[string]map[string]bool
	swapped   bool
	oldLock   bool
	twice     bool
	proven    map[string]map[string]bool
	ownFile   bool
	undecided bool
}

type savedConfig struct {
	data []byte
	user map[string]int
}

type savedLock struct {
	hashes map[string]map[string]string
	listed map[string][]string
}

type watchedHooks struct {
	memoryHooks
	wrote func()
}

func (s watchedHooks) write(rel string, data []byte) error {
	defer s.wrote()
	return s.memoryHooks.write(rel, data)
}

func (s watchedHooks) remove(rel string) error {
	defer s.wrote()
	return s.memoryHooks.remove(rel)
}

func (w *hookWorld) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nhistory:\n  %s\nconfig: %s\nsidecar: %s\nlock: %v", fmt.Sprintf(format, args...),
		strings.Join(w.history, "\n  "), w.disk[codexHooksPath], w.disk[codexSidecarPath], w.lock)
}

var packageCommands = []string{"echo a", "echo b", "echo 你", "echo c"}

func (w *hookWorld) nextVersion(name string) []HookEntry {
	if past := w.past[name]; len(past) > 0 && w.r.IntN(2) == 0 {
		return past[w.r.IntN(len(past))]
	}
	next := w.version()
	w.past[name] = append(w.past[name], next)
	return next
}

func (w *hookWorld) version() []HookEntry {
	var out []HookEntry
	for range w.r.IntN(4) {
		event := []string{"Stop", "PreToolUse", "New"}[w.r.IntN(3)]
		command := packageCommands[w.r.IntN(len(packageCommands))]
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

func (w *hookWorld) remember(entries []HookEntry) {
	for _, h := range entries {
		if w.had[h.Source] == nil {
			w.had[h.Source] = map[string]bool{}
		}
		w.had[h.Source][hookKey(w.t, h)] = true
	}
}

func (w *hookWorld) leftovers(key string, recorded map[string][]string, proven map[string]map[string]bool) int {
	if !w.unsure {
		return 0
	}
	n := 0
	for source, keys := range w.had {
		if keys[key] && (recorded[source] == nil || (w.oldLock || w.swapped) && proven[source] != nil && !proven[source][key] || !slices.ContainsFunc(w.entries(source), func(h HookEntry) bool { return hookKey(w.t, h) == key })) {
			n++
		}
	}
	if w.twice {
		return 2 * n
	}
	return n
}

func plainJSON(t *testing.T, val any) string {
	t.Helper()
	data, err := json.Marshal(val)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readPlain(t *testing.T, data []byte, into any) {
	t.Helper()
	if data == nil {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
}

func hooksInOrder(t *testing.T, config []byte) map[string][]string {
	t.Helper()
	var doc struct{ Hooks map[string][]any }
	readPlain(t, config, &doc)
	out := map[string][]string{}
	for event, items := range doc.Hooks {
		for _, item := range items {
			out[event] = append(out[event], plainJSON(t, item))
		}
	}
	return out
}

func listedBySource(t *testing.T, sidecar []byte) map[string][]string {
	t.Helper()
	var doc map[string][]any
	readPlain(t, sidecar, &doc)
	out := map[string][]string{}
	for event, items := range doc {
		for _, item := range items {
			entry, ok := item.(map[string]any)
			if !ok || strings.HasPrefix(event, "_apm_") {
				continue
			}
			source := entry["_apm_source"].(string)
			delete(entry, "_apm_source")
			out[source] = append(out[source], event+" "+plainJSON(t, entry))
		}
	}
	for _, items := range out {
		slices.Sort(items)
	}
	return out
}

func plannedBySource(t *testing.T, entries []HookEntry) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, h := range entries {
		out[h.Source] = append(out[h.Source], hookKey(t, h))
	}
	for _, items := range out {
		slices.Sort(items)
	}
	return out
}

func hookKey(t *testing.T, h HookEntry) string {
	t.Helper()
	var entry any
	readPlain(t, []byte(canonicalJSON(h.entry)), &entry)
	return h.Event + " " + plainJSON(t, entry)
}

func (w *hookWorld) counts() map[string]int {
	out := map[string]int{}
	for event, items := range hooksInOrder(w.t, w.disk[codexHooksPath]) {
		for _, item := range items {
			out[event+" "+item]++
		}
	}
	return out
}

func (w *hookWorld) files(disk memoryHooks, listed map[string][]string) string {
	if listed == nil {
		listed = map[string][]string{}
	}
	return plainJSON(w.t, hooksInOrder(w.t, disk[codexHooksPath])) + "\n" + string(disk[codexSidecarPath]) + "\n" + plainJSON(w.t, listed)
}

func (w *hookWorld) pass(files string, user map[string]int) {
	user = maps.Clone(user)
	maps.DeleteFunc(user, func(_ string, n int) bool { return n == 0 })
	if !slices.ContainsFunc(w.moments[files], func(other map[string]int) bool { return maps.Equal(other, user) }) {
		w.moments[files] = append(w.moments[files], user)
	}
}

func (w *hookWorld) save() {
	w.configs = append(w.configs, savedConfig{slices.Clone(w.disk[codexHooksPath]), maps.Clone(w.user)})
	w.sidecars = append(w.sidecars, slices.Clone(w.disk[codexSidecarPath]))
	w.locks = append(w.locks, savedLock{w.lock, w.listed})
}

func (w *hookWorld) watch(disk memoryHooks, req HookRequest, listed map[string][]string) (out *HookOutcome, after map[string][]string, passed []string) {
	disk = maps.Clone(disk)
	before := listedBySource(w.t, disk[codexSidecarPath])
	var halfway []string
	out = reconcileHooks(watchedHooks{disk, func() {
		passed = append(passed, w.files(disk, listed))
		halfway = append(halfway, string(disk[codexSidecarPath]))
	}}, req)
	if out.Err != nil || len(out.Blocked) > 0 {
		w.fail("%v %v", out.Err, out.Diags)
	}
	now, planned := listedBySource(w.t, disk[codexSidecarPath]), plannedBySource(w.t, req.Entries)
	after = map[string][]string{}
	for source, record := range out.Recorded[codexHooksPath] {
		switch {
		case planned[source] != nil:
			after[source] = planned[source]
		case record == req.Recorded[codexHooksPath][source]:
			after[source] = listed[source]
		default:
			after[source] = now[source]
		}
	}
	changing := map[string]bool{}
	for source := range before {
		changing[source] = !slices.Equal(before[source], now[source])
	}
	for source := range now {
		changing[source] = !slices.Equal(before[source], now[source])
	}
	for _, sidecar := range halfway {
		w.changing[sidecar] = changing
	}
	w.changing[string(disk[codexSidecarPath])] = map[string]bool{}
	return out, after, append(passed, w.files(disk, after))
}

func (w *hookWorld) mayTake(entries []HookEntry, diags []string) (take map[string][]string, alike map[string]int) {
	take, alike = map[string][]string{}, map[string]int{}
	sidecar := w.disk[codexSidecarPath]
	changing, written := w.changing[string(sidecar)]
	for source, items := range listedBySource(w.t, sidecar) {
		alone := len(w.listed) == 0 && (written || !strings.Contains(string(sidecar), "_apm_written"))
		if !changing[source] && (alone || slices.Equal(items, w.listed[source])) {
			take[source] = items
		}
	}
	for source, items := range plannedBySource(w.t, entries) {
		warned := slices.ContainsFunc(diags, func(d string) bool {
			return strings.Contains(d, "came from "+source+", so apm-go cannot tell which hooks are yours")
		})
		if warned || take[source] == nil && w.listed[source] != nil && slices.Equal(items, w.listed[source]) {
			take[source] = items
			for _, key := range items {
				alike[key]++
			}
		}
	}
	return take, alike
}

func (w *hookWorld) shareWhatIsLeft(take map[string][]string) {
	left := w.counts()
	for _, items := range take {
		for _, key := range items {
			left[key]--
		}
	}
	for key, n := range w.user {
		if less := n - max(0, left[key]); less > 0 {
			w.history = append(w.history, fmt.Sprintf("too few are left, so %d of the package: %s", less, key))
			w.user[key] -= less
			w.adopted[key] += less
			w.exact = false
		}
	}
}

func (w *hookWorld) reconcile(name string, entries []HookEntry, keep func(source string) bool, installed []string) {
	if w.undecided {
		return
	}
	mine := maps.Clone(w.user)
	maps.DeleteFunc(mine, func(_ string, n int) bool { return n == 0 })
	seen := w.moments[w.files(w.disk, w.listed)]
	if slices.ContainsFunc(seen, func(user map[string]int) bool { return !maps.Equal(user, mine) }) {
		w.undecided = true
		return
	}
	defer w.save()
	for _, h := range entries {
		name += "; " + h.Source + " " + h.Event + " " + h.Commands()[0].Text
		w.ever[hookKey(w.t, h)] = true
	}
	w.history = append(w.history, name)
	if os.Getenv("APM_HOOK_SEED") != "" {
		w.history = append(w.history, fmt.Sprintf("  user %v\n  had %v\n  have %v", w.user, w.had, w.counts()))
	}
	req := HookRequest{Entries: entries, Recorded: w.lock, Keep: func(_, source string) bool { return keep(source) }}
	planned, listed, passed := w.watch(w.disk, req, w.listed)
	take, alike := w.mayTake(entries, planned.Diags)
	w.shareWhatIsLeft(take)
	for _, files := range passed {
		w.pass(files, w.user)
	}
	recorded, proven := w.listed, map[string]map[string]bool{}
	if len(seen) > 0 {
		take = listedBySource(w.t, w.disk[codexSidecarPath])
	}
	for source, items := range take {
		proven[source] = map[string]bool{}
		for _, key := range items {
			proven[source][key] = w.proven[source] == nil || w.proven[source][key]
		}
	}
	lockAgrees := maps.EqualFunc(listedBySource(w.t, w.disk[codexSidecarPath]), w.listed, slices.Equal)
	w.ownFile = w.ownFile && !(w.swapped && lockAgrees)
	ownFile := w.ownFile && w.disk[codexHooksPath] != nil
	before := w.counts()
	w.remember(entries)
	left := -1
	if w.r.IntN(4) == 0 {
		left = w.r.IntN(4)
		w.history = append(w.history, fmt.Sprintf("stopped after %d writes", left))
	}
	out := reconcileHooks(stoppingHooks{w.disk, &left}, req)
	w.unsure = w.unsure || strings.Contains(strings.Join(out.Diags, "\n"), "cannot tell which hooks")
	have := w.counts()
	for key, n := range w.user {
		if have[key] < n {
			w.fail("%s: a hook of the user is gone: %s", name, key)
		}
	}
	w.history = append(w.history, out.Diags...)
	if ownFile && w.disk[codexHooksPath] == nil {
		w.fail("%s: the file of the user is gone", name)
	}
	if out.Err != nil {
		if !errors.Is(out.Err, errStopped) {
			w.fail("%s: %v", name, out.Err)
		}
		w.stopped, w.twice, w.proven = true, w.twice || w.unsure, proven
		return
	}
	if len(out.Blocked) > 0 {
		w.fail("%s: %q", name, out.Diags)
	}
	w.lock, w.listed = out.Recorded, listed
	least, most := maps.Clone(w.user), maps.Clone(w.user)
	for _, h := range entries {
		least[hookKey(w.t, h)]++
	}
	for _, h := range w.entries(installed...) {
		most[hookKey(w.t, h)]++
	}
	if !w.edited {
		least = most
	}
	for key, n := range least {
		if have[key] < n-alike[key] {
			w.fail("%s: %d of %s, want %d", name, have[key], key, n)
		}
		w.edited = w.edited || have[key] < n
	}
	for key, n := range have {
		extra := n - most[key]
		if extra <= 0 {
			continue
		}
		if allowed := w.adopted[key] + w.leftovers(key, recorded, proven); extra > allowed || n > most[key]+before[key] {
			w.fail("%s: %d of %s, want %d and at most %d left behind", name, n, key, most[key], allowed)
		}
		w.adopted[key] = max(0, w.adopted[key]-extra)
		w.user[key] += extra
		w.exact = false
	}
	if len(entries) == len(w.entries(installed...)) {
		w.edited, w.unsure, w.swapped, w.oldLock, w.twice, w.proven = false, false, false, false, false, nil
		clear(w.had)
		clear(w.adopted)
	}
	w.remember(w.entries(installed...))
	w.stopped = false
}

func (w *hookWorld) installAll() {
	all := slices.Sorted(maps.Keys(w.packages))
	w.reconcile("install", w.entries(all...), func(string) bool { return false }, all)
}

func (w *hookWorld) editConfig(edit func(e *jsonEdit) error) {
	data := w.disk[codexHooksPath]
	if data == nil {
		data = []byte("{}\n")
	}
	e, err := newJSONEdit(data)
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
	if w.r.IntN(2) == 0 {
		command = packageCommands[w.r.IntN(len(packageCommands))]
	}
	event := []string{"Stop", "Mine"}[w.r.IntN(2)]
	w.userAppends(event, plainJSON(w.t, map[string]any{"hooks": []any{map[string]string{"type": "command", "command": command}}}))
}

func (w *hookWorld) userAppends(event, item string) {
	w.history = append(w.history, "user adds "+item+" to "+event)
	entry, err := decodeOrderedJSON([]byte(item))
	if err != nil {
		w.fail("%v", err)
	}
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
		return e.insert(e.find("hooks", event), nil, entry)
	})
	w.user[event+" "+item]++
}

func (w *hookWorld) userWritesTheHookOfAPackage() {
	hooks := hooksInOrder(w.t, w.disk[codexHooksPath])
	type place struct {
		event, to string
		at        int
	}
	var places []place
	for _, event := range slices.Sorted(maps.Keys(hooks)) {
		for i, item := range hooks[event] {
			for _, key := range slices.Sorted(maps.Keys(w.ever)) {
				if to, same := strings.CutPrefix(key, event+" "); same && w.user[event+" "+item] > 0 && to != item {
					places = append(places, place{event, to, i})
				}
			}
		}
	}
	if len(places) == 0 {
		return
	}
	p := places[w.r.IntN(len(places))]
	w.userWrites(p.event, p.at, p.to)
}

func (w *hookWorld) userWrites(event string, at int, to string) {
	from := hooksInOrder(w.t, w.disk[codexHooksPath])[event][at]
	w.history = append(w.history, fmt.Sprintf("user changes hook %d of %s from %s to %s", at, event, from, to))
	w.editConfig(func(e *jsonEdit) error {
		part := e.find("hooks", event).parts[at]
		return e.replace(part.start, part.value.end, to)
	})
	w.user[event+" "+from]--
	w.user[event+" "+to]++
}

func (w *hookWorld) userWritesTheHooksOfAnEarlierRecord(then int) {
	w.swapSidecar("an earlier one", w.sidecars[then])
	wanted := hooksInOrder(w.t, w.configs[then].data)
	for _, event := range slices.Sorted(maps.Keys(wanted)) {
		missing, have := slices.Clone(wanted[event]), hooksInOrder(w.t, w.disk[codexHooksPath])[event]
		var spare []int
		mine := maps.Clone(w.user)
		for _, i := range w.r.Perm(len(have)) {
			if at := slices.Index(missing, have[i]); at >= 0 {
				missing = slices.Delete(missing, at, at+1)
			} else if mine[event+" "+have[i]] > 0 {
				mine[event+" "+have[i]]--
				spare = append(spare, i)
			}
		}
		for i, item := range missing {
			if i < len(spare) {
				w.userWrites(event, spare[i], item)
			} else {
				w.userAppends(event, item)
			}
		}
	}
}

func (w *hookWorld) userReturnsToAnEarlierRecord(name string) {
	if w.stopped || w.undecided {
		return
	}
	then := len(w.sidecars) - 1
	if w.packages[name] != nil && w.r.IntN(2) == 0 {
		delete(w.packages, name)
		w.installAll()
	} else {
		first, second := w.nextVersion(name), w.nextVersion(name)
		w.packages[name] = first
		w.installAll()
		if len(first) > 0 {
			h := first[w.r.IntN(len(first))]
			w.userAppends(h.Event, strings.TrimPrefix(hookKey(w.t, h), h.Event+" "))
		}
		w.packages[name] = second
		w.installAll()
		then = len(w.sidecars) - 1
		w.packages[name] = first
		w.installAll()
	}
	if !w.stopped && !w.undecided && len(w.listed) > 0 {
		w.userWritesTheHooksOfAnEarlierRecord(then)
	}
}

func (w *hookWorld) userReorders() {
	hooks := hooksInOrder(w.t, w.disk[codexHooksPath])
	var events []string
	for _, event := range slices.Sorted(maps.Keys(hooks)) {
		if len(hooks[event]) > 1 {
			events = append(events, event)
		}
	}
	if len(events) == 0 {
		return
	}
	event := events[w.r.IntN(len(events))]
	i := w.r.IntN(len(hooks[event]) - 1)
	w.history = append(w.history, fmt.Sprintf("user swaps the hooks %d and %d of %s", i, i+1, event))
	w.editConfig(func(e *jsonEdit) error {
		first, second := e.find("hooks", event).parts[i], e.find("hooks", event).parts[i+1]
		between := string(e.data[first.value.end:second.start])
		return e.replace(first.start, second.value.end, hooks[event][i+1]+between+hooks[event][i])
	})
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
		at := slices.Index(hooksInOrder(w.t, w.disk[codexHooksPath])[event], item)
		w.history = append(w.history, "user changes "+key)
		w.editConfig(func(e *jsonEdit) error {
			part := e.find("hooks", event).parts[at]
			return e.replace(part.start, part.value.end, canonicalJSON(mine.entry))
		})
		w.user[hookKey(w.t, mine)]++
		return
	}
}

func (w *hookWorld) userDeletesTheConfig() {
	w.history = append(w.history, "user deletes the config")
	delete(w.disk, codexHooksPath)
	w.user, w.original, w.edited, w.ownFile = map[string]int{}, "", true, false
}

func (w *hookWorld) swaps() {
	recorded := len(w.lock[codexHooksPath]) > 0
	switch pick := w.r.IntN(9); {
	case pick == 0 && len(w.configs) > 0:
		old := w.configs[w.r.IntN(len(w.configs))]
		w.history = append(w.history, "the config is an earlier one: "+string(old.data))
		w.disk[codexHooksPath] = slices.Clone(old.data)
		if old.data == nil {
			delete(w.disk, codexHooksPath)
		}
		w.user, w.edited, w.exact, w.unsure, w.ownFile = maps.Clone(old.user), true, false, true, false
		for key, n := range w.counts() {
			w.adopted[key] += n - w.user[key]
		}
	case pick == 1 && len(w.locks) > 0:
		old := w.locks[w.r.IntN(len(w.locks))]
		if len(old.listed) == 0 && (w.swapped || !strings.Contains(string(w.disk[codexSidecarPath]), hookWrittenKey)) {
			return
		}
		w.history = append(w.history, fmt.Sprintf("the lock is an earlier one: %v", old.listed))
		w.lock, w.listed, w.edited, w.exact, w.unsure, w.oldLock = old.hashes, old.listed, true, false, true, true
	case pick == 2 && recorded && len(w.sidecars) > 0:
		w.swapSidecar("an earlier one", w.sidecars[w.r.IntN(len(w.sidecars))])
	case pick == 3 && recorded:
		w.swapSidecar("the one of another project", w.anotherProject())
	case pick >= 6 && recorded && len(w.sidecars) > 0:
		w.userWritesTheHooksOfAnEarlierRecord(w.r.IntN(len(w.sidecars)))
	case pick >= 4:
		w.userChangesCreated()
	}
}

func (w *hookWorld) swapSidecar(what string, data []byte) {
	w.history = append(w.history, "the sidecar is "+what+": "+string(data))
	if delete(w.disk, codexSidecarPath); data != nil {
		w.disk[codexSidecarPath] = slices.Clone(data)
	}
	w.edited, w.exact, w.unsure, w.swapped = true, false, true, true
}

func (w *hookWorld) anotherProject() []byte {
	disk := memoryHooks{}
	if w.r.IntN(2) == 0 {
		disk[codexHooksPath] = []byte(randomHookFile(w.r))
	}
	user := (&hookWorld{t: w.t, disk: disk}).counts()
	var lock map[string]map[string]string
	var listed map[string][]string
	for range 1 + w.r.IntN(2) {
		var entries []HookEntry
		for _, source := range []string{"acme/a", "acme/b", "acme/x"} {
			for _, h := range w.version() {
				h.Source, h.DepKey = source, source
				entries = append(entries, h)
				w.ever[hookKey(w.t, h)] = true
			}
		}
		left := w.r.IntN(5)
		req := HookRequest{Entries: uniqueHookEntries(entries), Recorded: lock, Keep: removeAll}
		_, after, passed := w.watch(disk, req, listed)
		for _, files := range passed {
			w.pass(files, user)
		}
		if out := reconcileHooks(stoppingHooks{disk, &left}, req); out.Err == nil {
			lock, listed = out.Recorded, after
		}
	}
	return disk[codexSidecarPath]
}

func (w *hookWorld) userChangesCreated() {
	data, ok := w.disk[codexSidecarPath]
	if !ok {
		return
	}
	doc, err := decodeOrderedJSON(data)
	if err != nil {
		w.fail("%v", err)
	}
	top := doc.(*orderedObject)
	created, _ := top.vals[hookCreatedKey].([]any)
	mark := []any{createdFile, createdContainer, createdEvent + "Stop", createdEvent + "Mine"}[w.r.IntN(4)]
	if i := slices.Index(created, mark); i >= 0 {
		created = slices.Delete(slices.Clone(created), i, i+1)
	} else {
		created = append(slices.Clone(created), mark)
	}
	w.history = append(w.history, fmt.Sprintf("user makes %s %v", hookCreatedKey, created))
	top.set(hookCreatedKey, created)
	w.exact = false
	if w.disk[codexSidecarPath], err = encodeHookFile(top); err != nil {
		w.fail("%v", err)
	}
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
	w.exact = false
	switch pick := w.r.IntN(4); {
	case pick == 0:
		w.history = append(w.history, "user deletes the sidecar")
		delete(w.disk, codexSidecarPath)
		return
	case pick == 1:
		if w.swapped || len(w.lock[codexHooksPath]) == 0 {
			return
		}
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
	switch w.r.IntN(15) {
	case 0, 1, 2:
		w.packages[name] = w.nextVersion(name)
		w.installAll()
	case 3:
		w.installAll()
	case 4, 5:
		if w.stopped {
			w.installAll()
			return
		}
		if w.r.IntN(2) == 0 {
			w.packages[name] = w.nextVersion(name)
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
	case 10:
		w.userWritesTheHookOfAPackage()
	case 11:
		w.userReorders()
	case 12:
		w.userReturnsToAnEarlierRecord(name)
	default:
		w.swaps()
	}
}

func (w *hookWorld) uninstallAll() {
	clear(w.packages)
	for range 20 {
		w.reconcile("uninstall all", nil, func(string) bool { return false }, nil)
		if w.undecided || len(w.lock) == 0 && !w.stopped {
			break
		}
	}
	if w.undecided {
		return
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
			exact, undecided := 0, 0
			for seed := first; seed < last; seed++ {
				r := rand.New(rand.NewPCG(uint64(shard), uint64(seed)))
				w := &hookWorld{t: t, r: r, disk: memoryHooks{}, packages: map[string][]HookEntry{}, had: map[string]map[string]bool{}, adopted: map[string]int{}, past: map[string][][]HookEntry{},
					ever: map[string]bool{}, moments: map[string][]map[string]int{}, changing: map[string]map[string]bool{}, exact: true}
				w.history = append(w.history, fmt.Sprintf("shard %d seed %d", shard, seed))
				if r.IntN(4) > 0 {
					w.original = randomHookFile(r)
					w.disk[codexHooksPath], w.ownFile = []byte(w.original), true
				}
				w.user = w.counts()
				w.save()
				w.pass(w.files(w.disk, w.listed), w.user)
				for range 1 + r.IntN(12) {
					w.step()
				}
				w.uninstallAll()
				if w.undecided {
					undecided++
				} else if w.exact {
					exact++
				}
			}
			t.Logf("%d histories, %d of them compared byte for byte, %d given up for a state no record can tell apart", n, exact, undecided)
		})
	}
}
