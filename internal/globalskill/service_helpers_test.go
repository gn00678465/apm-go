package globalskill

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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type svcEnv struct {
	svc       Service
	home, src string
	requests  *[]projector.Request
	fail      map[projector.TargetKey]error
}

type recordingProjector struct {
	inner    Projector
	requests *[]projector.Request
	fail     map[projector.TargetKey]error
}

func (r recordingProjector) Project(req projector.Request) (projector.Result, error) {
	*r.requests = append(*r.requests, req)
	if err := r.fail[req.Target]; err != nil {
		return projector.Result{}, err
	}
	return r.inner.Project(req)
}

func (r recordingProjector) Check(req projector.Request) error {
	if err := r.fail[req.Target]; err != nil {
		return err
	}
	return r.inner.Check(req)
}

func (r recordingProjector) Remove(req projector.Request) (projector.Result, error) {
	*r.requests = append(*r.requests, req)
	if err := r.fail[req.Target]; err != nil {
		return projector.Result{}, err
	}
	return r.inner.Remove(req)
}

func newSvcEnv(t *testing.T, canLink bool) svcEnv {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := svcEnv{home: filepath.Join(base, "home"), src: filepath.Join(base, "src"), requests: &[]projector.Request{}, fail: map[projector.TargetKey]error{}}
	if err := os.MkdirAll(env.home, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(env.home)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	svc.LockTimeout = 5 * time.Second
	link := canLink && canMakeSymlinks(base)
	svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return recordingProjector{projector.NewDriver(reg, func() bool { return link }), env.requests, env.fail}
	}
	env.svc = svc
	return env
}

func (e svcEnv) skillDir(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(e.src, name)
	writeTree(t, dir, files)
	return dir
}

func (e svcEnv) state(t *testing.T) State {
	t.Helper()
	st, err := NewStateStore(e.svc.Paths).Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (e svcEnv) config(t *testing.T) Config {
	t.Helper()
	cfg, err := NewConfigStore(e.svc.Paths).Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func (e svcEnv) target(t projector.TargetKey, name string) string {
	switch t {
	case projector.TargetClaude:
		return filepath.Join(e.home, ".claude", "skills", name)
	case projector.TargetCodex:
		return filepath.Join(e.home, ".codex", "skills", name)
	}
	return filepath.Join(e.home, ".gemini", "config", "skills", name)
}

func (e svcEnv) install(t *testing.T, src Source, name string, targets ...projector.TargetKey) InstallResult {
	t.Helper()
	res, err := e.svc.Install(InstallRequest{Source: src, Name: name, Targets: targets})
	if err != nil {
		t.Fatalf("Install %s: %v", name, err)
	}
	if p := res.Reconcile.Problems(); len(p) > 0 {
		t.Fatalf("Install %s: %+v", name, p)
	}
	return res
}

type forbiddenFetcher struct{ t *testing.T }

func (f forbiddenFetcher) Fetch(src Source, _ string) (FetchResult, error) {
	f.t.Errorf("Fetch(%+v) was called", src)
	return FetchResult{}, fmt.Errorf("no fetch allowed")
}

func (f forbiddenFetcher) Check(src Source) (string, error) {
	f.t.Errorf("Check(%+v) was called", src)
	return "", fmt.Errorf("no check allowed")
}

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	if err := oGit(dir, args...); err != nil {
		t.Fatal(err)
	}
}

func gitRepo(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	writeTree(t, dir, files)
	gitT(t, dir, "init", "-q", "-b", "main")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "first")
	return gitHead(t, dir)
}

func gitCommit(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	writeTree(t, dir, files)
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "next")
	return gitHead(t, dir)
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	out, err := runLocalGit(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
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
	return buf.Bytes()
}

type fakeRegistry struct {
	*httptest.Server
	mu       sync.Mutex
	versions map[string][]byte
	digests  map[string]string
	hits     []string
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	t.Helper()
	f := &fakeRegistry{versions: map[string][]byte{}, digests: map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits = append(f.hits, r.URL.Path)
		const prefix = "/v1/packages/acme/demo/versions"
		switch {
		case r.URL.Path == prefix:
			var entries []string
			for v := range f.versions {
				entries = append(entries, fmt.Sprintf(`{"version":%q,"digest":%q,"published_at":"2026-12-01T00:00:00Z"}`, v, f.digests[v]))
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"package":"acme/demo","versions":[%s]}`, strings.Join(entries, ","))
		case strings.HasPrefix(r.URL.Path, prefix+"/") && strings.HasSuffix(r.URL.Path, "/download"):
			v := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/download")
			body, ok := f.versions[v]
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
	t.Cleanup(f.Close)
	return f
}

func (f *fakeRegistry) publish(t *testing.T, version string, files map[string]string) {
	t.Helper()
	body := tarGz(t, files)
	sum := sha256.Sum256(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[version] = body
	f.digests[version] = "sha256:" + hex.EncodeToString(sum[:])
}

func (f *fakeRegistry) ref() string { return f.URL + "/acme/demo" }
