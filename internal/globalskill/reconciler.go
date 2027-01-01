package globalskill

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type Projector interface {
	Project(projector.Request) (projector.Result, error)
	Remove(projector.Request) (projector.Result, error)
	Check(projector.Request) error
}

type Reconciler struct {
	Paths          Paths
	Home           string
	Registry       projector.TargetRegistry
	NewProjector   func(projector.TargetRegistry) Projector
	Policy         PolicyResolver
	Now            func() time.Time
	Commit         func(State) error
	WarnUnreadable func(string)
	projector      Projector
	chosen         map[SkillID]projector.Digest
}

type Outcome string

const (
	OutcomeUnchanged Outcome = "unchanged"
	OutcomeRefreshed Outcome = "refreshed"
	OutcomeProjected Outcome = "projected"
	OutcomeRemoved   Outcome = "removed"
	OutcomeReleased  Outcome = "released"
	OutcomeConflict  Outcome = "conflict"
	OutcomeFailed    Outcome = "failed"
)

type ProjectionResult struct {
	Key      ProjectionKey
	Outcome  Outcome
	Path     string
	Mode     projector.Mode
	Fallback error
	Leftover string
	Err      error
}

type ReconcileReport struct {
	Results []ProjectionResult
}

func (r ReconcileReport) Problems() []ProjectionResult {
	var out []ProjectionResult
	for _, res := range r.Results {
		if res.Err != nil {
			out = append(out, res)
		}
	}
	return out
}

func (r *ReconcileReport) refresh(st State, replaced func(SkillID) bool) {
	for i, res := range r.Results {
		if res.Outcome == OutcomeUnchanged && st.Projections[res.Key].Mode != projector.ModeCopy && replaced(res.Key.Skill) {
			r.Results[i].Outcome = OutcomeRefreshed
		}
	}
}

func (r Reconciler) Apply(cfg Config, st State, scope Scope, force bool) (State, ReconcileReport, error) {
	st = st.clone()
	r.projector = r.NewProjector(r.Registry)
	policy := r.Policy
	if policy == nil {
		policy = TargetListPolicy{}
	}
	desired := policy.Desired(cfg)
	var keys []ProjectionKey
	for k := range desired {
		if scope.Contains(k) {
			keys = append(keys, k)
		}
	}
	for k := range st.Projections {
		if scope.Contains(k) && !desired[k] {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, compareKeys)
	var rep ReconcileReport
	commit := func() error {
		if r.Commit == nil {
			return nil
		}
		return r.Commit(st)
	}
	run := func(res ProjectionResult, changed bool) error {
		rep.Results = append(rep.Results, res)
		if changed {
			return commit()
		}
		return nil
	}
	unproven := func(k ProjectionKey) bool {
		rec, has := st.Projections[k]
		if !has || force || !rec.unproven() {
			return false
		}
		rep.Results = append(rep.Results, ProjectionResult{Key: k, Outcome: OutcomeConflict, Path: rec.TargetPath, Mode: rec.Mode, Err: errUnproven})
		return true
	}
	for _, k := range keys {
		rec, has := st.Projections[k]
		if !has || desired[k] || unproven(k) {
			continue
		}
		res, changed := r.remove(&st, cfg, rec, force)
		if err := run(res, changed); err != nil {
			return st, rep, err
		}
	}
	for _, k := range keys {
		if !desired[k] || unproven(k) {
			continue
		}
		res, changed, err := r.project(&st, cfg, k, force, commit)
		if err != nil {
			rep.Results = append(rep.Results, res)
			return st, rep, err
		}
		if err := run(res, changed); err != nil {
			return st, rep, err
		}
	}
	settled := settleRollbacks(r.Paths, &st, desired, scope)
	if (pruneSkills(&st, cfg, scope) || settled) && r.Commit != nil {
		return st, rep, r.Commit(st)
	}
	return st, rep, nil
}

func pruneSkills(st *State, cfg Config, scope Scope) bool {
	pruned := false
	for id := range st.Skills {
		if _, ok := cfg.Skills[id]; ok || !scopeCoversSkill(scope, id) || deployed(*st, id) {
			continue
		}
		delete(st.Skills, id)
		pruned = true
	}
	return pruned
}

func scopeCoversSkill(scope Scope, id SkillID) bool {
	return slices.ContainsFunc(projector.TargetKeys(), func(t projector.TargetKey) bool {
		return scope.Contains(ProjectionKey{Target: t, Skill: id})
	})
}

func deployed(st State, id SkillID) bool {
	for k := range st.Projections {
		if k.Skill == id {
			return true
		}
	}
	return false
}

func compareKeys(a, b ProjectionKey) int {
	ta, tb := slices.Index(projector.TargetKeys(), a.Target), slices.Index(projector.TargetKeys(), b.Target)
	if ta != tb {
		return ta - tb
	}
	return strings.Compare(string(a.Skill), string(b.Skill))
}

func (r Reconciler) targetPath(cfg Config, k ProjectionKey) (string, error) {
	sk, ok := cfg.Skills[k.Skill]
	if !ok {
		return "", fmt.Errorf("skill %s is not in the config", k.Skill)
	}
	dir, err := r.Registry.SkillsDir(k.Target)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sk.Name), nil
}

func (r Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func recordedPolicy(rec SkillProjection, force bool) projector.ReplacePolicy {
	if force {
		return projector.UserConfirmed{}
	}
	return projector.Recorded{Mode: rec.Mode, SourceHash: rec.SourceHash, SourcePath: rec.SourcePath}
}

func (r Reconciler) fence(st State, cfg Config, k ProjectionKey, own ...string) projector.Fence {
	f := projector.Fence{Store: r.Paths.Root(), Own: own}
	for _, key := range slices.SortedFunc(maps.Keys(st.Projections), compareKeys) {
		p := st.Projections[key]
		f.Sources = append(f.Sources, p.SourcePath)
		if p.Pending != nil {
			f.Sources = append(f.Sources, p.Pending.SourcePath)
		}
		if key == k {
			for _, e := range p.entries() {
				if !slices.ContainsFunc(own, func(o string) bool { return projector.SameLocation(o, e) }) {
					f.Entries = append(f.Entries, e)
				}
			}
			continue
		}
		f.Entries = append(f.Entries, p.entries()...)
	}
	for _, id := range slices.Sorted(maps.Keys(cfg.Skills)) {
		if sk := cfg.Skills[id]; sk.Source.Type == SourceLocalLink {
			if p, err := r.linkSource(sk.Source); err == nil {
				f.Sources = append(f.Sources, p)
			}
		}
	}
	return f
}

func (p SkillProjection) entries() []string {
	out := []string{p.TargetPath}
	if p.Pending != nil {
		out = append(out, p.Pending.TargetPath)
	}
	return out
}

func (r Reconciler) remove(st *State, cfg Config, rec SkillProjection, force bool) (ProjectionResult, bool) {
	k := rec.Key()
	out := ProjectionResult{Key: k, Path: rec.TargetPath, Mode: rec.Mode}
	fail := func(err error) (ProjectionResult, bool) {
		out.Outcome, out.Err = OutcomeFailed, err
		return out, putRecord(st, rec.marked(ProjectionError, err))
	}
	if rec.Pending != nil {
		pending := rec.pendingRecord()
		gone, res, err := r.unproject(*st, cfg, pending, force)
		out.Leftover = res.Leftover
		if !gone {
			return fail(fmt.Errorf("remove the projection an unfinished move left at %s: %w", pending.TargetPath, err))
		}
		rec.Pending = nil
	}
	gone, res, err := r.unproject(*st, cfg, rec, force)
	if out.Leftover == "" {
		out.Leftover = res.Leftover
	}
	if !gone {
		return fail(err)
	}
	out.Outcome = OutcomeRemoved
	if err != nil {
		out.Outcome, out.Err = OutcomeReleased, err
	}
	delete(st.Projections, k)
	return out, true
}

func (p SkillProjection) unproven() bool {
	return p.Mode == projector.ModeCopy && p.SourceHash == "" || p.Pending != nil && p.Pending.Mode == projector.ModeCopy && p.Pending.SourceHash == ""
}

func (p SkillProjection) marked(status ProjectionStatus, err error) SkillProjection {
	if p.unproven() {
		return p
	}
	p.Status, p.LastError = status, errText(err.Error())
	return p
}

func putRecord(st *State, next SkillProjection) bool {
	if prev, ok := st.Projections[next.Key()]; ok && sameRecord(prev, next) {
		return false
	}
	st.Projections[next.Key()] = next
	return true
}

func (p SkillProjection) pendingRecord() SkillProjection {
	return SkillProjection{SkillID: p.SkillID, Target: p.Target, TargetPath: p.Pending.TargetPath, SourcePath: p.Pending.SourcePath, Mode: p.Pending.Mode, SourceHash: p.Pending.SourceHash}
}

func (r Reconciler) unproject(st State, cfg Config, rec SkillProjection, force bool) (bool, projector.Result, error) {
	driver, err := r.projectorAt(rec.Target, filepath.Dir(rec.TargetPath))
	if err != nil {
		return false, projector.Result{}, err
	}
	req := projector.Request{Target: rec.Target, Name: filepath.Base(rec.TargetPath), Source: rec.SourcePath, Policy: recordedPolicy(rec, force), Fence: r.fence(st, cfg, rec.Key(), rec.TargetPath),
		BeforeSwap: func(projector.Result) error { return gitops.BeginWrite() }}
	res, err := driver.Remove(req)
	var conflict *projector.ConflictError
	switch {
	case err == nil:
		return true, res, nil
	case errors.As(err, &conflict):
		return true, res, err
	}
	return false, res, err
}

func settlePending(rec SkillProjection) (SkillProjection, error) {
	switch held, err := holds(rec.pendingRecord()); {
	case err != nil:
		return rec, err
	case held && !rec.pendingRecord().unproven():
		p := rec.pendingRecord()
		p.Status, p.LastError, p.SyncedAt = rec.Status, rec.LastError, rec.SyncedAt
		return p, nil
	}
	o, err := projector.Inspect(rec.TargetPath, rec.SourcePath)
	if err != nil {
		return rec, err
	}
	held, err := holds(rec)
	if err != nil {
		return rec, err
	}
	if held || o.State == projector.Absent {
		rec.Pending = nil
		return rec, nil
	}
	return rec, &projector.ConflictError{Observation: o, Policy: recordedPolicy(rec, false), Reason: "it is neither the projection recorded there nor the one an unfinished move left at " + rec.Pending.TargetPath}
}

func onlyPending(rec SkillProjection) (*SkillProjection, bool, error) {
	o, err := projector.Inspect(rec.TargetPath, rec.SourcePath)
	if err != nil || o.State != projector.Absent {
		return nil, false, err
	}
	p := rec.pendingRecord()
	held, err := holds(p)
	if err != nil {
		return nil, false, err
	}
	p.Status, p.LastError, p.SyncedAt = rec.Status, rec.LastError, rec.SyncedAt
	return &p, held && !p.unproven(), nil
}

func (r Reconciler) warnUnreadable(dir string) {
	if r.WarnUnreadable == nil {
		return
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			var f *os.File
			f, err = os.Open(p)
			if err == nil {
				_, err = io.Copy(io.Discard, f)
				f.Close()
			}
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.WarnUnreadable(p)
		}
		return nil
	})
}

func (r Reconciler) onlyPendingIsWhole(st State, rec SkillProjection, src string) (bool, error) {
	main, err := r.whole(st, rec, src)
	if main {
		return false, nil
	}
	pending, perr := r.whole(st, rec.pendingRecord(), src)
	if pending {
		return true, nil
	}
	if perr != nil {
		return err == nil, err
	}
	return false, nil
}

func (r Reconciler) whole(st State, rec SkillProjection, src string) (bool, error) {
	if _, err := os.Stat(filepath.Join(rec.TargetPath, "SKILL.md")); err != nil {
		return false, unlessMissing(err)
	}
	sources := []string{rec.SourcePath, src}
	for _, rev := range st.Skills[rec.SkillID].Revisions {
		sources = append(sources, r.Paths.ObjectDir(rec.SkillID, rev.Rev))
	}
	store := NewObjectStore(r.Paths)
	known := []projector.Digest{rec.SourceHash}
	var unread error
	for _, s := range sources {
		if rev, ok := store.revAt(rec.SkillID, s); ok {
			known = append(known, rev)
			if objectFault(store.Check(rec.SkillID, rev)) == ObjectModified {
				continue
			}
		}
		ok, err := holdsTree(rec.TargetPath, s)
		if ok {
			return true, nil
		}
		unread = errors.Join(unread, err)
	}
	if unread != nil {
		return false, unread
	}
	h, err := projector.HashTree(rec.TargetPath)
	return h != "" && slices.Contains(known, h), unlessMissing(err)
}

func holdsTree(dir, source string) (bool, error) {
	entries, err := projector.ListTree(source)
	if err != nil || !slices.ContainsFunc(entries, func(e projector.TreeEntry) bool { return e.Rel == "SKILL.md" }) {
		return false, unlessMissing(err)
	}
	for _, e := range append([]projector.TreeEntry{{Abs: source, Dir: true}}, entries...) {
		p := filepath.Join(dir, filepath.FromSlash(e.Rel))
		info, err := os.Stat(p)
		if err != nil || info.IsDir() != e.Dir {
			return false, unlessMissing(err)
		}
		if e.Dir {
			continue
		}
		if !info.Mode().IsRegular() || info.Size() != e.Size {
			return false, nil
		}
		want, err := os.ReadFile(e.Abs)
		if err != nil {
			return false, err
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
			return false, err
		}
	}
	return true, nil
}

func unlessMissing(err error) error {
	var link *archive.SymlinkError
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.As(err, &link) {
		return nil
	}
	return err
}

func holds(rec SkillProjection) (bool, error) {
	o, err := projector.Authorize(rec.TargetPath, rec.SourcePath, recordedPolicy(rec, false))
	var conflict *projector.ConflictError
	switch {
	case errors.As(err, &conflict):
		return false, nil
	case err != nil:
		return false, err
	}
	return o.State != projector.Absent, nil
}

func (r Reconciler) projectorAt(t projector.TargetKey, dir string) (Projector, error) {
	current, err := r.Registry.SkillsDir(t)
	if err != nil {
		return nil, err
	}
	if samePath(current, dir) {
		return r.projector, nil
	}
	reg, err := projector.NewTargetRegistry(r.Home, map[projector.TargetKey]string{t: dir})
	if err != nil {
		return nil, fmt.Errorf("the recorded skills directory %s of target %s: %w", dir, t, err)
	}
	return r.NewProjector(reg), nil
}

func (r Reconciler) project(st *State, cfg Config, k ProjectionKey, force bool, commit func() error) (ProjectionResult, bool, error) {
	rec, has := st.Projections[k]
	out := ProjectionResult{Key: k}
	changed := false
	save := func(next SkillProjection) error {
		if putRecord(st, next) {
			changed = true
			return commit()
		}
		return nil
	}
	mark := func(outcome Outcome, status ProjectionStatus, err error) (ProjectionResult, bool, error) {
		out.Outcome, out.Err = outcome, err
		if !has {
			return out, changed, nil
		}
		return out, putRecord(st, rec.marked(status, err)) || changed, nil
	}
	failed := func(err error) (ProjectionResult, bool, error) {
		var conflict *projector.ConflictError
		if errors.As(err, &conflict) {
			return mark(OutcomeConflict, ProjectionConflict, err)
		}
		return mark(OutcomeFailed, ProjectionError, err)
	}
	path, err := r.targetPath(cfg, k)
	if err != nil {
		return mark(OutcomeFailed, ProjectionError, err)
	}
	out.Path = path
	src, hash, err := r.source(cfg, *st, k.Skill)
	if err != nil {
		return mark(OutcomeFailed, ProjectionError, err)
	}
	if has && rec.Pending != nil && projector.SameLocation(rec.Pending.TargetPath, rec.TargetPath) {
		settled, err := settlePending(rec)
		var conflict *projector.ConflictError
		switch {
		case err == nil:
			rec = settled
		case force && errors.As(err, &conflict):
			rec.Pending = nil
		default:
			return failed(err)
		}
	}
	retryMove := force && has && rec.Pending != nil
	replacesPending := false
	if has && rec.Pending != nil && !projector.SameLocation(rec.Pending.TargetPath, path) {
		moved, held, err := onlyPending(rec)
		switch {
		case err != nil:
			return failed(err)
		case held:
			rec = *moved
			if err := save(rec); err != nil {
				return out, true, err
			}
		default:
			replacesPending = force && (moved != nil || projector.SameLocation(rec.TargetPath, path))
		}
	}
	name := cfg.Skills[k.Skill].Name
	request := func(policy projector.ReplacePolicy) projector.Request {
		if force {
			policy = projector.UserConfirmed{}
		}
		var own []string
		if has {
			own = rec.entries()
		}
		return projector.Request{Target: k.Target, Name: name, Source: src, Policy: policy, Fence: r.fence(*st, cfg, k, own...)}
	}
	entry := func(res projector.Result) SkillProjection {
		next := SkillProjection{SkillID: k.Skill, Target: k.Target, TargetPath: res.Path, SourcePath: src, Mode: res.Mode, Status: ProjectionOK, SourceHash: hash}
		if res.Mode == projector.ModeCopy {
			next.SourceHash = res.SourceHash
		}
		return next
	}
	finish := func(next SkillProjection, res projector.Result) (ProjectionResult, bool, error) {
		out.Outcome = OutcomeProjected
		if !res.Changed {
			out.Outcome = OutcomeUnchanged
			if prev, ok := st.Projections[k]; ok && sameRecord(prev, next) {
				return out, changed, nil
			}
		}
		next.SyncedAt = r.now()
		st.Projections[k] = next
		return out, true, nil
	}
	retire := func(old SkillProjection) (bool, error) {
		if retryMove {
			r.warnUnreadable(old.TargetPath)
		}
		gone, res, err := r.unproject(*st, cfg, old, force)
		if out.Leftover == "" {
			out.Leftover = res.Leftover
		}
		if !gone {
			return false, fmt.Errorf("remove the projection at %s: %w", old.TargetPath, err)
		}
		return true, nil
	}
	if has && rec.Pending != nil && !replacesPending {
		keepsPending := false
		switch {
		case projector.SameLocation(rec.TargetPath, path):
			if err := r.projector.Check(request(recordedPolicy(rec, false))); err != nil {
				return failed(err)
			}
			if _, err := retire(rec.pendingRecord()); err != nil {
				return mark(OutcomeFailed, ProjectionError, err)
			}
		case projector.SameLocation(rec.Pending.TargetPath, path):
			err := r.projector.Check(request(recordedPolicy(rec.pendingRecord(), false)))
			var conflict *projector.ConflictError
			if err != nil && errors.As(err, &conflict) {
				rec.Pending = nil
				if serr := save(rec); serr != nil {
					return out, true, serr
				}
				if cerr := r.projector.Check(request(projector.NoClobber{})); cerr != nil {
					err = cerr
				}
			}
			if err != nil {
				return failed(err)
			}
			if rec.Pending != nil {
				o, err := projector.Inspect(rec.Pending.TargetPath, rec.Pending.SourcePath)
				if err != nil {
					return failed(err)
				}
				if keepsPending = force || o.State == projector.Absent; keepsPending {
					break
				}
			}
			if _, err := retire(rec); err != nil {
				return mark(OutcomeFailed, ProjectionError, err)
			}
			moved := rec.pendingRecord()
			moved.Status, moved.LastError, moved.SyncedAt = rec.Status, rec.LastError, rec.SyncedAt
			rec = moved
			if err := save(rec); err != nil {
				return out, true, err
			}
		default:
			if err := r.projector.Check(request(projector.NoClobber{})); err != nil {
				return failed(err)
			}
			goes := rec.pendingRecord()
			if force {
				if keepsPending, err = r.onlyPendingIsWhole(*st, rec, src); err != nil {
					return failed(err)
				}
				if replacesPending = keepsPending; keepsPending {
					goes = rec
				}
			}
			if _, err := retire(goes); err != nil {
				return mark(OutcomeFailed, ProjectionError, err)
			}
		}
		if !keepsPending {
			rec.Pending = nil
			if err := save(rec); err != nil {
				return out, true, err
			}
		}
	}
	inPlace := has && projector.SameLocation(rec.TargetPath, path)
	var policy projector.ReplacePolicy = projector.NoClobber{}
	if inPlace {
		policy = recordedPolicy(rec, false)
	}
	claimOf := func(next SkillProjection) SkillProjection {
		if has && !replacesPending {
			claim := rec
			claim.Pending = &PendingProjection{TargetPath: next.TargetPath, SourcePath: next.SourcePath, Mode: next.Mode, SourceHash: next.SourceHash}
			return claim
		}
		next.Status, next.LastError, next.Pending = ProjectionError, errText(unfinishedText), rec.Pending
		return next
	}
	claimed := false
	var claimErr error
	req := request(policy)
	req.BeforeSwap = func(res projector.Result) error {
		if claimErr = save(claimOf(entry(res))); claimErr == nil {
			claimErr = gitops.BeginWrite()
		}
		claimed = claimErr == nil
		if claimed && retryMove && (inPlace || rec.Pending != nil && projector.SameLocation(rec.Pending.TargetPath, path)) {
			r.warnUnreadable(path)
		}
		return claimErr
	}
	res, err := r.projector.Project(req)
	out.Mode, out.Fallback = res.Mode, res.Fallback
	if out.Leftover == "" {
		out.Leftover = res.Leftover
	}
	if err != nil {
		if claimed || claimErr != nil {
			if has {
				st.Projections[k] = rec
			} else {
				delete(st.Projections, k)
			}
			changed = changed || claimed
		}
		if claimErr != nil {
			return out, true, claimErr
		}
		return failed(err)
	}
	next := entry(res)
	if !has || inPlace && !replacesPending {
		return finish(next, res)
	}
	old := rec
	if replacesPending {
		old = rec.pendingRecord()
	}
	rec = claimOf(next)
	if err := save(rec); err != nil {
		return out, true, err
	}
	if _, err := retire(old); err != nil {
		return mark(OutcomeFailed, ProjectionError, err)
	}
	res.Changed = true
	return finish(next, res)
}

func (r Reconciler) linkSource(src Source) (string, error) {
	ref := src.Ref
	if src.Subpath != "" {
		ref = filepath.Join(ref, filepath.FromSlash(src.Subpath))
	}
	return NewObjectStore(r.Paths).ResolveLink(r.Home, ref)
}

func (r Reconciler) source(cfg Config, st State, id SkillID) (string, projector.Digest, error) {
	sk := cfg.Skills[id]
	if sk.Source.Type == SourceLocalLink {
		p, err := r.linkSource(sk.Source)
		return p, "", err
	}
	s, ok := st.Skills[id]
	if !ok || s.ActiveRev == "" {
		return "", "", fmt.Errorf("skill %s has no active revision in the object store; install or upgrade it", id)
	}
	if r.chosen[id] != s.ActiveRev {
		if err := versionError(id, sk.Source, s, s.ActiveRev); err != nil {
			return "", "", err
		}
	}
	if err := NewObjectStore(r.Paths).Check(id, s.ActiveRev); err != nil {
		return "", "", err
	}
	return r.Paths.ObjectDir(id, s.ActiveRev), s.ActiveRev, nil
}

func sameRecord(a, b SkillProjection) bool {
	return a.SkillID == b.SkillID && a.Target == b.Target && a.TargetPath == b.TargetPath &&
		a.SourcePath == b.SourcePath && a.Mode == b.Mode && a.Status == b.Status &&
		a.SourceHash == b.SourceHash && textOf(a.LastError) == textOf(b.LastError) &&
		(a.Pending == nil) == (b.Pending == nil) && (a.Pending == nil || *a.Pending == *b.Pending)
}

func errText(s string) *string { return &s }

func textOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (st State) clone() State {
	out := State{
		Skills:      maps.Clone(st.Skills),
		Projections: maps.Clone(st.Projections),
		Discovered:  slices.Clone(st.Discovered),
		unproven:    st.unproven,
	}
	if out.Skills == nil {
		out.Skills = map[SkillID]SkillState{}
	}
	if out.Projections == nil {
		out.Projections = map[ProjectionKey]SkillProjection{}
	}
	if out.Discovered == nil {
		out.Discovered = []DiscoveredSkill{}
	}
	for id, sk := range out.Skills {
		sk.Revisions = slices.Clone(sk.Revisions)
		out.Skills[id] = sk
	}
	return out
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

const unfinishedText = "apm-go was putting this projection in place and did not finish; a reconcile finishes it"
