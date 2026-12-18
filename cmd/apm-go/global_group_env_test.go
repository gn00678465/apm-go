package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

const (
	tcClaude      = projector.TargetClaude
	tcCodex       = projector.TargetCodex
	tcAntigravity = projector.TargetAntigravity
)

type groupEnv struct {
	*globalEnv
	src    string
	links  bool
	stuck  bool
	broken bool
}

type stuckRemoval struct{ globalskill.Projector }

func (stuckRemoval) Remove(projector.Request) (projector.Result, error) {
	return projector.Result{}, errors.New("injected: the old entry cannot be removed")
}

type brokenProject struct{ globalskill.Projector }

func (brokenProject) Project(projector.Request) (projector.Result, error) {
	return projector.Result{}, errors.New("injected: nothing can be written")
}

func symlinksWork(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	return os.Symlink(dir, filepath.Join(dir, "probe")) == nil
}

func newGroupEnv(t *testing.T, links bool) *groupEnv {
	t.Helper()
	if links && !symlinksWork(t) {
		t.Skip("this account cannot make symbolic links")
	}
	e := &groupEnv{globalEnv: newGlobalEnv(t), links: links}
	src, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.src = src
	inner := e.deps.newService
	e.deps.newService = func(home string) (globalskill.Service, error) {
		svc, err := inner(home)
		svc.NewProjector = func(reg projector.TargetRegistry) globalskill.Projector {
			d := projector.NewDriver(reg, func() bool { return e.links })
			switch {
			case e.stuck:
				return stuckRemoval{d}
			case e.broken:
				return brokenProject{d}
			}
			return d
		}
		return svc, err
	}
	return e
}

func (e *groupEnv) register(names ...string) {
	e.t.Helper()
	for _, name := range names {
		e.mustRun("global", "install", e.source(name), "--target", "claude")
		e.mustRun("global", "disable", name, "--target", "claude")
	}
	e.edit(func(c *globalskill.Config) { clear(c.Targets) })
}

func (e *groupEnv) source(name string) string {
	e.t.Helper()
	return writeSkillPackage(e.t, filepath.Join(e.src, name), map[string]string{"SKILL.md": skillDoc(name, name+" one")})
}

func (e *groupEnv) edit(fn func(*globalskill.Config)) {
	e.t.Helper()
	cfg := e.config()
	fn(&cfg)
	if err := globalskill.NewConfigStore(e.paths()).Save(cfg); err != nil {
		e.t.Fatal(err)
	}
}

func (e *groupEnv) editTarget(target projector.TargetKey, fn func(*globalskill.TargetConfig)) {
	e.t.Helper()
	e.edit(func(c *globalskill.Config) {
		tc := c.Targets[target]
		fn(&tc)
		c.Targets[target] = tc
	})
}

func (e *groupEnv) dropHash(target projector.TargetKey, skill string, main, pending bool) {
	e.t.Helper()
	_, raw := e.ledgerBytes()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		e.t.Fatal(err)
	}
	rec := doc["projections"].(map[string]any)[string(target)+":"+skill].(map[string]any)
	for _, r := range []struct {
		drop bool
		in   func() map[string]any
	}{
		{main, func() map[string]any { return rec }},
		{pending, func() map[string]any { return rec["pending"].(map[string]any) }},
	} {
		if !r.drop {
			continue
		}
		if _, ok := r.in()["source_hash"]; !ok {
			e.t.Fatalf("%s:%s has no source_hash to drop", target, skill)
		}
		delete(r.in(), "source_hash")
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		e.t.Fatal(err)
	}
	writeTestFile(e.t, e.paths().StateFile(), string(data))
}

func (e *groupEnv) userDir(target projector.TargetKey, skill string) string {
	e.t.Helper()
	p := e.skillPath(target, skill)
	if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(p); err != nil {
			e.t.Fatal(err)
		}
	} else if err == nil {
		if err := os.RemoveAll(p); err != nil {
			e.t.Fatal(err)
		}
	}
	writeTestFile(e.t, filepath.Join(p, "SKILL.md"), "private "+skill+"\n")
	writeTestFile(e.t, filepath.Join(p, "notes", "keep.txt"), "mine\n")
	return p
}

func (e *groupEnv) record(target projector.TargetKey, skill string) (globalskill.SkillProjection, bool) {
	e.t.Helper()
	p, ok := e.state().Projections[globalskill.ProjectionKey{Target: target, Skill: globalskill.SkillID(skill)}]
	return p, ok
}

func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := info.Mode().String()
		if !info.IsDir() {
			entry += " " + info.ModTime().String()
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			entry += " -> " + to
		case info.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + string(data)
		}
		out[p] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, after string, got, want map[string]string) {
	t.Helper()
	for p := range want {
		if _, ok := got[p]; !ok {
			t.Errorf("%s removed %s", after, p)
		}
	}
	for p, entry := range got {
		if was, ok := want[p]; !ok || was != entry {
			t.Errorf("%s changed %s:\n%s\nwas\n%s", after, p, entry, was)
		}
	}
}

func homeTree(e *globalEnv) map[string]string {
	e.t.Helper()
	tree := treeOf(e.t, e.home)
	delete(tree, e.paths().LockFile())
	return tree
}

type watched struct {
	e     *groupEnv
	trees map[string]map[string]string
	recs  map[globalskill.ProjectionKey]string
}

func (e *groupEnv) watch(paths ...string) watched {
	e.t.Helper()
	w := watched{e: e, trees: map[string]map[string]string{}, recs: map[globalskill.ProjectionKey]string{}}
	for _, p := range paths {
		w.trees[p] = treeOf(e.t, p)
		if len(w.trees[p]) == 0 {
			e.t.Fatalf("nothing to watch at %s", p)
		}
	}
	for k, rec := range e.state().Projections {
		if slices.Contains(paths, rec.TargetPath) {
			w.recs[k] = recordText(e.t, rec)
		}
	}
	return w
}

func recordText(t *testing.T, rec globalskill.SkillProjection) string {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (w watched) files() watched {
	w.recs = nil
	return w
}

func (w watched) unchanged(after string) {
	w.e.t.Helper()
	for p, want := range w.trees {
		sameTree(w.e.t, after, treeOf(w.e.t, p), want)
	}
	recs := w.e.state().Projections
	for k, want := range w.recs {
		if got := recordText(w.e.t, recs[k]); got != want {
			w.e.t.Errorf("%s changed the record of %s:\n%s\nwas\n%s", after, k, got, want)
		}
	}
}

func (e *groupEnv) plain(out string) string {
	for _, r := range [][2]string{{e.home, "<home>"}, {e.src, "<src>"}} {
		out = strings.ReplaceAll(out, r[0], r[1])
	}
	return strings.ReplaceAll(out, string(filepath.Separator), "/")
}

func (e *groupEnv) wantOut(code int, want string, args ...string) string {
	e.t.Helper()
	out, errOut, got := e.run(args...)
	if got != code || errOut != "" {
		e.t.Fatalf("apm-go %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), got, code, out, errOut)
	}
	if plain := e.plain(out); plain != strings.TrimPrefix(want, "\n") {
		e.t.Errorf("apm-go %s printed\n%s\nwant\n%s", strings.Join(args, " "), plain, strings.TrimPrefix(want, "\n"))
	}
	return out
}

func hintedCommands(t *testing.T, out string) (cmds [][]string) {
	t.Helper()
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "apm-go "); ok {
			cmds = append(cmds, shellWords(t, rest))
		}
	}
	return cmds
}

func shellWords(t *testing.T, line string) (words []string) {
	t.Helper()
	word, in, quote := "", false, rune(0)
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word += string(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ':
			if in {
				words = append(words, word)
			}
			word, in = "", false
		default:
			word, in = word+string(r), true
		}
	}
	if quote != 0 {
		t.Fatalf("unbalanced quotes in %q", line)
	}
	if in {
		words = append(words, word)
	}
	return words
}

func (e *groupEnv) hints(out string, want ...string) [][]string {
	e.t.Helper()
	cmds := hintedCommands(e.t, out)
	var got []string
	for _, c := range cmds {
		got = append(got, strings.Join(c, " "))
	}
	if !slices.Equal(got, want) {
		e.t.Fatalf("the output hints at %q, want %q:\n%s", got, want, out)
	}
	return cmds
}

func (e *groupEnv) follow(out string, want ...string) {
	e.t.Helper()
	for _, c := range e.hints(out, want...) {
		e.mustRun(c...)
	}
}
