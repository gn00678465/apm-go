package deploy

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func deployedTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		tree[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestRun_WithModulesDirReadsPackagesThereAndNamesTheProjects(t *testing.T) {
	project := t.TempDir()
	scratch := t.TempDir()
	write := func(root, body string) {
		mkFile(t, root, "acme/pkg/docs/guide.md", "guide\n")
		mkFile(t, root, "acme/pkg/.apm/context/style.context.md", "---\ndescription: d\n---\nstyle\n")
		mkFile(t, root, "acme/pkg/.apm/agents/a.agent.md", "---\nname: a\n---\n"+body+" [guide](../../docs/guide.md) [style](style.context.md) [gone](../../docs/gone.md)\n")
		mkFile(t, root, "acme/pkg/.apm/skills/s/SKILL.md", "---\nname: s\n---\n[guide](../../../docs/guide.md) [in](ref.md)\n")
		mkFile(t, root, "acme/pkg/.apm/skills/s/ref.md", "ref\n")
	}
	write(filepath.Join(project, "apm_modules"), "old")
	write(filepath.Join(scratch, "modules"), "new")
	mkFile(t, project, "apm_modules/acme/pkg/docs/gone.md", "only in the project\n")
	mkFile(t, project, ".apm/agents/own.agent.md", "---\nname: own\n---\n[guide](../../apm_modules/acme/pkg/docs/guide.md) [mine](../../mine.context.md)\n")
	mkFile(t, filepath.Join(scratch, "modules"), "acme/pkg/docs/new.md", "only in the scratch modules\n")
	mkFile(t, project, "root.agent.md", "---\nname: root\n---\n[new](apm_modules/acme/pkg/docs/new.md) [note](.apm/notes/n.md) [dir](.apm/notes) [none](.apm/none.md)\n")
	mkFile(t, project, ".apm/notes/n.md", "note\n")
	mkFile(t, project, "mine.context.md", "---\ndescription: d\n---\nmine\n")
	before := deployedTree(t, project)

	m, resolved := depManifest("acme/pkg")
	trial := filepath.Join(scratch, "trial")
	managed := &Managed{Root: project}
	if _, err := Run([]string{"claude"}, project, m, resolved, nil, trial, managed, WithModulesDir(filepath.Join(scratch, "modules"))); err != nil {
		t.Fatal(err)
	}
	got := deployedTree(t, trial)
	want := map[string]string{
		".claude/agents/a.md":       "---\nname: a\n---\nnew [guide](../../apm_modules/acme/pkg/docs/guide.md) [style](../../apm_modules/acme/pkg/.apm/context/style.context.md) [gone](../../docs/gone.md)\n",
		".claude/agents/own.md":     "---\nname: own\n---\n[guide](../../apm_modules/acme/pkg/docs/guide.md) [mine](../../mine.context.md)\n",
		".claude/agents/root.md":    "---\nname: root\n---\n[new](../../apm_modules/acme/pkg/docs/new.md) [note](../../.apm/notes/n.md) [dir](.apm/notes) [none](.apm/none.md)\n",
		".claude/skills/s/SKILL.md": "---\nname: s\n---\n[guide](../../../apm_modules/acme/pkg/docs/guide.md) [in](ref.md)\n",
		".claude/skills/s/ref.md":   "ref\n",
	}
	if !maps.Equal(got, want) {
		t.Errorf("deployed %q\nwant %q", got, want)
	}
	if after := deployedTree(t, project); !maps.Equal(after, before) {
		t.Errorf("the project changed:\nbefore %q\nafter  %q", before, after)
	}

	if err := os.RemoveAll(filepath.Join(project, "apm_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(project, "apm_modules"), os.DirFS(filepath.Join(scratch, "modules"))); err != nil {
		t.Fatal(err)
	}
	if _, err := Run([]string{"claude"}, project, m, resolved, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	inPlace := maps.Clone(deployedTree(t, project))
	maps.DeleteFunc(inPlace, func(rel, _ string) bool { return !strings.HasPrefix(rel, ".claude/") })
	if !maps.Equal(inPlace, got) {
		t.Errorf("a deploy in place writes %q\nthe trial wrote %q", inPlace, got)
	}
}
