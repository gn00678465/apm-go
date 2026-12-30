package globalskill

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func objectTree(p Paths) []string {
	var out []string
	filepath.WalkDir(p.ObjectsDir(), func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && path == p.ObjectsDir():
			return nil
		case err != nil:
			out = append(out, "error: "+err.Error())
			return nil
		}
		rel, _ := filepath.Rel(p.ObjectsDir(), path)
		out = append(out, filepath.ToSlash(rel)+map[bool]string{true: "/", false: ""}[d.IsDir()])
		return nil
	})
	return out
}

func ledgerFiles(t *testing.T, e svcEnv) string {
	t.Helper()
	var out string
	for _, p := range []string{e.svc.Paths.ConfigFile(), e.svc.Paths.StateFile()} {
		data, err := os.ReadFile(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			out += "<absent>\n"
		case err != nil:
			t.Fatal(err)
		default:
			out += string(data)
		}
	}
	return out
}

func stillClock(e svcEnv) {
	at := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	e.svc.Now = func() time.Time { return at }
}

func (e svcEnv) ledgerText(t *testing.T) (string, string) {
	t.Helper()
	f := files(t, e)
	strip := func(s string) string {
		s = strings.ReplaceAll(s, filepath.ToSlash(e.home), "<home>")
		s = strings.ReplaceAll(s, strings.ReplaceAll(e.home, `\`, `\\`), "<home>")
		return strings.ReplaceAll(s, e.home, "<home>")
	}
	return strip(f.config), strip(f.state)
}

func TestInstall_ABatchKeepsTheActiveRevisionOfAnInstalledSkill(t *testing.T) {
	t.Parallel()
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"skills/a/SKILL.md": "a 1.0.0", "skills/b/SKILL.md": "b 1.0.0"})
	repo := filepath.Join(t.TempDir(), "repo")
	first := gitRepo(t, repo, map[string]string{"skills/a/SKILL.md": "a one", "skills/b/SKILL.md": "b one"})
	sources := map[string]Source{
		"registry": {Type: SourceRegistry, Ref: reg.ref(), Version: "^1.0.0"},
		"git":      {Type: SourceGit, Ref: repo},
	}
	batch, alone := map[string]svcEnv{}, map[string]svcEnv{}
	for kind, src := range sources {
		for _, m := range []map[string]svcEnv{batch, alone} {
			e := newSvcEnv(t, false)
			stillClock(e)
			res, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a"), Targets: on(tClaude)})
			clean(t, kind+": the first install", res.Reconcile, err)
			m[kind] = e
		}
	}
	reg.publish(t, "1.1.0", map[string]string{"skills/a/SKILL.md": "a 1.1.0", "skills/b/SKILL.md": "b 1.1.0"})
	second := gitCommit(t, repo, map[string]string{"skills/a/SKILL.md": "a two", "skills/b/SKILL.md": "b two"})
	want := map[string]map[SkillID]string{
		"registry": {"a": "1.0.0", "b": "1.1.0"},
		"git":      {"a": first, "b": second},
	}
	content := map[string]map[SkillID]string{
		"registry": {"a": "a 1.0.0", "b": "b 1.1.0"},
		"git":      {"a": "a one", "b": "b two"},
	}
	for kind, src := range sources {
		t.Run(kind, func(t *testing.T) {
			e := batch[kind]
			res, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)})
			clean(t, "the batch", res.Reconcile, err)
			o := alone[kind]
			for _, name := range []string{"a", "b"} {
				one := src
				one.Subpath = "skills/" + name
				r, err := o.svc.Install(InstallRequest{Source: one, Targets: on(tClaude)})
				clean(t, "the install of "+name, r.Reconcile, err)
			}
			st := e.state(t)
			for id, v := range want[kind] {
				sk := st.Skills[id]
				got := sk.Revisions[0].ResolvedRef
				if kind == "git" {
					got = sk.Revisions[0].Commit
				}
				if got != v || len(sk.Revisions) != 1 {
					t.Errorf("%s holds %q of %d revisions, want %q", id, got, len(sk.Revisions), v)
				}
				if body := readSkill(t, e.svc.Paths.ObjectDir(id, sk.ActiveRev)); body != content[kind][id] {
					t.Errorf("the object of %s holds %q, want %q", id, body, content[kind][id])
				}
			}
			bc, bs := e.ledgerText(t)
			ac, as := o.ledgerText(t)
			if bc != ac {
				t.Errorf("config.yaml of the batch:\n%s\nof one at a time:\n%s", bc, ac)
			}
			if bs != as {
				t.Errorf("state.json of the batch:\n%s\nof one at a time:\n%s", bs, as)
			}
		})
	}
}

func TestInstall_AFailedStoreTakesBackTheObjectsOfTheCall(t *testing.T) {
	t.Parallel()
	pkgFiles := map[string]string{"skills/a/SKILL.md": "a one", "skills/b/SKILL.md": "b one", "skills/c/SKILL.md": "c one"}
	for name, tc := range map[string]struct {
		setup func(t *testing.T, e *svcEnv, src Source)
		want  string
	}{
		"objects/b is a file": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				writeTree(t, e.svc.Paths.ObjectsDir(), map[string]string{"b": "not a directory"})
			},
			want: "is not a directory",
		},
		"the lookup of an installed skill fails": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				b := src
				b.Subpath = "skills/b"
				e.install(t, b, "", tClaude)
				if err := os.RemoveAll(e.svc.Paths.SkillObjectsDir("b")); err != nil {
					t.Fatal(err)
				}
				writeTree(t, e.svc.Paths.ObjectsDir(), map[string]string{"b": "not a directory"})
			},
			want: "is not a directory",
		},
		"the copy of b fails": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				e.svc.storeFault = func(id SkillID) error {
					if id == "b" {
						return errors.New("injected copy failure")
					}
					return nil
				}
			},
			want: "injected copy failure",
		},
		"state.json cannot be written": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				e.svc.stateFault = func() error { return errors.New("injected state failure") }
			},
			want: "injected state failure",
		},
		"an object of a stays": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				if _, _, err := NewObjectStore(e.svc.Paths).Ingest("a", filepath.Join(src.Ref, "skills", "a")); err != nil {
					t.Fatal(err)
				}
				e.svc.storeFault = func(id SkillID) error {
					if id == "c" {
						return errors.New("injected copy failure")
					}
					return nil
				}
			},
			want: "injected copy failure",
		},
		"another source refuses the batch": {
			setup: func(t *testing.T, e *svcEnv, src Source) {
				e.install(t, e.copySource(t, "c"), "c", tClaude)
			},
			want: "already installed from",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, false)
			src := Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "pkg", pkgFiles)}
			tc.setup(t, &e, src)
			before, objects, home := ledgerFiles(t, e), objectTree(e.svc.Paths), targetDirs(e)
			res, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a", "b", "c"), Targets: on(tClaude)})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Install = %v, want an error with %q", err, tc.want)
			}
			if len(res.Warnings) != 0 {
				t.Errorf("warnings: %v", res.Warnings)
			}
			if got := objectTree(e.svc.Paths); !slices.Equal(got, objects) {
				t.Errorf("objects/ holds\n%q\nwas\n%q", got, objects)
			}
			if ledgerFiles(t, e) != before {
				t.Errorf("config.yaml or state.json changed")
			}
			if got := targetDirs(e); !mapsEqual(got, home) {
				t.Errorf("the skills directories changed: %v", diffKeys(got, home))
			}
		})
	}
}

func TestInstall_ARemovalThatFailsNamesTheObjectItLeft(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, false)
	src := Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "pkg", map[string]string{"skills/a/SKILL.md": "a one", "skills/b/SKILL.md": "b one"})}
	e.svc.storeFault = func(id SkillID) error {
		if id == "b" {
			return errors.New("injected copy failure")
		}
		return nil
	}
	e.svc.rename = func(string, string) error { return errors.New("injected rename failure") }
	res, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)})
	if err == nil || !strings.Contains(err.Error(), "injected copy failure") {
		t.Fatalf("Install = %v", err)
	}
	left := e.svc.Paths.ObjectDir("a", hashOf(t, filepath.Join(src.Ref, "skills", "a")))
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Error(), left) || !strings.Contains(res.Warnings[0].Error(), "injected rename failure") {
		t.Errorf("warnings = %v, want one that names %s", res.Warnings, left)
	}
}

func hashOf(t *testing.T, dir string) projector.Digest {
	t.Helper()
	d, err := projector.HashTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type swapAfterFetch struct {
	inner Fetcher
	swap  func()
}

func (s swapAfterFetch) Fetch(src Source, scratch string) (FetchResult, error) {
	res, err := s.inner.Fetch(src, scratch)
	s.swap()
	return res, err
}

func (s swapAfterFetch) Check(src Source) (string, error) { return s.inner.Check(src) }

func TestInstall_LocalCopyStoresOnlyWhatIsInThePackage(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, false)
			root := e.skillDir(t, "pkg", map[string]string{"skills/a/SKILL.md": "a one", "skills/b/SKILL.md": "b one"})
			outside := e.skillDir(t, "outside", map[string]string{"SKILL.md": "outside"})
			e.svc.storeFault = func(id SkillID) error {
				if id == "a" {
					if err := os.Rename(filepath.Join(root, "skills", "b"), filepath.Join(root, "b-moved")); err != nil {
						t.Fatal(err)
					}
					link(t, outside, filepath.Join(root, "skills", "b"))
				}
				return nil
			}
			objects := objectTree(e.svc.Paths)
			_, err := e.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: root}, Skills: selection(t, "a", "b"), Targets: on(tClaude)})
			if err == nil {
				for _, id := range []SkillID{"a", "b"} {
					sk := e.state(t).Skills[id]
					if body := readSkill(t, e.svc.Paths.ObjectDir(id, sk.ActiveRev)); body != string(id)+" one" {
						t.Errorf("the object of %s holds %q", id, body)
					}
				}
			} else if got := objectTree(e.svc.Paths); !slices.Equal(got, objects) {
				t.Errorf("Install = %v and objects/ holds %q", err, got)
			}
		})
	}
}

func TestUpgrade_LocalCopyStoresOnlyWhatIsInThePackage(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, false)
			root := e.skillDir(t, "pkg", map[string]string{"skills/b/SKILL.md": "b one"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: root, Subpath: "skills/b"}, "", tClaude)
			outside := e.skillDir(t, "outside", map[string]string{"SKILL.md": "outside"})
			e.svc.Fetchers[SourceLocalCopy] = swapAfterFetch{e.svc.Fetchers[SourceLocalCopy], func() {
				if err := os.Rename(filepath.Join(root, "skills", "b"), filepath.Join(root, "b-moved")); err != nil {
					t.Fatal(err)
				}
				link(t, outside, filepath.Join(root, "skills", "b"))
			}}
			if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"b"}}); err != nil {
				t.Logf("Upgrade = %v", err)
			}
			sk := e.state(t).Skills["b"]
			if body := readSkill(t, e.svc.Paths.ObjectDir("b", sk.ActiveRev)); body != "b one" {
				t.Errorf("the active object of b holds %q", body)
			}
			if len(sk.Revisions) != 1 {
				t.Errorf("b has %d revisions", len(sk.Revisions))
			}
		})
	}
}

func TestInstall_AScratchThatStaysIsAWarning(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, false)
	e.install(t, e.copySource(t, "taken"), "taken", tClaude)
	pkg := e.skillDir(t, "pkg", map[string]string{"skills/a/SKILL.md": "a one", "skills/b/SKILL.md": "b one"})
	missingRepo := filepath.Join(e.src, "no-repo")
	repo := filepath.Join(e.src, "repo")
	gitRepo(t, repo, map[string]string{"SKILL.md": "g"})
	for name, tc := range map[string]struct {
		req  InstallRequest
		fail bool
	}{
		"success":     {InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: pkg}, Skills: selection(t, "a"), Targets: on(tClaude)}, false},
		"fetch":       {InstallRequest{Source: Source{Type: SourceGit, Ref: missingRepo}, Targets: on(tClaude)}, true},
		"selection":   {InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: pkg}, Skills: selection(t, "zeta"), Targets: on(tClaude)}, true},
		"refusal":     {InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: pkg}, Skills: selection(t, "b"), Name: "taken", Targets: on(tClaude)}, true},
		"git success": {InstallRequest{Source: Source{Type: SourceGit, Ref: repo}, Name: "g", Targets: on(tClaude)}, false},
	} {
		var kept []string
		e.svc.removeAll = func(dir string) error {
			kept = append(kept, dir)
			return errors.New("injected removal failure")
		}
		res, err := e.svc.Install(tc.req)
		e.svc.removeAll = nil
		if (err != nil) != tc.fail {
			t.Errorf("%s: Install = %v", name, err)
		}
		var cleanup *StagingCleanupError
		if len(kept) != 1 || len(res.Warnings) != 1 || !errors.As(res.Warnings[0], &cleanup) || cleanup.Dir != kept[0] || !strings.Contains(res.Warnings[0].Error(), kept[0]) {
			t.Errorf("%s: warnings %v for the scratch directories %v", name, res.Warnings, kept)
		}
		for _, dir := range kept {
			if !strings.HasPrefix(filepath.Base(dir), "apm-go-global-fetch-") {
				t.Fatalf("%s: removal of %s", name, dir)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestLocalCopyPinsPackageRoot(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, op := range []string{"install", "upgrade"} {
			t.Run(op+"/"+kind, func(t *testing.T) {
				e := newSvcEnv(t, false)
				inside := e.skillDir(t, "inside", map[string]string{"skills/b/SKILL.md": "one"})
				outside := e.skillDir(t, "outside", map[string]string{"skills/b/SKILL.md": "outside"})
				root := filepath.Join(e.src, "pkg")
				link(t, inside, root)
				src := Source{Type: SourceLocalCopy, Ref: root}
				swapped := false
				swap := func() {
					if err := os.Remove(root); err != nil {
						t.Fatal(err)
					}
					link(t, outside, root)
					swapped = true
				}
				if op == "upgrade" {
					src.Subpath = "skills/b"
					e.install(t, src, "", tClaude)
					e.svc.Fetchers[SourceLocalCopy] = swapAfterFetch{e.svc.Fetchers[SourceLocalCopy], swap}
					_, _ = e.svc.Upgrade(UpgradeRequest{Skills: ids("b")})
				} else {
					_, _ = e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "b"), Targets: on(tClaude), Notes: func(string) []string { swap(); return nil }})
				}
				if !swapped {
					t.Fatal("root unchanged")
				}
				dirs, err := os.ReadDir(e.svc.Paths.SkillObjectsDir("b"))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				for _, dir := range dirs {
					body := readSkill(t, filepath.Join(e.svc.Paths.SkillObjectsDir("b"), dir.Name()))
					t.Logf("stored %q", body)
					if body != "one" {
						t.Errorf("stored %q from outside the package", body)
					}
				}
			})
		}
	}
}
