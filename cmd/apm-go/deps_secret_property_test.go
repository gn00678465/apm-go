package main

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func TestDepDisplayName_NoSchemeCredentialsNeverLeaks(t *testing.T) {
	commit := strings.Repeat("a", 40)
	cases := []struct {
		name  string
		entry lockEntry
		want  string
	}{
		{
			name:  "single slash with host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET/x@127.0.0.1/foo/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "double slash with host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1/foo/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "dot segment with host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET/./x@127.0.0.1/foo/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "double backslash with host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: `bob:SECRET\\x@127.0.0.1/foo/bar`, Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "double slash with host and virtual path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1/foo/bar", Host: "127.0.0.1", VirtualPath: "./skills/x/", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar/skills/x@aaaaaaa",
		},
		{
			name:  "double slash without host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1/foo/bar", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "double slash with github host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1/foo/bar", Host: "github.com", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "double slash with colon separator and host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1:foo/bar.git", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1:foo/bar.git@aaaaaaa",
		},
		{
			name:  "local source without local path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET//x@127.0.0.1/foo/bar", Source: "local", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "dot-dot segment inside password with host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET/../x@127.0.0.1/foo/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "digits start slash end with colon separator and host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@127.0.0.1:foo/bar.git", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1:foo/bar.git@aaaaaaa",
		},
		{
			name:  "digits slash with colon separator and host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123/@127.0.0.1:foo/bar.git", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1:foo/bar.git@aaaaaaa",
		},
		{
			name:  "digits start slash end with slash separator and host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@127.0.0.1/foo/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa",
		},
		{
			name:  "digits start slash end with single-segment path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123/SECRET/@127.0.0.1/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/bar@aaaaaaa",
		},
		{
			name:  "dotted user digits start slash end with single-segment host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@127.0.0.1/bar", Host: "127.0.0.1", ResolvedCommit: commit, Depth: 1}},
			want:  "127.0.0.1/127.0.0.1/bar@aaaaaaa",
		},
		{
			name:  "dotted user digits start slash end with git host and dot git",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo.git", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo.git@aaaaaaa",
		},
		{
			name:  "dotted user digits start slash end with git host without dot git",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo@aaaaaaa",
		},
		{
			name:  "dotted user digits start slash end with empty host and dot git",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo.git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/repo.git@aaaaaaa",
		},
		{
			name:  "localhost user digits start slash end with git host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "localhost:123/SECRET/@git/repo", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo@aaaaaaa",
		},
		{
			name:  "dotted user local source without local path and git host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo", Source: "local", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/repo@aaaaaaa",
		},
		{
			name:  "bob digits double slash with mismatched git host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@127.0.0.1:foo/bar.git", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/127.0.0.1:foo/bar.git@aaaaaaa",
		},
		{
			name:  "localhost port scoped registry stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "localhost:5000/@scope/pkg", Host: "localhost", ResolvedCommit: commit, Depth: 1}},
			want:  "localhost/localhost:5000/@scope/pkg@aaaaaaa",
		},
		{
			name:  "dotted user double slash with git host and sha256 digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123//SECRET/@git/repo@sha256:abcd", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo@sha256:abcd@aaaaaaa",
		},
		{
			name:  "dotted user double slash with empty host and sha256 digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123//SECRET/@git/repo@sha256:abcd", ResolvedCommit: commit, Depth: 1}},
			want:  "git/repo@sha256:abcd@aaaaaaa",
		},
		{
			name:  "dotted user single slash with git host dot git and sha256 digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo.git@sha256:abcd", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo.git@sha256:abcd@aaaaaaa",
		},
		{
			name:  "dotted user single slash with empty host dot git and sha256 digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo.git@sha256:abcd", ResolvedCommit: commit, Depth: 1}},
			want:  "git/repo.git@sha256:abcd@aaaaaaa",
		},
		{
			name:  "dotted user single slash with git host and sha256 digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:123/SECRET/@git/repo@sha256:abcd", Host: "git", ResolvedCommit: commit, Depth: 1}},
			want:  "git/git/repo@sha256:abcd@aaaaaaa",
		},
		{
			name:  "ghcr image tag with sha256 digest stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "ghcr.io/org/img:tag@sha256:abcd", ResolvedCommit: commit, Depth: 1}},
			want:  "ghcr.io/org/img:tag@sha256:abcd@aaaaaaa",
		},
		{
			name:  "registry port image with sha256 digest stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "registry.example.com:5000/org/img@sha256:abcd", Host: "registry.example.com", ResolvedCommit: commit, Depth: 1}},
			want:  "registry.example.com/registry.example.com:5000/org/img@sha256:abcd@aaaaaaa",
		},
		{
			name:  "localhost port scoped registry with sha256 digest stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "localhost:5000/@scope/pkg@sha256:abcd", Host: "localhost", ResolvedCommit: commit, Depth: 1}},
			want:  "localhost/localhost:5000/@scope/pkg@sha256:abcd@aaaaaaa",
		},
		{
			name:  "bob digits double slash with sha256 host and hex path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@SHA256:abcd", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@aaaaaaa",
		},
		{
			name:  "bob digits double slash with empty host and SHA256 hex path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@SHA256:abcd", ResolvedCommit: commit, Depth: 1}},
			want:  "SHA256:abcd@aaaaaaa",
		},
		{
			name:  "bob secret with sha256 host and SHA256 hex path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:SECRET@SHA256:abcd", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@aaaaaaa",
		},
		{
			name:  "bob digits double slash with sha256 host and chained digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//SECRET/@SHA256:abcd@sha512:ef01", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@sha512:ef01@aaaaaaa",
		},
		{
			name:  "image tag with lowercase sha256 digest and empty host stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "img:v1@sha256:abc123", ResolvedCommit: commit, Depth: 1}},
			want:  "img:v1@sha256:abc123@aaaaaaa",
		},
		{
			name:  "image tag with uppercase SHA256 digest and empty host stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "img:v1@SHA256:ABC123", ResolvedCommit: commit, Depth: 1}},
			want:  "img:v1@SHA256:ABC123@aaaaaaa",
		},
		{
			name:  "ghcr image tag with sha256 digest and ghcr host stays unchanged",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "ghcr.io/org/img:tag@sha256:abcd", Host: "ghcr.io", ResolvedCommit: commit, Depth: 1}},
			want:  "ghcr.io/ghcr.io/org/img:tag@sha256:abcd@aaaaaaa",
		},
		{
			name:  "sha256 host with path and uppercase SHA256 digest keeps path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:1552/SECRET/@SHA256/bar@SHA256:ABCD", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256/bar@SHA256:ABCD@aaaaaaa",
		},
		{
			name:  "password ending with at before SHA256 host and chained digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: `usr.q9:/\.\SECRET".@@SHA256:abcd@sha512:deadbeef`, Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@sha512:deadbeef@aaaaaaa",
		},
		{
			name:  "password containing at fake slash before SHA256 host",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//x@fake/SECRET@SHA256:abcd", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@aaaaaaa",
		},
		{
			name:  "password containing at fake slash before SHA256 host and chained digest",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "bob:123//x@fake/SECRET@SHA256:abcd@sha512:ef01", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256:abcd@sha512:ef01@aaaaaaa",
		},
		{
			name:  "sha256 host with path containing ZQSEC and uppercase SHA256 digest keeps path",
			entry: lockEntry{LockedDep: &lockfile.LockedDep{RepoURL: "alice.smith:1552/ZQSEC/@SHA256/bar@SHA256:ABCD", Host: "sha256", ResolvedCommit: commit, Depth: 1}},
			want:  "sha256/SHA256/bar@SHA256:ABCD@aaaaaaa",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := depDisplayName(tc.entry)
			if got != tc.want {
				t.Errorf("depDisplayName(%+v) = %q, want %q", *tc.entry.LockedDep, got, tc.want)
			}
			lower := strings.ToLower(got)
			if strings.Contains(lower, "bob:") || strings.Contains(lower, "alice.smith") || strings.Contains(lower, "usr.q9") || strings.Contains(lower, "secret") {
				t.Errorf("depDisplayName leaked credentials: %q", got)
			}
		})
	}
}

func TestDeps_NoSchemeCredentialsInTreeAndList(t *testing.T) {
	commit := strings.Repeat("a", 40)
	cases := []struct {
		user       string
		pw         string
		remoteHost string
		host       string
		sep        string
	}{
		{"bob", `SECRET/x`, "127.0.0.1", "127.0.0.1", "/foo/bar"},
		{"bob", `SECRET//x`, "127.0.0.1", "127.0.0.1", "/foo/bar"},
		{"bob", `SECRET/./x`, "127.0.0.1", "127.0.0.1", "/foo/bar"},
		{"bob", `SECRET\\x`, "127.0.0.1", "127.0.0.1", "/foo/bar"},
		{"bob", `123//SECRET/`, "127.0.0.1", "127.0.0.1", ":foo/bar.git"},
		{"bob", `123//SECRET/`, "127.0.0.1", "127.0.0.1", "/foo/bar"},
		{"bob", `123/./SECRET/`, "127.0.0.1", "127.0.0.1", ":foo/bar.git"},
		{"bob", `123/SECRET/`, "127.0.0.1", "127.0.0.1", "/bar"},
		{"alice.smith", `123/SECRET/`, "git", "git", "/repo.git"},
		{"alice.smith", `123/SECRET/`, "git", "git", "/repo"},
		{"alice.smith", `123/SECRET/`, "git", "", "/repo.git"},
		{"alice.smith", `123/SECRET/`, "git", "GIT", "/repo"},
		{"alice.smith", `123/SECRET/`, "git", "git:2222", "/repo"},
		{"localhost", `123/SECRET/`, "git", "git", "/repo"},
		{"alice.smith", `123//SECRET/`, "git", "git", "/repo@sha256:abcd"},
		{"alice.smith", `123//SECRET/`, "git", "", "/repo@sha256:abcd"},
		{"alice.smith", `123/SECRET/`, "git", "git", "/repo.git@sha256:abcd"},
		{"alice.smith", `123/SECRET/`, "git", "", "/repo.git@sha256:abcd"},
		{"alice.smith", `123/SECRET/`, "git", "git", "/repo@sha256:abcd"},
		{"alice.smith", `123//SECRET/`, "git", "git", "/repo@sha256:abcd@sha512:ef01"},
		{"bob", `123//SECRET/`, "127.0.0.1", "git", ":foo/bar.git"},
		{"bob", `123//SECRET/`, "SHA256", "sha256", ":abcd"},
		{"bob", `123//SECRET/`, "SHA256", "", ":abcd"},
		{"bob", `SECRET`, "SHA256", "sha256", ":abcd"},
		{"bob", `123//SECRET/`, "SHA256", "sha256", ":abcd@sha512:ef01"},
		{"bob", `123//SECRET/`, "SHA256", "", ":abcd@sha512:ef01"},
		{"alice.smith", `1552/SECRET/`, "SHA256", "sha256", "/bar@SHA256:ABCD"},
		{"alice.smith", `1552/ZQSEC/`, "SHA256", "sha256", "/bar@SHA256:ABCD"},
		{"bob", `123//x@fake/SECRET`, "SHA256", "sha256", ":abcd"},
		{"bob", `123//x@fake/SECRET`, "SHA256", "sha256", ":abcd@sha512:ef01"},
		{"usr.q9", `/\.\SECRET".@`, "SHA256", "sha256", ":abcd@sha512:deadbeef"},
	}
	for _, tc := range cases {
		t.Run(tc.user+"_"+tc.pw+"_"+tc.host+"_"+tc.remoteHost+tc.sep, func(t *testing.T) {
			root := t.TempDir()
			proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
			repoURL := tc.user + ":" + tc.pw + "@" + tc.remoteHost + tc.sep
			hostKey := tc.remoteHost + tc.sep
			resolvedBy := repoURL
			if tc.host != "" && strings.ToLower(tc.host) != "github.com" {
				hostKey = strings.ToLower(tc.host) + "/" + hostKey
				resolvedBy = strings.ToLower(tc.host) + "/" + repoURL
			}
			lock := fmt.Sprintf(
				"lockfile_version: '1'\ndependencies:\n- repo_url: %s\n  host: %s\n  resolved_commit: %s\n  depth: 1\n  deployed_files: []\n- repo_url: %s\n  host: %s\n  virtual_path: sub\n  resolved_commit: %s\n  depth: 2\n  resolved_by: %s\n  deployed_files: []\n- repo_url: %s\n  host: %s\n  virtual_path: alias-sub\n  alias: pkg\n  is_insecure: true\n  resolved_by: %s\n  resolved_commit: %s\n  depth: 1\n  deployed_files: []\n- repo_url: %s\n  host: %s\n  virtual_path: unres-sub\n  resolved_commit: %s\n  depth: 2\n  resolved_by: missing\n  deployed_files: []\n",
				inYAML(repoURL), inYAML(tc.host), commit,
				inYAML(repoURL), inYAML(tc.host), commit, inYAML(resolvedBy),
				inYAML(repoURL), inYAML(tc.host), inYAML(resolvedBy), commit,
				inYAML(repoURL), inYAML(tc.host), commit,
			)
			depsWriteFiles(t, proj,
				"apm.lock.yaml", lock,
				"apm_modules/pkg/apm.yml", "name: pkg\nversion: 1.0.0\n",
			)
			depsWriteFiles(t, filepath.Join(home, ".apm"), "apm.lock.yaml", lock)

			for _, args := range [][]string{{"deps", "tree"}, {"deps", "tree", "-g"}, {"deps", "list"}, {"deps", "list", "--insecure"}} {
				out, err := runDeps(t, proj, home, args...)
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				lower := strings.ToLower(out)
				if strings.Contains(lower, tc.user) || strings.Contains(lower, "secret") || strings.Contains(lower, "zqsec") || strings.Contains(lower, "fake/") {
					t.Errorf("%v leaked credentials for user=%q pw=%q host=%q remote=%q sep=%q:\n%s", args, tc.user, tc.pw, tc.host, tc.remoteHost, tc.sep, out)
				}
				if args[1] == "tree" {
					wantDirect := hostKey + "@aaaaaaa"
					wantChild := hostKey + "/sub@aaaaaaa"
					wantAlias := hostKey + "/alias-sub@aaaaaaa"
					wantUnres := hostKey + "/unres-sub@aaaaaaa"
					if !strings.Contains(out, wantDirect) || !strings.Contains(out, wantChild) || !strings.Contains(out, wantAlias) || !strings.Contains(out, wantUnres) {
						t.Errorf("%v output missing expected entries for user=%q pw=%q host=%q remote=%q sep=%q:\n%s", args, tc.user, tc.pw, tc.host, tc.remoteHost, tc.sep, out)
					}
				}
			}
		})
	}
}

func TestDeps_NoSchemeCredentialsProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(155))
	const (
		secretMark = "ZQSEC"
		commitFull = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	users := []string{"usrq9", "alice.smith", "usr.q9", "localhost"}
	prefixes := []string{"", "123", "0", "9876/", "123//", "123/./", "123/a/", "/", "."}
	suffixes := []string{"", "/", "//", "/./", "/../", `\\`, ":", "@", "123"}
	tokens := []string{"//", "/./", "/../", `\\`, `\.\`, "/", `\`, ":", "@", ".", "0", "123", "x", "p", "q", " ", "'", `"`, "%2", "#", "?", "=", "http://"}
	remoteHosts := []string{"127.0.0.1", "git", "myhost", "SHA256"}
	lockHosts := []string{"127.0.0.1", "127.0.0.1:2", "git.example.com", "github.com", ""}
	seps := []string{"/foo/bar", ":foo/bar.git", "/bar", "/repo.git", "/repo"}
	digestTails := []string{"", "@sha256:abcd", "@sha512:deadbeef", "@SHA256:ABCD", "@sha256:abcd@sha512:ef01"}
	virtuals := []string{"", "sub", "./skills/x/"}
	cleanVirtual := map[string]string{"": "", "sub": "/sub", "./skills/x/": "/skills/x"}

	cleanSegs := []string{"a", "v1.0", "x9", "ab-c"}
	for i := range 150 {
		var b strings.Builder
		userMark := users[i%len(users)]
		var pw string
		if i%3 == 0 {
			b.WriteString(strconv.Itoa(1 + rng.Intn(9999)))
			b.WriteByte('/')
			if i%2 == 0 {
				b.WriteString(cleanSegs[rng.Intn(len(cleanSegs))])
				b.WriteByte('/')
			}
			b.WriteString(secretMark)
			if i%6 == 0 {
				b.WriteString(".x")
			}
			b.WriteByte('/')
			pw = b.String()
		} else {
			prefix := prefixes[i%len(prefixes)]
			b.WriteString(prefix)
			if i%3 == 1 && !strings.HasPrefix(prefix+tokens[i%5], "//") {
				b.WriteString(tokens[i%5])
			}
			b.WriteString(secretMark)
			pieces := 1 + rng.Intn(4)
			for range pieces {
				b.WriteString(tokens[rng.Intn(len(tokens))])
			}
			b.WriteString(suffixes[i%len(suffixes)])
			pw = b.String()
		}
		remoteHost := remoteHosts[rng.Intn(len(remoteHosts))]
		host := lockHosts[rng.Intn(len(lockHosts))]
		sep := seps[rng.Intn(len(seps))]
		if remoteHost == "SHA256" {
			if i%2 == 0 {
				sep = ":abcd"
			}
			if i%4 == 0 && (strings.HasSuffix(sep, ".git") || strings.HasSuffix(pw, "/")) {
				host = ""
			} else if i%5 == 0 {
				host = "SHA256"
			} else if i%7 == 0 {
				host = "sha256:2222"
			} else {
				host = "sha256"
			}
			if host != "" && i%3 == 1 {
				pw = "123//x@fake/" + secretMark
			}
		} else if remoteHost != "127.0.0.1" {
			host = remoteHost
			if i%4 == 0 && strings.HasSuffix(sep, ".git") {
				host = ""
			} else if i%5 == 0 {
				host = strings.ToUpper(remoteHost)
			} else if i%7 == 0 {
				host = remoteHost + ":2222"
			}
		}
		vpath := virtuals[rng.Intn(len(virtuals))]
		digestTail := ""
		if rng.Intn(2) == 0 {
			digestTail = digestTails[1+rng.Intn(len(digestTails)-1)]
		}
		repoURL := userMark + ":" + pw + "@" + remoteHost + sep + digestTail

		prefix := remoteHost + sep
		if host != "" && strings.ToLower(host) != "github.com" {
			prefix = strings.ToLower(host) + "/" + prefix
		}
		wantVPath := cleanVirtual[vpath]
		if digestTail != "" && vpath == "./skills/x/" && strings.Contains(prefix, ":") {
			wantVPath = "/" + vpath
		}
		wantKey := prefix + digestTail + wantVPath

		entry := lockEntry{LockedDep: &lockfile.LockedDep{
			RepoURL:        repoURL,
			Host:           host,
			VirtualPath:    vpath,
			ResolvedCommit: commitFull,
			Depth:          1,
		}}
		if got := depDisplayName(entry); got != wantKey+"@aaaaaaa" {
			t.Errorf("iter %d user=%q pw=%q remote=%q host=%q sep=%q vpath=%q: depDisplayName = %q, want %q", i, userMark, pw, remoteHost, host, sep, vpath, got, wantKey+"@aaaaaaa")
		}

		root := t.TempDir()
		proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
		lock := fmt.Sprintf(
			"lockfile_version: '1'\ndependencies:\n- repo_url: %s\n  host: %s\n  virtual_path: %s\n  resolved_commit: %s\n  depth: 1\n  deployed_files: []\n- repo_url: %s\n  host: %s\n  alias: pkg\n  resolved_commit: %s\n  depth: 1\n  deployed_files: []\n",
			inYAML(repoURL), inYAML(host), inYAML(vpath), commitFull,
			inYAML(repoURL), inYAML(host), commitFull,
		)
		depsWriteFiles(t, proj,
			"apm.lock.yaml", lock,
			"apm_modules/pkg/apm.yml", "name: pkg\nversion: 1.0.0\n",
		)

		for _, args := range [][]string{{"deps", "tree"}, {"deps", "list"}} {
			out, err := runDeps(t, proj, home, args...)
			if err != nil {
				t.Fatalf("iter %d %v: %v", i, args, err)
			}
			lower := strings.ToLower(out)
			for _, secret := range []string{userMark + ":", strings.ToLower(secretMark)} {
				if strings.Contains(lower, secret) {
					t.Fatalf("iter %d %v leaked %q for user=%q pw=%q remote=%q host=%q sep=%q vpath=%q:\n%s", i, args, secret, userMark, pw, remoteHost, host, sep, vpath, out)
				}
			}
		}
	}
}
