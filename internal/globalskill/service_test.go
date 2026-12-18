package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestInstall_LocalCopyStoresAnObjectAndRecordsTheDriverSource(t *testing.T) {
	env := newSvcEnv(t, true)
	files := map[string]string{"SKILL.md": "demo\n", "ref/a.md": "a"}
	src := env.skillDir(t, "demo", files)
	res := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetAntigravity)
	if res.Skills[0].ID != "demo" || !res.Skills[0].Fetched {
		t.Fatalf("Install = %+v", res)
	}
	obj := env.svc.Paths.ObjectDir("demo", res.Skills[0].Rev)
	if got := readTree(t, obj); !reflect.DeepEqual(got, map[string]string{"SKILL.md": "demo\n", "ref/": "", "ref/a.md": "a"}) {
		t.Errorf("object holds %v", got)
	}
	st := env.state(t)
	if st.Skills["demo"].ActiveRev != res.Skills[0].Rev || !slices.ContainsFunc(st.Skills["demo"].Revisions, func(r SkillRevision) bool { return r.Rev == res.Skills[0].Rev }) {
		t.Errorf("skill state = %+v", st.Skills["demo"])
	}
	sources := map[projector.TargetKey]string{}
	for _, req := range *env.requests {
		sources[req.Target] = req.Source
	}
	for _, tk := range []projector.TargetKey{projector.TargetClaude, projector.TargetAntigravity} {
		rec := st.Projections[ProjectionKey{Target: tk, Skill: "demo"}]
		if rec.SourcePath != sources[tk] || rec.SourcePath != obj {
			t.Errorf("%s: ledger source_path %q, the driver got %q, the object is %q", tk, rec.SourcePath, sources[tk], obj)
		}
		if got := readTree(t, env.target(tk, "demo")); got["SKILL.md"] != "demo\n" {
			t.Errorf("%s holds %v", tk, got)
		}
	}
	if _, err := os.Lstat(env.target(projector.TargetCodex, "demo")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("codex was not named but got %v", err)
	}
}

func TestInstall_LocalLinkCopiesNothing(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "linked", map[string]string{"SKILL.md": "v1\n"})
	env.install(t, Source{Type: SourceLocalLink, Ref: src}, "", projector.TargetClaude)
	if entries, _ := os.ReadDir(env.svc.Paths.ObjectsDir()); len(entries) != 0 {
		t.Errorf("a local-link install stored objects: %v", entries)
	}
	rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "linked"}]
	if rec.SourcePath != src || (*env.requests)[0].Source != src {
		t.Errorf("source_path %q, driver source %q, want %q", rec.SourcePath, (*env.requests)[0].Source, src)
	}
	writeTree(t, src, map[string]string{"SKILL.md": "v2\n"})
	if rec.Mode != projector.ModeCopy {
		if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "linked"), "SKILL.md")); string(data) != "v2\n" {
			t.Errorf("the projection of a local-link skill does not follow its source: %q", data)
		}
	}
}

func TestInstall_GitRemovesDotGitAndRecordsTheCommit(t *testing.T) {
	env := newSvcEnv(t, true)
	repo := filepath.Join(env.src, "repo")
	commit := gitRepo(t, repo, map[string]string{"skills/demo/SKILL.md": "git demo\n", "README.md": "r"})
	res := env.install(t, Source{Type: SourceGit, Ref: repo, Subpath: "skills/demo"}, "", projector.TargetCodex)
	if res.Skills[0].ID != "demo" {
		t.Fatalf("name = %s", res.Skills[0].ID)
	}
	got := readTree(t, env.svc.Paths.ObjectDir("demo", res.Skills[0].Rev))
	if !reflect.DeepEqual(got, map[string]string{"SKILL.md": "git demo\n"}) {
		t.Errorf("object holds %v", got)
	}
	sk := env.state(t).Skills["demo"]
	if sk.SourceRevision != commit || sk.Revisions[0].Commit != commit {
		t.Errorf("source_revision %q, commit %q, want %q", sk.SourceRevision, sk.Revisions[0].Commit, commit)
	}
	if left := stagingLeftovers(t, env.svc.Paths); len(left) != 0 {
		t.Errorf("staging holds %v", left)
	}
}

func TestInstall_RegistryVerifiesAndExtractsTheNewestVersion(t *testing.T) {
	env := newSvcEnv(t, true)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.2.0", map[string]string{"SKILL.md": "old\n"})
	reg.publish(t, "1.10.0", map[string]string{"SKILL.md": "new\n", "docs/x.md": "x"})
	res := env.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", projector.TargetClaude)
	if got := readTree(t, env.svc.Paths.ObjectDir("demo", res.Skills[0].Rev)); got["SKILL.md"] != "new\n" || got["docs/x.md"] != "x" {
		t.Errorf("object holds %v", got)
	}
	sk := env.state(t).Skills["demo"]
	if sk.SourceRevision != "1.10.0" || !strings.HasSuffix(sk.SourceRefResolved, "/versions/1.10.0/download") {
		t.Errorf("skill state = %+v", sk)
	}
	reg.mu.Lock()
	reg.digests["1.10.0"] = "sha256:" + strings.Repeat("0", 64)
	reg.mu.Unlock()
	_, err := RegistryFetcher{}.Fetch(Source{Type: SourceRegistry, Ref: reg.ref()}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Errorf("Fetch of an archive with another digest = %v", err)
	}
}

func TestRegistryFetcher_RefusesPlainHTTPToAnotherHost(t *testing.T) {
	for _, ref := range []string{"http://registry.example/acme/demo", "https://registry.example/demo", "https://user@registry.example/acme/demo", "ftp://registry.example/acme/demo"} {
		if _, err := (RegistryFetcher{}).Check(Source{Type: SourceRegistry, Ref: ref}); err == nil {
			t.Errorf("Check(%s) = nil", ref)
		}
	}
}

func TestInstall_DefaultTargetsAreTheInstalledOnes(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	if _, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: src}}); err == nil || !strings.Contains(err.Error(), "no target") {
		t.Fatalf("Install with no target installed = %v", err)
	}
	if err := os.MkdirAll(filepath.Join(env.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: src}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Skills[0].Targets, []projector.TargetKey{projector.TargetCodex}) {
		t.Errorf("targets = %v, want codex", res.Skills[0].Targets)
	}
}

func TestInstall_RefusesAnotherSourceForTheSameName(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a/demo", map[string]string{"SKILL.md": "a"})
	b := env.skillDir(t, "b/demo", map[string]string{"SKILL.md": "b"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "", projector.TargetClaude)
	if _, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: b}, Targets: []projector.TargetKey{projector.TargetClaude}}); err == nil {
		t.Fatal("Install of another source under an installed name succeeded")
	}
}

func TestUpgradeCheck_ChangesOnlyTheRemoteFields(t *testing.T) {
	env := newSvcEnv(t, true)
	repo := filepath.Join(env.src, "demo")
	gitRepo(t, repo, map[string]string{"SKILL.md": "v1\n"})
	env.install(t, Source{Type: SourceGit, Ref: repo}, "", projector.TargetClaude)
	next := gitCommit(t, repo, map[string]string{"SKILL.md": "v2\n"})
	before := env.state(t)
	disk := homeSnapshot(filepath.Join(env.home, ".claude"))
	objects := homeSnapshot(env.svc.Paths.ObjectsDir())
	res, err := env.svc.Upgrade(UpgradeRequest{All: true, Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 1 || res.Skills[0].UpdateStatus != UpdateAvailable || res.Skills[0].Remote != next {
		t.Fatalf("Upgrade --check = %+v", res.Skills)
	}
	after := env.state(t)
	sk := after.Skills["demo"]
	if sk.RemoteRevision != next || sk.UpdateStatus != UpdateAvailable {
		t.Errorf("skill state = %+v", sk)
	}
	if sk.LastCheckedAt.Equal(before.Skills["demo"].LastCheckedAt) {
		t.Error("--check did not record when it checked")
	}
	was := before.Skills["demo"]
	sk.RemoteRevision, sk.UpdateStatus, sk.LastCheckedAt, sk.LastCheckError = was.RemoteRevision, was.UpdateStatus, was.LastCheckedAt, was.LastCheckError
	after.Skills["demo"] = sk
	if !reflect.DeepEqual(after, before) {
		t.Errorf("--check changed more than %v:\nbefore %+v\nafter  %+v", checkFields(), before, after)
	}
	if !reflect.DeepEqual(homeSnapshot(filepath.Join(env.home, ".claude")), disk) || !reflect.DeepEqual(homeSnapshot(env.svc.Paths.ObjectsDir()), objects) {
		t.Error("--check changed a projection or an object")
	}
}

func TestUpgrade_WritesANewObjectAndLeavesTheOldOneAsItWas(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "a1\n"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "b1\n"})
	ra := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "", projector.TargetClaude, projector.TargetCodex).Skills[0].Rev
	rb := env.install(t, Source{Type: SourceLocalCopy, Ref: b}, "", projector.TargetClaude).Skills[0].Rev
	oldA := homeSnapshot(env.svc.Paths.ObjectDir("a", ra))
	writeTree(t, a, map[string]string{"SKILL.md": "a2\n"})
	writeTree(t, b, map[string]string{"SKILL.md": "b2\n"})
	res, err := env.svc.Upgrade(UpgradeRequest{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 2 || res.Skills[0].To == ra || res.Skills[1].To == rb {
		t.Fatalf("Upgrade --all = %+v", res.Skills)
	}
	if got := homeSnapshot(env.svc.Paths.ObjectDir("a", ra)); !reflect.DeepEqual(got, oldA) {
		t.Errorf("Law 4 (Immutable Upgrade & Rollback): the old object changed")
	}
	st := env.state(t)
	for _, tk := range []projector.TargetKey{projector.TargetClaude, projector.TargetCodex} {
		if rec := st.Projections[ProjectionKey{Target: tk, Skill: "a"}]; rec.SourcePath != env.svc.Paths.ObjectDir("a", res.Skills[0].To) {
			t.Errorf("%s still projects %s", tk, rec.SourcePath)
		}
		if data, _ := os.ReadFile(filepath.Join(env.target(tk, "a"), "SKILL.md")); string(data) != "a2\n" {
			t.Errorf("%s holds %q", tk, data)
		}
	}
}

func TestUpgrade_FailedFetchRecordsTheErrorAndKeepsTheSkill(t *testing.T) {
	env := newSvcEnv(t, true)
	repo := filepath.Join(env.src, "demo")
	gitRepo(t, repo, map[string]string{"SKILL.md": "v1\n"})
	rev := env.install(t, Source{Type: SourceGit, Ref: repo}, "", projector.TargetClaude).Skills[0].Rev
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	res, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skills[0].Err == nil {
		t.Fatal("upgrade of a removed repository reported no error")
	}
	sk := env.state(t).Skills["demo"]
	if sk.ActiveRev != rev || sk.UpdateStatus != UpdateError || sk.LastCheckError == nil {
		t.Errorf("skill state = %+v", sk)
	}
}

func TestRollback_SwitchesEveryTargetBackWithoutFetching(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity).Skills[0].Rev
	writeTree(t, src, map[string]string{"SKILL.md": "v2\n"})
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	r2 := up.Skills[0].To
	env.svc.Fetchers = map[SourceType]Fetcher{SourceLocalCopy: forbiddenFetcher{t}, SourceGit: forbiddenFetcher{t}, SourceRegistry: forbiddenFetcher{t}}
	res, err := env.svc.Rollback("demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.From != r2 || res.To != r1 {
		t.Fatalf("Rollback = %+v, want %s -> %s", res, r2, r1)
	}
	for _, tk := range projector.TargetKeys() {
		if data, _ := os.ReadFile(filepath.Join(env.target(tk, "demo"), "SKILL.md")); string(data) != "v1\n" {
			t.Errorf("Law 4 (Immutable Upgrade & Rollback): %s holds %q after the rollback", tk, data)
		}
	}
	if _, err := env.svc.Rollback("demo", r2); err != nil {
		t.Fatalf("Rollback --rev %s: %v", r2, err)
	}
	if got := env.state(t).Skills["demo"].ActiveRev; got != r2 {
		t.Errorf("active_rev %s after --rev %s", got, r2)
	}
	missing := projector.Digest("sha256-" + strings.Repeat("ab", 32))
	if _, err := env.svc.Rollback("demo", missing); err == nil {
		t.Error("Rollback to a revision the skill never had succeeded")
	}
}

func TestRollback_SkipsARevisionNoLongerInTheStore(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	var revs []projector.Digest
	for _, body := range []string{"v2\n", "v3\n"} {
		writeTree(t, src, map[string]string{"SKILL.md": body})
		up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
		if err != nil {
			t.Fatal(err)
		}
		revs = append(revs, up.Skills[0].To)
	}
	if err := os.RemoveAll(env.svc.Paths.ObjectDir("demo", revs[0])); err != nil {
		t.Fatal(err)
	}
	env.svc.Fetchers = map[SourceType]Fetcher{SourceLocalCopy: forbiddenFetcher{t}}
	res, err := env.svc.Rollback("demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.To != r1 {
		t.Errorf("Rollback went to %s, want %s, the newest revision still stored", res.To, r1)
	}
	if _, err := env.svc.Rollback("demo", revs[0]); err == nil || !strings.Contains(err.Error(), "no longer in the object store") {
		t.Errorf("Rollback --rev of a deleted object = %v", err)
	}
}

func TestEnableDisable_TouchOnlyTheNamedTargets(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetCodex)
	claude := homeSnapshot(filepath.Join(env.home, ".claude"))
	if _, err := env.svc.Disable("demo", []projector.TargetKey{projector.TargetCodex}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(env.target(projector.TargetCodex, "demo")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("codex projection after disable: %v", err)
	}
	if !reflect.DeepEqual(homeSnapshot(filepath.Join(env.home, ".claude")), claude) {
		t.Error("Law 2 (Target Isolation): disable on codex changed claude")
	}
	if _, err := env.svc.Enable("demo", []projector.TargetKey{projector.TargetAntigravity}, false); err != nil {
		t.Fatal(err)
	}
	cfg := env.config(t)
	if !slices.Contains(cfg.Targets[projector.TargetAntigravity].Skills, "demo") || slices.Contains(cfg.Targets[projector.TargetCodex].Skills, "demo") {
		t.Errorf("targets = %+v", cfg.Targets)
	}
	if !reflect.DeepEqual(homeSnapshot(filepath.Join(env.home, ".claude")), claude) {
		t.Error("Law 2 (Target Isolation): enable on antigravity changed claude")
	}
	if _, err := env.svc.Enable("nope", []projector.TargetKey{projector.TargetClaude}, false); err == nil {
		t.Error("Enable of a skill that is not installed succeeded")
	}
}

func TestUninstall_RemovesEveryProjectionThenCollects(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity)
	res, err := env.svc.Uninstall("demo", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range projector.TargetKeys() {
		if _, err := os.Lstat(env.target(tk, "demo")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still has the skill: %v", tk, err)
		}
	}
	st, cfg := env.state(t), env.config(t)
	if _, ok := st.Skills["demo"]; ok || len(st.Projections) != 0 {
		t.Errorf("state after uninstall = %+v", st)
	}
	if _, ok := cfg.Skills["demo"]; ok {
		t.Error("config still has the skill")
	}
	if len(res.GC.Deleted) != 1 {
		t.Errorf("GC deleted %v", res.GC.Deleted)
	}
	if entries, _ := os.ReadDir(env.svc.Paths.ObjectsDir()); len(entries) != 0 {
		t.Errorf("objects left: %v", entries)
	}
}

func TestUninstall_FailedCollectionIsOnlyAWarning(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	rev := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	locked := errors.New("The process cannot access the file because it is being used by another process.")
	env.svc.rename = func(from, to string) error { return locked }
	res, err := env.svc.Uninstall("demo", false)
	if err != nil {
		t.Fatalf("Uninstall with a locked object = %v", err)
	}
	if len(res.Warnings) != 1 || !errors.Is(res.Warnings[0], locked) {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if _, ok := env.config(t).Skills["demo"]; ok {
		t.Error("the config was not written before the collection")
	}
	if len(env.state(t).Projections) != 0 {
		t.Error("the state was not written before the collection")
	}
	if _, err := os.Stat(env.svc.Paths.ObjectDir("demo", rev)); err != nil {
		t.Errorf("the object that could not be moved is gone: %v", err)
	}
}

func TestService_EveryChangeHoldsTheStateLock(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude)
	lock, err := AcquireLock(env.svc.Paths.LockFile(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	env.svc.LockTimeout = 50 * time.Millisecond
	before := homeSnapshot(env.home)
	ops := map[string]func() error{
		"install": func() error {
			_, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: src}, Targets: []projector.TargetKey{projector.TargetCodex}})
			return err
		},
		"upgrade":  func() error { _, err := env.svc.Upgrade(UpgradeRequest{All: true}); return err },
		"check":    func() error { _, err := env.svc.Upgrade(UpgradeRequest{All: true, Check: true}); return err },
		"rollback": func() error { _, err := env.svc.Rollback("demo", ""); return err },
		"enable": func() error {
			_, err := env.svc.Enable("demo", []projector.TargetKey{projector.TargetCodex}, false)
			return err
		},
		"disable": func() error {
			_, err := env.svc.Disable("demo", []projector.TargetKey{projector.TargetClaude})
			return err
		},
		"uninstall": func() error { _, err := env.svc.Uninstall("demo", false); return err },
		"gc":        func() error { _, err := env.svc.GC(DefaultKeep, false); return err },
		"doctor":    func() error { _, err := env.svc.Doctor(true); return err },
		"reconcile": func() error { _, err := env.svc.Reconcile(Scope{}, false); return err },
	}
	for name, op := range ops {
		var timeout *LockTimeoutError
		if err := op(); !errors.As(err, &timeout) {
			t.Errorf("%s while another process holds state.lock = %v, want a *LockTimeoutError", name, err)
		}
	}
	if !reflect.DeepEqual(homeSnapshot(env.home), before) {
		t.Error("an operation changed the home without the lock")
	}
}
