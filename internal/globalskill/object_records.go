package globalskill

import (
	"errors"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func (s ObjectStore) recordedRevs(rec SkillProjection) []projector.Digest {
	var out []projector.Digest
	paths := []string{rec.SourcePath}
	if rec.Pending != nil {
		paths = append(paths, rec.Pending.SourcePath)
	}
	for _, p := range paths {
		if rev, ok := s.revAt(rec.SkillID, p); ok && !slices.Contains(out, rev) {
			out = append(out, rev)
		}
	}
	return out
}

func (s ObjectStore) blamed(rec SkillProjection, rev projector.Digest) bool {
	return rec.Status == ProjectionError && slices.ContainsFunc([]ObjectFault{ObjectMissing, ObjectModified, ObjectUnreadable}, func(f ObjectFault) bool {
		e := &ObjectError{Skill: rec.SkillID, Rev: rev, Path: s.paths.ObjectDir(rec.SkillID, rev), Fault: f}
		return strings.HasPrefix(textOf(rec.LastError), e.what())
	})
}

func inPlace(rec SkillProjection) bool {
	held, err := holds(rec)
	if held || err != nil || rec.Pending == nil {
		return held || err != nil
	}
	held, err = holds(rec.pendingRecord())
	return held || err != nil
}

func (ss *session) markObject(rec SkillProjection, err error) bool {
	return inPlace(rec) && putRecord(&ss.st, rec.marked(ProjectionError, err))
}

func (ss *session) clearObject(rec SkillProjection, rev projector.Digest) bool {
	store := NewObjectStore(ss.svc.Paths)
	if !store.blamed(rec, rev) || !slices.Contains(store.recordedRevs(rec), rev) || !inPlace(rec) {
		return false
	}
	if rec.Pending != nil {
		return putRecord(&ss.st, rec.marked(ProjectionError, errors.New(unfinishedText)))
	}
	rec.Status, rec.LastError = ProjectionOK, nil
	return putRecord(&ss.st, rec)
}

func (ss *session) fixObjectRecords(rep DoctorReport, faults map[string]error) error {
	store := NewObjectStore(ss.svc.Paths)
	desired := ss.policy().Desired(ss.cfg)
	changed := false
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		if !desired[k] || versionHeld(rep.Findings, k) || rep.Fixed != nil && rep.Fixed.has(k) {
			continue
		}
		rec := ss.st.Projections[k]
		revs := store.recordedRevs(rec)
		damaged := slices.IndexFunc(revs, func(rev projector.Digest) bool { return faults[store.paths.ObjectDir(k.Skill, rev)] != nil })
		if damaged >= 0 {
			changed = ss.markObject(rec, faults[store.paths.ObjectDir(k.Skill, revs[damaged])]) || changed
			continue
		}
		for _, rev := range revs {
			if store.blamed(rec, rev) && store.Check(k.Skill, rev) == nil {
				changed = ss.clearObject(rec, rev) || changed
			}
		}
	}
	if !changed {
		return nil
	}
	return ss.saveState()
}

func (r ReconcileReport) has(k ProjectionKey) bool {
	return slices.ContainsFunc(r.Results, func(res ProjectionResult) bool { return res.Key == k })
}

func (ss *session) refreshOthers(rep *ReconcileReport, id SkillID, rev projector.Digest, replaced bool) bool {
	object := ss.svc.Paths.ObjectDir(id, rev)
	changed := false
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		rec := ss.st.Projections[k]
		if k.Skill != id || rep.has(k) {
			continue
		}
		changed = ss.clearObject(rec, rev) || changed
		if !replaced || rec.Mode == projector.ModeCopy || !samePath(rec.SourcePath, object) {
			continue
		}
		if held, err := holds(rec); err == nil && held {
			rep.Results = append(rep.Results, ProjectionResult{Key: k, Outcome: OutcomeRefreshed, Path: rec.TargetPath, Mode: rec.Mode})
		}
	}
	return changed
}
