package globalskill

import (
	"fmt"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func settleRollbacks(p Paths, st *State, desired map[ProjectionKey]bool, scope Scope) bool {
	settled := false
	for id, sk := range st.Skills {
		if sk.RollbackFrom == "" || !scopeCoversSkill(scope, id) || !onActiveRev(p, *st, desired, id) {
			continue
		}
		sk.RollbackFrom = ""
		st.Skills[id] = sk
		settled = true
	}
	return settled
}

func onActiveRev(p Paths, st State, desired map[ProjectionKey]bool, id SkillID) bool {
	for _, t := range projector.TargetKeys() {
		k := ProjectionKey{Target: t, Skill: id}
		rec, has := st.Projections[k]
		if !has && !desired[k] {
			continue
		}
		if !has || !desired[k] || rec.Status != ProjectionOK || rec.Pending != nil || !samePath(rec.SourcePath, p.ObjectDir(id, st.Skills[id].ActiveRev)) {
			return false
		}
	}
	return true
}

func (ss *session) staleRevisions(desired map[ProjectionKey]bool) []Finding {
	store := NewObjectStore(ss.svc.Paths)
	var out []Finding
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		active := ss.st.Skills[k.Skill].ActiveRev
		if !desired[k] || active == "" || ss.cfg.Skills[k.Skill].Source.Type == SourceLocalLink {
			continue
		}
		rec := ss.st.Projections[k]
		for _, rev := range store.recordedRevs(rec) {
			if rev != active {
				out = append(out, Finding{Kind: FindingStaleRevision, Key: k, Path: rec.TargetPath, Detail: fmt.Sprintf("it has revision %s and the active revision is %s", rev, active)})
				break
			}
		}
	}
	return out
}

func (ss *session) chooseUnfinishedRollbacks() {
	for id, sk := range ss.st.Skills {
		if sk.RollbackFrom == "" {
			continue
		}
		if ss.chosen == nil {
			ss.chosen = map[SkillID]projector.Digest{}
		}
		ss.chosen[id] = sk.ActiveRev
	}
}
