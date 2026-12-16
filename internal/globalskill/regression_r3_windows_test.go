//go:build windows

package globalskill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func platformAliases(t *testing.T, root, p string) map[string]string {
	t.Helper()
	out := map[string]string{
		"case":         strings.ToUpper(p),
		"back":         p + `\`,
		"extended":     `\\?\` + p,
		"extended-nt":  `\??\` + p,
		"unc":          `\\localhost\` + p[:1] + `$` + p[2:],
		"extended-unc": `\\?\UNC\localhost\` + p[:1] + `$` + p[2:],
	}
	buf := make([]uint16, 1024)
	if u, err := windows.UTF16PtrFromString(p); err == nil {
		if n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf))); err == nil && n > 0 {
			out["short"] = windows.UTF16ToString(buf)
		}
	}
	for _, k := range []string{"js", "sj"} {
		a, b := filepath.Join(root, k), filepath.Join(root, k+"2")
		if err := makeDirLink(p, b, k == "sj"); err != nil {
			t.Logf("%s: %v", k, err)
			continue
		}
		if err := makeDirLink(b, a, k == "js"); err != nil {
			t.Logf("%s: %v", k, err)
			continue
		}
		out[k] = a
	}
	return out
}

func unreliableSpellings(p string) []string {
	return []string{`\\.\` + p, `\\?\Volume{00000000-0000-0000-0000-000000000000}` + p[2:]}
}

func TestRegression_A2R2_AnExtendedSkillsDirectoryWritesNoObject(t *testing.T) {
	e := newSvcEnv(t, false)
	a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetAntigravity, projector.TargetClaude)
	st := e.state(t)
	obj := st.Projections[ProjectionKey{Skill: "demo", Target: projector.TargetAntigravity}].SourcePath
	before := homeSnapshot(obj)
	setOverride(t, e, projector.TargetAntigravity, `\\?\`+obj+`\sub`)
	rep, err := e.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Results {
		switch r.Key.Target {
		case projector.TargetAntigravity:
			if r.Err == nil {
				t.Errorf("antigravity below an extended spelling of the object = %+v, want it refused", r)
			}
		default:
			if r.Err != nil {
				t.Errorf("%s failed with the antigravity override: %+v", r.Key, r)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(obj, "sub")); err == nil {
		t.Errorf("Law 4 (Immutable Upgrade & Rollback): the object %s holds sub/", obj)
	}
	if after := homeSnapshot(obj); len(after) != len(before) {
		t.Errorf("Law 4 (Immutable Upgrade & Rollback): the object changed: %v -> %v", before, after)
	}
	if got := readSkill(t, e.target(projector.TargetClaude, "demo")); got != "A" {
		t.Errorf("claude holds %q, want A", got)
	}
}

func TestRegression_A2R2_ALocalLinkIntoTheStoreByAnExtendedSpellingIsRefused(t *testing.T) {
	e := newSvcEnv(t, false)
	a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetAntigravity)
	obj := e.state(t).Projections[ProjectionKey{Skill: "demo", Target: projector.TargetAntigravity}].SourcePath
	if _, err := NewObjectStore(e.svc.Paths).ResolveLink(e.home, `\\?\`+obj); err == nil {
		t.Errorf("ResolveLink accepts the object %s by its extended spelling", obj)
	}
}
