package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const emptySkillsEntry = "Plugin skills entry '%s' has no SKILL.md at its root or in any immediate subdirectory; nothing under it will deploy or be selectable with --skill. Declare each skill directory, or place skills one level below the declared container."

func pluginBox(t *testing.T, manifest map[string]any, skills ...string) staleBox {
	t.Helper()
	manifest["name"], manifest["version"] = "kit", "1.0.0"
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"proj/apm.yml":                   "name: proj\nversion: 1.0.0\ntargets: [claude, codex]\n",
		"kit/.claude-plugin/plugin.json": string(data),
		"kit/agents/r.md":                "---\nname: r\ndescription: d\n---\nx\n",
	}
	for _, s := range skills {
		files["kit/"+s+"/SKILL.md"] = "---\nname: x\ndescription: d\n---\n" + s + "\n"
	}
	return newStaleBox(t, files)
}

func deployedSkillNames(b staleBox, t *testing.T, root string) []string {
	t.Helper()
	names := []string{}
	for _, f := range b.files(t) {
		if rest, ok := strings.CutPrefix(f, root+"/skills/"); ok && strings.HasSuffix(rest, "/SKILL.md") {
			names = append(names, strings.TrimSuffix(rest, "/SKILL.md"))
		}
	}
	slices.Sort(names)
	return names
}

func TestPluginSkillContainers(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		declared any
		skills   []string
		want     []string
		empty    []string
	}{
		{"a container", "./skills/", []string{"skills/one", "skills/two"}, []string{"one", "two"}, nil},
		{"a container in a list", []string{"./my/"}, []string{"my/one", "skills/undeclared"}, []string{"one"}, nil},
		{"a skill and a container", []string{"./skills/one", "./my"}, []string{"skills/one", "skills/undeclared", "my/two"}, []string{"one", "two"}, nil},
		{"a skill that holds skills", []string{"./my"}, []string{"my", "my/inner"}, []string{"my", "my/inner"}, nil},
		{"the plugin's directory", "./", []string{"one"}, []string{"one"}, nil},
		{"a skill two levels down", []string{"./my", "./top"}, []string{"my/a/deep", "top/one"}, []string{"one"}, []string{"my"}},
		{"a SKILL.md", []string{"./my/one/SKILL.md"}, []string{"my/one"}, []string{}, []string{"my/one/SKILL.md"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := pluginBox(t, map[string]any{"skills": tt.declared}, tt.skills...)
			out := b.run(t, "install", "../kit")
			for _, root := range []string{".claude", ".agents"} {
				if got := deployedSkillNames(b, t, root); !slices.Equal(got, tt.want) {
					t.Errorf("skills in %s = %q, want %q\n%s", root, got, tt.want, out)
				}
			}
			if n := strings.Count(out, "Plugin skills entry"); n != len(tt.empty) {
				t.Errorf("%d warnings about a skills entry, want %d\n%s", n, len(tt.empty), out)
			}
			for _, e := range tt.empty {
				if !strings.Contains(out, "   ! [kit] "+fmt.Sprintf(emptySkillsEntry, e)) {
					t.Errorf("no warning for %s\n%s", e, out)
				}
			}
			if out := b.run(t, "install", "--frozen"); strings.Contains(out, "Plugin skills entry") {
				t.Errorf("a frozen install warns\n%s", out)
			}
		})
	}
}

func TestPluginSkillContainers_Select(t *testing.T) {
	t.Parallel()
	b := pluginBox(t, map[string]any{"skills": []string{"./my/", "./empty"}}, "my/one", "my/two", "empty/a/deep")
	b.run(t, "install", "../kit", "--skill", "two")
	for _, root := range []string{".claude", ".agents"} {
		if got := deployedSkillNames(b, t, root); !slices.Equal(got, []string{"two"}) {
			t.Errorf("skills in %s = %q", root, got)
		}
	}
	if _, out := b.try(t, "install", "../kit", "--skill", "deep"); !strings.Contains(out, "unknown skill(s) deep") {
		t.Errorf("a skill two levels down can be selected\n%s", out)
	}
	out := b.run(t, "global", "install", "../kit", "--skill", "one", "--target", "claude")
	if !strings.Contains(out, " + Installed one (") || !strings.Contains(out, " ! "+fmt.Sprintf(emptySkillsEntry, "empty")) {
		t.Errorf("global install:\n%s", out)
	}
}

func TestPluginSkills_Counted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		manifest map[string]any
		skills   []string
		want     []string
	}{
		{"a container", map[string]any{"skills": "./my"}, []string{"my/one", "my/two", "skills/undeclared"}, []string{"one", "two"}},
		{"a list", map[string]any{"skills": []string{"./skills/one"}}, []string{"skills/one", "skills/undeclared"}, []string{"one"}},
		{"none declared", map[string]any{}, []string{"skills/one", "skills/two"}, []string{"one", "two"}},
		{"an empty list", map[string]any{"skills": []string{}}, []string{"skills/one"}, nil},
		{"a root skill", map[string]any{"skills": []string{"./", "./my"}}, []string{".", "my/one"}, []string{"kit", "one"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := pluginBox(t, tt.manifest)
			manifest := b.read(t, "../kit/.claude-plugin/plugin.json")
			files := map[string]string{
				"proj/apm.yml": "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/kit\n",
				"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n- repo_url: acme/kit\n" +
					"  resolved_commit: 3333333333333333333333333333333333333333\n  version: 1.0.0\n",
				"proj/apm_modules/acme/kit/.claude-plugin/plugin.json": manifest,
			}
			for _, s := range tt.skills {
				files["proj/apm_modules/acme/kit/"+s+"/SKILL.md"] = "---\nname: x\ndescription: d\n---\n"
			}
			b.write(t, files)
			want, count := "-", "-"
			if len(tt.want) > 0 {
				want, count = strings.Join(tt.want, ", "), fmt.Sprint(len(tt.want))
			}
			out := b.run(t, "deps", "list", "--skills")
			if !strings.Contains(out, "  - acme/kit: "+want+"\n") {
				t.Errorf("deps list --skills, want %s\n%s", want, out)
			}
			if rows := depsTableRows(out); len(rows) != 1 || rows[0][6] != count {
				t.Errorf("the Skills column of %q, want %s", rows, count)
			}
			tree := b.run(t, "deps", "tree")
			if got := strings.Contains(tree, count+" skills"); got != (len(tt.want) > 0) {
				t.Errorf("deps tree, want %s skills\n%s", count, tree)
			}
		})
	}
}
