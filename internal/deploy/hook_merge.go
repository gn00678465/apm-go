package deploy

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/rootfs"
)

const hookCreatedKey = "_apm_created"

const (
	createdFile      = "file"
	createdContainer = "container"
	createdEvent     = "event:"
)

type HookRequest struct {
	LinkRoot string
	Entries  []HookEntry
	Keep     func(target, source string) bool
	Recorded map[string]map[string]string
	Whole    map[string][]WrittenHookFile
}

type WrittenHookFile struct {
	Source string
	Hash   string
}

type HookOutcome struct {
	Recorded map[string]map[string]string
	Added    []HookEntry
	Removed  map[string][]string
	Written  []string
	Blocked  map[string]string
	Diags    []string
	Err      error
}

type ownedHook struct {
	source string
	entry  *orderedObject
}

type hookSidecar struct {
	present bool
	order   []string
	events  map[string][]ownedHook
	created []string
}

func ReconcileHooks(root string, req HookRequest) *HookOutcome {
	out := &HookOutcome{Recorded: map[string]map[string]string{}, Removed: map[string][]string{}, Blocked: map[string]string{}}
	for _, c := range hookConfigs {
		var plan []HookEntry
		for _, h := range uniqueHookEntries(req.Entries) {
			if h.Config == c.path {
				plan = append(plan, h)
			}
		}
		m := &hookMerge{root: root, c: c, req: req, plan: plan, old: req.Recorded[c.path], out: out}
		m.run()
	}
	return out
}

type hookMerge struct {
	root string
	c    hookConfig
	req  HookRequest
	plan []HookEntry
	old  map[string]string
	out  *HookOutcome

	original []byte
	edit     *jsonEdit
	sidecar  hookSidecar
	claimed  map[string]map[int]string
	lost     map[string][]ownedHook
	stripped []HookEntry
}

func (m *hookMerge) keeps(source string) bool {
	return m.req.Keep != nil && m.req.Keep(m.c.target, source) && !m.plans(source)
}

func (m *hookMerge) plans(source string) bool {
	return slices.ContainsFunc(m.plan, func(h HookEntry) bool { return h.Source == source })
}

func (m *hookMerge) run() {
	_, err := os.Lstat(m.abs(m.c.sidecar()))
	if len(m.plan) == 0 && len(m.old) == 0 && len(m.req.Whole[m.c.path]) == 0 && errors.Is(err, fs.ErrNotExist) {
		return
	}
	linkRoot, written := cmp.Or(m.req.LinkRoot, m.root), m.wasWritten()
	if written != nil {
		m.original, _, err = readHookFile(m.root, linkRoot, m.c.path)
	} else {
		m.original, m.edit, m.sidecar, err = m.c.load(m.root, linkRoot)
	}
	if err == nil {
		err = m.prepare(written)
	}
	if err != nil {
		m.block(err)
		return
	}
	next, err := m.merge()
	if err == nil {
		err = m.write(next)
	}
	if err == nil && written != nil && !m.keeps(written.Source) && !m.plans(written.Source) {
		m.out.Removed[m.c.path] = append(m.out.Removed[m.c.path], written.Source)
	}
	if err != nil {
		m.keepRecords()
		m.out.Err = errors.Join(m.out.Err, fmt.Errorf("write hooks to %s: %w", m.c.path, err))
	}
}

func (m *hookMerge) abs(rel string) string {
	return filepath.Join(m.root, filepath.FromSlash(rel))
}

func (m *hookMerge) keepRecords() {
	if len(m.old) > 0 {
		m.out.Recorded[m.c.path] = m.old
	}
}

func (m *hookMerge) block(err error) {
	m.keepRecords()
	if len(m.plan) == 0 && !m.removes() {
		return
	}
	m.out.Blocked[m.c.path] = err.Error()
	text := fmt.Sprintf("%v, so apm-go left it unchanged", err)
	if names := m.sourcesOf(m.plan); len(names) > 0 {
		text += fmt.Sprintf(" and the hooks of %s are not installed", strings.Join(names, ", "))
	}
	text += "."
	var left []string
	for _, source := range m.sources() {
		if !m.keeps(source) && !m.plans(source) {
			left = append(left, source)
		}
	}
	if len(left) > 0 {
		text += fmt.Sprintf(" The hooks of %s may still be in it: fix the file and run 'apm-go install', which removes them, or delete them by hand.", strings.Join(left, ", "))
	} else {
		text += " Fix the file, then run 'apm-go install' again."
	}
	m.out.Diags = append(m.out.Diags, text)
}

func (m *hookMerge) removes() bool {
	return slices.ContainsFunc(m.sources(), func(source string) bool { return !m.keeps(source) })
}

func (m *hookMerge) sources() []string {
	names := slices.Collect(maps.Keys(m.old))
	for _, w := range m.req.Whole[m.c.path] {
		names = append(names, w.Source)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (m *hookMerge) sourcesOf(entries []HookEntry) []string {
	var names []string
	for _, h := range entries {
		if !slices.Contains(names, h.Source) {
			names = append(names, h.Source)
		}
	}
	return names
}

func readHookFile(root, linkRoot, rel string) (data []byte, exists bool, err error) {
	if err := CheckDeployWrite(linkRoot, rel); err != nil {
		return nil, false, err
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(filepath.Join(linkRoot, filepath.FromSlash(rel)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("%s cannot be read (%w)", rel, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, false, fmt.Errorf("%s is a symlink", rel)
	case !info.Mode().IsRegular():
		return nil, false, fmt.Errorf("%s is not a regular file", rel)
	}
	if data, err = os.ReadFile(abs); err != nil {
		return nil, false, fmt.Errorf("%s cannot be read (%w)", rel, err)
	}
	return data, true, nil
}

func (c hookConfig) load(root, linkRoot string) (original []byte, edit *jsonEdit, sidecar hookSidecar, err error) {
	original, exists, err := readHookFile(root, linkRoot, c.path)
	if err != nil {
		return nil, nil, sidecar, err
	}
	if !exists {
		original = nil
	} else if original == nil {
		original = []byte{}
	}
	if edit, err = c.parse(original); err != nil {
		return nil, nil, sidecar, err
	}
	data, present, err := readHookFile(root, linkRoot, c.sidecar())
	if err != nil {
		return nil, nil, sidecar, err
	}
	if !present {
		return original, edit, hookSidecar{events: map[string][]ownedHook{}}, nil
	}
	if sidecar, err = parseHookSidecar(data); err != nil {
		return nil, nil, sidecar, fmt.Errorf("%s is %w", c.sidecar(), err)
	}
	return original, edit, sidecar, nil
}

const emptyHookFile = "{}\n"

func (c hookConfig) parse(data []byte) (*jsonEdit, error) {
	if data == nil {
		data = []byte(emptyHookFile)
	}
	edit, err := newJSONEdit(data)
	if err != nil {
		return nil, fmt.Errorf("%s is %w", c.path, err)
	}
	if edit.root.kind != '{' {
		return nil, fmt.Errorf("%s holds no JSON object", c.path)
	}
	if events := edit.find(c.container); events != nil && events.kind != '{' {
		return nil, fmt.Errorf("'%s' in %s is not an object", c.container, c.path)
	}
	return edit, nil
}

func (c hookConfig) checkLists(edit *jsonEdit, events []string) error {
	for _, event := range events {
		if list := edit.find(c.container, event); list != nil && list.kind != '[' {
			return fmt.Errorf("'%s.%s' in %s is not a list", c.container, event, c.path)
		}
	}
	return nil
}

func parseHookSidecar(data []byte) (hookSidecar, error) {
	s := hookSidecar{present: true, events: map[string][]ownedHook{}}
	if _, err := newJSONEdit(data); err != nil {
		return s, err
	}
	decoded, err := decodeOrderedJSON(data)
	if err != nil {
		return s, fmt.Errorf("not valid JSON (%w)", err)
	}
	doc, ok := decoded.(*orderedObject)
	if !ok {
		return s, errors.New("no JSON object")
	}
	for _, name := range doc.keys {
		items, _ := doc.vals[name].([]any)
		if name == hookCreatedKey {
			for _, item := range items {
				if text, ok := item.(string); ok {
					s.created = append(s.created, text)
				}
			}
			continue
		}
		s.order = append(s.order, name)
		for _, item := range items {
			entry, ok := item.(*orderedObject)
			if !ok {
				continue
			}
			if source, ok := entry.vals[hookSourceKey].(string); ok && source != "" {
				s.events[name] = append(s.events[name], ownedHook{source: source, entry: withoutKeys(entry, hookSourceKey)})
			}
		}
	}
	return s, nil
}

func (s hookSidecar) encode() ([]byte, error) {
	doc := newOrderedObject()
	for _, event := range s.order {
		var items []any
		for _, h := range s.events[event] {
			entry := withoutKeys(h.entry)
			entry.set(hookSourceKey, h.source)
			items = append(items, entry)
		}
		if len(items) > 0 {
			doc.set(event, items)
		}
	}
	if len(doc.keys) == 0 {
		return nil, nil
	}
	if len(s.created) > 0 {
		doc.set(hookCreatedKey, s.created)
	}
	return encodeHookFile(doc)
}

func (s hookSidecar) hashes() map[string]string {
	bySource := map[string]map[string][]string{}
	for event, hooks := range s.events {
		for _, h := range hooks {
			if bySource[h.source] == nil {
				bySource[h.source] = map[string][]string{}
			}
			bySource[h.source][event] = append(bySource[h.source][event], canonicalJSON(h.entry))
		}
	}
	out := map[string]string{}
	for source, events := range bySource {
		out[source] = hashHookEntries(events)
	}
	return out
}

func hashHookEntries(events map[string][]string) string {
	sum := sha256.Sum256([]byte(compactJSON(events)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func HookHashes(entries []HookEntry) map[string]map[string]string {
	entries = slices.DeleteFunc(slices.Clone(entries), func(h HookEntry) bool {
		_, shared := HookConfigTarget(h.Config)
		return !shared
	})
	byConfig := map[string]map[string]map[string][]string{}
	for _, h := range uniqueHookEntries(entries) {
		if byConfig[h.Config] == nil {
			byConfig[h.Config] = map[string]map[string][]string{}
		}
		if byConfig[h.Config][h.Source] == nil {
			byConfig[h.Config][h.Source] = map[string][]string{}
		}
		byConfig[h.Config][h.Source][h.Event] = append(byConfig[h.Config][h.Source][h.Event], canonicalJSON(h.entry))
	}
	out := map[string]map[string]string{}
	for config, sources := range byConfig {
		out[config] = map[string]string{}
		for source, events := range sources {
			out[config][source] = hashHookEntries(events)
		}
	}
	return out
}

func (m *hookMerge) prepare(written *WrittenHookFile) (err error) {
	m.claimed, m.lost = map[string]map[int]string{}, map[string][]ownedHook{}
	if written != nil {
		had, _, err := m.c.entriesOf(Primitive{DepKey: written.Source, Origin: m.c.path}, written.Source, m.original, nil)
		if m.keeps(written.Source) {
			if err != nil {
				return fmt.Errorf("%s is %w", m.c.path, err)
			}
			m.plan = uniqueHookEntries(append(had, m.plan...))
		}
		m.stripped = had
		m.edit, err = m.c.parse(nil)
		m.sidecar = hookSidecar{events: map[string][]ownedHook{}, created: []string{createdFile}}
		return err
	}
	if len(m.req.Whole[m.c.path]) > 0 && m.original != nil {
		if err := m.stripWritten(); err != nil {
			return err
		}
	}
	if err := m.c.checkLists(m.edit, m.events()); err != nil {
		return err
	}
	if !m.sidecar.present && m.original != nil {
		m.adopt()
	}
	m.claim()
	return nil
}

func (m *hookMerge) wasWritten() *WrittenHookFile {
	for _, w := range m.req.Whole[m.c.path] {
		if same, err := lockfile.DeployedFileMatches(m.abs(m.c.path), w.Hash); err == nil && same {
			return &w
		}
	}
	return nil
}

func (m *hookMerge) events() []string {
	events := slices.Clone(m.sidecar.order)
	for _, h := range m.plan {
		if !slices.Contains(events, h.Event) {
			events = append(events, h.Event)
		}
	}
	return events
}

func (m *hookMerge) stripWritten() error {
	for _, h := range m.plan {
		list := m.edit.find(append(slices.Clone(h.rawIn), h.rawEvent)...)
		if list == nil || list.kind != '[' {
			continue
		}
		i := lastIndex(canonicalItems(m.edit, list), h.raw)
		if i < 0 {
			continue
		}
		if err := m.edit.remove(list, i); err != nil {
			return err
		}
		if err := m.removeEmpty(h.rawIn, h.rawEvent); err != nil {
			return err
		}
		if len(h.rawIn) > 0 {
			if err := m.removeEmpty(nil, h.rawIn[0]); err != nil {
				return err
			}
		}
		m.stripped = append(m.stripped, h)
	}
	if len(m.edit.root.parts) == 0 {
		m.sidecar.created = []string{createdFile}
		return nil
	}
	m.out.Diags = append(m.out.Diags, fmt.Sprintf("%s was changed since an earlier apm-go wrote it, so what is left in it stays as yours; delete the hooks you no longer want.", m.c.path))
	return nil
}

func (m *hookMerge) removeEmpty(container []string, name string) error {
	parent := m.edit.find(container...)
	if parent == nil || parent.kind != '{' {
		return nil
	}
	i, node := parent.member(name)
	if node == nil || len(node.parts) > 0 || node.kind != '{' && node.kind != '[' {
		return nil
	}
	return m.edit.remove(parent, i)
}

func (m *hookMerge) adopt() {
	planned := HookHashes(m.plan)[m.c.path]
	unsure := map[string]bool{}
	for source, hash := range m.old {
		if !m.keeps(source) && planned[source] != hash {
			unsure[source] = true
		}
	}
	free := map[string][]string{}
	for _, h := range m.plan {
		if _, recorded := m.old[h.Source]; !recorded {
			continue
		}
		if _, read := free[h.Event]; !read {
			free[h.Event] = m.canonicalItems(h.Event)
		}
		if i := lastIndex(free[h.Event], canonicalJSON(h.entry)); i >= 0 {
			free[h.Event][i] = ""
			m.sidecar.add(h.Event, ownedHook{source: h.Source, entry: h.entry})
		}
	}
	if sources := slices.Sorted(maps.Keys(unsure)); len(sources) > 0 {
		m.out.Diags = append(m.out.Diags, fmt.Sprintf("%s is missing, so apm-go cannot tell which hooks in %s came from %s; delete the ones you no longer want.", m.c.sidecar(), m.c.path, strings.Join(sources, ", ")))
	}
}

func lastIndex(items []string, want string) int {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i] == want {
			return i
		}
	}
	return -1
}

func (s *hookSidecar) mark(created string) {
	if !slices.Contains(s.created, created) {
		s.created = append(s.created, created)
	}
}

func (s *hookSidecar) add(event string, h ownedHook) {
	if !slices.Contains(s.order, event) {
		s.order = append(s.order, event)
	}
	s.events[event] = append(s.events[event], h)
}

func (m *hookMerge) canonicalItems(event string) []string {
	return canonicalItems(m.edit, m.edit.find(m.c.container, event))
}

func canonicalItems(edit *jsonEdit, list *jsonNode) []string {
	if list == nil {
		return nil
	}
	out := make([]string, len(list.parts))
	for i, p := range list.parts {
		if val, err := edit.decode(p.value); err == nil {
			out[i] = canonicalJSON(val)
		}
	}
	return out
}

func claimHooks(items []string, owned []ownedHook) (at map[int]string, found, lost []ownedHook) {
	at = map[int]string{}
	for i := len(owned) - 1; i >= 0; i-- {
		j := lastIndex(items, canonicalJSON(owned[i].entry))
		if j < 0 {
			lost = append(lost, owned[i])
			continue
		}
		items[j] = ""
		at[j] = owned[i].source
		found = append(found, owned[i])
	}
	slices.Reverse(found)
	slices.Reverse(lost)
	return at, found, lost
}

func (m *hookMerge) claim() {
	changed := map[string]bool{}
	for _, event := range m.sidecar.order {
		m.claimed[event], m.sidecar.events[event], m.lost[event] = claimHooks(m.canonicalItems(event), m.sidecar.events[event])
		for _, h := range m.lost[event] {
			if !m.keeps(h.source) {
				changed[h.source] = true
			}
		}
	}
	if m.original == nil {
		return
	}
	for _, source := range slices.Sorted(maps.Keys(changed)) {
		text := fmt.Sprintf("a hook of %s in %s was changed or removed since install", source, m.c.path)
		if m.plans(source) {
			text += "; the package's own hook is added again, and a changed one stays as yours."
		} else {
			text += "; a changed one stays as yours."
		}
		m.out.Diags = append(m.out.Diags, text)
	}
}

func (m *hookMerge) merge() (hookSidecar, error) {
	next := hookSidecar{events: map[string][]ownedHook{}, created: slices.Clone(m.sidecar.created)}
	if m.original == nil {
		next.created = []string{createdFile}
	}
	for _, event := range m.events() {
		if err := m.mergeEvent(event, &next); err != nil {
			return next, err
		}
	}
	return next, m.dropEmpty(m.c.container, createdContainer, &next)
}

func (m *hookMerge) mergeEvent(event string, next *hookSidecar) error {
	var want []HookEntry
	for _, h := range m.plan {
		if h.Event == event {
			want = append(want, h)
		}
	}
	var indexes []int
	for i, source := range m.claimed[event] {
		if !m.keeps(source) {
			indexes = append(indexes, i)
		}
	}
	sort.Ints(indexes)
	items := m.canonicalItems(event)
	had := map[string]int{}
	for _, i := range indexes {
		had[m.claimed[event][i]+"\x00"+items[i]]++
	}
	same := 0
	for same < len(indexes) && same < len(want) &&
		m.claimed[event][indexes[same]] == want[same].Source && items[indexes[same]] == canonicalJSON(want[same].entry) {
		same++
	}
	for i := len(indexes) - 1; i >= same; i-- {
		if err := m.edit.remove(m.edit.find(m.c.container, event), indexes[i]); err != nil {
			return err
		}
	}
	for _, h := range want[same:] {
		if err := m.ensure(event, next); err != nil {
			return err
		}
		if err := m.edit.insert(m.edit.find(m.c.container, event), nil, h.entry); err != nil {
			return err
		}
	}
	for _, h := range m.stripped {
		if h.Event == event {
			had[h.Source+"\x00"+canonicalJSON(h.entry)]++
		}
	}
	for _, h := range want {
		key := h.Source + "\x00" + canonicalJSON(h.entry)
		if had[key] > 0 {
			had[key]--
		} else {
			m.out.Added = append(m.out.Added, h)
		}
	}
	for i, source := range m.claimed[event] {
		if slices.Contains(indexes, i) && !m.plans(source) && !slices.Contains(m.out.Removed[m.c.path], source) {
			m.out.Removed[m.c.path] = append(m.out.Removed[m.c.path], source)
		}
	}
	for _, h := range slices.Concat(m.sidecar.events[event], m.lost[event]) {
		if m.keeps(h.source) {
			next.add(event, h)
		}
	}
	for _, h := range want {
		next.add(event, ownedHook{source: h.Source, entry: h.entry})
	}
	return m.dropEmpty(event, createdEvent+event, next)
}

func (m *hookMerge) ensure(event string, next *hookSidecar) error {
	if m.edit.find(m.c.container) == nil {
		if err := m.edit.insert(m.edit.root, &m.c.container, newOrderedObject()); err != nil {
			return err
		}
		next.mark(createdContainer)
	}
	if m.edit.find(m.c.container, event) == nil {
		if err := m.edit.insert(m.edit.find(m.c.container), &event, []any{}); err != nil {
			return err
		}
		next.mark(createdEvent + event)
	}
	return nil
}

func (m *hookMerge) dropEmpty(name, mark string, next *hookSidecar) error {
	parent := m.edit.root
	if mark != createdContainer {
		parent = m.edit.find(m.c.container)
	}
	at := slices.Index(next.created, mark)
	if parent == nil || at < 0 {
		return nil
	}
	i, node := parent.member(name)
	if node != nil && len(node.parts) > 0 {
		return nil
	}
	next.created = slices.Delete(next.created, at, at+1)
	if node == nil {
		return nil
	}
	return m.edit.remove(parent, i)
}

func (m *hookMerge) write(next hookSidecar) error {
	hashes := next.hashes()
	for source, hash := range m.old {
		if _, ok := hashes[source]; !ok && m.keeps(source) {
			hashes[source] = hash
		}
	}
	if len(hashes) > 0 {
		m.out.Recorded[m.c.path] = hashes
	}
	final, err := next.encode()
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.abs(m.c.path))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return &WriteError{m.c.path, err}
	}
	rw, err := rootfs.OpenRootWriter(dir)
	if err != nil {
		return &WriteError{m.c.path, err}
	}
	defer rw.Close()
	remove := len(m.edit.root.parts) == 0 && slices.Contains(next.created, createdFile)
	changed := !bytes.Equal(m.edit.data, m.original)
	if remove {
		changed = m.original != nil
	}
	if changed {
		union, err := m.sidecar.with(next).encode()
		if err != nil {
			return err
		}
		if err := writeIfOther(rw, hookSidecarName, union); err != nil {
			return &WriteError{m.c.sidecar(), err}
		}
		if remove {
			err = os.Remove(m.abs(m.c.path))
		} else {
			err = rw.WriteFileAtomic(path.Base(m.c.path), m.edit.data)
		}
		if err != nil {
			return &WriteError{m.c.path, err}
		}
		m.out.Written = append(m.out.Written, m.c.path)
	}
	if len(final) > 0 {
		if err := writeIfOther(rw, hookSidecarName, final); err != nil {
			return &WriteError{m.c.sidecar(), err}
		}
		return nil
	}
	if err := os.Remove(m.abs(m.c.sidecar())); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &WriteError{m.c.sidecar(), err}
	}
	rw.Close()
	cleanupEmptyParents(m.root, dir)
	return nil
}

func (s hookSidecar) with(next hookSidecar) hookSidecar {
	union := hookSidecar{events: map[string][]ownedHook{}, created: next.created}
	for _, from := range []hookSidecar{s, next} {
		for _, event := range from.order {
			for _, h := range from.events[event] {
				if !union.has(event, h) {
					union.add(event, h)
				}
			}
		}
	}
	return union
}

func (s *hookSidecar) has(event string, want ownedHook) bool {
	return slices.ContainsFunc(s.events[event], func(h ownedHook) bool {
		return h.source == want.source && canonicalJSON(h.entry) == canonicalJSON(want.entry)
	})
}

func writeIfOther(rw *rootfs.RootWriter, rel string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if old, err := rw.ReadFile(rel); err == nil && string(old) == string(data) {
		return nil
	}
	return rw.WriteFileAtomic(rel, data)
}
