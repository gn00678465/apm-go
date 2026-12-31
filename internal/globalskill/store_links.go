package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type UnprovenEntryError struct {
	Path string
}

func (e *UnprovenEntryError) Error() string {
	return fmt.Sprintf("left %s as it is: state.json has no record of it, so apm-go cannot prove it made it; delete it by hand if you do not need it", e.Path)
}

func (ss *session) skillName(id SkillID) string {
	if sk, ok := ss.cfg.Skills[id]; ok {
		return sk.Name
	}
	return string(id)
}

func (ss *session) storeLinkTarget(p string) (string, bool) {
	o, err := projector.Inspect(p, p)
	if err != nil || o.State != projector.ForeignLink || o.LinkTarget == "" {
		return "", false
	}
	return o.LinkTarget, projector.Inside(ss.svc.Paths.ObjectsDir(), o.LinkTarget)
}

func (ss *session) unrecordedLink(reg projector.TargetRegistry, t projector.TargetKey, p, target string) (SkillProjection, bool) {
	id, err := ParseSkillID(filepath.Base(filepath.Dir(target)))
	if err != nil || filepath.Base(p) != ss.skillName(id) {
		return SkillProjection{}, false
	}
	rev, ok := NewObjectStore(ss.svc.Paths).revAt(id, target)
	if _, recorded := ss.st.Projections[ProjectionKey{Target: t, Skill: id}]; !ok || recorded || ss.managedPath(p) {
		return SkillProjection{}, false
	}
	profile, err := reg.Profile(t)
	if err != nil {
		return SkillProjection{}, false
	}
	mode, err := projector.LinkMode(p)
	if err != nil || !slices.Contains(profile.AllowedModes, mode) {
		return SkillProjection{}, false
	}
	return SkillProjection{SkillID: id, Target: t, TargetPath: p, SourcePath: target, Mode: mode, Status: ProjectionOK, SourceHash: rev, SyncedAt: ss.svc.now()}, true
}

func (ss *session) unrecorded(id SkillID) (links []SkillProjection, unproven []string, err error) {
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
		if target, ok := ss.storeLinkTarget(p); ok {
			if rec, ok := ss.unrecordedLink(reg, t, p, target); ok && rec.SkillID == id {
				links = append(links, rec)
				continue
			}
		}
		if _, err := os.Lstat(p); err == nil && !known && !ss.managedPath(p) {
			unproven = append(unproven, p)
		}
	}
	return links, unproven, nil
}

func (ss *session) hasObjects(id SkillID) (bool, error) {
	objects, _, ok, err := NewObjectStore(ss.svc.Paths).realDir(false, "objects")
	if err != nil || !ok {
		return false, err
	}
	entries, err := os.ReadDir(objects)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", objects, err)
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == string(id) }), nil
}

func (ss *session) danglingStoreLinks(reg projector.TargetRegistry) ([]Finding, map[ProjectionKey]SkillProjection, error) {
	var out []Finding
	owned := map[ProjectionKey]SkillProjection{}
	for _, t := range projector.TargetKeys() {
		dir, err := reg.SkillsDir(t)
		if err != nil {
			return nil, nil, err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if strings.HasPrefix(e.Name(), projector.StagePrefix) || ss.managedPath(p) {
				continue
			}
			target, ok := ss.storeLinkTarget(p)
			if !ok {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				continue
			}
			f := Finding{Kind: FindingDanglingLink, Key: ProjectionKey{Target: t}, Path: p, Detail: target, Unproven: true}
			if rec, ok := ss.unrecordedLink(reg, t, p, target); ok {
				f.Key, f.Unproven = rec.Key(), false
				owned[rec.Key()] = rec
			}
			out = append(out, f)
		}
	}
	return out, owned, nil
}
