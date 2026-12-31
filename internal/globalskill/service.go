package globalskill

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/semver"
)

type Service struct {
	Paths          Paths
	Home           string
	Fetchers       map[SourceType]Fetcher
	NewProjector   func(projector.TargetRegistry) Projector
	Policy         PolicyResolver
	Now            func() time.Time
	LockTimeout    time.Duration
	WarnUnreadable func(string)
	rename         func(from, to string) error
	removeAll      func(path string) error
	stateSaves     *int
	commitFault    func() error
	configFault    func() error
	stateFault     func() error
	storeFault     func(SkillID) error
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
		removeAll:    gitops.RemoveTemp,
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
	err = fn(&session{svc: s, cfg: cfg, st: st})
	return cmp.Or(gitops.Stopped(), err)
}

func (s Service) saveState(st State) error {
	if s.stateSaves != nil {
		*s.stateSaves++
	}
	if s.stateFault != nil {
		if err := s.stateFault(); err != nil {
			return err
		}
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

func (ss *session) saveConfig() error {
	if ss.svc.configFault != nil {
		if err := ss.svc.configFault(); err != nil {
			return err
		}
	}
	return NewConfigStore(ss.svc.Paths).Save(ss.cfg)
}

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
		Paths:          ss.svc.Paths,
		Home:           ss.svc.Home,
		Registry:       reg,
		NewProjector:   newProjector,
		Policy:         ss.svc.Policy,
		Now:            ss.svc.Now,
		Commit:         ss.svc.commit,
		WarnUnreadable: ss.svc.WarnUnreadable,
		chosen:         ss.chosen,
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

func (ss *session) reconcileNamed(targets []projector.TargetKey, ids []SkillID, force bool, skip ...ProjectionKey) (rep ReconcileReport, held []HeldEntry, err error) {
	desired := ss.policy().Desired(ss.cfg)
	var deployed, outside []ProjectionKey
	for _, k := range keysOf(targets, ids) {
		switch {
		case slices.Contains(skip, k):
		case desired[k]:
			deployed = append(deployed, k)
		default:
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
	Source   Source
	Skills   SkillSelection
	Name     string
	Targets  []projector.TargetKey
	Group    GroupID
	Tags     []string
	Force    bool
	Notes    func(root string) []string
	Declared func(root string) []string
}

type InstalledSkill struct {
	ID       SkillID
	Source   Source
	Rev      projector.Digest
	Fetched  bool
	Replaced string
	Targets  []projector.TargetKey
}

type InstallResult struct {
	Skills []InstalledSkill
	Notes  []string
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
		return "", fmt.Errorf("cannot name the skill after %q: %w; give a name", gitops.SafeURL(src.Ref), err)
	}
	return name, nil
}

type installItem struct {
	id   SkillID
	src  Source
	tree *FetchResult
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
	pkg, err := s.openPackage(req.Source)
	defer func() {
		if rmErr := pkg.close(); rmErr != nil {
			res.Warnings = append(res.Warnings, rmErr)
		}
	}()
	if err != nil {
		return res, err
	}
	var declared []string
	if req.Declared != nil {
		declared = req.Declared(pkg.res.Dir)
	}
	picked, notes, err := req.Skills.pick(pkg.discover(req.Source, declared...))
	if err != nil {
		return res, err
	}
	res.Notes = notes
	if req.Notes != nil {
		res.Notes = append(res.Notes, req.Notes(pkg.res.Dir)...)
	}
	items, err := pkg.items(req, picked)
	if err != nil {
		return res, err
	}
	err = s.locked(func(ss *session) error {
		return ss.install(req, items, &res)
	})
	return res, err
}

type openedPackage struct {
	res       FetchResult
	scratch   string
	root      *os.Root
	removeAll func(string) error
}

func (s Service) openPackage(src Source) (openedPackage, error) {
	if src.Type == SourceLocalLink {
		root, err := expandHome(s.Home, src.Ref)
		if err != nil {
			return openedPackage{}, err
		}
		info, err := os.Stat(root)
		if err != nil {
			return openedPackage{}, fmt.Errorf("local source %s: %w", src.Ref, err)
		}
		if !info.IsDir() {
			return openedPackage{}, fmt.Errorf("local source %s is not a directory", src.Ref)
		}
		dir, err := subtree(root, src.Subpath)
		return openedPackage{res: FetchResult{Dir: dir}}, err
	}
	f, ok := s.Fetchers[src.Type]
	if !ok || f == nil {
		return openedPackage{}, fmt.Errorf("no fetcher for source type %s", src.Type)
	}
	pkg := openedPackage{removeAll: s.removeAll}
	scratch, err := os.MkdirTemp("", "apm-go-global-fetch-")
	if err != nil {
		return openedPackage{}, err
	}
	pkg.scratch = scratch
	fetchDir := scratch
	if src.Type == SourceLocalCopy {
		pkg.root, err = openLocalRoot(s.Home, src)
		if err != nil {
			return pkg, err
		}
		fetchDir = ""
	}
	res, err := f.Fetch(src, fetchDir)
	if err != nil {
		return pkg, fmt.Errorf("fetch %s: %w", gitops.SafeURL(src.Ref), err)
	}
	pkg.res = res
	return pkg, nil
}

func (p openedPackage) close() error {
	if p.root != nil {
		p.root.Close()
	}
	if p.scratch == "" {
		return nil
	}
	removeAll := p.removeAll
	if removeAll == nil {
		removeAll = gitops.RemoveTemp
	}
	if err := removeAll(p.scratch); err != nil {
		return &StagingCleanupError{Dir: p.scratch, Err: err}
	}
	return nil
}

func (p openedPackage) items(req InstallRequest, picked []pickedSkill) ([]installItem, error) {
	var items []installItem
	by := map[SkillID]string{}
	for i, c := range picked {
		src := req.Source
		src.Subpath = path.Join(req.Source.Subpath, c.Subpath)
		name := req.Name
		if name == "" {
			var err error
			if name, err = SkillNameFromSource(src); err != nil {
				return nil, err
			}
		}
		id, err := ParseSkillID(name)
		if err != nil {
			return nil, err
		}
		if first, ok := by[id]; ok {
			return nil, fmt.Errorf("--skill %s and --skill %s resolve to the same skill id %q; install one at a time with --name to give them different ids; nothing was changed", first, c.value, id)
		}
		by[id] = c.value
		it := installItem{id: id, src: src}
		if src.Type != SourceLocalLink {
			dir, err := subtree(p.res.Dir, c.Subpath)
			if err != nil {
				return nil, err
			}
			tree := p.res
			tree.Dir = dir
			if src.Type == SourceLocalCopy {
				tree.ResolvedSource = dir
				tree.Dir = filepath.Join(p.scratch, strconv.Itoa(i))
				if err := copyLocalSkill(p.root, src, tree.Dir); err != nil {
					return nil, err
				}
			}
			it.tree = &tree
		}
		items = append(items, it)
	}
	return items, nil
}

func (ss *session) install(req InstallRequest, items []installItem, res *InstallResult) error {
	ids := make([]SkillID, len(items))
	res.Skills = make([]InstalledSkill, len(items))
	for i, it := range items {
		ids[i] = it.id
		res.Skills[i] = InstalledSkill{ID: it.id, Source: it.src}
	}
	var targets []projector.TargetKey
	var skip []ProjectionKey
	if req.Group != "" {
		if _, err := ss.group(req.Group); err != nil {
			return err
		}
		targets = Subscribers(ss.cfg, req.Group)
	} else {
		var err error
		if targets, skip, err = ss.installTargets(req.Targets, ids); err != nil {
			return err
		}
		res.Skipped = skip
	}
	known := make([]bool, len(items))
	for i, it := range items {
		existing, ok := ss.cfg.Skills[it.id]
		if ok && existing.Source != it.src {
			return fmt.Errorf("skill %s is already installed from %s %s; uninstall it first", it.id, existing.Source.Type, gitops.SafeURL(existing.Source.Ref))
		}
		if ok {
			if err := ss.checkRepublished(it.id, it.src, it.tree); err != nil {
				return fmt.Errorf("skill %s: %w; nothing was changed", it.id, err)
			}
		}
		known[i] = ok
	}
	for i, it := range items {
		if !known[i] {
			ss.cfg.Skills[it.id] = SkillConfig{Kind: KindSkill, Name: string(it.id), Enabled: true, Tags: slices.Clone(req.Tags), Source: it.src}
		}
		res.Skills[i].Targets = slices.DeleteFunc(slices.Clone(targets), func(t projector.TargetKey) bool {
			return slices.Contains(skip, ProjectionKey{Target: t, Skill: it.id})
		})
	}
	if req.Group != "" {
		res.Handover = ss.addMembers(req.Group, ids)
	} else {
		for i, it := range items {
			res.Restored = append(res.Restored, ss.enableOn(it.id, res.Skills[i].Targets)...)
		}
	}
	if err := ss.checkConfig(); err != nil {
		return err
	}
	var u storedObjects
	if err := ss.store(items, known, res, &u); err != nil {
		res.Warnings = append(res.Warnings, ss.undo(u)...)
		return err
	}
	if err := ss.saveConfig(); err != nil {
		return err
	}
	var err error
	res.Reconcile, res.Held, err = ss.reconcileNamed(targets, ids, req.Force, skip...)
	res.Reconcile.refresh(ss.st, func(id SkillID) bool {
		return slices.ContainsFunc(res.Skills, func(sk InstalledSkill) bool { return sk.ID == id && sk.Replaced != "" })
	})
	if err != nil {
		return err
	}
	cleared := false
	for _, sk := range res.Skills {
		if sk.Rev != "" {
			cleared = ss.refreshOthers(&res.Reconcile, sk.ID, sk.Rev, sk.Replaced != "") || cleared
		}
	}
	if !cleared {
		return nil
	}
	return ss.saveState()
}

func (ss *session) store(items []installItem, known []bool, res *InstallResult, u *storedObjects) error {
	stored := false
	for i, it := range items {
		fresh := !known[i] || !ss.ledgerFrom(it.id, it.src)
		need := fresh
		if !fresh {
			var err error
			if need, err = ss.needsObject(it.id, it.src); err != nil {
				return err
			}
		}
		if !need {
			res.Skills[i].Rev = ss.st.Skills[it.id].ActiveRev
			continue
		}
		stored = true
		if it.src.Type == SourceLocalLink {
			if err := ss.link(it.id, it.src); err != nil {
				return err
			}
			continue
		}
		got, err := ss.ingest(it.id, *it.tree)
		res.Warnings = append(res.Warnings, got.warnings...)
		object := ss.svc.Paths.ObjectDir(it.id, got.rev.Rev)
		u.add(object, got.did)
		if err != nil {
			return err
		}
		if got.did.Replaced {
			res.Skills[i].Replaced = object
		}
		if fresh {
			delete(ss.st.Skills, it.id)
		}
		ss.activate(it.id, it.src, got, *it.tree)
		res.Skills[i].Rev, res.Skills[i].Fetched = got.rev.Rev, true
	}
	if !stored {
		return nil
	}
	return ss.saveState()
}

func (ss *session) installTargets(asked []projector.TargetKey, ids []SkillID) (targets []projector.TargetKey, skipped []ProjectionKey, err error) {
	if len(asked) > 0 {
		targets, err = checkTargets(asked)
		return targets, nil, err
	}
	found, err := ss.defaultTargets()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		for _, t := range found {
			if SkillSources(ss.cfg, t, id).Excluded {
				skipped = append(skipped, ProjectionKey{Target: t, Skill: id})
			}
		}
	}
	return found, skipped, nil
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

type RepublishedError struct {
	Source, Version  string
	Recorded, Served projector.Digest
}

func (e *RepublishedError) Error() string {
	return fmt.Sprintf("the registry now serves other content as %s %s: state.json records %s, the registry sent %s; if you trust the new content, uninstall the skill and install it again",
		e.Source, e.Version, e.Recorded, e.Served)
}

func (ss *session) checkRepublished(id SkillID, src Source, res *FetchResult) error {
	if src.Type != SourceRegistry || !ss.ledgerFrom(id, src) {
		return nil
	}
	served, err := projector.HashTree(res.Dir)
	if err != nil {
		return err
	}
	var recorded projector.Digest
	for _, r := range ss.st.Skills[id].Revisions {
		switch {
		case r.ResolvedRef != res.ResolvedRef:
		case r.Rev == served:
			return nil
		case recorded == "":
			recorded = r.Rev
		}
	}
	if recorded == "" {
		return nil
	}
	return &RepublishedError{Source: src.Ref, Version: res.ResolvedRef, Recorded: recorded, Served: served}
}

func (ss *session) needsObject(id SkillID, src Source) (bool, error) {
	sk, ok := ss.st.Skills[id]
	if src.Type == SourceLocalLink {
		return !ok, nil
	}
	if !ok || sk.ActiveRev == "" || !sk.activeMatches(src.Version) {
		return true, nil
	}
	err := NewObjectStore(ss.svc.Paths).Check(id, sk.ActiveRev)
	switch objectFault(err) {
	case ObjectMissing, ObjectModified:
		return true, nil
	}
	return false, err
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

func (ss *session) link(id SkillID, src Source) error {
	p, err := NewObjectStore(ss.svc.Paths).ResolveLink(ss.svc.Home, linkRef(src))
	if err != nil {
		return err
	}
	sk := SkillState{SourceRefResolved: p, Status: SkillOK, UpdateStatus: UpdateUnknown, Revisions: []SkillRevision{}}
	sk.recordSource(src)
	ss.st.Skills[id] = sk
	return nil
}

func linkRef(src Source) string {
	if src.Subpath == "" {
		return src.Ref
	}
	return src.Ref + "/" + src.Subpath
}

type ingested struct {
	rev      SkillRevision
	revision string
	did      Stored
	warnings []error
}

func (ss *session) fetch(id SkillID, src Source) (got ingested, res FetchResult, err error) {
	f, ok := ss.svc.Fetchers[src.Type]
	if !ok || f == nil {
		return got, res, fmt.Errorf("no fetcher for source type %s", src.Type)
	}
	scratch, made, err := NewObjectStore(ss.svc.Paths).createStaging()
	if err != nil {
		return got, res, err
	}
	defer func() {
		if rmErr := gitops.RemoveTemp(scratch); rmErr != nil {
			got.warnings = append(got.warnings, &StagingCleanupError{Dir: scratch, Err: rmErr})
		}
		removeWhenStopped(made)
	}()
	var root *os.Root
	if src.Type == SourceLocalCopy {
		root, err = openLocalRoot(ss.svc.Home, src)
		if err != nil {
			return got, res, fmt.Errorf("fetch skill %s: %w", id, err)
		}
		defer root.Close()
	}
	res, err = f.Fetch(src, scratch)
	if ierr := gitops.Interrupted(); ierr != nil {
		return got, res, ierr
	}
	if err != nil {
		return got, res, fmt.Errorf("fetch skill %s: %w", id, err)
	}
	if src.Type == SourceLocalCopy {
		res.Dir = filepath.Join(scratch, "skill")
		if err := copyLocalSkill(root, src, res.Dir); err != nil {
			return got, res, fmt.Errorf("fetch skill %s: %w", id, err)
		}
	}
	if err := ss.checkRepublished(id, src, &res); err != nil {
		return got, res, err
	}
	got, err = ss.ingest(id, res)
	return got, res, err
}

func (ss *session) ingest(id SkillID, res FetchResult) (got ingested, err error) {
	if ss.svc.storeFault != nil {
		if err := ss.svc.storeFault(id); err != nil {
			return got, fmt.Errorf("store skill %s: %w", id, err)
		}
	}
	digest, did, err := NewObjectStore(ss.svc.Paths).Ingest(id, res.Dir)
	got.did = did
	if err != nil {
		var cleanup *StagingCleanupError
		if digest == "" || !errors.As(err, &cleanup) {
			return got, fmt.Errorf("store skill %s: %w", id, err)
		}
		got.warnings = append(got.warnings, err)
	}
	got.revision = res.Revision
	if got.revision == "" {
		got.revision = string(digest)
	}
	got.rev = SkillRevision{Rev: digest, ResolvedRef: res.ResolvedRef, Commit: res.Commit, ObjectPath: ObjectPath(id, digest), InstalledAt: ss.svc.now()}
	return got, nil
}

func (sk *SkillState) recordSource(src Source) {
	sk.SourceType, sk.SourceRef, sk.SourceSubpath, sk.SourceBranch = src.Type, src.Ref, src.Subpath, src.Branch
}

func (ss *session) activate(id SkillID, src Source, got ingested, res FetchResult) {
	rev, revision := got.rev, got.revision
	sk := ss.st.Skills[id]
	sk.recordSource(src)
	revs := []SkillRevision{rev}
	for _, r := range sk.Revisions {
		if r.Rev != rev.Rev {
			revs = append(revs, r)
		}
	}
	sk.Revisions = revs
	sk.ActiveRev, sk.ContentHash, sk.RollbackFrom = rev.Rev, rev.Rev, ""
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
	Replaced     string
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
			if err := gitops.Interrupted(); err != nil {
				return err
			}
			var u SkillUpgrade
			var err error
			if req.Check {
				u, err = ss.check(id)
			} else {
				var warnings []error
				u, warnings, err = ss.upgrade(id)
				res.Warnings = append(res.Warnings, warnings...)
			}
			if errors.Is(err, gitops.ErrInterrupted) {
				return err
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
	if ierr := gitops.Interrupted(); ierr != nil {
		return u, ierr
	}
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
	got, res, err := ss.fetch(id, src)
	warnings := got.warnings
	if errors.Is(err, gitops.ErrInterrupted) || gitops.Stopped() != nil {
		return u, warnings, gitops.ErrInterrupted
	}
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
	ss.activate(id, src, got, res)
	u.To, u.Remote, u.UpdateStatus = got.rev.Rev, got.revision, UpdateUpToDate
	if got.did.Replaced {
		u.Replaced = ss.svc.Paths.ObjectDir(id, u.To)
	}
	if err := ss.saveState(); err != nil {
		return u, warnings, err
	}
	u.Reconcile, err = ss.reconcile(Scope{Skills: []SkillID{id}}, false)
	u.Reconcile.refresh(ss.st, func(SkillID) bool { return u.Replaced != "" })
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
			return fmt.Errorf("the revisions of skill %s come from %s %s and the config names %s %s; upgrade or install it first", id, from.Type, gitops.SafeURL(from.Ref), cfg.Source.Type, gitops.SafeURL(cfg.Source.Ref))
		}
		sk := ss.st.Skills[id]
		res.From = cmp.Or(sk.RollbackFrom, sk.ActiveRev)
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
		if target.Rev != sk.ActiveRev {
			sk.RollbackFrom = res.From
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
		return sk.Revisions[i], store.Check(id, to)
	}
	active := slices.IndexFunc(sk.Revisions, func(r SkillRevision) bool { return r.Rev == sk.ActiveRev })
	if sk.RollbackFrom != "" && active >= 0 {
		return sk.Revisions[active], store.Check(id, sk.ActiveRev)
	}
	start := active + 1
	for _, r := range sk.Revisions[start:] {
		if r.Rev == sk.ActiveRev {
			continue
		}
		if err := store.Check(id, r.Rev); objectFault(err) != ObjectMissing {
			return r, err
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
		links, unproven, err := ss.unrecorded(id)
		if err != nil {
			return err
		}
		_, notInstalled := ss.skill(id)
		if err := ss.removable(id, notInstalled, len(links) > 0, unproven); err != nil {
			return err
		}
		for _, u := range unproven {
			res.Warnings = append(res.Warnings, u)
		}
		if len(links) > 0 {
			for _, rec := range links {
				ss.st.Projections[rec.Key()] = rec
			}
			if err := ss.saveState(); err != nil {
				return err
			}
		}
		if notInstalled == nil {
			if err := ss.dropFromConfig(id); err != nil {
				return err
			}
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

func (ss *session) removable(id SkillID, notInstalled error, linked bool, unproven []*UnprovenEntryError) error {
	_, known := ss.st.Skills[id]
	left := notInstalled == nil || linked || known || deployed(ss.st, id)
	stored, err := ss.stored(id)
	unread := err != nil && !errors.As(err, new(*StoreDirError))
	switch {
	case unread:
		err = fmt.Errorf("the stored content of skill %s cannot be read, so nothing was removed: %w", id, err)
	case left:
		return nil
	case err == nil && stored:
		return nil
	case err == nil:
		err = notInstalled
	}
	unrecorded := false
	for _, u := range unproven {
		switch {
		case !u.mayBeALink():
		case u.Err != nil && !unread:
			err = fmt.Errorf("%w; %w", err, u)
		default:
			err = fmt.Errorf("%w; left %s as it is", err, u.Path)
			unrecorded = !unread
		}
	}
	if unrecorded {
		err = fmt.Errorf("%w; state.json has no record of what is left, so apm-go cannot prove it made it; delete it by hand if you do not need it", err)
	}
	return err
}

func (ss *session) dropFromConfig(id SkillID) error {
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
	return ss.saveConfig()
}

func (s Service) UnfinishedUninstalls(names ...string) (left map[SkillID]SkillConfig, err error) {
	left = map[SkillID]SkillConfig{}
	if _, err := os.Stat(s.Paths.Root()); errors.Is(err, os.ErrNotExist) {
		return left, nil
	}
	err = s.locked(func(ss *session) error {
		for _, name := range names {
			id, err := ParseSkillID(name)
			if err != nil {
				continue
			}
			links, unproven, err := ss.unrecorded(id)
			if err != nil {
				return err
			}
			stored, err := ss.stored(id)
			if stored || err != nil || len(links) > 0 || slices.ContainsFunc(unproven, (*UnprovenEntryError).mayBeALink) {
				left[id] = SkillConfig{}
			}
		}
		for k := range ss.st.Projections {
			left[k.Skill] = SkillConfig{}
		}
		for id, sk := range ss.st.Skills {
			src, _ := sk.source()
			left[id] = SkillConfig{Source: src}
		}
		for id := range ss.cfg.Skills {
			delete(left, id)
		}
		return nil
	})
	return left, err
}
