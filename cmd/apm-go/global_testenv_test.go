package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type globalEnv struct {
	t       *testing.T
	home    string
	repos   map[string]string
	fetches *int
	deps    globalDeps
}

func newGlobalEnv(t *testing.T) *globalEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, d := range []string{".claude", ".codex", ".gemini/antigravity"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := &globalEnv{t: t, home: home, repos: map[string]string{}, fetches: new(int)}
	e.deps = globalDeps{
		home: func() (string, error) { return home, nil },
		newService: func(h string) (globalskill.Service, error) {
			svc, err := globalskill.NewService(h)
			if err != nil {
				return svc, err
			}
			svc.Fetchers[globalskill.SourceGit] = repoFetcher{repos: e.repos, fetches: e.fetches}
			return svc, nil
		},
	}
	t.Cleanup(func() {
		if _, err := os.Lstat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
			t.Errorf("~/.agents was written: %v", err)
		}
	})
	return e
}

func (e *globalEnv) run(args ...string) (stdout, stderr string, code int) {
	e.t.Helper()
	root := buildRootCmdWith(e.deps)
	stderr = captureStderr(e.t, func() {
		stdout = captureStdout(e.t, func() {
			cmd, err := executeRoot(root, args)
			if err != nil {
				code = renderRootError(cmd, err)
			}
		})
	})
	return stdout, stderr, code
}

func (e *globalEnv) mustRun(args ...string) string {
	e.t.Helper()
	out, errOut, code := e.run(args...)
	if code != 0 {
		e.t.Fatalf("%v: exit %d\nstdout:\n%s\nstderr:\n%s", args, code, out, errOut)
	}
	return out
}

func (e *globalEnv) runCode(want int, args ...string) string {
	e.t.Helper()
	out, errOut, code := e.run(args...)
	if code != want {
		e.t.Fatalf("%v: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", args, code, want, out, errOut)
	}
	return out + errOut
}

func (e *globalEnv) paths() globalskill.Paths {
	e.t.Helper()
	p, err := globalskill.NewPaths(globalskill.DefaultRoot(e.home))
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *globalEnv) config() globalskill.Config {
	e.t.Helper()
	cfg, err := globalskill.NewConfigStore(e.paths()).Load()
	if err != nil {
		e.t.Fatal(err)
	}
	return cfg
}

func (e *globalEnv) state() globalskill.State {
	e.t.Helper()
	st, err := globalskill.NewStateStore(e.paths()).Load()
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func (e *globalEnv) skillPath(target projector.TargetKey, name string) string {
	dirs := map[projector.TargetKey]string{
		projector.TargetClaude:      ".claude/skills",
		projector.TargetCodex:       ".codex/skills",
		projector.TargetAntigravity: ".gemini/config/skills",
	}
	return filepath.Join(e.home, filepath.FromSlash(dirs[target]), name)
}

func (e *globalEnv) assertSkill(target projector.TargetKey, name, want string) {
	e.t.Helper()
	got, err := os.ReadFile(filepath.Join(e.skillPath(target, name), "SKILL.md"))
	if err != nil {
		e.t.Errorf("%s %s: %v", target, name, err)
		return
	}
	if string(got) != want {
		e.t.Errorf("%s %s SKILL.md = %q, want %q", target, name, got, want)
	}
}

func (e *globalEnv) assertNoSkill(target projector.TargetKey, name string) {
	e.t.Helper()
	if _, err := os.Lstat(e.skillPath(target, name)); !os.IsNotExist(err) {
		e.t.Errorf("%s %s is there (err %v), want nothing", target, name, err)
	}
}

func (e *globalEnv) assertNoGlobalStore() {
	e.t.Helper()
	for _, p := range []string{e.paths().ConfigFile(), e.paths().StateFile(), filepath.Join(e.home, ".agents")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			e.t.Errorf("%s was written (err %v)", p, err)
		}
	}
	for _, target := range projector.TargetKeys() {
		entries, _ := os.ReadDir(filepath.Dir(e.skillPath(target, "x")))
		if len(entries) > 0 {
			e.t.Errorf("%s skills directory holds %d entries, want none", target, len(entries))
		}
	}
}

func (e *globalEnv) assertNoJunctionOnAntigravity() {
	e.t.Helper()
	for k, p := range e.state().Projections {
		if k.Target == projector.TargetAntigravity && (p.Mode == projector.ModeJunction || p.Pending != nil && p.Pending.Mode == projector.ModeJunction) {
			e.t.Errorf("antigravity %s is a junction", k.Skill)
		}
	}
}

func skillDoc(name, body string) string {
	return "---\nname: " + name + "\ndescription: " + name + " skill\n---\n" + body + "\n"
}

func writeSkillPackage(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for rel, content := range files {
		writeTestFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
	}
	return dir
}

type repoFetcher struct {
	repos   map[string]string
	fetches *int
}

func (f repoFetcher) local(src globalskill.Source) (globalskill.Source, error) {
	dir, ok := f.repos[src.Ref]
	if !ok {
		return src, fmt.Errorf("no test repository for %s", src.Ref)
	}
	src.Ref = dir
	return src, nil
}

func (f repoFetcher) Fetch(src globalskill.Source, scratch string) (globalskill.FetchResult, error) {
	*f.fetches++
	local, err := f.local(src)
	if err != nil {
		return globalskill.FetchResult{}, err
	}
	return globalskill.GitFetcher{}.Fetch(local, scratch)
}

func (f repoFetcher) Check(src globalskill.Source) (string, error) {
	*f.fetches++
	local, err := f.local(src)
	if err != nil {
		return "", err
	}
	return globalskill.GitFetcher{}.Check(local)
}

func (e *globalEnv) gitRepo(url string, files map[string]string) string {
	e.t.Helper()
	dir := e.t.TempDir()
	gitCmd(e.t, dir, "init", "-b", "main")
	e.commit(dir, files, "first")
	e.repos[url] = dir
	return dir
}

func (e *globalEnv) commit(dir string, files map[string]string, msg string) string {
	e.t.Helper()
	writeSkillPackage(e.t, dir, files)
	gitCmd(e.t, dir, "add", "-A")
	gitCmd(e.t, dir, "commit", "-m", msg)
	return gitCmd(e.t, dir, "rev-parse", "HEAD")
}

type testRegistry struct {
	*httptest.Server
	mu        sync.Mutex
	versions  map[string][]byte
	downloads int
}

func newTestRegistry(t *testing.T) *testRegistry {
	t.Helper()
	r := &testRegistry{versions: map[string][]byte{}}
	const prefix = "/v1/packages/acme/demo/versions"
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		switch {
		case req.URL.Path == prefix:
			var entries []string
			versions := make([]string, 0, len(r.versions))
			for v := range r.versions {
				versions = append(versions, v)
			}
			slices.Sort(versions)
			for _, v := range versions {
				sum := sha256.Sum256(r.versions[v])
				entries = append(entries, fmt.Sprintf(`{"version":%q,"digest":"sha256:%s","published_at":"2026-12-01T00:00:00Z"}`, v, hex.EncodeToString(sum[:])))
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"package":"acme/demo","versions":[%s]}`, strings.Join(entries, ","))
		case strings.HasPrefix(req.URL.Path, prefix+"/") && strings.HasSuffix(req.URL.Path, "/download"):
			r.downloads++
			body, ok := r.versions[strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, prefix+"/"), "/download")]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/gzip")
			w.Write(body)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *testRegistry) publish(t *testing.T, version string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, name := range names {
		body := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.versions[version] = buf.Bytes()
}

func (r *testRegistry) ref() string { return r.URL + "/acme/demo" }

func (e *globalEnv) assertNoAgentsDir(step string) {
	e.t.Helper()
	if _, err := os.Lstat(filepath.Join(e.home, ".agents")); !os.IsNotExist(err) {
		e.t.Errorf("%s: ~/.agents was written (err %v)", step, err)
	}
}

func (e *globalEnv) assertStep(step, skill string, rev projector.Digest, content map[projector.TargetKey]string) {
	e.t.Helper()
	id := globalskill.SkillID(skill)
	cfg, st := e.config(), e.state()
	if _, ok := cfg.Skills[id]; ok != (len(content) > 0) {
		e.t.Errorf("%s: config.yaml skills has %s = %v, want %v", step, skill, ok, len(content) > 0)
	}
	if _, ok := st.Skills[id]; ok != (len(content) > 0) {
		e.t.Errorf("%s: state.json skills has %s = %v, want %v", step, skill, ok, len(content) > 0)
	}
	if rev != "" && st.Skills[id].ActiveRev != rev {
		e.t.Errorf("%s: state.json active_rev of %s = %s, want %s", step, skill, st.Skills[id].ActiveRev, rev)
	}
	for _, target := range allGlobalTargets() {
		body, wanted := content[target]
		got, err := os.ReadFile(filepath.Join(e.skillPath(target, skill), "SKILL.md"))
		switch {
		case wanted && (err != nil || string(got) != body):
			e.t.Errorf("%s: %s %s SKILL.md = %q (err %v), want %q", step, target, skill, got, err, body)
		case !wanted:
			if _, err := os.Lstat(e.skillPath(target, skill)); !os.IsNotExist(err) {
				e.t.Errorf("%s: %s %s is there (err %v), want nothing", step, target, skill, err)
			}
		}
		if listed := slices.Contains(cfg.Targets[target].Skills, id); listed != wanted {
			e.t.Errorf("%s: config.yaml targets.%s.skills has %s = %v, want %v", step, target, skill, listed, wanted)
		}
		p, recorded := st.Projections[globalskill.ProjectionKey{Target: target, Skill: id}]
		if recorded != wanted || wanted && (p.Status != globalskill.ProjectionOK || p.Pending != nil) {
			e.t.Errorf("%s: state.json projection %s:%s = %+v (recorded %v), want recorded %v and ok", step, target, skill, p, recorded, wanted)
		}
	}
	e.assertNoAgentsDir(step)
}

func (e *globalEnv) ledgerBytes() (config, state string) {
	e.t.Helper()
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			e.t.Fatal(err)
		}
		return string(b)
	}
	return read(e.paths().ConfigFile()), read(e.paths().StateFile())
}

func (e *globalEnv) assertLedgerUnchanged(step, config, state string) {
	e.t.Helper()
	if gotConfig, gotState := e.ledgerBytes(); gotConfig != config || gotState != state {
		e.t.Errorf("%s changed the ledger\nconfig.yaml:\n%s\nstate.json:\n%s", step, gotConfig, gotState)
	}
	e.assertNoAgentsDir(step)
}

func (e *globalEnv) assertEmptyLedger(step string) {
	e.t.Helper()
	cfg, st := e.config(), e.state()
	if len(cfg.Skills) > 0 || len(st.Skills) > 0 || len(st.Projections) > 0 {
		e.t.Errorf("%s: ledger holds config skills %v, state skills %v, projections %v, want none", step, cfg.Skills, st.Skills, st.Projections)
	}
	for _, target := range allGlobalTargets() {
		if len(cfg.Targets[target].Skills) > 0 {
			e.t.Errorf("%s: config.yaml targets.%s.skills = %v, want none", step, target, cfg.Targets[target].Skills)
		}
		entries, _ := os.ReadDir(filepath.Dir(e.skillPath(target, "x")))
		if len(entries) > 0 {
			e.t.Errorf("%s: %s skills directory holds %d entries, want none", step, target, len(entries))
		}
	}
	e.assertNoAgentsDir(step)
}

func onTargets(body string, targets ...projector.TargetKey) map[projector.TargetKey]string {
	if len(targets) == 0 {
		targets = allGlobalTargets()
	}
	out := map[projector.TargetKey]string{}
	for _, t := range targets {
		out[t] = body
	}
	return out
}
