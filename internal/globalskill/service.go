package globalskill

import (
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/semver"
)

type Service struct {
	Paths        Paths
	Home         string
	Fetchers     map[SourceType]Fetcher
	NewProjector func(projector.TargetRegistry) Projector
	Policy       PolicyResolver
	Now          func() time.Time
	LockTimeout  time.Duration
	rename       func(from, to string) error
	removeAll    func(path string) error
	stateSaves   *int
	commitFault  func() error
}

func NewService(home string) (Service, error) {
	p, err := NewPaths(DefaultRoot(home))
	if err != nil {
		return Service{}, err
	}
	return Service{
		Paths:        p,
		Home:         home,
		Fetchers:     DefaultFetchers(home),
		NewProjector: func(r projector.TargetRegistry) Projector { return projector.NewDriver(r, nil) },
		Policy:       TargetListPolicy{},
		LockTimeout:  30 * time.Second,
		rename:       os.Rename,
		removeAll:    os.RemoveAll,
	}, nil
}

type session struct {
	svc    Service
	cfg    Config
	st     State
	chosen map[SkillID]projector.Digest
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Service) locked(fn func(*session) error) (err error) {
	timeout := s.LockTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	lock, err := AcquireLock(s.Paths.LockFile(), timeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	cfg, err := NewConfigStore(s.Paths).Load()
	if err != nil {
		return err
	}
	st, err := NewStateStore(s.Paths).Load()
	if err != nil {
		return err
	}
	return fn(&session{svc: s, cfg: cfg, st: st})
}

func (s Service) saveState(st State) error {
	if s.stateSaves != nil {
		*s.stateSaves++
	}
	return NewStateStore(s.Paths).Save(st)
}

func (s Service) commit(st State) error {
	if s.commitFault != nil {
		if err := s.commitFault(); err != nil {
			return err
		}
	}
	return s.saveState(st)
}

func (ss *session) saveState() error { return ss.svc.saveState(ss.st) }

func (ss *session) saveConfig() error { return NewConfigStore(ss.svc.Paths).Save(ss.cfg) }

func (ss *session) checkConfig() error {
	if err := ss.cfg.Validate(); err != nil {
		return fmt.Errorf("refusing to write %s: %w", ss.svc.Paths.ConfigFile(), err)
	}
	return nil
}

func (ss *session) policy() PolicyResolver {
	if ss.svc.Policy == nil {
		return TargetListPolicy{}
	}
	return ss.svc.Policy
}

func (ss *session) registry() (projector.TargetRegistry, error) {
	overrides := map[projector.TargetKey]string{}
	for t, tc := range ss.cfg.Targets {
		if tc.OverrideSkillsDir != "" {
			overrides[t] = tc.OverrideSkillsDir
		}
	}
	return projector.NewTargetRegistry(ss.svc.Home, overrides)
}

func (ss *session) reconciler() (Reconciler, error) {
	reg, err := ss.registry()
	if err != nil {
		return Reconciler{}, err
	}
	newProjector := ss.svc.NewProjector
	if newProjector == nil {
		newProjector = func(r projector.TargetRegistry) Projector { return projector.NewDriver(r, nil) }
	}
	return Reconciler{
		Paths:        ss.svc.Paths,
		Home:         ss.svc.Home,
		Registry:     reg,
		NewProjector: newProjector,
		Policy:       ss.svc.Policy,
		Now:          ss.svc.Now,
		Commit:       ss.svc.commit,
		chosen:       ss.chosen,
	}, nil
}

func (ss *session) reconcile(scope Scope, force bool) (ReconcileReport, error) {
	r, err := ss.reconciler()
	if err != nil {
		return ReconcileReport{}, err
	}
	st, rep, err := r.Apply(ss.cfg, ss.st, scope, force)
	ss.st = st
	return rep, err
}

func (ss *session) reconcileKeys(keys []ProjectionKey, force bool) (ReconcileReport, error) {
	if len(keys) == 0 {
		return ReconcileReport{}, nil
	}
	return ss.reconcile(Scope{Keys: keys}, force)
}

type HeldEntry struct {
	Result         ProjectionResult
	Paths          []string
	Excluded       bool
	TargetDisabled bool
	SkillDisabled  bool
}

func (ss *session) reconcileNamed(targets []projector.TargetKey, ids []SkillID, force bool) (rep ReconcileReport, held []HeldEntry, err error) {
	desired := ss.policy().Desired(ss.cfg)
	var deployed, outside []ProjectionKey
	for _, k := range keysOf(targets, ids) {
		if desired[k] {
			deployed = append(deployed, k)
		} else {
			outside = append(outside, k)
		}
	}
	rep, err = ss.reconcileKeys(outside, false)
	held = ss.heldEntries(rep, desired)
	if err != nil {
		return rep, held, err
	}
	rest, err := ss.reconcileKeys(deployed, force)
	rep.Results = append(rep.Results, rest.Results...)
	return rep, held, err
}

func (ss *session) heldEntries(rep ReconcileReport, desired map[ProjectionKey]bool) (out []HeldEntry) {
	for _, r := range rep.Problems() {
		if desired[r.Key] {
			continue
		}
		out = append(out, HeldEntry{
			Result:         r,
			Paths:          ss.heldPaths(r),
			Excluded:       SkillSources(ss.cfg, r.Key.Target, r.Key.Skill).Excluded,
			TargetDisabled: !ss.cfg.Targets[r.Key.Target].Enabled,
			SkillDisabled:  !ss.cfg.Skills[r.Key.Skill].Enabled,
		})
	}
	return out
}

func (ss *session) heldPaths(r ProjectionResult) (out []string) {
	if !errors.Is(r.Err, errUnproven) {
		return []string{r.Path}
	}
	rec := ss.st.Projections[r.Key]
	if rec.Pending != nil && rec.pendingRecord().unproven() {
		out = append(out, rec.Pending.TargetPath)
	}
	rec.Pending = nil
	if rec.unproven() && !slices.Contains(out, rec.TargetPath) {
		out = append([]string{rec.TargetPath}, out...)
	}
	return out
}

func keysOf(targets []projector.TargetKey, ids []SkillID) (out []ProjectionKey) {
	for _, t := range targets {
		for _, id := range ids {
			out = append(out, ProjectionKey{Target: t, Skill: id})
		}
	}
	return out
}

func (s Service) Reconcile(scope Scope, force bool) (rep ReconcileReport, err error) {
	err = s.locked(func(ss *session) error {
		rep, err = ss.reconcile(scope, force)
		return err
	})
	return rep, err
}

type InstallRequest struct {
	Source  Source
	Name    string
	Targets []projector.TargetKey
	Group   GroupID
	Tags    []string
	Force   bool
}

type InstallResult struct {
	ID      SkillID
	Rev     projector.Digest
	Fetched bool
	Targets []projector.TargetKey
	Handover
	Restored  []KeySource
	Reconcile ReconcileReport
	Held      []HeldEntry
	Warnings  []error
}

func SkillNameFromSource(src Source) (string, error) {
	ref := src.Ref
	if src.Subpath != "" {
		ref = src.Subpath
	}
	ref = strings.TrimRight(strings.ReplaceAll(ref, `\`, "/"), "/")
	name := strings.TrimSuffix(path.Base(ref), ".git")
	if err := checkDirName(name); err != nil {
		return "", fmt.Errorf("cannot name the skill after %q: %w; give a name", src.Ref, err)
	}
	return name, nil
}

func (s Service) Install(req InstallRequest) (res InstallResult, err error) {
	if req.Group != "" && len(req.Targets) > 0 {
		return res, fmt.Errorf("name a group or targets, not both")
	}
	var t SourceType
	if err := t.UnmarshalText([]byte(req.Source.Type)); err != nil {
		return res, err
	}
	if err := checkSourceVersion(req.Source); err != nil {
		return res, fmt.Errorf("source version: %w", err)
	}
	name := req.Name
	if name == "" {
		if name, err = SkillNameFromSource(req.Source); err != nil {
			return res, err
		}
	}
	id, err := ParseSkillID(name)
	if err != nil {
		return res, err
	}
	res.ID = id
	err = s.locked(func(ss *session) error {
		var err error
		if req.Group != "" {
			if _, err := ss.group(req.Group); err != nil {
				return err
			}
			res.Targets = Subscribers(ss.cfg, req.Group)
		} else if res.Targets, res.Skipped, err = ss.installTargets(req.Targets, id); err != nil {
			return err
		}
		existing, known := ss.cfg.Skills[id]
		if known && existing.Source != req.Source {
			return fmt.Errorf("skill %s is already installed from %s %s; uninstall it first", id, existing.Source.Type, existing.Source.Ref)
		}
		if !known {
			ss.cfg.Skills[id] = SkillConfig{Kind: KindSkill, Name: name, Enabled: true, Tags: slices.Clone(req.Tags), Source: req.Source}
		}
		if req.Group != "" {
			res.Handover = ss.addMembers(req.Group, []SkillID{id})
		} else {
			res.Restored = ss.enableOn(id, res.Targets)
		}
		if err := ss.checkConfig(); err != nil {
			return err
		}
		fresh := !known || !ss.ledgerFrom(id, req.Source)
		need := fresh
		if !fresh {
			if need, err = ss.needsObject(id, req.Source); err != nil {
				return err
			}
		}
		if need {
			rev, warnings, err := ss.materialize(id, req.Source, fresh)
			res.Warnings = append(res.Warnings, warnings...)
			if err != nil {
				return err
			}
			res.Rev, res.Fetched = rev, req.Source.Type != SourceLocalLink
			if err := ss.saveState(); err != nil {
				return err
			}
		} else {
			res.Rev = ss.st.Skills[id].ActiveRev
		}
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, res.Held, err = ss.reconcileNamed(res.Targets, []SkillID{id}, req.Force)
		return err
	})
	return res, err
}

func (ss *session) installTargets(asked []projector.TargetKey, id SkillID) (targets []projector.TargetKey, skipped []ProjectionKey, err error) {
	if len(asked) > 0 {
		targets, err = checkTargets(asked)
		return targets, nil, err
	}
	found, err := ss.defaultTargets()
	if err != nil {
		return nil, nil, err
	}
	for _, t := range found {
		if SkillSources(ss.cfg, t, id).Excluded {
			skipped = append(skipped, ProjectionKey{Target: t, Skill: id})
		} else {
			targets = append(targets, t)
		}
	}
	return targets, skipped, nil
}

func (ss *session) defaultTargets() ([]projector.TargetKey, error) {
	reg, err := ss.registry()
	if err != nil {
		return nil, err
	}
	var out []projector.TargetKey
	for _, t := range projector.TargetKeys() {
		if tc, ok := ss.cfg.Targets[t]; ok && tc.Enabled {
			out = append(out, t)
			continue
		}
		dirs, err := reg.DetectDirs(t)
		if err != nil {
			return nil, err
		}
		for _, d := range dirs {
			if info, err := os.Stat(d); err == nil && info.IsDir() {
				out = append(out, t)
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no target is enabled in the config or installed in %s; name one with --target", ss.svc.Home)
	}
	return out, nil
}

func dedupTargets(in []projector.TargetKey) []projector.TargetKey {
	var out []projector.TargetKey
	for _, t := range projector.TargetKeys() {
		if slices.Contains(in, t) {
			out = append(out, t)
		}
	}
	return out
}

func (sk SkillState) source() (Source, bool) {
	return Source{Type: sk.SourceType, Ref: sk.SourceRef, Subpath: sk.SourceSubpath, Branch: sk.SourceBranch}, sk.SourceType != ""
}

func (ss *session) ledgerFrom(id SkillID, src Source) bool {
	from, known := ss.st.Skills[id].source()
	return known && from == src.origin()
}

func (ss *session) ledgerFromAnother(id SkillID, src Source) bool {
	from, known := ss.st.Skills[id].source()
	return known && from != src.origin()
}

func (ss *session) needsObject(id SkillID, src Source) (bool, error) {
	sk, ok := ss.st.Skills[id]
	if src.Type == SourceLocalLink {
		return !ok, nil
	}
	if !ok || sk.ActiveRev == "" || !sk.activeMatches(src.Version) {
		return true, nil
	}
	has, err := NewObjectStore(ss.svc.Paths).Has(id, sk.ActiveRev)
	return !has, err
}

func (sk SkillState) activeMatches(constraint string) bool {
	return sk.revMatches(sk.ActiveRev, constraint)
}

func (sk SkillState) revMatches(rev projector.Digest, constraint string) bool {
	if constraint == "" {
		return true
	}
	for _, r := range sk.Revisions {
		if r.Rev == rev {
			_, ok, err := semver.MaxSatisfying([]semver.TagInfo{{Name: r.ResolvedRef}}, constraint)
			return err == nil && ok
		}
	}
	return false
}

func versionError(id SkillID, src Source, sk SkillState, rev projector.Digest) error {
	if sk.revMatches(rev, src.Version) {
		return nil
	}
	e := &VersionMismatchError{Skill: id, Rev: rev, Constraint: src.Version}
	for _, r := range sk.Revisions {
		if r.Rev == rev {
			e.Version = r.ResolvedRef
		}
	}
	return e
}

func (ss *session) activeVersionError(id SkillID) error {
	sk, ok := ss.st.Skills[id]
	if !ok || sk.ActiveRev == "" {
		return nil
	}
	return versionError(id, ss.cfg.Skills[id].Source, sk, sk.ActiveRev)
}

type VersionMismatchError struct {
	Skill      SkillID
	Rev        projector.Digest
	Version    string
	Constraint string
}

func (e *VersionMismatchError) Error() string {
	v := e.Version
	if v == "" {
		v = string(e.Rev)
	}
	return fmt.Sprintf("revision %s of skill %s does not match its source.version %q; run upgrade or install to fetch a version that matches", v, e.Skill, e.Constraint)
}

func (ss *session) materialize(id SkillID, src Source, fresh bool) (projector.Digest, []error, error) {
	if src.Type == SourceLocalLink {
		p, err := NewObjectStore(ss.svc.Paths).ResolveLink(ss.svc.Home, linkRef(src))
		if err != nil {
			return "", nil, err
		}
		sk := SkillState{SourceRefResolved: p, Status: SkillOK, UpdateStatus: UpdateUnknown, Revisions: []SkillRevision{}}
		sk.recordSource(src)
		ss.st.Skills[id] = sk
		return "", nil, nil
	}
	rev, revision, res, warnings, err := ss.fetch(id, src)
	if err != nil {
		return "", warnings, err
	}
	if fresh {
		delete(ss.st.Skills, id)
	}
	ss.activate(id, src, rev, revision, res)
	return rev.Rev, warnings, nil
}

func linkRef(src Source) string {
	if src.Subpath == "" {
		return src.Ref
	}
	return src.Ref + "/" + src.Subpath
}

func (ss *session) fetch(id SkillID, src Source) (rev SkillRevision, revision string, res FetchResult, warnings []error, err error) {
	f, ok := ss.svc.Fetchers[src.Type]
	if !ok || f == nil {
		return rev, "", res, nil, fmt.Errorf("no fetcher for source type %s", src.Type)
	}
	store := NewObjectStore(ss.svc.Paths)
	scratch, err := store.CreateStaging()
	if err != nil {
		return rev, "", res, nil, err
	}
	defer func() {
		if rmErr := os.RemoveAll(scratch); rmErr != nil {
			warnings = append(warnings, &StagingCleanupError{Dir: scratch, Err: rmErr})
		}
	}()
	res, err = f.Fetch(src, scratch)
	if err != nil {
		return rev, "", res, nil, fmt.Errorf("fetch skill %s: %w", id, err)
	}
	digest, err := store.Ingest(id, res.Dir)
	if err != nil {
		var cleanup *StagingCleanupError
		if digest == "" || !errors.As(err, &cleanup) {
			return rev, "", res, nil, fmt.Errorf("store skill %s: %w", id, err)
		}
		warnings = append(warnings, err)
	}
	revision = res.Revision
	if revision == "" {
		revision = string(digest)
	}
	rev = SkillRevision{Rev: digest, ResolvedRef: res.ResolvedRef, Commit: res.Commit, ObjectPath: ObjectPath(id, digest), InstalledAt: ss.svc.now()}
	return rev, revision, res, warnings, nil
}

func (sk *SkillState) recordSource(src Source) {
	sk.SourceType, sk.SourceRef, sk.SourceSubpath, sk.SourceBranch = src.Type, src.Ref, src.Subpath, src.Branch
}

func (ss *session) activate(id SkillID, src Source, rev SkillRevision, revision string, res FetchResult) {
	sk := ss.st.Skills[id]
	sk.recordSource(src)
	revs := []SkillRevision{rev}
	for _, r := range sk.Revisions {
		if r.Rev != rev.Rev {
			revs = append(revs, r)
		}
	}
	sk.Revisions = revs
	sk.ActiveRev, sk.ContentHash = rev.Rev, rev.Rev
	sk.SourceRevision, sk.RemoteRevision = revision, revision
	sk.SourceRefResolved = res.ResolvedSource
	sk.Status, sk.UpdateStatus = SkillOK, UpdateUpToDate
	sk.LastCheckedAt, sk.LastCheckError = rev.InstalledAt, nil
	ss.st.Skills[id] = sk
}

func (ss *session) target(t projector.TargetKey) TargetConfig {
	tc, ok := ss.cfg.Targets[t]
	if !ok {
		tc.Enabled = true
	}
	return tc
}

func without(ids []SkillID, drop ...SkillID) []SkillID {
	return slices.DeleteFunc(slices.Clone(ids), func(id SkillID) bool { return slices.Contains(drop, id) })
}

func (ss *session) enableOn(id SkillID, targets []projector.TargetKey) (restored []KeySource) {
	for _, t := range targets {
		was := SkillSources(ss.cfg, t, id).Excluded
		tc := ss.target(t)
		tc.Exclude = without(tc.Exclude, id)
		ss.cfg.Targets[t] = tc
		if !ss.policy().Assigned(ss.cfg, t)[id] {
			tc.Skills = append(slices.Clone(tc.Skills), id)
			ss.cfg.Targets[t] = tc
		} else if was {
			restored = append(restored, KeySource{Key: ProjectionKey{Target: t, Skill: id}, Source: SkillSources(ss.cfg, t, id)})
		}
	}
	return restored
}

func (ss *session) skill(id SkillID) (SkillConfig, error) {
	sk, ok := ss.cfg.Skills[id]
	if !ok {
		return SkillConfig{}, fmt.Errorf("skill %s is not installed", id)
	}
	return sk, nil
}

func checkTargets(targets []projector.TargetKey) ([]projector.TargetKey, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("name at least one target")
	}
	for _, t := range targets {
		if !slices.Contains(projector.TargetKeys(), t) {
			return nil, fmt.Errorf("unknown target %q", t)
		}
	}
	return dedupTargets(targets), nil
}

type EnableResult struct {
	Restored  []KeySource
	Reconcile ReconcileReport
	Held      []HeldEntry
}

func (s Service) Enable(id SkillID, targets []projector.TargetKey, force bool) (res EnableResult, err error) {
	targets, err = checkTargets(targets)
	if err != nil {
		return res, err
	}
	err = s.locked(func(ss *session) error {
		if _, err := ss.skill(id); err != nil {
			return err
		}
		if err := ss.activeVersionError(id); err != nil {
			return err
		}
		res.Restored = ss.enableOn(id, targets)
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, res.Held, err = ss.reconcileNamed(targets, []SkillID{id}, force)
		return err
	})
	return res, err
}

type DisableResult struct {
	Excluded  []KeySource
	Reconcile ReconcileReport
	Held      []HeldEntry
}

func (s Service) Disable(id SkillID, targets []projector.TargetKey) (res DisableResult, err error) {
	targets, err = checkTargets(targets)
	if err != nil {
		return res, err
	}
	err = s.locked(func(ss *session) error {
		if _, err := ss.skill(id); err != nil {
			return err
		}
		res.Excluded = ss.disableOn(id, targets)
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, err = ss.reconcileKeys(keysOf(targets, []SkillID{id}), false)
		res.Held = ss.heldEntries(res.Reconcile, ss.policy().Desired(ss.cfg))
		return err
	})
	return res, err
}

func (ss *session) disableOn(id SkillID, targets []projector.TargetKey) (excluded []KeySource) {
	for _, t := range targets {
		if !ss.policy().Assigned(ss.cfg, t)[id] {
			continue
		}
		tc := ss.cfg.Targets[t]
		tc.Skills = without(tc.Skills, id)
		ss.cfg.Targets[t] = tc
		if !ss.policy().Assigned(ss.cfg, t)[id] {
			continue
		}
		tc.Exclude = append(slices.Clone(tc.Exclude), id)
		ss.cfg.Targets[t] = tc
		excluded = append(excluded, KeySource{Key: ProjectionKey{Target: t, Skill: id}, Source: SkillSources(ss.cfg, t, id)})
	}
	return excluded
}

type SkillUpgrade struct {
	ID           SkillID
	From         projector.Digest
	To           projector.Digest
	Remote       string
	UpdateStatus UpdateStatus
	Skipped      string
	Err          error
	Reconcile    ReconcileReport
}

type UpgradeRequest struct {
	Skills []SkillID
	All    bool
	Check  bool
}

type UpgradeResult struct {
	Skills   []SkillUpgrade
	Warnings []error
}

func (s Service) Upgrade(req UpgradeRequest) (res UpgradeResult, err error) {
	if !req.All && len(req.Skills) == 0 {
		return res, fmt.Errorf("name a skill or use --all")
	}
	err = s.locked(func(ss *session) error {
		ids := req.Skills
		if req.All {
			ids = sortedKeys(ss.cfg.Skills)
		}
		for _, id := range ids {
			if _, err := ss.skill(id); err != nil {
				return err
			}
		}
		for _, id := range ids {
			var u SkillUpgrade
			var err error
			if req.Check {
				u, err = ss.check(id)
			} else {
				var warnings []error
				u, warnings, err = ss.upgrade(id)
				res.Warnings = append(res.Warnings, warnings...)
			}
			res.Skills = append(res.Skills, u)
			if err != nil {
				return err
			}
		}
		return nil
	})
	return res, err
}

func (ss *session) check(id SkillID) (SkillUpgrade, error) {
	src := ss.cfg.Skills[id].Source
	sk, recorded := ss.st.Skills[id]
	u := SkillUpgrade{ID: id, From: sk.ActiveRev}
	if src.Type == SourceLocalLink {
		u.Skipped = "a local-link skill follows its directory"
		return u, nil
	}
	f, ok := ss.svc.Fetchers[src.Type]
	if !ok || f == nil {
		return u, fmt.Errorf("no fetcher for source type %s", src.Type)
	}
	remote, err := f.Check(src)
	var unmatched *NoMatchingVersionError
	if errors.As(err, &unmatched) {
		u.Err = err
		return u, err
	}
	if err != nil {
		u.Err, u.UpdateStatus = err, UpdateError
	} else {
		u.Remote, u.UpdateStatus = remote, UpdateAvailable
		if remote == sk.SourceRevision {
			u.UpdateStatus = UpdateUpToDate
		}
	}
	if !recorded {
		return u, nil
	}
	sk.LastCheckedAt, sk.UpdateStatus = ss.svc.now(), u.UpdateStatus
	if err != nil {
		sk.LastCheckError = errText(err.Error())
	} else {
		sk.RemoteRevision, sk.LastCheckError = remote, nil
	}
	u.Remote = sk.RemoteRevision
	ss.st.Skills[id] = sk
	return u, ss.saveState()
}

func (ss *session) upgrade(id SkillID) (SkillUpgrade, []error, error) {
	src := ss.cfg.Skills[id].Source
	u := SkillUpgrade{ID: id, From: ss.st.Skills[id].ActiveRev}
	if src.Type == SourceLocalLink {
		u.Skipped = "a local-link skill follows its directory"
		return u, nil, nil
	}
	rev, revision, res, warnings, err := ss.fetch(id, src)
	var unmatched *NoMatchingVersionError
	if errors.As(err, &unmatched) {
		u.Err = err
		return u, warnings, err
	}
	if err != nil {
		u.Err = err
		sk, ok := ss.st.Skills[id]
		if !ok {
			return u, warnings, nil
		}
		sk.UpdateStatus, sk.LastCheckError, sk.LastCheckedAt = UpdateError, errText(err.Error()), ss.svc.now()
		ss.st.Skills[id] = sk
		u.UpdateStatus = UpdateError
		return u, warnings, ss.saveState()
	}
	if ss.ledgerFromAnother(id, src) {
		delete(ss.st.Skills, id)
	}
	ss.activate(id, src, rev, revision, res)
	u.To, u.Remote, u.UpdateStatus = rev.Rev, revision, UpdateUpToDate
	if err := ss.saveState(); err != nil {
		return u, warnings, err
	}
	u.Reconcile, err = ss.reconcile(Scope{Skills: []SkillID{id}}, false)
	return u, warnings, err
}

type RollbackResult struct {
	ID        SkillID
	From      projector.Digest
	To        projector.Digest
	Reconcile ReconcileReport
}

func (s Service) Rollback(id SkillID, to projector.Digest) (res RollbackResult, err error) {
	res.ID = id
	err = s.locked(func(ss *session) error {
		cfg, err := ss.skill(id)
		if err != nil {
			return err
		}
		if cfg.Source.Type == SourceLocalLink {
			return fmt.Errorf("skill %s is a local-link skill and has no revisions", id)
		}
		if ss.ledgerFromAnother(id, cfg.Source) {
			from, _ := ss.st.Skills[id].source()
			return fmt.Errorf("the revisions of skill %s come from %s %s and the config names %s %s; upgrade or install it first", id, from.Type, from.Ref, cfg.Source.Type, cfg.Source.Ref)
		}
		sk := ss.st.Skills[id]
		res.From = sk.ActiveRev
		target, err := ss.rollbackTarget(id, sk, to)
		if err != nil {
			return err
		}
		if to == "" {
			if err := versionError(id, cfg.Source, sk, target.Rev); err != nil {
				return err
			}
		} else {
			ss.chosen = map[SkillID]projector.Digest{id: target.Rev}
		}
		sk.ActiveRev, sk.ContentHash = target.Rev, target.Rev
		sk.SourceRevision = target.Commit
		if sk.SourceRevision == "" {
			sk.SourceRevision = target.ResolvedRef
		}
		if sk.SourceRevision == "" || sk.SourceRevision == "local" {
			sk.SourceRevision = string(target.Rev)
		}
		sk.UpdateStatus = UpdateUnknown
		ss.st.Skills[id] = sk
		res.To = target.Rev
		if err := ss.saveState(); err != nil {
			return err
		}
		res.Reconcile, err = ss.reconcile(Scope{Skills: []SkillID{id}}, false)
		return err
	})
	return res, err
}

func (ss *session) rollbackTarget(id SkillID, sk SkillState, to projector.Digest) (SkillRevision, error) {
	store := NewObjectStore(ss.svc.Paths)
	if to != "" {
		if _, err := projector.ParseDigest(string(to)); err != nil {
			return SkillRevision{}, err
		}
		i := slices.IndexFunc(sk.Revisions, func(r SkillRevision) bool { return r.Rev == to })
		if i < 0 {
			return SkillRevision{}, fmt.Errorf("skill %s has no revision %s", id, to)
		}
		has, err := store.Has(id, to)
		if err != nil {
			return SkillRevision{}, err
		}
		if !has {
			return SkillRevision{}, fmt.Errorf("revision %s of skill %s is no longer in the object store", to, id)
		}
		return sk.Revisions[i], nil
	}
	start := slices.IndexFunc(sk.Revisions, func(r SkillRevision) bool { return r.Rev == sk.ActiveRev }) + 1
	for _, r := range sk.Revisions[start:] {
		if r.Rev == sk.ActiveRev {
			continue
		}
		has, err := store.Has(id, r.Rev)
		if err != nil {
			return SkillRevision{}, err
		}
		if has {
			return r, nil
		}
	}
	return SkillRevision{}, fmt.Errorf("skill %s has no earlier revision in the object store", id)
}

type UninstallResult struct {
	ID        SkillID
	Reconcile ReconcileReport
	GC        GCReport
	Warnings  []error
}

func (s Service) Uninstall(id SkillID, force bool) (res UninstallResult, err error) {
	res.ID = id
	err = s.locked(func(ss *session) error {
		if _, err := ss.skill(id); err != nil {
			return err
		}
		delete(ss.cfg.Skills, id)
		for g, gc := range ss.cfg.Groups {
			gc.Skills = without(gc.Skills, id)
			ss.cfg.Groups[g] = gc
		}
		for t, tc := range ss.cfg.Targets {
			tc.Skills = without(tc.Skills, id)
			tc.Exclude = without(tc.Exclude, id)
			ss.cfg.Targets[t] = tc
		}
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, err = ss.reconcile(Scope{Skills: []SkillID{id}}, force)
		if err != nil {
			return err
		}
		gc, err := ss.gc(DefaultKeep, false)
		res.GC = gc
		if err != nil {
			res.Warnings = append(res.Warnings, err)
		}
		for _, f := range gc.Failed {
			res.Warnings = append(res.Warnings, f.Err)
		}
		return nil
	})
	return res, err
}
