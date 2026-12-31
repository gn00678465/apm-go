package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

type replacedModules struct {
	prefix  string
	lock    string
	store   string
	newRoot bool
	steps   []moduleStep
	fresh   map[string]bool
	holds   map[string][]string
	made    []string
}

var afterModuleStep = func() {}

const updateRecord = "the digest of the new directory is in written"

type moduleStep struct {
	dir, entry string
	lock       string
	replaced   bool
	made       bool
	parents    []string
	sources    []string
	remotes    []string
	noDigest   bool
	setsAside  bool
}

func (s moduleStep) content() string { return filepath.Join(s.entry, "content") }

func (s moduleStep) incoming() string { return filepath.Join(s.entry, "new") }

func (s moduleStep) written() string { return filepath.Join(s.entry, "written") }

func (s moduleStep) kind() string {
	if s.replaced {
		return "replaced"
	}
	return "created"
}

func (r *replacedModules) replace(dir string) error {
	there, err := present(dir)
	if !there || err != nil {
		return err
	}
	if err := r.record(moduleStep{dir: dir, replaced: true}); err != nil {
		return err
	}
	err = os.Rename(dir, r.steps[len(r.steps)-1].content())
	afterModuleStep()
	return err
}

func (r *replacedModules) place(dir string, write func(into string) error) error {
	step, err := r.stepFor(dir)
	if err != nil {
		return err
	}
	if err := gitops.RemoveTemp(step.incoming()); err != nil {
		return err
	}
	if err := write(step.incoming()); err != nil {
		return packagePathsError(err, step.incoming(), dir)
	}
	afterModuleStep()
	digest, err := treeDigest(step.incoming())
	if err != nil {
		return err
	}
	moved, err := present(step.content())
	if err != nil {
		return err
	}
	if err := r.noteFresh(dir, step.incoming()); err != nil {
		return err
	}
	if step.replaced && !moved {
		err = os.Rename(dir, step.content())
	} else {
		err = gitops.RemoveTemp(dir)
	}
	afterModuleStep()
	if err != nil {
		return err
	}
	if err := os.WriteFile(step.written(), []byte(digest+"\n"), 0o644); err != nil {
		return err
	}
	afterModuleStep()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := beforeProjectWrite("new " + filepath.ToSlash(dir)); err != nil {
		return err
	}
	if err := renameNew(step.incoming(), dir); err != nil {
		return err
	}
	afterModuleStep()
	return r.noteChangedAround(dir)
}

func (r *replacedModules) stepFor(dir string) (moduleStep, error) {
	i := slices.IndexFunc(r.steps, func(s moduleStep) bool { return s.dir == dir })
	if i >= 0 {
		return r.steps[i], nil
	}
	there, err := present(dir)
	if err != nil {
		return moduleStep{}, err
	}
	made, err := r.makes(dir, there)
	if err != nil {
		return moduleStep{}, err
	}
	step := moduleStep{dir: dir, replaced: there, made: made}
	if !there {
		step.parents = absentParents(dir)
	}
	if err := r.record(step); err != nil {
		return moduleStep{}, err
	}
	return r.steps[len(r.steps)-1], nil
}

func (r *replacedModules) makes(dir string, there bool) (bool, error) {
	for _, step := range r.steps {
		if slices.Contains(step.parents, dir) {
			return true, nil
		}
		rel, err := filepath.Rel(step.dir, dir)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		if there || !step.replaced {
			return !there, nil
		}
		had, err := present(filepath.Join(step.content(), rel))
		return !had, err
	}
	return !there, nil
}

func (r *replacedModules) noteFresh(dir, incoming string) error {
	if r.fresh == nil {
		r.fresh, r.holds = map[string]bool{}, map[string][]string{}
	}
	for _, absent := range absentParents(filepath.Join(dir, "content")) {
		made, err := r.makes(absent, false)
		if err != nil {
			return err
		}
		r.fresh[absent] = made && !r.heldByOuter(absent)
	}
	inside := dir + string(filepath.Separator)
	maps.DeleteFunc(r.fresh, func(d string, _ bool) bool { return strings.HasPrefix(d, inside) })
	maps.DeleteFunc(r.holds, func(d string, _ []string) bool { return strings.HasPrefix(d, inside) })
	held := []string{}
	err := filepath.WalkDir(incoming, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == incoming {
			return err
		}
		held = append(held, filepath.Join(dir, strings.TrimPrefix(path, incoming)))
		return nil
	})
	r.holds[dir] = held
	return err
}

func (r *replacedModules) heldByOuter(dir string) bool {
	for _, held := range r.holds {
		if slices.Contains(held, dir) {
			return true
		}
	}
	return false
}

func (r *replacedModules) noteChangedAround(dir string) error {
	for _, step := range r.steps {
		rel, err := filepath.Rel(step.dir, dir)
		if err != nil || rel == "." || !filepath.IsLocal(rel) || !isFile(step.written()) {
			continue
		}
		digest, err := treeDigest(step.dir)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(step.written(), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString(digest + "\n")
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func renameNew(from, to string) (err error) {
	for range 40 {
		if err = os.Rename(from, to); err == nil || os.IsNotExist(err) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

func (r *replacedModules) record(step moduleStep) error {
	if r.store == "" {
		_, err := os.Lstat("apm_modules")
		r.newRoot = os.IsNotExist(err)
		if err := os.MkdirAll("apm_modules", 0o755); err != nil {
			return err
		}
		if r.store, err = newScratch(cmp.Or(r.prefix, updateBackupPrefix)); err != nil {
			return err
		}
	}
	rel, err := filepath.Rel("apm_modules", step.dir)
	if err != nil {
		return err
	}
	step.entry = filepath.Join(r.store, strconv.Itoa(len(r.steps)))
	if err := os.Mkdir(step.entry, 0o755); err != nil {
		return err
	}
	afterModuleStep()
	step.lock = r.lock
	text := filepath.ToSlash(rel) + "\n" + cmp.Or(r.lock, updateRecord) + "\n"
	if err := os.WriteFile(filepath.Join(step.entry, step.kind()), []byte(text), 0o644); err != nil {
		return err
	}
	r.steps = append(r.steps, step)
	afterModuleStep()
	return nil
}

func (r *replacedModules) commit() error {
	if r == nil || r.store == "" {
		return nil
	}
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	r.made = slices.Sorted(maps.Keys(r.fresh))
	r.steps = nil
	r.dropStore()
	return nil
}

func (r *replacedModules) removeMade() {
	for _, dir := range slices.Backward(r.made) {
		if _, placed := r.holds[dir]; !placed || !r.fresh[dir] {
			removeEmpty([]string{dir})
			continue
		}
		err := moduleStep{dir: dir}.check()
		if err == nil {
			err = gitops.RemoveTemp(dir)
		}
		if err != nil {
			ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(dir), err)
		}
	}
	r.made = nil
	if r.newRoot {
		removeEmpty([]string{"apm_modules"})
	}
}

func (r *replacedModules) keepCreated() {
	r.steps = slices.DeleteFunc(r.steps, func(step moduleStep) bool {
		there, err := present(step.dir)
		return step.made && there && err == nil
	})
}

func (r *replacedModules) rollback() {
	restored := true
	for _, step := range slices.Backward(r.steps) {
		if there, err := present(step.content()); step.replaced && !there && err == nil {
			continue
		}
		if err := step.undo(); err != nil {
			dir := filepath.ToSlash(step.dir)
			if !step.replaced {
				ux.Warn(os.Stderr, "could not remove %s: %v", dir, err)
				continue
			}
			restored = false
			ux.Warn(os.Stderr, "could not restore %s: %v; what it held before this %s is in %s", dir, err, step.command(), filepath.ToSlash(step.content()))
		}
	}
	r.steps = nil
	if restored {
		r.dropStore()
		if r.newRoot {
			removeEmpty([]string{"apm_modules"})
		}
	}
}

func (s moduleStep) command() string { return stoppedCommand(filepath.Base(filepath.Dir(s.entry))) }

func (s moduleStep) check() error {
	rel, err := filepath.Rel("apm_modules", s.dir)
	if err != nil {
		return err
	}
	return deploy.CheckModuleDir(".", filepath.ToSlash(rel))
}

func (s moduleStep) undo() error {
	if err := s.check(); err != nil {
		return err
	}
	if s.replaced {
		if _, err := os.Lstat(s.content()); err != nil {
			return err
		}
	}
	if err := s.clearDir(); err != nil {
		return err
	}
	afterModuleStep()
	if s.replaced {
		if err := os.MkdirAll(filepath.Dir(s.dir), 0o755); err != nil {
			return err
		}
		if err := os.Rename(s.content(), s.dir); err != nil {
			return err
		}
		afterModuleStep()
	}
	removeEmpty(s.parents)
	return s.dropEntry()
}

func (s moduleStep) clearDir() error {
	to := s.incoming()
	if s.setsAside {
		var err error
		if to, err = s.freeAside(); err != nil {
			return err
		}
	} else if err := gitops.RemoveTemp(to); err != nil {
		return err
	}
	if err := renameNew(s.dir, to); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s moduleStep) freeAside() (string, error) {
	rel, err := filepath.Rel("apm_modules", s.dir)
	if err != nil {
		return "", err
	}
	first := filepath.Join(asideOf(s.entry), rel)
	aside := first
	for n := 2; ; n++ {
		if there, err := present(aside); err != nil {
			return "", err
		} else if !there {
			return aside, os.MkdirAll(filepath.Dir(aside), 0o755)
		}
		aside = first + "-" + strconv.Itoa(n)
	}
}

func asideOf(entry string) string { return filepath.Join(entry, "aside") }

func (s moduleStep) dropEntry() error {
	for _, path := range []string{s.content(), s.incoming(), s.incoming() + ".apmtmp", s.written(), filepath.Join(s.entry, s.kind())} {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		afterModuleStep()
	}
	if kept, err := holdsFile(asideOf(s.entry)); kept || err != nil {
		return err
	}
	err := os.RemoveAll(s.entry)
	afterModuleStep()
	return err
}

func (r *replacedModules) dropStore() {
	if r.store == "" {
		return
	}
	if done := strings.TrimSuffix(r.store, backupDone) + backupDone; os.Rename(r.store, done) == nil {
		r.store = done
	} else {
		_ = os.WriteFile(filepath.Join(r.store, scratchDone), nil, 0o644)
	}
	afterModuleStep()
	if err := dropScratch(r.store); err != nil {
		ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(r.store), err)
	}
	r.store = ""
}

func recoverDecided(m *manifest.Manifest, lock *lockfile.Lockfile) error {
	left, err := decidedByStopped(m, lock)
	if err != nil {
		return err
	}
	return left.recover()
}

func recoverStopped(m *manifest.Manifest, lock *lockfile.Lockfile, commands ...string) error {
	cleanUninstallParents()
	left, err := leftByStopped(m, lock, commands...)
	if err != nil {
		return err
	}
	defer func() {
		for _, message := range left.kept {
			ux.Warn(os.Stderr, "%s", message)
		}
	}()
	return left.recover()
}

func (left *leftModules) recover() error {
	for _, step := range left.undone {
		if err := step.undo(); err != nil {
			return restoreError(step, err)
		}
		if step.replaced {
			ux.Info(os.Stdout, "Restored %s, which a stopped %s had replaced", filepath.ToSlash(step.dir), step.command())
		}
		if message := asideMessage(step.entry); step.setsAside && !slices.Contains(left.kept, message) {
			left.kept = append(left.kept, message)
		}
	}
	for _, step := range left.settled {
		if err := step.dropEntry(); err != nil {
			ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(step.entry), err)
		}
	}
	for _, store := range left.stores {
		(&replacedModules{store: store}).dropStore()
	}
	return nil
}

func restoreError(step moduleStep, err error) error {
	return fmt.Errorf("restore %s, which a stopped %s replaced: %w", filepath.ToSlash(step.dir), step.command(), err)
}

type leftModules struct {
	stores  []string
	undone  []moduleStep
	settled []moduleStep
	kept    []string
}

func leftByStopped(m *manifest.Manifest, lock *lockfile.Lockfile, commands ...string) (leftModules, error) {
	return judgeStopped(m, lock, true, commands...)
}

func decidedByStopped(m *manifest.Manifest, lock *lockfile.Lockfile) (leftModules, error) {
	return judgeStopped(m, lock, false)
}

func judgeStopped(m *manifest.Manifest, lock *lockfile.Lockfile, allDeclared bool, commands ...string) (left leftModules, err error) {
	declared := declaredModuleDirs(m, lock)
	stores, err := leftScratch("apm_modules", declared)
	if err != nil {
		return leftModules{}, err
	}
	paths := map[string][]string{}
	for dir := range declared {
		paths[filepath.Join("apm_modules", filepath.FromSlash(dir))] = nil
	}
	for _, d := range allDirectDeps(m) {
		ref := *d
		normalizeLocalDep(&ref)
		if dir := filepath.Join("apm_modules", filepath.FromSlash(deploy.DepRefDir(&ref))); ref.LocalSourcePath != "" {
			paths[dir] = append(paths[dir], ref.LocalSourcePath)
		}
	}
	undecided := func(step moduleStep) bool {
		sources, isPackage := paths[step.dir]
		locked := lockedAt(lock, step.dir)
		return !allDeclared && (!isPackage || len(sources) == 0 && locked != nil && locked.Source == "local")
	}
	remotes := declaredRemotes(m, lock)
	for _, store := range stores {
		if len(commands) > 0 && !slices.Contains(commands, stoppedCommand(filepath.Base(store))) {
			continue
		}
		steps, kept, err := leftSteps(store)
		if err != nil {
			return leftModules{}, leftError(store, err)
		}
		var settled, waiting []moduleStep
		setsAside := false
		for _, step := range slices.Backward(steps) {
			if undecided(step) {
				waiting = append(waiting, step)
				continue
			}
			current := left.at(step.dir)
			sources, isPackage := paths[step.dir]
			if !isPackage {
				message, err := step.undeclared(current)
				if err != nil {
					return leftModules{}, restoreError(step, err)
				}
				if message != "" {
					kept = append(kept, message)
				} else {
					settled = append(settled, step)
				}
				continue
			}
			step.sources, step.remotes = sources, remotes[step.dir]
			undoes, err := step.undoes(current, lock)
			if undoes && err == nil {
				err = step.check()
			}
			if err != nil {
				return leftModules{}, restoreError(step, err)
			}
			if undoes {
				left.undone = append(left.undone, step)
				setsAside = setsAside || step.setsAside
				inside := func(s moduleStep) bool { return archive.Within(step.dir, s.dir) }
				for _, s := range waiting {
					if inside(s) {
						settled = append(settled, s)
					}
				}
				waiting = slices.DeleteFunc(waiting, inside)
			} else {
				settled = append(settled, step)
			}
		}
		if len(kept)+len(waiting) > 0 || setsAside {
			left.kept = append(left.kept, kept...)
			left.settled = append(left.settled, settled...)
		} else {
			left.stores = append(left.stores, store)
		}
	}
	return left, nil
}

func (s moduleStep) undeclared(current string) (string, error) {
	dir, entry := filepath.ToSlash(s.dir), filepath.ToSlash(s.entry)
	if s.replaced {
		there, err := present(s.content())
		if !there {
			return "", err
		}
		return fmt.Sprintf("%s was not put back: neither apm.yml nor apm.lock.yaml declares it. What it held before a stopped %s is in %s/content. Copy what you need, then delete %s.", dir, s.command(), entry, entry), nil
	}
	there, err := present(current)
	if !there {
		return "", err
	}
	return fmt.Sprintf("%s was not removed: a stopped %s recorded that it made it, but neither apm.yml nor apm.lock.yaml declares it. Delete it if you do not need it, then delete %s.", dir, s.command(), entry), nil
}

func (s *moduleStep) keepUnlessWritten(current string) error {
	wrote, err := s.wrote(current)
	if wrote || err != nil {
		return err
	}
	if s.setsAside = s.noDigest; s.setsAside {
		return nil
	}
	dir := filepath.ToSlash(s.dir)
	reason := fmt.Sprintf("%s is not what the stopped %s wrote, so it was left as it is. Move what you need out of it, delete %s, and run the same command again.", dir, s.command(), dir)
	if there, err := present(s.content()); s.replaced && there && err == nil {
		reason += " What it held before is in " + filepath.ToSlash(s.content()) + "."
	}
	return errors.New(reason)
}

func (s moduleStep) wrote(current string) (bool, error) {
	if holds, err := holdsFile(current); !holds || err != nil {
		return err == nil, err
	}
	digest, err := treeDigest(current)
	if err != nil {
		return false, err
	}
	written, err := os.ReadFile(s.written())
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	lines := strings.SplitAfter(string(written), "\n")
	recorded := lines[:len(lines)-1]
	if digest != "" && slices.Contains(recorded, digest+"\n") {
		return true, nil
	}
	for _, source := range s.sources {
		if of, err := treeDigest(source); err == nil && digest != "" && of == digest {
			return true, nil
		}
	}
	return len(recorded) == 0 && gitops.UnchangedClone(current, s.remotes), nil
}

func holdsFile(root string) (holds bool, err error) {
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if holds = !d.IsDir(); holds {
			return filepath.SkipAll
		}
		return nil
	})
	if os.IsNotExist(err) {
		return false, nil
	}
	return holds, err
}

func declaredRemotes(m *manifest.Manifest, lock *lockfile.Lockfile) map[string][]string {
	remotes := map[string][]string{}
	loader, ok := newGitPackageLoader("apm_modules").(interface {
		CloneURL(*manifest.DependencyReference) string
	})
	if !ok {
		return remotes
	}
	add := func(ref *manifest.DependencyReference) {
		kind := resolver.ClassifyReference(ref)
		if (kind == resolver.KindGitLiteral || kind == resolver.KindGitSemver) && ref.VirtualPath == "" && !ref.IsParent {
			dir := filepath.Join("apm_modules", filepath.FromSlash(deploy.DepRefDir(ref)))
			remotes[dir] = append(remotes[dir], loader.CloneURL(ref))
		}
	}
	for _, d := range allDirectDeps(m) {
		ref := *d
		normalizeLocalDep(&ref)
		add(&ref)
	}
	if lock != nil {
		for i := range lock.Dependencies {
			if d := &lock.Dependencies[i]; d.Source != "registry" && d.Source != "local" {
				add(lockedGitRef(d))
			}
		}
	}
	return remotes
}

func treeDigest(root string) (string, error) {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return "", err
	}
	sum := sha256.New()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if filepath.Dir(rel) == ".git" && !slices.Contains([]string{"HEAD", "packed-refs", "refs"}, d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		var data []byte
		switch {
		case d.Type().IsRegular():
			data, err = os.ReadFile(path)
		case d.Type()&fs.ModeSymlink != 0:
			var target string
			target, err = os.Readlink(path)
			data = []byte(target)
		}
		fmt.Fprintf(sum, "%s\x00%s\x00%d\x00", d.Type(), filepath.ToSlash(rel), len(data))
		sum.Write(data)
		return err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

func (l leftModules) at(dir string) string {
	if at, stays := l.moved(dir); stays {
		return at
	}
	return ""
}

func (l leftModules) readFrom(path string) string {
	if len(l.undone) == 0 {
		return path
	}
	modules, err := archive.RealPath("apm_modules")
	if err != nil {
		return path
	}
	real, err := archive.RealPath(path)
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(modules, real)
	if err != nil || !filepath.IsLocal(rel) {
		return path
	}
	dir := filepath.Join("apm_modules", rel)
	at, _ := l.moved(dir)
	if at == dir {
		return path
	}
	if at, err = filepath.Abs(at); err != nil {
		return path
	}
	return at
}

func (l leftModules) moved(dir string) (at string, stays bool) {
	for _, step := range slices.Backward(l.undone) {
		rel, err := filepath.Rel(step.dir, dir)
		switch {
		case err == nil && filepath.IsLocal(rel):
			return filepath.Join(step.content(), rel), step.replaced
		}
	}
	return dir, true
}

func leftSteps(store string) (steps []moduleStep, kept []string, err error) {
	name := filepath.Base(store)
	if !isBackup(name) {
		return nil, nil, nil
	}
	entries, err := os.ReadDir(store)
	if err != nil {
		return nil, nil, err
	}
	var numbers []int
	for _, e := range entries {
		if n, ok := entryNumber(e.Name()); ok {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	done := strings.HasSuffix(name, backupDone) || isFile(filepath.Join(store, scratchDone))
	for _, n := range numbers {
		entry := filepath.Join(store, strconv.Itoa(n))
		aside, err := holdsFile(asideOf(entry))
		if err != nil {
			return nil, nil, err
		}
		if aside {
			kept = append(kept, asideMessage(entry))
		}
		if done {
			continue
		}
		step, whole, err := readStep(entry, stoppedCommand(name))
		if err != nil {
			return nil, nil, err
		}
		if whole {
			steps = append(steps, step)
			continue
		}
		inside, err := os.ReadDir(entry)
		if err != nil {
			return nil, nil, err
		}
		if slices.ContainsFunc(inside, func(f fs.DirEntry) bool { return f.Name() != "aside" }) {
			slash := filepath.ToSlash(entry)
			kept = append(kept, fmt.Sprintf("nothing was put back or removed for %s: nothing shows which package directory a stopped %s recorded there. If a package directory is missing below apm_modules, its content is in %s/content. Copy what you need, then delete %s.", slash, stoppedCommand(name), slash, slash))
		}
	}
	return steps, kept, nil
}

func asideMessage(entry string) string {
	slash := filepath.ToSlash(entry)
	return fmt.Sprintf("%s/aside holds what was below apm_modules when a stopped %s was undone, because nothing shows whether you changed it. Copy what you need, then delete %s.", slash, stoppedCommand(filepath.Base(filepath.Dir(entry))), slash)
}

func readStep(entry, command string) (step moduleStep, whole bool, err error) {
	var records [][]byte
	for _, replaced := range []bool{true, false} {
		s := moduleStep{entry: entry, replaced: replaced}
		data, err := os.ReadFile(filepath.Join(entry, s.kind()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return moduleStep{}, false, err
		}
		step, records = s, append(records, data)
	}
	if len(records) != 1 {
		return moduleStep{}, false, nil
	}
	text, ended := strings.CutSuffix(string(records[0]), "\n")
	rel, second, hasSecond := strings.Cut(text, "\n")
	switch {
	case !ended || !isModulePath(rel):
		return moduleStep{}, false, nil
	case command == "update" && !hasSecond:
		step.noDigest = true
	case (command == "update" || command == "install") && second == updateRecord:
	case command == "uninstall" && lockFingerprintText.MatchString(second):
		step.lock = second
	default:
		return moduleStep{}, false, nil
	}
	step.dir = filepath.Join("apm_modules", filepath.FromSlash(rel))
	for dir := filepath.Dir(step.dir); archive.Contained("apm_modules", dir) && dir != "apm_modules"; dir = filepath.Dir(dir) {
		step.parents = append(step.parents, dir)
	}
	return step, true, nil
}

func isModulePath(rel string) bool {
	return rel != "." && path.Clean(rel) == rel && filepath.ToSlash(rel) == rel && filepath.IsLocal(filepath.FromSlash(rel)) && !strings.ContainsFunc(rel, unicode.IsControl)
}

func (s *moduleStep) undoes(current string, lock *lockfile.Lockfile) (bool, error) {
	if s.lock != "" {
		return s.undoesUninstall(current)
	}
	if there, err := present(s.content()); s.replaced && !there {
		return false, err
	}
	locked := lockedAt(lock, s.dir)
	if locked != nil && locked.Source == "local" {
		return false, nil
	}
	if locked != nil && current != "" {
		if holds, err := holdsLocked(current, locked); holds || err != nil {
			return false, err
		}
	}
	if err := s.keepUnlessWritten(current); err != nil {
		return false, err
	}
	if locked == nil || !s.replaced {
		return !s.replaced, nil
	}
	return backsUpLocked(s.content(), locked)
}

func (s *moduleStep) undoesUninstall(current string) (bool, error) {
	if there, err := present(s.content()); s.replaced && !there {
		return false, err
	}
	if there, err := present(current); !there {
		return err == nil, err
	}
	lock, err := lockFingerprint()
	if err != nil || lock != s.lock {
		return false, err
	}
	return true, s.keepUnlessWritten(current)
}

var lockFingerprintText = regexp.MustCompile(`^(no apm\.lock\.yaml|apm\.lock\.yaml [0-9a-f]{64})$`)

func lockFingerprint() (string, error) {
	data, err := os.ReadFile("apm.lock.yaml")
	if os.IsNotExist(err) {
		return "no apm.lock.yaml", nil
	}
	return fmt.Sprintf("apm.lock.yaml %x", sha256.Sum256(data)), err
}

func lockedAt(lock *lockfile.Lockfile, dir string) *lockfile.LockedDep {
	if lock == nil {
		return nil
	}
	for i := range lock.Dependencies {
		if filepath.Join("apm_modules", filepath.FromSlash(lock.Dependencies[i].ModuleDir())) == dir {
			return &lock.Dependencies[i]
		}
	}
	return nil
}

func hashesToLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if there, err := present(dir); !there || locked.ContentHash == "" {
		return false, err
	}
	hash, err := lockfile.ComputePackageHash(dir)
	return err == nil && hash == locked.ContentHash, err
}

func holdsLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	if there, err := present(dir); !there {
		return false, err
	}
	if gitops.Reusable(dir, &manifest.DependencyReference{}, locked.ResolvedRef, gitops.Pin{Commit: locked.ResolvedCommit, Locked: locked.ResolvedCommit != ""}) {
		return true, nil
	}
	var refused *exec.ExitError
	if _, err := gitops.ResolveCommit(dir); err != nil && !errors.As(err, &refused) {
		return false, err
	}
	return false, readable(dir)
}

func backsUpLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	if locked.ResolvedCommit == "" {
		return false, nil
	}
	git := filepath.Join(dir, ".git")
	for _, path := range []string{dir, git, filepath.Join(git, "HEAD")} {
		if there, err := present(path); !there {
			return false, err
		}
	}
	if err := readable(git); err != nil {
		return false, err
	}
	head, err := gitops.ResolveCommit(dir)
	var refused *exec.ExitError
	if errors.As(err, &refused) {
		return false, fmt.Errorf("read the commit of %s: %s", filepath.ToSlash(dir), gitops.GitFailureReason(string(refused.Stderr)))
	}
	return err == nil && head == locked.ResolvedCommit, err
}

func readable(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			var f *os.File
			if f, err = os.Open(path); err == nil {
				_, err = io.Copy(io.Discard, f)
				f.Close()
			}
		}
		if os.IsNotExist(err) {
			return nil
		}
		return err
	})
}

func present(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func absentParents(path string) []string {
	var absent []string
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			break
		}
		absent = append(absent, dir)
	}
	return absent
}

func removeEmpty(dirs []string) {
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
}
