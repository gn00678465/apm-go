package globalskill

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

var linkedFiles = map[string]string{
	"SKILL.md":            "good",
	"notes/detail.txt":    "same",
	"notes/deep/one.txt":  "one",
	"refs/one.txt":        "one",
	"refs/other.txt":      "same",
	".DS_Store":           "same",
	"__pycache__/one.pyc": "one",
	"shared/one.pyc":      "one",
}

func batchEnv(t *testing.T) (env svcEnv, all InstallRequest, object string) {
	t.Helper()
	env = newSvcEnv(t, true)
	files := map[string]string{"skills/other/SKILL.md": "other"}
	for rel, body := range linkedFiles {
		files["skills/demo/"+rel] = body
	}
	src := Source{Type: SourceLocalCopy, Ref: env.skillDir(t, "pkg", files)}
	all = InstallRequest{Source: src, Skills: selection(t, "demo", "other"), Targets: on(tClaude)}
	res, err := env.svc.Install(all)
	clean(t, "install", res.Reconcile, err)
	return env, all, env.svc.Paths.ObjectDir("demo", res.Skills[0].Rev)
}

func contentChanges() map[string]func(t *testing.T, object, outside string) {
	out := map[string]func(t *testing.T, object, outside string){
		"no other change":  func(*testing.T, string, string) {},
		"a dangling link":  func(t *testing.T, object, _ string) { symlink(t, "nowhere", filepath.Join(object, "a-link")) },
		"a link to itself": func(t *testing.T, object, _ string) { symlink(t, "a-link", filepath.Join(object, "a-link")) },
		"another file changed": func(t *testing.T, object, _ string) {
			writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
		},
		"a file missing": func(t *testing.T, object, _ string) {
			if err := os.Remove(filepath.Join(object, "refs", "one.txt")); err != nil {
				t.Fatal(err)
			}
		},
		"a file added": func(t *testing.T, object, _ string) { writeTree(t, object, map[string]string{"a-file.txt": "mine"}) },
	}
	for kind, link := range dirLinkKinds() {
		out["a "+kind+" that points outside"] = func(t *testing.T, object, outside string) { link(t, outside, filepath.Join(object, "a-link")) }
		out["a "+kind+" that points inside"] = func(t *testing.T, object, _ string) {
			link(t, filepath.Join(object, "refs"), filepath.Join(object, "a-link"))
		}
	}
	return out
}

func TestDamagedObject_UnreadableContentIsNeverReplacedWhateverElseChanged(t *testing.T) {
	for how, hide := range unreadableKinds() {
		for _, hidden := range []string{"notes/detail.txt", "notes/deep"} {
			for change, do := range contentChanges() {
				t.Run(how+"/"+hidden+"/"+change, func(t *testing.T) {
					t.Parallel()
					env, all, object := batchEnv(t)
					if !canHoldUnreadable(env.home) {
						t.Skip("this user can read everything")
					}
					outside := filepath.Join(env.src, "outside")
					writeTree(t, outside, map[string]string{"keep.txt": "keep"})
					writeTree(t, object, map[string]string{"notes/deep/one.txt": "a unique edit"})
					do(t, object, outside)
					before := homeSnapshot(object)
					release, err := hide(filepath.Join(object, filepath.FromSlash(hidden)))
					if err != nil {
						t.Fatal(err)
					}
					released := false
					t.Cleanup(func() {
						if !released {
							release()
						}
					})

					one := all
					one.Skills = selection(t, "demo")
					forced := all
					forced.Force = true
					for what, req := range map[string]InstallRequest{"install": one, "install of several skills": all, "install --force": forced} {
						_, err := env.svc.Install(req)
						wantFault(t, what, err, ObjectUnreadable)
					}
					for what, req := range map[string]UpgradeRequest{"upgrade": {Skills: []SkillID{"demo"}}, "upgrade --all": {All: true}} {
						up, err := env.svc.Upgrade(req)
						if err != nil {
							t.Fatal(err)
						}
						wantFault(t, what, up.Skills[0].Err, ObjectUnreadable)
					}
					if found, _ := objectFindings(t, env, true); len(found) != 1 || found[0].Kind != FindingUnreadableObject || found[0].Path != object {
						t.Errorf("findings = %+v, want one %s", found, FindingUnreadableObject)
					}
					released = true
					if err := release(); err != nil {
						t.Fatal(err)
					}
					if got := homeSnapshot(object); !reflect.DeepEqual(got, before) {
						t.Errorf("the stored content changed: %v -> %v", before, got)
					}
					if got := readTree(t, outside); !reflect.DeepEqual(got, map[string]string{"keep.txt": "keep"}) {
						t.Errorf("what the link points at changed: %v", got)
					}
					if left, err := os.ReadDir(env.svc.Paths.StagingDir()); err != nil || len(left) != 0 {
						t.Errorf("staging holds %v, %v", left, err)
					}
				})
			}
		}
	}
}

func TestDamagedObject_ALinkToTheSameContentIsDamage(t *testing.T) {
	type swap struct {
		at   string
		link func(t *testing.T, object, outside, at string)
	}
	instead := func(link func(t *testing.T, target, link string), target string) func(t *testing.T, object, outside, at string) {
		return func(t *testing.T, object, outside, at string) {
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			base := object
			if strings.HasPrefix(target, "outside/") {
				base = filepath.Dir(outside)
			}
			link(t, filepath.Join(base, filepath.FromSlash(target)), at)
		}
	}
	swaps := map[string]swap{
		"a file":                              {"notes/detail.txt", instead(symlink, "refs/other.txt")},
		"a file that points outside":          {"notes/detail.txt", instead(symlink, "outside/other.txt")},
		"a .DS_Store":                         {".DS_Store", instead(symlink, "refs/other.txt")},
		"a file in a __pycache__":             {"__pycache__/one.pyc", instead(symlink, "shared/one.pyc")},
		"a new file in a __pycache__":         {"notes/__pycache__/mine.pyc", instead(symlink, "shared/one.pyc")},
		"SKILL.md with a same file elsewhere": {"SKILL.md", instead(symlink, "outside/SKILL.md")},
	}
	for kind, link := range dirLinkKinds() {
		swaps["a directory as a "+kind] = swap{"notes/deep", instead(link, "outside/deep")}
		swaps["a __pycache__ as a "+kind] = swap{"__pycache__", instead(link, "shared")}
	}
	for name, s := range swaps {
		for _, repair := range []string{"install", "upgrade"} {
			t.Run(name+"/"+repair, func(t *testing.T) {
				t.Parallel()
				env, all, object := batchEnv(t)
				outside := filepath.Join(env.src, "outside")
				writeTree(t, outside, map[string]string{"other.txt": "same", "SKILL.md": "good", "deep/one.txt": "one"})
				stored, elsewhere := homeSnapshot(object), homeSnapshot(outside)
				s.link(t, object, outside, filepath.Join(object, filepath.FromSlash(s.at)))
				found, _ := objectFindings(t, env, false)
				if len(found) != 1 || found[0].Kind != FindingModifiedObject || !strings.Contains(found[0].Detail, s.at) {
					t.Fatalf("findings = %+v, want one %s that names %s", found, FindingModifiedObject, s.at)
				}
				if repair == "install" {
					res, err := env.svc.Install(all)
					clean(t, repair, res.Reconcile, err)
					if res.Skills[0].Replaced != object || res.Skills[1].Replaced != "" {
						t.Errorf("replaced = %+v", res.Skills)
					}
				} else {
					res, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
					clean(t, repair, res.Skills[0].Reconcile, err)
					if res.Skills[0].Replaced != object {
						t.Errorf("replaced = %+v", res.Skills[0])
					}
				}
				if got := homeSnapshot(object); !reflect.DeepEqual(got, stored) {
					t.Errorf("the object holds %v, want %v", got, stored)
				}
				if got := homeSnapshot(outside); !reflect.DeepEqual(got, elsewhere) {
					t.Errorf("what the link points at changed: %v -> %v", elsewhere, got)
				}
			})
		}
	}
}

func TestDamagedObject_AnUnreadableFileLeftByUseIsNoDamageUntilTheRestChanges(t *testing.T) {
	env, _, object := damagedEnv(t, true)
	if !canHoldUnreadable(env.home) {
		t.Skip("this user can read everything")
	}
	writeTree(t, object, map[string]string{"__pycache__/a.pyc": "x"})
	release, err := holdUnreadable(filepath.Join(object, "__pycache__", "a.pyc"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if found, _ := objectFindings(t, env, false); len(found) != 0 {
		t.Errorf("findings = %+v", found)
	}
	writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
	if found, _ := objectFindings(t, env, false); len(found) != 1 || found[0].Kind != FindingUnreadableObject {
		t.Errorf("findings = %+v, want one %s", found, FindingUnreadableObject)
	}
}

func TestDamagedObject_ASkillThatNowFollowsItsDirectory(t *testing.T) {
	for _, link := range []bool{true, false} {
		t.Run(map[bool]string{true: "links", false: "copies"}[link], func(t *testing.T) {
			env := newSvcEnv(t, link)
			dir := env.skillDir(t, "demo", damageFiles)
			res := env.install(t, Source{Type: SourceLocalCopy, Ref: dir}, "", tClaude, tCodex)
			object := env.svc.Paths.ObjectDir("demo", res.Skills[0].Rev)
			writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
			step := func(when string, want int) {
				t.Helper()
				if found, _ := objectFindings(t, env, false); len(found) != want {
					t.Errorf("%s: findings = %+v, want %d", when, found, want)
				}
			}
			step("before the switch", 1)
			env.edit(t, func(c *Config) {
				sk := c.Skills["demo"]
				sk.Source = Source{Type: SourceLocalLink, Ref: dir}
				c.Skills["demo"] = sk
			})
			step("before a target follows the directory", 1)
			for i, tg := range on(tClaude, tCodex) {
				en, err := env.svc.Enable("demo", on(tg), false)
				clean(t, "enable", en.Reconcile, err)
				step("once "+string(tg)+" follows the directory", 1-i)
			}
			old := object
			st := env.state(t)
			k := ProjectionKey{Target: tCodex, Skill: "demo"}
			rec := st.Projections[k]
			rec.Pending = &PendingProjection{TargetPath: filepath.Join(env.home, "moved", "demo"), SourcePath: old, Mode: projector.ModeSymlink}
			st.Projections[k] = rec
			if err := NewStateStore(env.svc.Paths).Save(st); err != nil {
				t.Fatal(err)
			}
			step("while an unfinished move still uses it", 1)
		})
	}
}
