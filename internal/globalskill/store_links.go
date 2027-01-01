package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type UnprovenEntryError struct {
	Path      string
	Err       error
	intoStore bool
}

func (e *UnprovenEntryError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("left %s as it is: apm-go cannot check whether it made it: %v; make that readable and run the command again, or delete it by hand if you do not need it", e.Path, e.Err)
	}
	return fmt.Sprintf("left %s as it is: state.json has no record of it, so apm-go cannot prove it made it; delete it by hand if you do not need it", e.Path)
}

func (e *UnprovenEntryError) Unwrap() error { return e.Err }

func (e *UnprovenEntryError) mayBeALink() bool { return e.intoStore || e.Err != nil }

func (ss *session) skillName(id SkillID) string {
	if sk, ok := ss.cfg.Skills[id]; ok {
		return sk.Name
	}
	return string(id)
}

func (ss *session) storeLinkTarget(p string) (target string, intoStore bool, err error) {
	o, err := projector.Inspect(p, p)
	if err != nil || o.State != projector.ForeignLink {
		return "", false, err
	}
	if o.LinkTarget == "" {
		_, err := os.Readlink(p)
		return "", false, err
	}
	return o.LinkTarget, projector.Inside(ss.svc.Paths.ObjectsDir(), o.LinkTarget), nil
}

func entryName(p string) (string, error) {
	entries, err := os.ReadDir(filepath.Dir(p))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", filepath.Dir(p), err)
	}
	name := ""
	for _, e := range entries {
		if e.Name() == filepath.Base(p) {
			return e.Name(), nil
		}
		if strings.EqualFold(e.Name(), filepath.Base(p)) {
			name = e.Name()
		}
	}
	return name, nil
}

func (ss *session) unrecordedLink(reg projector.TargetRegistry, t projector.TargetKey, p, target string) (rec SkillProjection, ok bool, err error) {
	id, err := ParseSkillID(filepath.Base(filepath.Dir(target)))
	if err != nil {
		return rec, false, nil
	}
	store := NewObjectStore(ss.svc.Paths)
	rev, ok := store.revAt(id, target)
	_, known := ss.st.Skills[id]
	_, recorded := ss.st.Projections[ProjectionKey{Target: t, Skill: id}]
	if !ok || known || recorded || ss.managedPath(p) {
		return rec, false, nil
	}
	if name, err := entryName(p); err != nil || name != ss.skillName(id) {
		return rec, false, err
	}
	if name, err := entryName(filepath.Dir(target)); err != nil || name != string(id) {
		return rec, false, err
	}
	if raw, err := os.Readlink(p); err != nil || !filepath.IsAbs(raw) {
		return rec, false, err
	}
	if _, _, _, err := store.realDir(false, "objects", string(id), string(rev)); err != nil {
		if errors.As(err, new(*StoreDirError)) {
			return rec, false, nil
		}
		return rec, false, err
	}
	profile, err := reg.Profile(t)
	if err != nil {
		return rec, false, err
	}
	mode, err := projector.LinkMode(p)
	if err != nil || !slices.Contains(profile.AllowedModes, mode) {
		return rec, false, err
	}
	return SkillProjection{SkillID: id, Target: t, TargetPath: p, SourcePath: target, Mode: mode, Status: ProjectionOK, SourceHash: rev, SyncedAt: ss.svc.now()}, true, nil
}

func (ss *session) unrecorded(id SkillID) (links []SkillProjection, unproven []*UnprovenEntryError, err error) {
	reg, err := ss.registry()
	if err != nil {
		return nil, nil, err
	}
	_, known := ss.st.Skills[id]
	for _, t := range projector.TargetKeys() {
		if _, ok := ss.st.Projections[ProjectionKey{Target: t, Skill: id}]; ok {
			continue
		}
		dir, err := reg.SkillsDir(t)
		if err != nil {
			return nil, nil, err
		}
		p := filepath.Join(dir, ss.skillName(id))
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || ss.managedPath(p) {
			continue
		}
		name, unread := entryName(p)
		if name != "" {
			p = filepath.Join(dir, name)
		}
		target, intoStore, err := ss.storeLinkTarget(p)
		if unread == nil {
			unread = err
		}
		if intoStore && unread == nil {
			rec, ok, err := ss.unrecordedLink(reg, t, p, target)
			if ok && rec.SkillID == id {
				links = append(links, rec)
				continue
			}
			unread = err
		}
		if !known || intoStore || unread != nil {
			unproven = append(unproven, &UnprovenEntryError{Path: p, Err: unread, intoStore: intoStore})
		}
	}
	return links, unproven, nil
}

func (ss *session) stored(id SkillID) (bool, error) {
	if _, _, ok, err := NewObjectStore(ss.svc.Paths).realDir(false, "objects"); err != nil || !ok {
		return false, err
	}
	dir := ss.svc.Paths.SkillObjectsDir(id)
	name, err := entryName(dir)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || info.Mode().Type() != fs.ModeDir {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", dir, err)
	}
	return name == string(id) && (len(entries) == 0 || slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		_, err := projector.ParseDigest(e.Name())
		return err == nil && e.Type() == fs.ModeDir
	})), nil
}

func (ss *session) danglingStoreLinks(reg projector.TargetRegistry) (out []Finding, owned map[ProjectionKey]SkillProjection, unread []error, err error) {
	owned = map[ProjectionKey]SkillProjection{}
	for _, t := range projector.TargetKeys() {
		dir, err := reg.SkillsDir(t)
		if err != nil {
			return nil, nil, nil, err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if strings.HasPrefix(e.Name(), projector.StagePrefix) || ss.managedPath(p) {
				continue
			}
			target, intoStore, err := ss.storeLinkTarget(p)
			if err != nil && e.Type()&fs.ModeSymlink != 0 {
				unread = append(unread, &UnprovenEntryError{Path: p, Err: err})
			}
			if !intoStore {
				continue
			}
			if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
				if err != nil {
					unread = append(unread, &UnprovenEntryError{Path: p, Err: err})
				}
				continue
			}
			f := Finding{Kind: FindingDanglingLink, Key: ProjectionKey{Target: t}, Path: p, Detail: target, Unproven: true}
			rec, ok, err := ss.unrecordedLink(reg, t, p, target)
			f.Err = err
			if ok {
				f.Key, f.Unproven = rec.Key(), false
				owned[rec.Key()] = rec
			}
			out = append(out, f)
		}
	}
	return out, owned, unread, nil
}
