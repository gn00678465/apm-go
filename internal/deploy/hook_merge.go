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

const (
	hookReservedPrefix = "_apm_"
	hookCreatedKey     = hookReservedPrefix + "created"
	hookWrittenKey     = hookReservedPrefix + "written"
	hookAdding         = "adding"
	hookRemoving       = "removing"
	hookEdited         = "edited"
	hookLock           = "lock"
	hookSection        = "hooks"
	hookMissing        = "missing"
	hookSum            = "sum"
	hookNone           = "none"
)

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
	open    bool

	checked    bool
	whole      bool
	vouched    bool
	unfinished map[string]string
	behind     map[string]string
	absent     map[string]bool
	section    []string
	doubt      map[string]bool
}

func (h ownedHook) id(event string) string {
	sum := sha256.Sum256([]byte(h.source + "\x00" + event + "\x00" + canonicalJSON(h.entry)))
	return hex.EncodeToString(sum[:])
}

func ReconcileHooks(root string, req HookRequest) *HookOutcome {
	return reconcileHooks(diskHooks{root: root, linkRoot: cmp.Or(req.LinkRoot, root)}, req)
}

func reconcileHooks(store hookStore, req HookRequest) *HookOutcome {
	out := &HookOutcome{Recorded: map[string]map[string]string{}, Removed: map[string][]string{}, Blocked: map[string]string{}}
	for _, c := range hookConfigs {
		var plan []HookEntry
		for _, h := range uniqueHookEntries(req.Entries) {
			if h.Config == c.path {
				plan = append(plan, h)
			}
		}
		m := &hookMerge{store: store, c: c, req: req, plan: plan, old: req.Recorded[c.path], out: out}
		m.run()
	}
	for config, sources := range req.Recorded {
		if _, shared := HookConfigTarget(config); !shared {
			out.Recorded[config] = sources
		}
	}
	return out
}

type hookMerge struct {
	store hookStore
	c     hookConfig
	req   HookRequest
	plan  []HookEntry
	old   map[string]string
	out   *HookOutcome

	original []byte
	edit     *jsonEdit
	sidecar  hookSidecar
	claimed  map[string]map[int]string
	lost     map[string]bool
	missing  map[string]bool
	before   string
	emptied  bool
	stripped []HookEntry
}

func (m *hookMerge) keeps(source string) bool {
	return m.req.Keep != nil && m.req.Keep(m.c.target, source) && !m.plans(source)
}

func (m *hookMerge) plans(source string) bool {
	return slices.ContainsFunc(m.plan, func(h HookEntry) bool { return h.Source == source })
}

func (m *hookMerge) run() {
	_, present, err := m.store.read(m.c.sidecar())
	if len(m.plan) == 0 && len(m.old) == 0 && len(m.req.Whole[m.c.path]) == 0 && !present && err == nil {
		return
	}
	replaced, err := m.prepare()
	if err != nil {
		m.block(err)
		return
	}
	next, err := m.merge()
	if err == nil {
		err = m.write(next)
	}
	if err == nil && replaced != "" && !m.keeps(replaced) && !m.plans(replaced) {
		m.out.Removed[m.c.path] = append(m.out.Removed[m.c.path], replaced)
	}
	if err != nil {
		m.keepRecords()
		m.out.Blocked[m.c.path] = err.Error()
		if !slices.Contains(m.out.Written, m.c.path) {
			m.out.Added = slices.DeleteFunc(m.out.Added, func(h HookEntry) bool { return h.Config == m.c.path })
			delete(m.out.Removed, m.c.path)
		}
		m.out.Err = errors.Join(m.out.Err, fmt.Errorf("write hooks to %s: %w", m.c.path, err))
	}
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
	text += lockfile.InstallNote("apm-go install")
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

type hookStore interface {
	read(rel string) (data []byte, exists bool, err error)
	write(rel string, data []byte) error
	remove(rel string) error
}

type diskHooks struct {
	root, linkRoot string
}

func (d diskHooks) abs(rel string) string { return filepath.Join(d.root, filepath.FromSlash(rel)) }

func (d diskHooks) read(rel string) (data []byte, exists bool, err error) {
	if err := CheckDeployWrite(d.linkRoot, rel); err != nil {
		return nil, false, err
	}
	info, err := os.Lstat(filepath.Join(d.linkRoot, filepath.FromSlash(rel)))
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
	if data, err = os.ReadFile(d.abs(rel)); err != nil {
		return nil, false, fmt.Errorf("%s cannot be read (%w)", rel, err)
	}
	return data, true, nil
}

func (d diskHooks) write(rel string, data []byte) error {
	if err := BeforeWrite(); err != nil {
		return err
	}
	dir := filepath.Dir(d.abs(rel))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return &WriteError{rel, err}
	}
	rw, err := rootfs.OpenRootWriter(dir)
	if err != nil {
		return &WriteError{rel, err}
	}
	defer rw.Close()
	if err := rw.WriteFileAtomic(path.Base(rel), data); err != nil {
		return &WriteError{rel, err}
	}
	return nil
}

func (d diskHooks) remove(rel string) error {
	if _, err := os.Lstat(d.abs(rel)); err == nil {
		if err := BeforeWrite(); err != nil {
			return err
		}
	}
	if err := os.Remove(d.abs(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &WriteError{rel, err}
	}
	cleanupEmptyParents(d.root, filepath.Dir(d.abs(rel)))
	return nil
}

func (c hookConfig) load(store hookStore) (original []byte, edit *jsonEdit, sidecar hookSidecar, err error) {
	original, _, err = store.read(c.path)
	if err != nil {
		return nil, nil, sidecar, err
	}
	if edit, err = c.parse(original); err != nil {
		return nil, nil, sidecar, err
	}
	sidecar, err = c.loadSidecar(store, nil)
	return original, edit, sidecar, err
}

func (c hookConfig) loadSidecar(store hookStore, deployed []WrittenHookFile) (hookSidecar, error) {
	data, present, err := store.read(c.sidecar())
	if err != nil {
		return hookSidecar{}, err
	}
	if !present || writtenBy(deployed, data) != nil {
		return hookSidecar{events: map[string][]ownedHook{}}, nil
	}
	sidecar, err := parseHookSidecar(data)
	if err != nil {
		return sidecar, fmt.Errorf("%s is %w", c.sidecar(), err)
	}
	return sidecar, nil
}

func writtenBy(files []WrittenHookFile, data []byte) *WrittenHookFile {
	for _, w := range files {
		if lockfile.DeployedBytesMatch(data, w.Hash) {
			return &w
		}
	}
	return nil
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
		if strings.HasPrefix(name, hookReservedPrefix) {
			s.note(name, items)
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
	if s.checked {
		s.whole = hasItsSum(doc)
	}
	return s, nil
}

func (s *hookSidecar) note(name string, items []any) {
	if name == hookWrittenKey {
		s.checked, s.unfinished, s.behind = true, map[string]string{}, map[string]string{}
		s.doubt, s.absent = map[string]bool{}, map[string]bool{}
	}
	for _, item := range items {
		text, ok := item.(string)
		switch {
		case !ok:
		case name == hookCreatedKey:
			s.created = append(s.created, text)
		case name == hookWrittenKey:
			s.noteWritten(text)
		}
	}
}

func (s *hookSidecar) noteWritten(text string) {
	kind, rest, _ := strings.Cut(text, " ")
	switch kind {
	case hookAdding, hookRemoving:
		s.unfinished[rest] = kind
	case hookEdited:
		s.doubt[rest] = true
	case hookMissing:
		s.absent[rest] = true
	case hookSection:
		s.section = strings.Fields(rest)
	case hookLock:
		hash, source, _ := strings.Cut(rest, " ")
		s.behind[source] = strings.TrimPrefix(hash, hookNone)
	}
}

func hasItsSum(doc *orderedObject) bool {
	items, _ := doc.vals[hookWrittenKey].([]any)
	if len(items) == 0 {
		return false
	}
	rest := withoutKeys(doc)
	rest.set(hookWrittenKey, items[:len(items)-1])
	return items[len(items)-1] == hookSum+" "+hashText(canonicalJSON(rest))
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s hookSidecar) check() []any {
	out := []any{}
	for _, source := range slices.Sorted(maps.Keys(s.hashes())) {
		if s.doubt[source] {
			out = append(out, hookEdited+" "+source)
		}
	}
	for _, source := range slices.Sorted(maps.Keys(s.behind)) {
		out = append(out, hookLock+" "+cmp.Or(s.behind[source], hookNone)+" "+source)
	}
	for _, source := range slices.Sorted(maps.Keys(s.absent)) {
		out = append(out, hookMissing+" "+source)
	}
	if len(s.section) > 0 {
		out = append(out, hookSection+" "+strings.Join(s.section, " "))
	}
	for _, id := range slices.Sorted(maps.Keys(s.unfinished)) {
		out = append(out, s.unfinished[id]+" "+id)
	}
	return out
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
	if len(doc.keys) == 0 && !s.open {
		return nil, nil
	}
	if len(s.created) > 0 {
		doc.set(hookCreatedKey, s.created)
	}
	written := s.check()
	doc.set(hookWrittenKey, written)
	data, err := encodeHookFile(doc)
	if err != nil {
		return nil, err
	}
	plain, err := decodeOrderedJSON(data)
	if err != nil {
		return nil, err
	}
	doc.set(hookWrittenKey, append(written, hookSum+" "+hashText(canonicalJSON(plain))))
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
	for _, items := range events {
		slices.Sort(items)
	}
	return hashText(compactJSON(events))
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

func (m *hookMerge) prepare() (replaced string, err error) {
	original, _, err := m.store.read(m.c.path)
	if err != nil {
		return "", err
	}
	m.original = original
	written := writtenBy(m.req.Whole[m.c.path], original)
	if original == nil {
		written = nil
	}
	if written != nil && !m.c.settings {
		return written.Source, m.replace(*written)
	}
	if m.edit, err = m.c.parse(original); err != nil {
		return "", err
	}
	m.before = m.section()
	if written != nil {
		return "", m.takeAll(written.Source)
	}
	if m.sidecar, err = m.c.loadSidecar(m.store, m.req.Whole[m.c.sidecar()]); err != nil {
		return "", err
	}
	if len(m.req.Whole[m.c.path]) > 0 && original != nil && !m.sidecar.checked {
		if err := m.stripWritten(); err != nil {
			return "", err
		}
	}
	return "", m.claim()
}

func (m *hookMerge) replace(written WrittenHookFile) error {
	had, _, err := m.c.entriesOf(Primitive{DepKey: written.Source, Origin: m.c.path}, written.Source, m.original, nil)
	if m.keeps(written.Source) {
		if err != nil {
			return fmt.Errorf("%s is %w", m.c.path, err)
		}
		m.plan = uniqueHookEntries(append(had, m.plan...))
	}
	m.stripped = had
	m.edit, err = m.c.parse(nil)
	m.sidecar = hookSidecar{events: map[string][]ownedHook{}}
	m.emptied = true
	return err
}

func (m *hookMerge) takeAll(source string) error {
	m.sidecar = hookSidecar{events: map[string][]ownedHook{}, created: []string{createdFile, createdContainer}, vouched: true}
	if events := m.edit.find(m.c.container); events != nil {
		for _, event := range events.parts {
			m.sidecar.mark(createdEvent + event.name)
			if event.value.kind != '[' {
				continue
			}
			for _, item := range event.value.parts {
				if val, err := m.edit.decode(item.value); err == nil {
					if entry, ok := val.(*orderedObject); ok {
						m.sidecar.add(event.name, ownedHook{source: source, entry: entry})
					}
				}
			}
		}
	}
	return m.claim()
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
		m.emptied = true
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

func (m *hookMerge) section() string {
	events := map[string][]string{}
	if all := m.edit.find(m.c.container); all != nil {
		for _, event := range all.parts {
			if items := canonicalItems(m.edit, event.value); len(items) > 0 {
				events[event.name] = items
			}
		}
	}
	return hashText(compactJSON(events))
}

func (m *hookMerge) judge() {
	s := &m.sidecar
	edited := s.doubt
	s.doubt, m.missing = map[string]bool{}, map[string]bool{}
	listed := s.hashes()
	if s.vouched {
		return
	}
	notWritten, written := false, false
	if s.whole && len(s.section) > 0 {
		notWritten, written = m.before == s.section[0], m.before == s.section[len(s.section)-1]
	}
	lockSays := func(expected func(source string) string) bool {
		for _, sources := range []map[string]string{m.old, listed, s.behind} {
			for source := range sources {
				if !edited[source] && !s.absent[source] && m.old[source] != expected(source) {
					return false
				}
			}
		}
		return true
	}
	finished := lockSays(func(source string) string { return listed[source] })
	stopped := (written || notWritten) && (len(m.old) == 0 || lockSays(func(source string) string {
		if lock, behind := s.behind[source]; behind {
			return lock
		}
		return listed[source]
	}))
	for source, recorded := range m.old {
		if listed[source] == "" && (s.behind[source] != recorded || !stopped) {
			m.missing[source] = true
		}
	}
	created := s.whole && (len(m.missing) == 0 || stopped || finished && (written || notWritten))
	changing := map[string]bool{}
	for event, hooks := range s.events {
		for _, h := range hooks {
			changing[h.source] = changing[h.source] || s.unfinished[h.id(event)] != ""
		}
	}
	for source, hash := range listed {
		recorded := m.old[source]
		_, behind := s.behind[source]
		switch {
		case edited[source]:
			s.doubt[source] = true
		case !changing[source] && (recorded == hash || len(m.old) == 0 && (s.whole || !s.checked)):
		case behind && stopped:
		default:
			s.doubt[source], created = true, false
		}
	}
	if !created {
		s.created, s.whole = nil, false
	}
	drop := hookAdding
	if written {
		drop = hookRemoving
	}
	for event, hooks := range s.events {
		s.events[event] = slices.DeleteFunc(hooks, func(h ownedHook) bool {
			return !s.doubt[h.source] && s.unfinished[h.id(event)] == drop
		})
	}
}

func (m *hookMerge) doubts(source string) bool { return m.sidecar.doubt[source] && !m.keeps(source) }

func (m *hookMerge) claim() error {
	if err := m.c.checkLists(m.edit, m.events()); err != nil {
		return err
	}
	m.claimed, m.lost = map[string]map[int]string{}, map[string]bool{}
	m.judge()
	free := map[string][]string{}
	claimListed := func(edited bool) {
		for event, items := range free {
			at, lost := claimHooks(items, slices.DeleteFunc(slices.Clone(m.sidecar.events[event]), func(h ownedHook) bool {
				return m.doubts(h.source) || m.sidecar.doubt[h.source] != edited
			}))
			maps.Copy(m.claimed[event], at)
			for _, h := range lost {
				m.lost[h.source] = true
			}
		}
	}
	for _, event := range m.events() {
		free[event], m.claimed[event] = m.canonicalItems(event), map[int]string{}
	}
	claimListed(false)
	planned, taken := HookHashes(m.plan)[m.c.path], map[string]bool{}
	for _, h := range m.plan {
		if !m.missing[h.Source] && !m.doubts(h.Source) || m.old[h.Source] == "" && !m.sidecar.has(h.Event, ownedHook{h.Source, h.entry}) {
			continue
		}
		if i := lastIndex(free[h.Event], canonicalJSON(h.entry)); i >= 0 {
			free[h.Event][i] = ""
			m.claimed[h.Event][i] = h.Source
			if own := (ownedHook{h.Source, h.entry}); !m.sidecar.has(h.Event, own) {
				m.sidecar.add(h.Event, own)
				m.sidecar.whole = false
			}
			if planned[h.Source] != m.old[h.Source] {
				taken[h.Source] = true
			}
		}
	}
	claimListed(true)
	for _, source := range slices.Sorted(maps.Keys(taken)) {
		m.out.Diags = append(m.out.Diags, fmt.Sprintf("%s does not say which hooks in %s came from %s, so apm-go cannot tell which hooks are yours; it took the ones that are the same as the package's as the package's.",
			m.c.sidecar(), m.c.path, source))
	}
	m.warnUnsure(free)
	m.warnLost()
	return nil
}

func (m *hookMerge) warnUnsure(free map[string][]string) {
	unclaimed := m.unclaimed(free)
	if !unclaimed {
		return
	}
	planned := HookHashes(m.plan)[m.c.path]
	var gone, edited []string
	for source := range m.missing {
		if !m.keeps(source) && planned[source] != m.old[source] {
			gone = append(gone, source)
		}
	}
	for source := range m.sidecar.doubt {
		left := false
		for event, hooks := range m.sidecar.events {
			left = left || slices.ContainsFunc(hooks, func(h ownedHook) bool {
				return h.source == source && slices.Contains(free[event], canonicalJSON(h.entry))
			})
		}
		if m.doubts(source) && (left || m.old[source] != "" && planned[source] != m.old[source]) {
			edited = append(edited, source)
		}
	}
	why := m.c.sidecar() + " is missing"
	if m.sidecar.present {
		why = m.c.sidecar() + " does not list the hooks of " + strings.Join(slices.Sorted(slices.Values(gone)), ", ")
	}
	m.unsure(why, gone)
	m.unsure(m.c.sidecar()+" was changed since install", edited)
}

func (m *hookMerge) unclaimed(free map[string][]string) bool {
	events := m.edit.find(m.c.container)
	if events == nil {
		return false
	}
	for _, event := range events.parts {
		items, read := free[event.name]
		if !read && len(event.value.parts) > 0 || slices.ContainsFunc(items, func(item string) bool { return item != "" }) {
			return true
		}
	}
	return false
}

func (m *hookMerge) unsure(why string, sources []string) {
	if len(sources) == 0 {
		return
	}
	slices.Sort(sources)
	m.out.Diags = append(m.out.Diags, fmt.Sprintf("%s, so apm-go cannot tell which hooks in %s came from %s and left them there; delete the ones you no longer want from %s by hand.",
		why, m.c.path, strings.Join(sources, ", "), m.c.path))
}

func (m *hookMerge) warnLost() {
	if m.original == nil || len(m.sidecar.unfinished) > 0 {
		return
	}
	for _, source := range slices.Sorted(maps.Keys(m.lost)) {
		if m.keeps(source) {
			continue
		}
		text := fmt.Sprintf("a hook of %s in %s was changed or removed since install", source, m.c.path)
		if m.plans(source) {
			text += "; the package's own hook is added again, and a changed one stays as yours."
		} else {
			text += "; a changed one stays as yours."
		}
		m.out.Diags = append(m.out.Diags, text)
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

func claimHooks(items []string, owned []ownedHook) (at map[int]string, lost []ownedHook) {
	at = map[int]string{}
	for i := len(owned) - 1; i >= 0; i-- {
		if j := lastIndex(items, canonicalJSON(owned[i].entry)); j >= 0 {
			items[j] = ""
			at[j] = owned[i].source
		} else {
			lost = append(lost, owned[i])
		}
	}
	return at, lost
}

func (m *hookMerge) merge() (hookSidecar, error) {
	next := hookSidecar{events: map[string][]ownedHook{}, created: slices.Clone(m.sidecar.created), doubt: map[string]bool{}}
	if m.original == nil || m.emptied {
		next.created = []string{createdFile}
	}
	for source := range m.sidecar.doubt {
		next.doubt[source] = m.keeps(source)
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
	for _, h := range m.sidecar.events[event] {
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
	if at < 0 {
		return nil
	}
	if parent == nil {
		next.created = slices.Delete(next.created, at, at+1)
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

func (m *hookMerge) records(next hookSidecar) map[string]string {
	hashes := next.hashes()
	for source := range hashes {
		if m.keeps(source) && m.old[source] == "" && (next.doubt[source] || m.lost[source]) {
			delete(hashes, source)
		}
	}
	for source, hash := range m.old {
		if m.keeps(source) && (hashes[source] == "" || next.doubt[source]) {
			hashes[source] = hash
		}
	}
	return hashes
}

func (m *hookMerge) write(next hookSidecar) error {
	hashes := m.records(next)
	if len(hashes) > 0 {
		m.out.Recorded[m.c.path], next.open = hashes, true
	}
	remove := len(m.edit.root.parts) == 0 && slices.Contains(next.created, createdFile)
	changed := !bytes.Equal(m.edit.data, m.original)
	if remove {
		changed = m.original != nil
	}
	next.absent = m.absent(next)
	if next.behind = m.behind(next); !maps.Equal(hashes, m.old) {
		next.section = []string{m.section()}
	} else if !changed && (next.open || !m.sidecar.present) && m.sidecar.says(next) {
		return nil
	}
	final, err := next.encode()
	if err != nil {
		return err
	}
	if changed {
		union, err := m.unfinished(next).encode()
		if err != nil {
			return err
		}
		if err := m.writeSidecar(union); err != nil {
			return err
		}
		if remove {
			err = m.store.remove(m.c.path)
		} else {
			err = m.store.write(m.c.path, m.edit.data)
		}
		if err != nil {
			return err
		}
		m.out.Written = append(m.out.Written, m.c.path)
	}
	if len(final) > 0 {
		return m.writeSidecar(final)
	}
	return m.store.remove(m.c.sidecar())
}

func (m *hookMerge) behind(s hookSidecar) map[string]string {
	out, listed := map[string]string{}, s.hashes()
	for source, hash := range listed {
		if m.old[source] != hash && !s.doubt[source] {
			out[source] = m.old[source]
		}
	}
	for source, hash := range m.old {
		if listed[source] == "" && !m.missing[source] && !m.sidecar.doubt[source] {
			out[source] = hash
		}
	}
	return out
}

func (m *hookMerge) absent(s hookSidecar) map[string]bool {
	out, listed := maps.Clone(m.missing), s.hashes()
	maps.DeleteFunc(out, func(source string, _ bool) bool { return listed[source] != "" })
	return out
}

func (s hookSidecar) says(next hookSidecar) bool {
	return s.whole && len(s.unfinished) == 0 && maps.Equal(s.hashes(), next.hashes()) && slices.Equal(s.created, next.created) &&
		len(s.doubt) == 0 && !slices.Contains(slices.Collect(maps.Values(next.doubt)), true)
}

func (m *hookMerge) unfinished(next hookSidecar) hookSidecar {
	union := hookSidecar{events: map[string][]ownedHook{}, created: slices.Clone(m.sidecar.created), open: true, doubt: maps.Clone(m.sidecar.doubt),
		unfinished: map[string]string{}, section: []string{cmp.Or(m.before, hookNone), m.section()}}
	for _, mark := range next.created {
		union.mark(mark)
	}
	if union.doubt == nil {
		union.doubt = map[string]bool{}
	}
	for source, planned := range HookHashes(m.plan)[m.c.path] {
		if m.missing[source] && planned != m.old[source] {
			union.doubt[source] = true
		}
	}
	add := func(from, other hookSidecar, kind string, skipShared bool) {
		for _, event := range from.order {
			for _, h := range from.events[event] {
				shared := other.has(event, h)
				if shared && skipShared {
					continue
				}
				union.add(event, h)
				if !shared {
					union.unfinished[h.id(event)] = kind
				}
			}
		}
	}
	add(m.sidecar, next, hookRemoving, false)
	add(next, m.sidecar, hookAdding, true)
	union.behind, union.absent = m.behind(union), m.absent(union)
	for event, hooks := range union.events {
		for _, h := range hooks {
			if union.unfinished[h.id(event)] != "" {
				union.behind[h.source] = m.old[h.source]
			}
		}
	}
	return union
}

func (m *hookMerge) writeSidecar(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if old, _, err := m.store.read(m.c.sidecar()); err == nil && string(old) == string(data) {
		return nil
	}
	return m.store.write(m.c.sidecar(), data)
}

func (s *hookSidecar) has(event string, want ownedHook) bool {
	return slices.ContainsFunc(s.events[event], func(h ownedHook) bool {
		return h.source == want.source && canonicalJSON(h.entry) == canonicalJSON(want.entry)
	})
}
