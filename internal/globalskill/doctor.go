package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type FindingKind string

const (
	FindingDanglingLink        FindingKind = "dangling-link"
	FindingMissingProjection   FindingKind = "missing-projection"
	FindingOrphanProjection    FindingKind = "orphan-projection"
	FindingCrossToolShadow     FindingKind = "cross-tool-shadow"
	FindingDegradedCopy        FindingKind = "degraded-copy"
	FindingDiscoveredUnmanaged FindingKind = "discovered-unmanaged"
	FindingUnprovenCopy        FindingKind = "unproven-copy"
	FindingVersionMismatch     FindingKind = "version-mismatch"
	FindingMissingObject       FindingKind = "missing-object"
	FindingModifiedObject      FindingKind = "modified-object"
	FindingUnreadableObject    FindingKind = "unreadable-object"
	FindingStaleRevision       FindingKind = "stale-revision"
)

func (k FindingKind) Fixable() bool {
	return k == FindingDanglingLink || k == FindingMissingProjection || k == FindingOrphanProjection || k == FindingStaleRevision
}

type Finding struct {
	Kind     FindingKind
	Key      ProjectionKey
	Path     string
	Detail   string
	Unproven bool
	Err      error
}

func (f Finding) Fixable() bool { return f.Kind.Fixable() && !f.Unproven }

type DoctorReport struct {
	Findings   []Finding
	Leftovers  []string
	Unowned    []string
	Kept       []string
	Fixed      *ReconcileReport
	Cleaned    []string
	Warnings   []error
	Discovered []DiscoveredSkill
}

func (s Service) Doctor(fix bool) (rep DoctorReport, err error) {
	err = s.locked(func(ss *session) error {
		reg, err := ss.registry()
		if err != nil {
			return err
		}
		var faults map[string]error
		rep.Findings, faults, err = ss.diagnose(reg)
		if err != nil {
			return err
		}
		dangling, owned, unread, err := ss.danglingStoreLinks(reg)
		if err != nil {
			return err
		}
		rep.Findings, rep.Warnings = append(dangling, rep.Findings...), unread
		leftovers, unowned, kept, err := ss.leftovers(reg)
		if err != nil {
			return err
		}
		rep.Leftovers, rep.Unowned, rep.Kept = leftovers, unowned, kept
		if fix {
			ss.chooseUnfinishedRollbacks()
			var keys []ProjectionKey
			for _, f := range rep.Findings {
				if f.Fixable() && !slices.Contains(keys, f.Key) && (ss.chosen[f.Key.Skill] != "" || !versionHeld(rep.Findings, f.Key)) {
					if rec, ok := owned[f.Key]; ok {
						ss.st.Projections[f.Key] = rec
					}
					keys = append(keys, f.Key)
				}
			}
			if len(keys) > 0 {
				fixed, err := ss.reconcile(Scope{Keys: keys}, false)
				rep.Fixed = &fixed
				if err != nil {
					return err
				}
			}
			if err := ss.fixObjectRecords(rep, faults); err != nil {
				return err
			}
			if settleRollbacks(ss.svc.Paths, &ss.st, ss.policy().Desired(ss.cfg), Scope{}) {
				if err := ss.saveState(); err != nil {
					return err
				}
			}
		}
		discovered, err := ss.discover(reg)
		if err != nil {
			return err
		}
		for _, d := range discovered {
			rep.Findings = append(rep.Findings, Finding{Kind: FindingDiscoveredUnmanaged, Key: ProjectionKey{Target: d.Target}, Path: d.FoundPath, Detail: d.NameGuess})
		}
		rep.Discovered = discovered
		if !slices.EqualFunc(discovered, ss.st.Discovered, sameDiscovered) {
			ss.st.Discovered = discovered
			if err := ss.saveState(); err != nil {
				return err
			}
		}
		if fix {
			for _, l := range leftovers {
				if err := removeEntry(l); err != nil {
					rep.Warnings = append(rep.Warnings, err)
					continue
				}
				rep.Cleaned = append(rep.Cleaned, l)
			}
		}
		return nil
	})
	return rep, err
}

func versionHeld(findings []Finding, k ProjectionKey) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Kind == FindingVersionMismatch && f.Key == k })
}

func sameDiscovered(a, b DiscoveredSkill) bool {
	return a.ID == b.ID && a.Target == b.Target && a.FoundPath == b.FoundPath && a.NameGuess == b.NameGuess &&
		a.Fingerprint == b.Fingerprint && (a.ImportedSkillID == nil) == (b.ImportedSkillID == nil) &&
		(a.ImportedSkillID == nil || *a.ImportedSkillID == *b.ImportedSkillID)
}

func (ss *session) diagnose(reg projector.TargetRegistry) ([]Finding, map[string]error, error) {
	desired := ss.policy().Desired(ss.cfg)
	var out []Finding
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		rec := ss.st.Projections[k]
		if rec.Mode == projector.ModeSymlink || rec.Mode == projector.ModeJunction {
			if info, err := os.Lstat(rec.TargetPath); err == nil && info.Mode()&fs.ModeSymlink != 0 {
				if _, err := os.Stat(rec.TargetPath); err != nil {
					out = append(out, Finding{Kind: FindingDanglingLink, Key: k, Path: rec.TargetPath, Detail: rec.SourcePath})
				}
			}
		}
		if !desired[k] {
			out = append(out, Finding{Kind: FindingOrphanProjection, Key: k, Path: rec.TargetPath})
		}
		if rec.unproven() {
			out = append(out, Finding{Kind: FindingUnprovenCopy, Key: k, Path: rec.TargetPath, Detail: unprovenText})
		}
	}
	keys := make([]ProjectionKey, 0, len(desired))
	for k := range desired {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)
	for _, k := range keys {
		dir, err := reg.SkillsDir(k.Target)
		if err != nil {
			return nil, nil, err
		}
		p := filepath.Join(dir, ss.cfg.Skills[k.Skill].Name)
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			out = append(out, Finding{Kind: FindingMissingProjection, Key: k, Path: p})
		}
		if err := ss.activeVersionError(k.Skill); err != nil {
			out = append(out, Finding{Kind: FindingVersionMismatch, Key: k, Path: p, Detail: err.Error()})
		}
	}
	out = append(out, ss.staleRevisions(desired)...)
	damaged, faults := ss.damagedObjects()
	out = append(out, damaged...)
	var scanned []string
	for _, t := range projector.TargetKeys() {
		dirs, err := reg.ScanDirs(t)
		if err != nil {
			return nil, nil, err
		}
		for _, dir := range dirs {
			if slices.ContainsFunc(scanned, func(s string) bool { return samePath(s, dir) }) {
				continue
			}
			scanned = append(scanned, dir)
			for _, id := range sortedKeys(ss.cfg.Skills) {
				p := filepath.Join(dir, ss.cfg.Skills[id].Name)
				if _, err := os.Lstat(p); err == nil {
					out = append(out, Finding{Kind: FindingCrossToolShadow, Key: ProjectionKey{Skill: id}, Path: p})
				}
			}
		}
	}
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		rec := ss.st.Projections[k]
		if rec.Mode != projector.ModeCopy {
			continue
		}
		p, err := reg.Profile(k.Target)
		if err != nil {
			return nil, nil, err
		}
		if slices.Contains(p.AllowedModes, projector.ModeSymlink) || slices.Contains(p.AllowedModes, projector.ModeJunction) {
			out = append(out, Finding{Kind: FindingDegradedCopy, Key: k, Path: rec.TargetPath, Detail: "a copy deploy; turn on Windows Developer Mode so apm-go can link instead"})
		}
	}
	return out, faults, nil
}

func (ss *session) damagedObjects() ([]Finding, map[string]error) {
	kinds := map[ObjectFault]FindingKind{ObjectMissing: FindingMissingObject, ObjectModified: FindingModifiedObject, ObjectUnreadable: FindingUnreadableObject}
	store := NewObjectStore(ss.svc.Paths)
	var out []Finding
	faults := map[string]error{}
	for _, id := range sortedKeys(ss.cfg.Skills) {
		var active projector.Digest
		if ss.cfg.Skills[id].Source.Type != SourceLocalLink {
			active = ss.st.Skills[id].ActiveRev
		}
		for _, rev := range ss.deployedRevs(id, active) {
			err := store.Check(id, rev)
			var oe *ObjectError
			if err == nil || errors.As(err, &oe) && oe.Fault == ObjectMissing && rev != active {
				continue
			}
			out = append(out, Finding{Kind: kinds[oe.Fault], Key: ProjectionKey{Skill: id}, Path: oe.Path, Detail: textOfErr(oe.Err)})
			faults[oe.Path] = err
		}
	}
	return out, faults
}

func (ss *session) deployedRevs(id SkillID, active projector.Digest) []projector.Digest {
	var revs []projector.Digest
	if active != "" {
		revs = append(revs, active)
	}
	for _, k := range sortedProjectionKeys(ss.st.Projections) {
		if k.Skill != id {
			continue
		}
		for _, rev := range NewObjectStore(ss.svc.Paths).recordedRevs(ss.st.Projections[k]) {
			if !slices.Contains(revs, rev) {
				revs = append(revs, rev)
			}
		}
	}
	return revs
}

func textOfErr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func sortedProjectionKeys(m map[ProjectionKey]SkillProjection) []ProjectionKey {
	keys := make([]ProjectionKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)
	return keys
}

func (ss *session) leftovers(reg projector.TargetRegistry) (owned, unowned, kept []string, err error) {
	store, err := projector.Resolve(ss.svc.Paths.Root())
	if err != nil {
		return nil, nil, nil, err
	}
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
		real, err := projector.Resolve(dir)
		if err != nil {
			return nil, nil, nil, err
		}
		inStore := projector.Inside(store, real)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), projector.StagePrefix) {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if !inStore && driverStage(p) {
				owned = append(owned, p)
			} else {
				unowned = append(unowned, p)
			}
		}
	}
	staging, _, ok, err := NewObjectStore(ss.svc.Paths).realDir(false, "staging")
	if err != nil || !ok {
		return owned, unowned, nil, err
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", staging, err)
	}
	for _, e := range entries {
		p := filepath.Join(staging, e.Name())
		if old := filepath.Join(p, replacedDir); e.IsDir() && !isMissing(old) {
			kept = append(kept, old)
			continue
		}
		if storeStage(p) {
			owned = append(owned, p)
		} else {
			unowned = append(unowned, p)
		}
	}
	return owned, unowned, kept, nil
}

func isMissing(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, fs.ErrNotExist)
}

func validStageName(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	n, err := strconv.ParseUint(suffix, 10, 32)
	return ok && err == nil && strconv.FormatUint(n, 10) == suffix
}

func driverStage(dir string) bool {
	if !validStageName(filepath.Base(dir), projector.StagePrefix) {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	p := filepath.Join(dir, projector.StageMarker)
	marker, err := os.Lstat(p)
	if err != nil || !marker.Mode().IsRegular() || marker.Size() != int64(len(projector.StageContents)) {
		return false
	}
	if data, err := os.ReadFile(p); err != nil || string(data) != projector.StageContents {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != projector.StageMarker && e.Name() != "new" && e.Name() != "old" {
			return false
		}
	}
	return true
}

func storeStage(dir string) bool {
	if !validStageName(filepath.Base(dir), "stage-") {
		return false
	}
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir()
}

func removeEntry(p string) error {
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 && info.IsDir() {
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		return nil
	}
	if err := os.Remove(p); err != nil {
		return fmt.Errorf("remove %s: %w", p, err)
	}
	return nil
}

func (ss *session) discover(reg projector.TargetRegistry) ([]DiscoveredSkill, error) {
	out := []DiscoveredSkill{}
	for _, t := range projector.TargetKeys() {
		dir, err := reg.SkillsDir(t)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if strings.HasPrefix(e.Name(), projector.StagePrefix) || ss.managedPath(p) {
				continue
			}
			if info, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil || !info.Mode().IsRegular() {
				continue
			}
			fingerprint := ""
			if d, err := projector.HashTree(p); err == nil {
				fingerprint = string(d)
			}
			out = append(out, DiscoveredSkill{ID: string(t) + ":" + e.Name(), Target: t, FoundPath: p, NameGuess: e.Name(), Fingerprint: fingerprint})
		}
	}
	return out, nil
}

func (ss *session) managedPath(p string) bool {
	for _, rec := range ss.st.Projections {
		if projector.SameLocation(rec.TargetPath, p) || rec.Pending != nil && projector.SameLocation(rec.Pending.TargetPath, p) {
			return true
		}
	}
	return false
}
