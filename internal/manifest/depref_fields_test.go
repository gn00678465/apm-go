package manifest

import (
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func parseEntry(t *testing.T, src string) (*DependencyReference, error) {
	t.Helper()
	node, err := yamlcore.SafeLoad([]byte(src))
	if err != nil {
		t.Fatalf("SafeLoad: %v", err)
	}
	return ParseDepDict(node.Content[0], 0)
}

// TestParseDepDict_RefusesWhatTheOracleRefuses holds the reasons Oracle 0.33.0
// prints for each entry (~/.cache/apm-go-verify/issue151/r3-or/<case>/i1.out,
// models/dependency/object_fields.py:26-72, reference.py:831-891), behind
// apm-go's own `dependency entry <N>: `.
func TestParseDepDict_RefusesWhatTheOracleRefuses(t *testing.T) {
	cases := []struct{ name, entry, want string }{
		{"ukpath", "path: ./dep\nfoo: 1\n", "Unsupported field(s) for path dependency: 'foo'"},
		{"ukgit", "git: https://127.0.0.1/o/pkg.git\nreff: v1.0.0\n", "Unsupported field(s) for git dependency: 'reff'"},
		{"ukver", "git: https://127.0.0.1/o/pkg.git\nversion: 1.0.0\n", "Git dependency field 'version' is unsupported; use 'ref' for a branch, tag, or commit"},
		{"uktwo", "git: https://127.0.0.1/o/pkg.git\nzz: 1\naa: 2\n", "Unsupported field(s) for git dependency: 'aa', 'zz'"},
		{"ukparent", "git: parent\npath: x\nskills: [a]\n", "Unsupported field(s) for parent git dependency: 'skills'"},
		{"ukparenttype", "git: parent\npath: x\ntype: github\n", "Unsupported field(s) for parent git dependency: 'type'"},
		{"parentnopath", "git: parent\nfoo: 1\n", "Unsupported field(s) for parent git dependency: 'foo'"},
		{"httpbad", "git: https://127.0.0.1/o/pkg.git\nallow_insecure: yes-please\n", "'allow_insecure' field must be a boolean"},
		{"httpnull", "git: https://127.0.0.1/o/pkg.git\nallow_insecure:\n", "'allow_insecure' field must be a boolean"},
		{"aliasbad", "git: https://127.0.0.1/o/skill.git\nalias: ../x\n", "Invalid alias: ../x. Aliases can only contain letters, numbers, dots, underscores, and hyphens"},
		{"aliasdot", "git: https://127.0.0.1/o/skill.git\nalias: ..\n", "Invalid dependency alias '..': '.' and '..' are reserved directory names. Set alias to a name such as 'my-skill.v2' in apm.yml and rerun apm-go install."},
		{"aliasblank", "path: ./dep\nalias: '  '\n", "'alias' field must be a non-empty string"},
		{"aliasint", "id: acme/sample\nversion: 1.0.0\nalias: 12\n", "'alias' field must be a non-empty string"},
		{"aliasparent", "git: parent\npath: x\nalias: a/b\n", "Invalid alias: a/b. Aliases can only contain letters, numbers, dots, underscores, and hyphens"},
		{"registry", "id: acme/sample\nversion: 1.0.0\nfoo: 1\n", "Object-form registry entry has unknown fields: ['foo']. Known fields: ['alias', 'id', 'path', 'registry', 'skills', 'targets', 'version']"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEntry(t, tc.entry)
			if want := "dependency entry 0: " + tc.want; err == nil || err.Error() != want {
				t.Errorf("error %v\nwant      %s", err, want)
			}
		})
	}
}

// TestParseDepDict_TakesWhatTheOracleTakes is entries both install.
func TestParseDepDict_TakesWhatTheOracleTakes(t *testing.T) {
	cases := []struct {
		name, entry, alias string
		insecure           bool
	}{
		{"path alias", "path: ./dep\nalias: ' ldep '\n", "ldep", false},
		{"git type", "git: https://127.0.0.1/o/pkg.git\ntype: github\nref: main\n", "", false},
		{"git alias", "git: https://127.0.0.1/o/pkg.git\nalias: my.pkg_v2-x\n", "my.pkg_v2-x", false},
		{"git insecure", "git: http://127.0.0.1/o/pkg.git\nallow_insecure: true\n", "", true},
		{"git insecure no", "git: http://127.0.0.1/o/pkg.git\nallow_insecure: no\n", "", false},
		{"git alias null", "git: https://127.0.0.1/o/pkg.git\nalias:\n", "", false},
		{"registry alias", "id: acme/sample\nversion: 1.0.0\nalias: regal\n", "regal", false},
		{"parent alias", "git: parent\npath: x\nref: main\nalias: px\n", "px", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := parseEntry(t, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if d.Alias != tc.alias || d.AllowInsecure != tc.insecure {
				t.Errorf("alias %q insecure %v, want %q %v", d.Alias, d.AllowInsecure, tc.alias, tc.insecure)
			}
		})
	}
}

func TestParseDepDict_NameFormTakesOnlyNameAndAlias(t *testing.T) {
	refused := []struct{ name, entry, want string }{
		{"ref", "name: github/gh-stack\nref: v0.2.0\n", "Unsupported field(s) for name dependency: 'ref'"},
		{"reff", "name: github/gh-stack\nreff: v0.2.0\n", "Unsupported field(s) for name dependency: 'reff'"},
		{"path", "name: github/gh-stack\npath: skills/gh-stack\n", "Unsupported field(s) for name dependency: 'path'"},
		{"version", "name: github/gh-stack\nversion: 1.0.0\n", "Unsupported field(s) for name dependency: 'version'"},
		{"version and ref", "name: github/gh-stack\nversion: 1.0.0\nref: v1\n", "Unsupported field(s) for name dependency: 'ref', 'version'"},
		{"targets", "name: github/gh-stack\ntargets: [claude]\n", "Unsupported field(s) for name dependency: 'targets'"},
		{"two sorted", "name: github/gh-stack\nzz: 1\nalias: ok\naa: 2\n", "Unsupported field(s) for name dependency: 'aa', 'zz'"},
		{"skills first", "name: github/gh-stack\nskills: [a]\nref: v1\n", "'skills' is only supported for git dependencies"},
		{"alias with slash", "name: github/gh-stack\nalias: other/pkg\n", "Invalid alias: other/pkg. Aliases can only contain letters, numbers, dots, underscores, and hyphens"},
		{"alias dotdot", "name: github/gh-stack\nalias: \"..\"\n", "Invalid dependency alias '..': '.' and '..' are reserved directory names. Set alias to a name such as 'my-skill.v2' in apm.yml and rerun apm-go install."},
		{"alias dot", "name: github/gh-stack\nalias: .\n", "Invalid dependency alias '.': '.' and '..' are reserved directory names. Set alias to a name such as 'my-skill.v2' in apm.yml and rerun apm-go install."},
		{"alias blank", "name: github/gh-stack\nalias: '  '\n", "'alias' field must be a non-empty string"},
		{"alias int", "name: github/gh-stack\nalias: 12\n", "'alias' field must be a non-empty string"},
		{"parent git version", "git: parent\npath: x\nversion: 1.0.0\n", "Git dependency field 'version' is unsupported; use 'ref' for a branch, tag, or commit"},
		{"path version", "path: ./dep\nversion: 1.0.0\n", "Unsupported field(s) for path dependency: 'version'"},
		{"git alias with slash", "git: github/gh-stack\nalias: other/pkg\n", "Invalid alias: other/pkg. Aliases can only contain letters, numbers, dots, underscores, and hyphens"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEntry(t, tc.entry)
			if want := "dependency entry 0: " + tc.want; err == nil || err.Error() != want {
				t.Errorf("error %v\nwant      %s", err, want)
			}
		})
	}

	taken := []struct{ name, entry, repo, ref, alias string }{
		{"name", "name: github/gh-stack\n", "github/gh-stack", "", ""},
		{"name ref", "name: github/gh-stack#v0.2.0\n", "github/gh-stack", "v0.2.0", ""},
		{"alias", "name: github/gh-stack\nalias: ghs\n", "github/gh-stack", "", "ghs"},
		{"alias stripped", "name: github/gh-stack\nalias: ' ghs '\n", "github/gh-stack", "", "ghs"},
		{"alias null", "name: github/gh-stack\nalias:\n", "github/gh-stack", "", ""},
		{"alias and ref", "alias: my.pkg_v2-x\nname: github/gh-stack#v1\n", "github/gh-stack", "v1", "my.pkg_v2-x"},
	}
	for _, tc := range taken {
		t.Run(tc.name, func(t *testing.T) {
			d, err := parseEntry(t, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if d.RepoURL != tc.repo || d.Reference != tc.ref || d.Alias != tc.alias {
				t.Errorf("repo %q ref %q alias %q, want %q %q %q", d.RepoURL, d.Reference, d.Alias, tc.repo, tc.ref, tc.alias)
			}
		})
	}
}
