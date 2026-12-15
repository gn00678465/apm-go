import json, os, sys
root = os.getcwd()
out = os.path.abspath(sys.argv[1])
G = 'internal/globalskill/'
P = G + 'projector/'
M = {
 'skip-ownership-guard': [(P+'guard.go', 'if o.State == Absent || o.State == LinkToSource {', 'if o.State == Absent || o.State == LinkToSource || true {')],
 'antigravity-allows-junction': [(P+'registry.go', '			AllowedModes:       []Mode{ModeSymlink, ModeCopy},', '			AllowedModes:       []Mode{ModeSymlink, ModeJunction, ModeCopy},')],
 'gc-deletes-active-rev': [(G+'gc.go', '		kept[sk.ActiveRev] = true\n', '')],
 'unchanged-also-commits': [(G+'reconciler.go', '		rep.Results = append(rep.Results, res)\n		if changed {', '		rep.Results = append(rep.Results, res)\n		if true {')],
 'reinstall-reuses-old-object': [(G+'service.go', 'fresh := !known || !ss.ledgerFrom(id, req.Source)', 'fresh := known && !ss.ledgerFrom(id, req.Source)')],
 'install-ignores-ledger-source': [(G+'service.go', 'fresh := !known || !ss.ledgerFrom(id, req.Source)', 'fresh := !known')],
 'move-removes-old-first': [(G+'reconciler.go', '	next, res, err := put(policy)\n	var conflict', '	if _, err := retire(rec); err != nil {\n		return mark(OutcomeFailed, ProjectionError, err)\n	}\n	next, res, err := put(policy)\n	var conflict')],
 'move-compares-strings-only': [(G+'reconciler.go', '	if projector.SameLocation(rec.TargetPath, path) {', '	if samePath(rec.TargetPath, path) {')],
 'move-keeps-no-pending': [(G+'reconciler.go', '	moving.Pending = &PendingProjection{TargetPath: next.TargetPath, SourcePath: next.SourcePath, Mode: next.Mode, SourceHash: next.SourceHash}', '	moving.Pending = nil')],
 'failed-projection-records-new-rev': [(G+'reconciler.go', '		next, res, err := put(recordedPolicy(rec, false))\n		if err != nil {\n', '		next, res, err := put(recordedPolicy(rec, false))\n		if err != nil {\n			rec.SourcePath, rec.SourceHash = next.SourcePath, next.SourceHash\n')],
 'fence-compares-only-the-parent': [(P+'locate.go', '	finals := []string{raw, t.At()}\n	steps := append([]string{raw}, t.Steps...)', '	finals := []string{raw}\n	steps := []string{raw, filepath.Dir(raw)}\n	_ = t')],
 'fence-without-pending': [(G+'reconciler.go', 'func (p SkillProjection) entries() []string {\n	out := []string{p.TargetPath}\n	if p.Pending != nil {', 'func (p SkillProjection) entries() []string {\n	out := []string{p.TargetPath}\n	if false {')],
 'fence-without-local-link-sources': [(G+'reconciler.go', '	}\n	return f\n}', '	}\n	f.Sources = nil\n	return f\n}')],
 'move-drops-pending-before-check': [(G+'reconciler.go', '''		if err := r.projector.Check(request(check)); err != nil {
			return failed(err)
		}
		if _, err := retire(rec.pendingRecord()); err != nil {
			return mark(OutcomeFailed, ProjectionError, err)
		}
		rec.Pending = nil
		if err := save(rec); err != nil {
			return out, true, err
		}''', '''		if _, err := retire(rec.pendingRecord()); err != nil {
			return mark(OutcomeFailed, ProjectionError, err)
		}
		rec.Pending = nil
		if err := save(rec); err != nil {
			return out, true, err
		}
		if err := r.projector.Check(request(check)); err != nil {
			return failed(err)
		}''')],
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
