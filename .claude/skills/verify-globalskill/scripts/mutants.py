import json, os, sys
root = os.getcwd()
out = os.path.abspath(sys.argv[1])
G = 'internal/globalskill/'
C = 'cmd/apm-go/'
P = G + 'projector/'
M = {
 'skip-ownership-guard': [(P+'guard.go', 'if o.State == Absent || o.State == LinkToSource {', 'if o.State == Absent || o.State == LinkToSource || true {')],
 'antigravity-allows-junction': [(P+'registry.go', '			AllowedModes:       []Mode{ModeSymlink, ModeCopy},', '			AllowedModes:       []Mode{ModeSymlink, ModeJunction, ModeCopy},')],
 'gc-deletes-active-rev': [(G+'gc.go', '		kept[sk.ActiveRev] = true\n', '')],
 'unchanged-also-commits': [(G+'reconciler.go', '		rep.Results = append(rep.Results, res)\n		if changed {', '		rep.Results = append(rep.Results, res)\n		if true {')],
 'reinstall-reuses-old-object': [(G+'service.go', 'fresh := !known[i] || !ss.ledgerFrom(it.id, it.src)', 'fresh := known[i] && !ss.ledgerFrom(it.id, it.src)')],
 'install-ignores-ledger-source': [(G+'service.go', 'fresh := !known[i] || !ss.ledgerFrom(it.id, it.src)', 'fresh := !known[i]')],
 'move-removes-old-first': [(G+'reconciler.go', '	res, err := r.projector.Project(req)\n', '	if has && !inPlace {\n		if _, err := retire(rec); err != nil {\n			return mark(OutcomeFailed, ProjectionError, err)\n		}\n	}\n	res, err := r.projector.Project(req)\n')],
 'move-compares-strings-only': [(G+'reconciler.go', '	inPlace := has && projector.SameLocation(rec.TargetPath, path)', '	inPlace := has && samePath(rec.TargetPath, path)'), (G+'reconciler.go', '		case projector.SameLocation(rec.TargetPath, path):', '		case samePath(rec.TargetPath, path):')],
 'move-keeps-no-pending': [(G+'reconciler.go', '	rec = claimOf(next)\n', '	rec = claimOf(next)\n	rec.Pending = nil\n')],
 'failed-projection-records-new-rev': [(G+'reconciler.go', '	if err != nil {\n		if claimed || claimErr != nil {', '	if err != nil {\n		if has {\n			rec.SourcePath, rec.SourceHash = src, hash\n		}\n		if claimed || claimErr != nil {')],
 'fence-compares-only-the-parent': [(P+'locate.go', '	finals := []string{raw, t.At()}\n	steps := append([]string{raw}, t.Steps...)', '	finals := []string{raw}\n	steps := []string{raw, filepath.Dir(raw)}\n	_ = t')],
 'fence-without-pending': [(G+'reconciler.go', 'func (p SkillProjection) entries() []string {\n	out := []string{p.TargetPath}\n	if p.Pending != nil {', 'func (p SkillProjection) entries() []string {\n	out := []string{p.TargetPath}\n	if false {')],
 'fence-without-local-link-sources': [(G+'reconciler.go', '	}\n	return f\n}', '	}\n	f.Sources = nil\n	return f\n}')],
 'move-drops-pending-before-check': [(G+'reconciler.go', '''		default:
			if err := r.projector.Check(request(projector.NoClobber{})); err != nil {
				return failed(err)
			}
			goes := rec.pendingRecord()
			if force {''', '''		default:
			goes := rec.pendingRecord()
			if _, err := retire(goes); err != nil {
				return mark(OutcomeFailed, ProjectionError, err)
			}
			rec.Pending = nil
			if err := save(rec); err != nil {
				return out, true, err
			}
			if err := r.projector.Check(request(projector.NoClobber{})); err != nil {
				return failed(err)
			}
			if force && rec.Pending != nil {''')],
 'unrelated-resolve-failure-blocks-all': [(P+'locate.go', '''	entry := func(e string, own bool) {
		at := []string{filepath.Clean(e)}
		if t, err := Locate(e); err == nil {
			at = append(at, t.At())
		}''', '''	var bad error
	entry := func(e string, own bool) {
		at := []string{filepath.Clean(e)}
		if t, err := Locate(e); err == nil {
			at = append(at, t.At())
		} else {
			bad = err
		}'''), (P+'locate.go', '''	for _, e := range f.Entries {
		entry(e, false)
	}
	return out, nil''', '''	for _, e := range f.Entries {
		entry(e, false)
	}
	return out, bad''')],
}
M.update({
 'unreadable-is-a-takeover': [(P+'guard.go', '				return c, &UnreadableError{Observation: o, Policy: policy, Err: err}', '				return refuse("its content cannot be checked against the ledger: " + err.Error())')],
 'record-after-write': [(G+'reconciler.go', '	res, err := r.projector.Project(req)\n', '	req.BeforeSwap = nil\n	res, err := r.projector.Project(req)\n')],
 'remove-skips-pending': [(G+'reconciler.go', '	if rec.Pending != nil {\n		pending := rec.pendingRecord()', '	if false && rec.Pending != nil {\n		pending := rec.pendingRecord()')],
 'rollback-ignores-rev': [(G+'service.go', 'target, err := ss.rollbackTarget(id, sk, to)', 'target, err := ss.rollbackTarget(id, sk, "")')],
 'load-fails-on-missing-hash': [(G+'state_store.go', '			if p.unproven() {\n				p.Status, p.LastError', '			if false && p.unproven() {\n				p.Status, p.LastError')],
 'hashless-copy-is-ours': [(G+'reconciler.go', '		if !has || force || !rec.unproven() {\n			return false\n		}', '		if _, _ = rec, has; true {\n			return false\n		}'), (G+'reconciler.go', 'func recordedPolicy(rec SkillProjection, force bool) projector.ReplacePolicy {\n	if force {', 'func recordedPolicy(rec SkillProjection, force bool) projector.ReplacePolicy {\n	if force || rec.unproven() {')],
})
M.update({
 'fence-ignores-extended-prefix': [(P+'locate.go', '	p, err := plainVolume(filepath.Clean(p))\n	if err != nil {\n		return nil, "", err\n	}\n', '	p, err := filepath.Clean(p), error(nil)\n	_ = err\n'), (P+'locate.go', '	c := places{}\n	for _, z := range zones {', '	c := stringPlaces{}\n	for _, z := range zones {'), (P+'place.go', 'func Inside(dir, p string) bool {', 'type stringPlaces struct{}\n\nfunc (stringPlaces) same(a, b string) bool { return samePath(a, b) }\n\nfunc (stringPlaces) within(dir, p string) bool { return archive.Within(dir, p) }\n\nfunc Inside(dir, p string) bool {')],
 'absent-pending-retires-first': [(G+'reconciler.go', '				if keepsPending = force || o.State == projector.Absent; keepsPending {', '				_ = o\n				if keepsPending = force; keepsPending {')],
 'pending-promoted-without-hash': [(G+'reconciler.go', '	case held && !rec.pendingRecord().unproven():', '	case held:'), (G+'reconciler.go', '	return &p, held && !p.unproven(), nil', '	return &p, held, nil'), (G+'reconciler.go', 'keepsPending = force || o.State == projector.Absent;', 'keepsPending = o.State == projector.Absent;')],
 'save-trusts-status': [(G+'state_store.go', '		mainLoaded, pendingLoaded := st.loadedWithoutHash(key, p)', '		mainLoaded, pendingLoaded := p.degraded(), p.degraded()')],
 'reuse-ignores-version': [(G+'service.go', '!sk.activeMatches(src.Version)', 'false')],
})
M.update({
 'enable-ignores-version': [(G+'service.go', '		if err := ss.activeVersionError(id); err != nil {\n			return err\n		}\n', '')],
 'reconcile-ignores-version': [(G+'reconciler.go', '	if r.chosen[id] != s.ActiveRev {', '	if false && r.chosen[id] != s.ActiveRev {')],
 'doctor-fix-ignores-version': [(G+'doctor.go', ' && !versionHeld(rep.Findings, f.Key) {', ' {')],
 'unproven-shallow-copy': [(G+'state_store.go', '				st.unproven[k] = p.snapshot()', '				st.unproven[k] = p')],
 'unproven-main-partial': [(G+'state_store.go', '	main = was.Mode == projector.ModeCopy && was.SourceHash == "" && sameRecord(loaded, now) && loaded.SyncedAt.Equal(now.SyncedAt)', '	main = was.Mode == projector.ModeCopy && was.SourceHash == "" && was.TargetPath == p.TargetPath && was.SourcePath == p.SourcePath && was.Mode == p.Mode && loaded.Mode == now.Mode')],
})
M.update({
 'forced-move-back-drops-pending-first': [(G+'reconciler.go', 'replacesPending = force && (moved != nil || projector.SameLocation(rec.TargetPath, path))', 'replacesPending = force && moved != nil')],
 'forced-pending-place-retires-record-first': [(G+'reconciler.go', 'keepsPending = force || o.State == projector.Absent;', 'keepsPending = o.State == projector.Absent || rec.pendingRecord().unproven();')],
 'forced-third-place-drops-whole-pending': [(G+'reconciler.go', '			if force {\n				if keepsPending, err = r.onlyPendingIsWhole(*st, rec, src); err != nil {', '			if false && force {\n				if keepsPending, err = r.onlyPendingIsWhole(*st, rec, src); err != nil {')],
})
RECONCILE = '		res.Reconcile, res.Held, err = ss.reconcileNamed(res.Targets, res.Skills, force)\n'
ENABLE = '''		res.Handover = ss.handOver(res.Targets, res.Skills)
		if err := ss.saveConfig(); err != nil {
			return err
		}
''' + RECONCILE
M.update({
 'policy-skills-overrides-exclude': [(G+'policy.go', '''	for _, id := range tc.Skills {
		out[id] = true
	}
	for _, id := range tc.Exclude {
		delete(out, id)
	}
''', '''	for _, id := range tc.Exclude {
		delete(out, id)
	}
	for _, id := range tc.Skills {
		out[id] = true
	}
''')],
 'policy-ignores-disabled-target': [(G+'policy.go', '		if !cfg.Targets[t].Enabled {\n', '		if false {\n')],
 'handover-forgets-direct-cleanup': [(G+'group_service.go', 'res.Handover = ss.handOver(res.Targets, res.Skills)', 'res.Handover = ss.handOver(res.Targets, nil)')],
 'group-add-handover-touches-unnamed-skill': [(G+'group_service.go', 'return ss.handOver(Subscribers(ss.cfg, g), ids)', 'return ss.handOver(Subscribers(ss.cfg, g), gc.Skills)')],
 'disable-checks-desired-instead-of-assigned': [(G+'service.go', '''		if !ss.policy().Assigned(ss.cfg, t)[id] {
			continue
		}
		tc := ss.cfg.Targets[t]
''', '''		if !ss.policy().Desired(ss.cfg)[ProjectionKey{Target: t, Skill: id}] {
			continue
		}
		tc := ss.cfg.Targets[t]
''')],
 'enable-duplicates-into-target-skills': [(G+'service.go', '''		if !ss.policy().Assigned(ss.cfg, t)[id] {
			tc.Skills = append(slices.Clone(tc.Skills), id)
''', '''		if !slices.Contains(tc.Skills, id) {
			tc.Skills = append(slices.Clone(tc.Skills), id)
''')],
 'group-reconcile-uses-before-after-diff': [(G+'group_service.go', '''		for _, t := range res.Targets {
			tc := ss.target(t)
''', '''		before := ss.policy().Desired(ss.cfg)
		for _, t := range res.Targets {
			tc := ss.target(t)
'''), (G+'group_service.go', ENABLE, ENABLE.replace(RECONCILE, '''		after := ss.policy().Desired(ss.cfg)
		var diff []ProjectionKey
		for _, t := range projector.TargetKeys() {
			for id := range ss.cfg.Skills {
				if k := (ProjectionKey{Target: t, Skill: id}); before[k] != after[k] {
					diff = append(diff, k)
				}
			}
		}
		res.Reconcile, err = ss.reconcileKeys(diff, force)
'''))],
 'group-force-uses-target-wide-scope': [(G+'group_service.go', ENABLE, ENABLE.replace(RECONCILE, '		res.Reconcile, err = ss.reconcile(Scope{Targets: res.Targets}, force)\n'))],
 'force-applied-to-non-desired': [(G+'service.go', 'rep, err = ss.reconcileKeys(outside, false)', 'rep, err = ss.reconcileKeys(outside, force)')],
 'group-force-reaches-other-targets': [(G+'service.go', '	rest, err := ss.reconcileKeys(deployed, force)\n', '''	if force && len(deployed) > 0 {
		deployed = slices.DeleteFunc(keysOf(projector.TargetKeys(), ids), func(k ProjectionKey) bool { return !desired[k] })
	}
	rest, err := ss.reconcileKeys(deployed, force)
''')],
 'uninstall-leaks-group-membership': [(G+'service.go', '			gc.Skills = without(gc.Skills, id)\n', '')],
 'uninstall-leaks-target-exclude': [(G+'service.go', '			tc.Skills = without(tc.Skills, id)\n			tc.Exclude = without(tc.Exclude, id)\n', '			tc.Skills = without(tc.Skills, id)\n')],
})
M.update({
 'batch-install-partial-commit-on-conflict': [(G+'service.go', '''		if ok && existing.Source != it.src {
			return fmt.Errorf(''', '''		if ok && existing.Source != it.src {
			for _, done := range items[:i] {
				ss.cfg.Skills[done.id] = SkillConfig{Kind: KindSkill, Name: string(done.id), Enabled: true, Source: done.src}
			}
			_ = ss.saveConfig()
			return fmt.Errorf(''')],
 'batch-install-fetches-per-skill': [(G+'service.go', '	items, err := pkg.items(req, picked)\n', '''	for range picked[1:] {
		if again, err := s.openPackage(req.Source); err == nil {
			again.close()
		}
	}
	items, err := pkg.items(req, picked)
''')],
 'batch-install-ignores-unknown-skill': [(G+'install_select.go', '			missing = append(missing, v)\n', '')],
 'batch-install-force-touches-unrelated': [(G+'service.go', '	res.Reconcile, res.Held, err = ss.reconcileNamed(targets, ids, req.Force, skip...)\n', '	res.Reconcile, err = ss.reconcile(Scope{Targets: targets}, req.Force)\n')],
 'batch-install-allows-name-with-multi-skill': [(C+'global_install.go', '	if in.named && sel.Len() > 1 {', '	if false && in.named && sel.Len() > 1 {')],
})
M.update({
 'batch-install-keeps-stored-objects': [(G+'service.go', '\t\tres.Warnings = append(res.Warnings, ss.undo(u)...)\n', '')],
 'local-copy-stores-from-the-live-tree': [(G+'service.go', '\t\t\t\ttree.Dir = filepath.Join(p.scratch, strconv.Itoa(i))\n\t\t\t\tif err := copyLocalSkill(p.home, src, tree.Dir); err != nil {\n\t\t\t\t\treturn nil, err\n\t\t\t\t}\n', '\t\t\t\t_, _ = strconv.Itoa(i), filepath.Join\n'), (G+'service.go', '\t\tres.Dir = filepath.Join(scratch, "skill")\n\t\tif err := copyLocalSkill(ss.svc.Home, src, res.Dir); err != nil {\n\t\t\treturn got, res, fmt.Errorf("fetch skill %s: %w", id, err)\n\t\t}\n', '')],
 'empty-name-is-no-name': [(C+'global_install.go', '\tif in.named && sel.Len() > 1 {', '\tif in.name != "" && sel.Len() > 1 {'), (C+'global_install.go', '\tif in.named {\n', '\tif in.name != "" {\n')],
 'group-target-empty-is-no-target': [(C+'global_install.go', '\t\t\tif in.byGroup && cmd.Flags().Changed("target") {', '\t\t\tif in.byGroup && in.targets != "" {')],
 'scratch-cleanup-error-dropped': [(G+'service.go', '\t\treturn &StagingCleanupError{Dir: p.scratch, Err: err}\n', '\t\treturn nil\n')],
 'root-namesake-is-plain-ambiguity': [(G+'install_select.go', '\tif root && slices.ContainsFunc(found, func(c SkillCandidate) bool { return c.Subpath == v }) {', '\tif false && root && slices.ContainsFunc(found, func(c SkillCandidate) bool { return c.Subpath == v }) {')],
})
CHECK = '	case whole:\n		return nil\n	}\n'
M.update({
 'object-check-trusts-the-name': [(G+'object_check.go', CHECK, '	case whole || link == "":\n		return nil\n	}\n')],
 'any-added-file-is-left-by-use': [(G+'object_check.go', CHECK, CHECK + '''	entries, _ := projector.ListTree(dir)
	for _, e := range entries {
		if ok, _, _ := projector.MatchStoredTree(dir, rev, func(p string) bool { return p == e.Abs }); ok {
			return nil
		}
	}
''')],
 'left-by-use-ignores-the-type': [(G+'object_check.go', '		return info.Mode().Type() == fs.ModeDir\n', '		return info != nil\n'), (G+'object_check.go', '		return info.Mode().IsRegular()\n', '		return info != nil\n')],
 'unreadable-object-is-modified': [(G+'object_check.go', '		return fault(ObjectUnreadable, err)\n	case link != "":\n', '		return fault(ObjectModified, err)\n	case link != "":\n')],
 'ingest-keeps-a-damaged-object': [(G+'object_store.go', '	case ObjectModified:\n', '	case ObjectModified:\n		if true {\n			return did, nil\n		}\n')],
 'doctor-fix-deletes-kept-content': [(G+'doctor.go', 'e.IsDir() && !isMissing(old)', 'e.IsDir() && !isMissing(old) && false')],
 'finished-replace-looks-unfinished': [(G+'object_store.go', '		_ = os.Rename(old, filepath.Join(stage, "discard"))\n', '')],
 'replace-deletes-before-it-has-the-new': [(G+'object_store.go', '	if err := s.rename(dest, old); err != nil {\n', '	if err := s.removeAll(dest); err != nil {\n')],
 'install-reuses-a-damaged-object': [(G+'service.go', '	case ObjectMissing, ObjectModified:\n', '	case ObjectMissing:\n		return true, nil\n	case ObjectModified:\n		return false, nil\n	case "never":\n')],
 'reconcile-deploys-a-damaged-object': [(G+'reconciler.go', '	if err := NewObjectStore(r.Paths).Check(id, s.ActiveRev); err != nil {\n', '	if err := NewObjectStore(r.Paths).Check(id, s.ActiveRev); err != nil && objectFault(err) != ObjectModified {\n')],
 'rollback-takes-a-damaged-object': [(G+'service.go', '		if err := store.Check(id, r.Rev); objectFault(err) != ObjectMissing {\n			return r, err\n', '		if err := store.Check(id, r.Rev); objectFault(err) != ObjectMissing {\n			return r, nil\n')],
 'doctor-hides-a-damaged-object': [(G+'doctor.go', 'errors.As(err, &oe) && oe.Fault == ObjectMissing && rev != active', 'errors.As(err, &oe) && (oe.Fault == ObjectModified || rev != active)')],
 'doctor-checks-only-the-active-object': [(G+'doctor.go', '			if !slices.Contains(revs, rev) {\n', '			if false && !slices.Contains(revs, rev) {\n')],
 'undo-takes-back-an-object-that-was-there': [(G+'install_undo.go', '	if did.New {\n', '	if true {\n')],
 'whole-trusts-a-damaged-object': [(G+'reconciler.go', '			if objectFault(store.Check(rec.SkillID, rev)) == ObjectModified {\n', '			if false && objectFault(store.Check(rec.SkillID, rev)) == ObjectModified {\n')],
})
M.update({
 'object-check-stops-at-a-link': [(P+'stored_tree.go', '		return false, slices.Min(t.links), err\n', '		return false, slices.Min(t.links), nil\n')],
 'object-check-follows-a-link': [(P+'stored_tree.go', 'info, err := os.Lstat(abs)', 'info, err := os.Stat(abs)')],
 'doctor-checks-the-old-content-of-a-local-link': [(G+'doctor.go', '		if ss.cfg.Skills[id].Source.Type != SourceLocalLink {\n', '		if true {\n')],
 'doctor-fix-leaves-the-records-of-damaged-content': [(G+'object_records.go', '		if damaged >= 0 {\n', '		if damaged >= 0 {\n			continue\n')],
 'doctor-fix-marks-what-the-user-took-over': [(G+'object_records.go', 'return inPlace(rec) && putRecord(', 'return putRecord(')],
 'install-keeps-the-error-of-the-other-targets': [(G+'object_records.go', '		changed = ss.clearObject(rec, rev) || changed\n		if !replaced', '		if !replaced')],
 'install-heals-an-unfinished-move': [(G+'object_records.go', '	if rec.Pending != nil {\n		return putRecord(&ss.st, rec.marked(ProjectionError, errors.New(unfinishedText)))\n	}\n', '	_ = errors.New(unfinishedText)\n')],
 'install-refreshes-only-the-named-targets': [(G+'object_records.go', '		if !replaced || rec.Mode', '		if true || !replaced || rec.Mode')],
 'install-calls-a-copy-refreshed': [(G+'object_records.go', 'rec.Mode == projector.ModeCopy || ', '')],
})
for name, edits in M.items():
    d = os.path.join(out, name)
    os.makedirs(d, exist_ok=True)
    files = {}
    for rel, old, new in edits:
        src = files.get(rel)
        if src is None:
            src = open(os.path.join(root, rel), encoding='utf-8').read()
        if src.count(old) != 1:
            sys.exit(f'{name}: {rel}: found {src.count(old)} times')
        files[rel] = src.replace(old, new)
    rep = {}
    for rel, src in files.items():
        dst = os.path.join(d, os.path.basename(rel))
        open(dst, 'w', encoding='utf-8', newline='\n').write(src)
        rep[os.path.normpath(os.path.join(root, rel))] = dst
    json.dump({'Replace': rep}, open(os.path.join(d, 'overlay.json'), 'w'), indent=1)
    print(name)
