package gitops

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/manifest"
)

func latestProject(t *testing.T) (loader *RealPackageLoader, ref *manifest.DependencyReference, remote, first string) {
	t.Helper()
	t.Chdir(t.TempDir())
	remote = filepath.Join("remotes", "r")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	first = initRepoWithTag(t, remote, "one", "v1")
	gitCmd(t, remote, "branch", "-M", "main")
	gitCmd(t, remote, "branch", "dev")
	return &RealPackageLoader{ModulesDir: "apm_modules"}, &manifest.DependencyReference{RepoURL: "./remotes/r", Alias: "r"}, remote, first
}

func commitTo(t *testing.T, repo, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, repo, "commit", "-am", content)
	return gitCmd(t, repo, "rev-parse", "HEAD")
}

func loadHead(t *testing.T, loader *RealPackageLoader, ref *manifest.DependencyReference, resolvedRef string) string {
	t.Helper()
	if _, err := loader.LoadPackage(ref, resolvedRef); err != nil {
		t.Fatal(err)
	}
	head, err := ResolveCommit(filepath.Join("apm_modules", "r"))
	if err != nil {
		t.Fatal(err)
	}
	return head
}

func TestLatestPin_FollowsTheRemote(t *testing.T) {
	for _, tt := range []struct {
		name, ref string
		move      func(t *testing.T, remote string) string
	}{
		{"branch", "main", func(t *testing.T, r string) string { return commitTo(t, r, "two") }},
		{"other branch", "dev", func(t *testing.T, r string) string { gitCmd(t, r, "checkout", "dev"); return commitTo(t, r, "two") }},
		{"no ref", "", func(t *testing.T, r string) string { return commitTo(t, r, "two") }},
		{"moved tag", "v1", func(t *testing.T, r string) string {
			c := commitTo(t, r, "two")
			gitCmd(t, r, "tag", "-f", "v1")
			return c
		}},
		{"moved annotated tag", "v1", func(t *testing.T, r string) string {
			c := commitTo(t, r, "two")
			gitCmd(t, r, "tag", "-f", "-a", "-m", "m", "v1")
			return c
		}},
		{"branch named like a tag", "v1", func(t *testing.T, r string) string {
			gitCmd(t, r, "checkout", "-b", "v1")
			return commitTo(t, r, "two")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			loader, ref, remote, first := latestProject(t)
			if got := loadHead(t, loader, ref, tt.ref); got != first {
				t.Fatalf("first checkout at %s, want %s", got, first)
			}
			second := tt.move(t, remote)
			loader.PinCheckout("r", Pin{Commit: first})
			if got := loadHead(t, loader, ref, tt.ref); got != first {
				t.Errorf("without Latest the checkout moved to %s", got)
			}
			loader.PinCheckout("r", Pin{Commit: first, Latest: true})
			if got := loadHead(t, loader, ref, tt.ref); got != second {
				t.Errorf("checkout at %s, want the remote's %s", got, second)
			}
		})
	}
}

func TestLatestPin_AsksTheRemoteOnce(t *testing.T) {
	loader, ref, remote, first := latestProject(t)
	loadHead(t, loader, ref, "main")
	marker := filepath.Join("apm_modules", "r", ".git", "kept")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	loader.PinCheckout("r", Pin{Commit: first, Latest: true})
	loadHead(t, loader, ref, "main")
	if err := os.Rename(remote, remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	loadHead(t, loader, ref, "main")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("an up-to-date checkout was cloned again: %v", err)
	}
}

func TestLatestPin_CommitIsNotAskedFor(t *testing.T) {
	loader, ref, remote, first := latestProject(t)
	for _, commit := range []string{first, first[:8]} {
		loadHead(t, loader, ref, commit)
		loader.PinCheckout("r", Pin{Commit: first, Latest: true})
		if err := os.Rename(remote, remote+"-gone"); err != nil {
			t.Fatal(err)
		}
		if got := loadHead(t, loader, ref, commit); got != first {
			t.Errorf("checkout at %s, want %s", got, first)
		}
		if err := os.Rename(remote+"-gone", remote); err != nil {
			t.Fatal(err)
		}
		loader.PinCheckout("r", Pin{Refetch: true})
	}
}

func TestLatestPin_FailureKeepsTheCheckout(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		fail       func(t *testing.T, remote string)
	}{
		{"branch gone", `cannot check ./remotes/r for a newer commit: the remote has no branch or tag "dev"`, func(t *testing.T, r string) { gitCmd(t, r, "branch", "-D", "dev") }},
		{"remote gone", "cannot check ./remotes/r for a newer commit: './remotes/r' does not appear to be a git repository", func(t *testing.T, r string) {
			if err := os.Rename(r, r+"-gone"); err != nil {
				t.Fatal(err)
			}
		}},
		{"timeout", "cannot check ./remotes/r for a newer commit: git ls-remote timed out after 1ns", func(t *testing.T, _ string) {
			previous := latestCommitTimeout
			latestCommitTimeout = time.Nanosecond
			t.Cleanup(func() { latestCommitTimeout = previous })
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			loader, ref, remote, first := latestProject(t)
			loadHead(t, loader, ref, "dev")
			tt.fail(t, remote)
			loader.PinCheckout("r", Pin{Commit: first, Latest: true})
			if _, err := loader.LoadPackage(ref, "dev"); err == nil || err.Error() != tt.want {
				t.Errorf("error = %v\nwant    %s", err, tt.want)
			}
			if head, err := ResolveCommit(filepath.Join("apm_modules", "r")); err != nil || head != first {
				t.Errorf("checkout at %s (%v), want it kept at %s", head, err, first)
			}
		})
	}
}

func TestPin_AnotherCheckoutIsJudgedAndTaken(t *testing.T) {
	loader, ref, remote, first := latestProject(t)
	loadHead(t, loader, ref, "main")
	installed, copied := filepath.Join("apm_modules", "r"), filepath.Join("scratch", "r")
	load := func(pin Pin) (head string, taken int, err error) {
		if err := os.RemoveAll("scratch"); err != nil {
			t.Fatal(err)
		}
		scratch := &RealPackageLoader{ModulesDir: "scratch"}
		pin.Commit, pin.Latest, pin.Checkout = first, true, installed
		take := pin.Take
		pin.Take = func() error {
			taken++
			if take != nil {
				return take()
			}
			return os.CopyFS(copied, os.DirFS(installed))
		}
		scratch.PinCheckout("r", pin)
		if _, err = scratch.LoadPackage(ref, "main"); err != nil {
			return "", taken, err
		}
		head, err = ResolveCommit(copied)
		return head, taken, err
	}
	if head, taken, err := load(Pin{}); head != first || taken != 1 || err != nil {
		t.Errorf("a checkout at the remote's commit: at %s, taken %d times, %v; want %s taken once", head, taken, err, first)
	}
	refused := errors.New("no room")
	if _, _, err := load(Pin{Take: func() error { return refused }}); !errors.Is(err, refused) {
		t.Errorf("error = %v, want that of the copy", err)
	}
	second := commitTo(t, remote, "two")
	if head, taken, err := load(Pin{}); head != second || taken != 0 || err != nil {
		t.Errorf("a checkout behind the remote: at %s, taken %d times, %v; want a clone at %s", head, taken, err, second)
	}
	if head, err := ResolveCommit(installed); head != first || err != nil {
		t.Errorf("the checkout that was judged is at %s (%v), want it left at %s", head, err, first)
	}
}

func TestReusable_HeadNamesTheCommitATagHasNow(t *testing.T) {
	dir := t.TempDir()
	head := initRepoWithTag(t, dir, "one", "v1")
	ref := &manifest.DependencyReference{RepoURL: "o/r"}
	if !Reusable(dir, ref, "v1", Pin{Head: head}) {
		t.Error("a checkout at the tag's commit is not reused")
	}
	if Reusable(dir, ref, "v1", Pin{Head: strings.Repeat("0", 40)}) {
		t.Error("a checkout of a tag that moved is reused")
	}
}

func TestLatestPin_AsksOverHTTPOnlyWhenApproved(t *testing.T) {
	for _, tc := range []struct {
		url, want string
		approved  bool
	}{
		{"http://127.0.0.1/o/p.git", "https:ssh:git", false},
		{"http://127.0.0.1/o/p.git", "https:ssh:git:http", true},
		{"https://127.0.0.1/o/p.git", "https:ssh:git", true},
	} {
		ref, err := manifest.ParseDepString(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		ref.HTTPApproved = tc.approved
		lines := recordGit(t)
		if _, err := (&RealPackageLoader{}).atLatest(t.TempDir(), ref, "main"); err == nil {
			t.Fatal("the recording git fails every command")
		}
		if got := lines(); len(got) != 2 || !strings.HasPrefix(got[1], tc.want+" ls-remote ") {
			t.Errorf("%s, approved %v: git calls %q, want GIT_ALLOW_PROTOCOL=%s", tc.url, tc.approved, got, tc.want)
		}
	}
}

func TestLatestCommit_HTTPOnlyWhenApproved(t *testing.T) {
	for url, want := range map[string]string{"http://127.0.0.1/o/p.git": "https:ssh:git:http", "https://127.0.0.1/o/p.git": "https:ssh:git"} {
		lines := recordGit(t)
		if _, err := latestCommit(url, "main", true); err == nil {
			t.Fatal("the recording git fails every command")
		}
		wanted := want + " ls-remote -- " + url + " refs/heads/main refs/tags/main^{} refs/tags/main"
		if got := lines(); len(got) != 2 || got[0] != "probe" || got[1] != wanted {
			t.Errorf("git calls %q, want the rewrite check and then %q", got, wanted)
		}
	}
	lines := recordGit(t)
	if _, err := latestCommit("http://127.0.0.1/o/p.git", "", false); err == nil {
		t.Fatal("the recording git fails every command")
	}
	if got := lines(); len(got) != 2 || !strings.HasPrefix(got[1], "https:ssh:git ls-remote ") || !strings.HasSuffix(got[1], " HEAD") {
		t.Errorf("git calls %q, want no http without approval", got)
	}
}

func TestLatestCommit_ErrorHasNoPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/info/refs") {
			http.NotFound(w, r)
		}
	}))
	host := strings.TrimPrefix(server.URL, "http://")
	url, shown := "http://bob:s3cret@"+host+"/r.git", "cannot check http://"+host+"/r.git for a newer commit: "
	check := func(ref, want string) {
		t.Helper()
		_, err := latestCommit(url, ref, true)
		if err == nil || !strings.HasPrefix(err.Error(), shown+want) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("ref %q: %v, want %q", ref, err, shown+want)
		}
	}
	check("", "the remote has no HEAD")
	check("dev", `the remote has no branch or tag "dev"`)
	server.Close()
	check("dev", "")
}
