package main

import (
	"fmt"
	"math/rand"
	"path/filepath"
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := depDisplayName(tc.entry)
			if got != tc.want {
				t.Errorf("depDisplayName(%+v) = %q, want %q", *tc.entry.LockedDep, got, tc.want)
			}
			lower := strings.ToLower(got)
			if strings.Contains(lower, "bob:") || strings.Contains(lower, "secret") {
				t.Errorf("depDisplayName leaked credentials: %q", got)
			}
		})
	}
}

func TestDeps_NoSchemeCredentialsInTreeAndList(t *testing.T) {
	commit := strings.Repeat("a", 40)
	passwords := []string{
		`SECRET/x`,
		`SECRET//x`,
		`SECRET/./x`,
		`SECRET\\x`,
	}
	for _, pw := range passwords {
		t.Run(pw, func(t *testing.T) {
			root := t.TempDir()
			proj, home := filepath.Join(root, "proj"), filepath.Join(root, "home")
			repoURL := "bob:" + pw + "@127.0.0.1/foo/bar"
			lock := fmt.Sprintf(
				"lockfile_version: '1'\ndependencies:\n- repo_url: %s\n  host: 127.0.0.1\n  resolved_commit: %s\n  depth: 1\n  deployed_files: []\n- repo_url: %s\n  host: 127.0.0.1\n  virtual_path: sub\n  resolved_commit: %s\n  depth: 2\n  resolved_by: %s\n  deployed_files: []\n",
				inYAML(repoURL), commit, inYAML(repoURL), commit, inYAML("127.0.0.1/"+repoURL),
			)
			depsWriteFiles(t, proj, "apm.lock.yaml", lock)
			depsWriteFiles(t, filepath.Join(home, ".apm"), "apm.lock.yaml", lock)

			for _, args := range [][]string{{"deps", "tree"}, {"deps", "tree", "-g"}, {"deps", "list"}} {
				out, err := runDeps(t, proj, home, args...)
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				lower := strings.ToLower(out)
				if strings.Contains(lower, "bob") || strings.Contains(lower, "secret") {
					t.Errorf("%v leaked credentials for pw=%q:\n%s", args, pw, out)
				}
				if args[1] == "tree" {
					wantDirect := "127.0.0.1/127.0.0.1/foo/bar@aaaaaaa"
					wantChild := "127.0.0.1/127.0.0.1/foo/bar/sub@aaaaaaa"
					if !strings.Contains(out, wantDirect) || !strings.Contains(out, wantChild) {
						t.Errorf("%v output missing expected entries for pw=%q:\n%s", args, pw, out)
					}
				}
			}
		})
	}
}

func TestDeps_NoSchemeCredentialsProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(155))
	const (
		userMark   = "usrq9"
		headMark   = "ZQHEAD"
		tailMark   = "ZRTAIL"
		commitFull = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	tokens := []string{"//", "/./", "/../", `\\`, `\.\`, "/", `\`, ":", "@", ".", "x", "p", "q", " ", "'", `"`, "%2", "#", "?", "=", "http://"}
	hosts := []string{"127.0.0.1", "127.0.0.1:2", "git.example.com", "github.com", ""}
	seps := []string{"/foo/bar", ":foo/bar.git"}
	virtuals := []string{"", "sub", "./skills/x/"}
	cleanVirtual := map[string]string{"": "", "sub": "/sub", "./skills/x/": "/skills/x"}

	for i := range 80 {
		var b strings.Builder
		b.WriteString(headMark)
		pieces := 1 + rng.Intn(4)
		b.WriteString(tokens[i%5])
		for range pieces {
			b.WriteString(tokens[rng.Intn(len(tokens))])
		}
		b.WriteString(tailMark)
		pw := b.String()
		host := hosts[rng.Intn(len(hosts))]
		sep := seps[rng.Intn(len(seps))]
		vpath := virtuals[rng.Intn(len(virtuals))]
		repoURL := userMark + ":" + pw + "@127.0.0.1" + sep

		wantKey := "127.0.0.1" + sep + cleanVirtual[vpath]
		if host != "" && host != "github.com" {
			wantKey = strings.ToLower(host) + "/" + wantKey
		}

		entry := lockEntry{LockedDep: &lockfile.LockedDep{
			RepoURL:        repoURL,
			Host:           host,
			VirtualPath:    vpath,
			ResolvedCommit: commitFull,
			Depth:          1,
		}}
		if got := depDisplayName(entry); got != wantKey+"@aaaaaaa" {
			t.Errorf("iter %d pw=%q host=%q sep=%q vpath=%q: depDisplayName = %q, want %q", i, pw, host, sep, vpath, got, wantKey+"@aaaaaaa")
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
			for _, secret := range []string{userMark, strings.ToLower(headMark), strings.ToLower(tailMark)} {
				if strings.Contains(lower, secret) {
					t.Fatalf("iter %d %v leaked %q for pw=%q host=%q sep=%q vpath=%q:\n%s", i, args, secret, pw, host, sep, vpath, out)
				}
			}
		}
	}
}
