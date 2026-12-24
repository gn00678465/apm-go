package globalskill

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func caseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "case-probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "CASE-PROBE"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestInvariant_UndoAndUninstallKeepObjectsThatExisted(t *testing.T) {
	t.Parallel()
	if !caseInsensitiveDir(t, t.TempDir()) {
		if runtime.GOOS == "windows" {
			t.Fatal("the temporary directory of a Windows machine is case-sensitive, so names that differ in case are not checked")
		}
		t.Skip("names that differ in case need a case-insensitive file system")
	}
	for _, upper := range []bool{false, true} {
		for _, action := range []string{"undo", "uninstall"} {
			name := action + map[bool]string{false: " beside an object named as apm-go names it", true: " beside an object whose name differs in case"}[upper]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := newSvcEnv(t, false)
				src := Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "pkg", map[string]string{"skills/a/SKILL.md": "one", "skills/b/SKILL.md": "two"})}
				kept := SkillID("a")
				if action == "uninstall" {
					kept = "b"
				}
				rev, err := NewObjectStore(e.svc.Paths).Ingest(kept, filepath.Join(src.Ref, "skills", string(kept)))
				if err != nil {
					t.Fatal(err)
				}
				object := e.svc.Paths.ObjectDir(kept, rev)
				if upper {
					if err := os.Rename(object, filepath.Join(filepath.Dir(object), strings.ToUpper(filepath.Base(object)))); err != nil {
						t.Fatal(err)
					}
				}
				before, ledger := objectTree(e.svc.Paths), ledgerFiles(t, e)
				if action == "undo" {
					e.svc.storeFault = func(id SkillID) error {
						if id == "b" {
							return errors.New("injected store failure")
						}
						return nil
					}
					if _, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)}); err == nil || !strings.Contains(err.Error(), "injected store failure") {
						t.Fatalf("Install = %v, want the injected failure", err)
					}
					if after := ledgerFiles(t, e); after != ledger {
						t.Errorf("config.yaml and state.json after undo:\n%s\nwant those of before:\n%s", after, ledger)
					}
				} else {
					if _, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)}); err != nil {
						t.Fatal(err)
					}
					if _, err := e.svc.Uninstall("a", false); err != nil {
						t.Fatal(err)
					}
				}
				after := objectTree(e.svc.Paths)
				if slices.Equal(after, before) {
					if upper && action == "undo" {
						t.Error("P08 (issue #206) looks fixed; remove the known marker")
					}
					return
				}
				if upper && action == "undo" && slices.Equal(after, []string{"./", "a/"}) {
					return
				}
				t.Errorf("objects after %s:\n%q\nwant those of before:\n%q", action, after, before)
			})
		}
	}
}
