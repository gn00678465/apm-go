package globalskill

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/rootfs"
)

const stateSchemaVersion = 1

type CorruptStateError struct {
	Path string
	Err  error
}

func (e *CorruptStateError) Error() string {
	return fmt.Sprintf("%s is corrupt: %v", e.Path, e.Err)
}

func (e *CorruptStateError) Unwrap() error { return e.Err }

type SchemaVersionError struct {
	Path    string
	Version string
	Want    int
}

func (e *SchemaVersionError) Error() string {
	if e.Version == "" {
		return fmt.Sprintf("%s has no schema_version; this apm-go reads schema_version %d", e.Path, e.Want)
	}
	return fmt.Sprintf("%s has schema_version %s; this apm-go reads schema_version %d only", e.Path, e.Version, e.Want)
}

type StateStore struct {
	paths Paths
}

func NewStateStore(p Paths) StateStore { return StateStore{paths: p} }

func NewState() State {
	return State{
		Skills:      map[SkillID]SkillState{},
		Projections: map[ProjectionKey]SkillProjection{},
		Discovered:  []DiscoveredSkill{},
	}
}

type stateFile struct {
	SchemaVersion int                               `json:"schema_version"`
	Skills        map[SkillID]SkillState            `json:"skills"`
	Projections   map[ProjectionKey]SkillProjection `json:"projections"`
	Discovered    []DiscoveredSkill                 `json:"discovered"`
}

func (s StateStore) Load() (State, error) {
	path := s.paths.StateFile()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return State{}, fmt.Errorf("read %s: %w", path, err)
	}
	return decodeState(path, data, nil)
}

const unprovenText = "the ledger records a copy here without its source_hash, so apm-go cannot prove it made this entry; only --force replaces or removes it"

var errUnproven = errors.New(unprovenText)

func (p SkillProjection) degraded() bool {
	return p.Status == ProjectionConflict && textOf(p.LastError) == unprovenText
}

func (p SkillProjection) snapshot() SkillProjection {
	if p.Pending != nil {
		pending := *p.Pending
		p.Pending = &pending
	}
	if p.LastError != nil {
		text := *p.LastError
		p.LastError = &text
	}
	return p
}

func (st State) loadedWithoutHash(k ProjectionKey, p SkillProjection) (main, pending bool) {
	was, ok := st.unproven[k]
	if !ok {
		return false, false
	}
	loaded, now := was, p
	loaded.Pending, now.Pending = nil, nil
	main = was.Mode == projector.ModeCopy && was.SourceHash == "" && sameRecord(loaded, now) && loaded.SyncedAt.Equal(now.SyncedAt)
	pending = was.Pending != nil && p.Pending != nil && was.Pending.Mode == projector.ModeCopy && was.Pending.SourceHash == "" && *was.Pending == *p.Pending
	return main, pending
}

func decodeState(path string, data []byte, saving *State) (State, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	if err := checkKeys(data, nil); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	for _, key := range sortedKeys(top) {
		if key != "schema_version" && strings.EqualFold(key, "schema_version") {
			return State{}, &CorruptStateError{Path: path, Err: unknownFieldError(key, "at the top level", "schema_version")}
		}
	}
	if version := top["schema_version"]; string(version) != fmt.Sprint(stateSchemaVersion) {
		return State{}, &SchemaVersionError{Path: path, Version: string(version), Want: stateSchemaVersion}
	}
	if err := checkKeys(data, reflect.TypeFor[stateFile]()); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f stateFile
	if err := dec.Decode(&f); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	if _, err := dec.Token(); err != io.EOF {
		return State{}, &CorruptStateError{Path: path, Err: fmt.Errorf("unexpected data after the JSON document")}
	}
	st := State{Skills: f.Skills, Projections: f.Projections, Discovered: f.Discovered}
	if st.Skills == nil {
		st.Skills = map[SkillID]SkillState{}
	}
	if st.Projections == nil {
		st.Projections = map[ProjectionKey]SkillProjection{}
	}
	if st.Discovered == nil {
		st.Discovered = []DiscoveredSkill{}
	}
	for id, sk := range st.Skills {
		if sk.Revisions == nil {
			sk.Revisions = []SkillRevision{}
			st.Skills[id] = sk
		}
	}
	if saving != nil {
		st.unproven = saving.unproven
	} else {
		for k, p := range st.Projections {
			if p.unproven() {
				p.Status, p.LastError = ProjectionConflict, errText(unprovenText)
				st.Projections[k] = p
				if st.unproven == nil {
					st.unproven = map[ProjectionKey]SkillProjection{}
				}
				st.unproven[k] = p.snapshot()
			}
		}
	}
	if err := st.validate(); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	return st, nil
}

type jsonFrame struct {
	object  bool
	wantKey bool
	keys    map[string]bool
	path    string
	key     string
	index   int
	typ     reflect.Type
	fields  map[string]reflect.Type
	next    reflect.Type
}

func (f *jsonFrame) child() string {
	switch {
	case !f.object:
		return fmt.Sprintf("%s[%d]", f.path, f.index)
	case f.path == "":
		return f.key
	default:
		return f.path + "." + f.key
	}
}

func (f *jsonFrame) place() string {
	if f.path == "" {
		return "at the top level"
	}
	return "in " + f.path
}

func newJSONFrame(delim json.Delim, path string, typ reflect.Type) *jsonFrame {
	f := &jsonFrame{object: delim == '{', wantKey: true, keys: map[string]bool{}, path: path}
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ == nil || decodesItself(typ) {
		return f
	}
	switch {
	case f.object && typ.Kind() == reflect.Struct:
		f.typ = typ
		f.fields = jsonFields(typ)
	case f.object && typ.Kind() == reflect.Map, !f.object && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array):
		f.typ = typ
		f.next = typ.Elem()
	}
	return f
}

func decodesItself(typ reflect.Type) bool {
	ptr := reflect.PointerTo(typ)
	return ptr.Implements(reflect.TypeFor[json.Unmarshaler]()) || ptr.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

func jsonFields(typ reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := range typ.NumField() {
		sf := typ.Field(i)
		name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
		switch name {
		case "-":
			continue
		case "":
			name = sf.Name
		}
		fields[name] = sf.Type
	}
	return fields
}

func unknownFieldError(key, place, want string) error {
	if want == "" {
		return fmt.Errorf("unknown field %q %s", key, place)
	}
	return fmt.Errorf("unknown field %q %s; field names are case-sensitive, want %q", key, place, want)
}

func (f *jsonFrame) enter(key string) error {
	f.keys[key] = true
	f.key = key
	f.wantKey = false
	if f.fields == nil {
		return nil
	}
	typ, ok := f.fields[key]
	if !ok {
		want := ""
		for _, name := range sortedKeys(f.fields) {
			if strings.EqualFold(name, key) {
				want = name
				break
			}
		}
		return unknownFieldError(key, f.place(), want)
	}
	f.next = typ
	return nil
}

func checkKeys(data []byte, typ reflect.Type) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var stack []*jsonFrame
	valueDone := func() {
		if len(stack) == 0 {
			return
		}
		top := stack[len(stack)-1]
		if top.object {
			top.wantKey = true
		} else {
			top.index++
		}
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if len(stack) > 0 {
			if top := stack[len(stack)-1]; top.object && top.wantKey {
				if key, ok := tok.(string); ok {
					if top.keys[key] {
						return fmt.Errorf("key %q appears twice %s", key, top.place())
					}
					if err := top.enter(key); err != nil {
						return err
					}
					continue
				}
			}
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			valueDone()
			continue
		}
		switch delim {
		case '{', '[':
			path, next := "", typ
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				path, next = parent.child(), parent.next
			}
			stack = append(stack, newJSONFrame(delim, path, next))
		default:
			stack = stack[:len(stack)-1]
			valueDone()
		}
	}
}

func (st State) validate() error {
	for _, id := range sortedKeys(st.Skills) {
		sk := st.Skills[id]
		field := "skills." + string(id)
		if _, err := ParseSkillID(string(id)); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
		if err := checkText(field+".status", sk.Status, new(SkillStatus)); err != nil {
			return err
		}
		if err := checkText(field+".update_status", sk.UpdateStatus, new(UpdateStatus)); err != nil {
			return err
		}
		if err := checkDigests(field, sk.ActiveRev, sk.ContentHash, sk.RollbackFrom); err != nil {
			return err
		}
		seen := map[projector.Digest]bool{}
		for i, r := range sk.Revisions {
			f := fmt.Sprintf("%s.revisions[%d]", field, i)
			if err := checkText(f+".rev", r.Rev, new(projector.Digest)); err != nil {
				return err
			}
			if seen[r.Rev] {
				return fmt.Errorf("%s: rev %s is listed twice", f, r.Rev)
			}
			seen[r.Rev] = true
		}
	}
	for key, p := range st.Projections {
		name := string(key.Target) + ":" + string(key.Skill)
		if err := new(ProjectionKey).UnmarshalText([]byte(name)); err != nil {
			return fmt.Errorf("projections: %w", err)
		}
		if p.Key() != key {
			return fmt.Errorf("projections: entry %s holds skill_id %q and target %q", name, p.SkillID, p.Target)
		}
		field := "projections." + name
		if err := checkText(field+".mode", p.Mode, new(projector.Mode)); err != nil {
			return err
		}
		if err := checkText(field+".status", p.Status, new(ProjectionStatus)); err != nil {
			return err
		}
		if err := checkDigests(field, p.SourceHash); err != nil {
			return err
		}
		mainLoaded, pendingLoaded := st.loadedWithoutHash(key, p)
		if p.Mode == projector.ModeCopy && p.SourceHash == "" && !mainLoaded {
			return fmt.Errorf("%s.source_hash is missing; a copy needs the digest apm-go copied", field)
		}
		if q := p.Pending; q != nil {
			if q.TargetPath == "" || q.SourcePath == "" {
				return fmt.Errorf("%s.pending needs a target_path and a source_path", field)
			}
			if err := checkText(field+".pending.mode", q.Mode, new(projector.Mode)); err != nil {
				return err
			}
			if err := checkDigests(field+".pending", q.SourceHash); err != nil {
				return err
			}
			if q.Mode == projector.ModeCopy && q.SourceHash == "" && !pendingLoaded {
				return fmt.Errorf("%s.pending.source_hash is missing; a copy needs the digest apm-go copied", field)
			}
		}
	}
	ids := map[string]int{}
	for i, d := range st.Discovered {
		if d.ID == "" {
			return fmt.Errorf("discovered[%d].id is missing", i)
		}
		if j, dup := ids[d.ID]; dup {
			return fmt.Errorf("discovered[%d].id: %q is also the id of discovered[%d]", i, d.ID, j)
		}
		ids[d.ID] = i
		if err := checkText(fmt.Sprintf("discovered[%d].target", i), d.Target, new(projector.TargetKey)); err != nil {
			return err
		}
	}
	return nil
}

func checkText[T ~string](field string, v T, dst interface{ UnmarshalText([]byte) error }) error {
	if v == "" {
		return fmt.Errorf("%s is missing", field)
	}
	if err := dst.UnmarshalText([]byte(v)); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

func checkDigests(field string, ds ...projector.Digest) error {
	for _, d := range ds {
		if d == "" {
			continue
		}
		if _, err := projector.ParseDigest(string(d)); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	return nil
}

func (s StateStore) Save(st State) error {
	path := s.paths.StateFile()
	f := stateFile{
		SchemaVersion: stateSchemaVersion,
		Skills:        make(map[SkillID]SkillState, len(st.Skills)),
		Projections:   st.Projections,
		Discovered:    st.Discovered,
	}
	for id, sk := range st.Skills {
		if sk.Revisions == nil {
			sk.Revisions = []SkillRevision{}
		}
		f.Skills[id] = sk
	}
	if f.Projections == nil {
		f.Projections = map[ProjectionKey]SkillProjection{}
	}
	if f.Discovered == nil {
		f.Discovered = []DiscoveredSkill{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	data = append(data, '\n')
	if _, err := decodeState(path, data, &st); err != nil {
		var corrupt *CorruptStateError
		if errors.As(err, &corrupt) {
			err = corrupt.Err
		}
		return fmt.Errorf("refusing to write %s: %w", path, err)
	}
	return writeRootFile(s.paths, stateFileName, data)
}

func writeRootFile(p Paths, name string, data []byte) error {
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	rw, err := rootfs.OpenRootWriter(p.Root())
	if err != nil {
		return err
	}
	defer rw.Close()
	return rw.WriteFileAtomic(name, data)
}
