package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

const DefaultKeep = 2

type ObjectRef struct {
	Skill SkillID
	Rev   projector.Digest
	Path  string
	Fault ObjectFault
}

type GCFailure struct {
	Object ObjectRef
	Err    error
}

type GCReport struct {
	DryRun   bool
	Deleted  []ObjectRef
	Failed   []GCFailure
	Leftover []string
}

func (s Service) GC(keep int, dryRun bool) (rep GCReport, err error) {
	if keep < 0 {
		return rep, fmt.Errorf("keep must not be negative, got %d", keep)
	}
	err = s.locked(func(ss *session) error {
		rep, err = ss.gc(keep, dryRun)
		return err
	})
	return rep, err
}

func (ss *session) gc(keep int, dryRun bool) (GCReport, error) {
	rep := GCReport{DryRun: dryRun}
	store := NewObjectStore(ss.svc.Paths)
	objects, _, ok, err := store.realDir(false, "objects")
	if err != nil || !ok {
		return rep, err
	}
	skillDirs, err := os.ReadDir(objects)
	if err != nil {
		return rep, fmt.Errorf("read %s: %w", objects, err)
	}
	var referenced []string
	for _, p := range ss.st.Projections {
		referenced = append(referenced, p.SourcePath)
		if p.Pending != nil {
			referenced = append(referenced, p.Pending.SourcePath)
		}
	}
	deleted := map[SkillID][]projector.Digest{}
	for _, e := range skillDirs {
		id, err := ParseSkillID(e.Name())
		if err != nil || e.Type() != fs.ModeDir {
			continue
		}
		revs, err := ss.revsOnDisk(id)
		if err != nil {
			rep.Failed = append(rep.Failed, GCFailure{Object: ObjectRef{Skill: id, Path: ss.svc.Paths.SkillObjectsDir(id)}, Err: err})
			continue
		}
		if ss.lostRecord(id) {
			continue
		}
		kept := ss.keptRevs(id, revs, keep)
		for _, rev := range revs {
			ref := ObjectRef{Skill: id, Rev: rev, Path: ss.svc.Paths.ObjectDir(id, rev)}
			if kept[rev] || slices.ContainsFunc(referenced, func(p string) bool { return projector.SameLocation(p, ref.Path) }) {
				continue
			}
			ref.Fault = objectFault(store.Check(id, rev))
			if dryRun {
				rep.Deleted = append(rep.Deleted, ref)
				continue
			}
			leftover, err := ss.deleteObject(store, ref.Path)
			if err != nil {
				rep.Failed = append(rep.Failed, GCFailure{Object: ref, Err: err})
				continue
			}
			if leftover != "" {
				rep.Leftover = append(rep.Leftover, leftover)
			}
			rep.Deleted = append(rep.Deleted, ref)
			deleted[id] = append(deleted[id], rev)
		}
		dir := ss.svc.Paths.SkillObjectsDir(id)
		if left, err := os.ReadDir(dir); !dryRun && err == nil && len(left) == 0 && gitops.BeginWrite() == nil {
			os.Remove(dir)
		}
	}
	changed := false
	for id, revs := range deleted {
		sk, ok := ss.st.Skills[id]
		if !ok {
			continue
		}
		sk.Revisions = slices.DeleteFunc(slices.Clone(sk.Revisions), func(r SkillRevision) bool { return slices.Contains(revs, r.Rev) })
		ss.st.Skills[id] = sk
		changed = true
	}
	if !changed {
		return rep, nil
	}
	return rep, ss.saveState()
}

func (ss *session) lostRecord(id SkillID) bool {
	_, wanted := ss.cfg.Skills[id]
	_, known := ss.st.Skills[id]
	return wanted && !known
}

func (ss *session) revsOnDisk(id SkillID) ([]projector.Digest, error) {
	entries, err := os.ReadDir(ss.svc.Paths.SkillObjectsDir(id))
	if err != nil {
		return nil, err
	}
	var out []projector.Digest
	for _, e := range entries {
		d, err := projector.ParseDigest(e.Name())
		if err != nil || e.Type() != fs.ModeDir {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

func (ss *session) keptRevs(id SkillID, onDisk []projector.Digest, keep int) map[projector.Digest]bool {
	kept := map[projector.Digest]bool{}
	sk, ok := ss.st.Skills[id]
	if !ok {
		return kept
	}
	if sk.ActiveRev != "" {
		kept[sk.ActiveRev] = true
	}
	n := 0
	for _, r := range sk.Revisions {
		if n >= keep {
			break
		}
		if r.Rev == sk.ActiveRev || !slices.Contains(onDisk, r.Rev) {
			continue
		}
		kept[r.Rev] = true
		n++
	}
	return kept
}

func (ss *session) deleteObject(store ObjectStore, dir string) (string, error) {
	rename, removeAll := ss.svc.rename, ss.svc.removeAll
	if rename == nil {
		rename = os.Rename
	}
	if removeAll == nil {
		removeAll = gitops.RemoveTemp
	}
	if err := gitops.BeginWrite(); err != nil {
		return "", err
	}
	stage, err := store.CreateStaging()
	if err != nil {
		return "", err
	}
	if err := rename(dir, filepath.Join(stage, "object")); err != nil {
		return "", errors.Join(fmt.Errorf("move %s out of the object store: %w", dir, err), os.Remove(stage))
	}
	if err := removeAll(stage); err != nil {
		return stage, nil
	}
	return "", nil
}
