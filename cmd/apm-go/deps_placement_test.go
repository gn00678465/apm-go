package main

import (
	"strings"
	"testing"
)

func TestDeps_ListsDevAndUncleanPaths(t *testing.T) {
	t.Parallel()
	repo := "    - git: https://github.com/acme/repo.git\n      path: "
	for name, tc := range map[string]struct{ deps, dir, lock string }{
		"dev":            {"devDependencies:\n  apm:\n    - acme/.apm\n", "acme/.apm", ""},
		"dev, plain":     {"devDependencies:\n  apm:\n    - acme/tool\n", "acme/tool", ""},
		"leading slash":  {"dependencies:\n  apm:\n" + repo + "/.apm/\n", "acme/repo/.apm", ".apm/"},
		"trailing slash": {"dependencies:\n  apm:\n" + repo + ".apm/\n", "acme/repo/.apm", ".apm/"},
		"dot":            {"dependencies:\n  apm:\n" + repo + "./.apm\n", "acme/repo/.apm", "./.apm"},
		"dot, a skill":   {"dependencies:\n  apm:\n" + repo + "./skills/x/\n", "acme/repo/skills/x", "./skills/x/"},
		"dev, dot":       {"devDependencies:\n  apm:\n" + repo + "./.apm\n", "acme/repo/.apm", "./.apm"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, map[string]string{
				"apm.yml":                            "name: proj\nversion: 1.0.0\n" + tc.deps,
				"apm_modules/" + tc.dir + "/apm.yml": "name: zz\nversion: 1.0.0\n",
			})
			check := func(when string) string {
				t.Helper()
				list, tree := depsListPackages(t, p.dir), depsTreePackages(p.dir)
				if list != tc.dir {
					t.Errorf("%s: deps list shows %q, want %q", when, list, tc.dir)
				}
				if !strings.Contains(tree, tc.dir+"@1.0.0") && !strings.Contains(tree, "zz@1.0.0") {
					t.Errorf("%s: deps tree shows %q", when, tree)
				}
				return list
			}
			check("no lock")
			repoURL, virtual := strings.Join(strings.Split(tc.dir, "/")[:2], "/"), ""
			if tc.lock != "" {
				virtual = "    virtual_path: " + tc.lock + "\n    is_virtual: true\n"
			}
			p.write(map[string]string{"apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n  - repo_url: " + repoURL + "\n" + virtual + "    resolved_commit: " + strings.Repeat("a", 40) + "\n    version: 1.0.0\n"})
			check("with a lock")
		})
	}
}

func TestPlacedKey(t *testing.T) {
	for key, want := range map[string]string{"": "", "acme/repo": "acme/repo", "acme/repo//a/./b/": "acme/repo/a/b", "acme/repo/../x": "acme/repo/../x", "https://u:p@h/acme//repo": "https://u:p@h/acme//repo", "h/ssh://u:p@h/r": "h/ssh://u:p@h/r", "127.0.0.1:2/acme/repo/": "127.0.0.1:2/acme/repo", "bob:p//w@h/r/": "bob:p//w@h/r/", "127.0.0.1/bob:SECRET//x@127.0.0.1/foo/bar": "127.0.0.1/bob:SECRET//x@127.0.0.1/foo/bar", "127.0.0.1/bob:SECRET/./x@127.0.0.1/foo/bar": "127.0.0.1/bob:SECRET/./x@127.0.0.1/foo/bar", `127.0.0.1/bob:SECRET\\x@127.0.0.1/foo/bar`: `127.0.0.1/bob:SECRET\\x@127.0.0.1/foo/bar`, "a/b/bob:p//w@h/r/": "a/b/bob:p//w@h/r/", "https://h/acme//repo": "https://h/acme//repo"} {
		if got := placedKey(key); got != want {
			t.Errorf("placedKey(%q) = %q, want %q", key, got, want)
		}
	}
}
