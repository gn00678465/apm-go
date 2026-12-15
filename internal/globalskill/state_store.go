package globalskill

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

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
	return decodeState(path, data)
}

func decodeState(path string, data []byte) (State, error) {
	var head struct {
		SchemaVersion json.RawMessage `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	if err := checkDuplicateKeys(data); err != nil {
		return State{}, &CorruptStateError{Path: path, Err: err}
	}
	if string(head.SchemaVersion) != fmt.Sprint(stateSchemaVersion) {
		return State{}, &SchemaVersionError{Path: path, Version: string(head.SchemaVersion), Want: stateSchemaVersion}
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

func checkDuplicateKeys(data []byte) error {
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
						if top.path == "" {
							return fmt.Errorf("key %q appears twice at the top level", key)
						}
						return fmt.Errorf("key %q appears twice in %s", key, top.path)
					}
					top.keys[key] = true
					top.key = key
					top.wantKey = false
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
			path := ""
			if len(stack) > 0 {
				path = stack[len(stack)-1].child()
			}
			stack = append(stack, &jsonFrame{object: delim == '{', wantKey: true, keys: map[string]bool{}, path: path})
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
		if err := checkDigests(field, sk.ActiveRev, sk.ContentHash); err != nil {
			return err
		}
		seen := map[Digest]bool{}
		for i, r := range sk.Revisions {
			f := fmt.Sprintf("%s.revisions[%d]", field, i)
			if err := checkText(f+".rev", r.Rev, new(Digest)); err != nil {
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
		if err := checkText(field+".mode", p.Mode, new(Mode)); err != nil {
			return err
		}
		if err := checkText(field+".status", p.Status, new(ProjectionStatus)); err != nil {
			return err
		}
		if err := checkDigests(field, p.SourceHash); err != nil {
			return err
		}
	}
	for i, d := range st.Discovered {
		if err := checkText(fmt.Sprintf("discovered[%d].target", i), d.Target, new(TargetKey)); err != nil {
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

func checkDigests(field string, ds ...Digest) error {
	for _, d := range ds {
		if d == "" {
			continue
		}
		if _, err := ParseDigest(string(d)); err != nil {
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
	if _, err := decodeState(path, data); err != nil {
		var corrupt *CorruptStateError
		if errors.As(err, &corrupt) {
			err = corrupt.Err
		}
		return fmt.Errorf("refusing to write %s: %w", path, err)
	}
	return writeRootFile(s.paths, stateFileName, data)
}

func writeRootFile(p Paths, name string, data []byte) error {
	rw, err := rootfs.OpenRootWriter(p.Root())
	if err != nil {
		return err
	}
	defer rw.Close()
	return rw.WriteFileAtomic(name, data)
}
