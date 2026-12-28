package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestRun_WithStop(t *testing.T) {
	project := func(t *testing.T) string {
		root := t.TempDir()
		writeFiles(t, root, unmanagedSource)
		writeFiles(t, root, map[string]string{"apm_modules/_local/dep/apm.yml": "name: dep\nversion: 1.0.0\n", "apm_modules/_local/dep/.apm/agents/d.agent.md": "---\nname: d\ndescription: d\n---\nd\n"})
		return root
	}
	run := func(root string, opts ...RunOption) (*DeployResult, error) {
		return Run([]string{"claude", "copilot"}, root, &manifest.Manifest{}, nil, nil, root, &Managed{Root: root}, opts...)
	}
	names := func(root string) []string {
		var out []string
		for _, dir := range []string{".claude", ".github"} {
			if _, err := os.Lstat(filepath.Join(root, dir)); err == nil {
				out = append(out, dir)
			}
		}
		return out
	}

	plain := project(t)
	want, err := run(plain)
	if err != nil {
		t.Fatal(err)
	}

	stopped, root := errors.New("stopped"), project(t)
	if _, err := run(root, WithStop(func() error { return stopped })); !errors.Is(err, stopped) {
		t.Errorf("Run = %v, want the error of the stop", err)
	}
	if made := names(root); len(made) > 0 {
		t.Errorf("a stopped Run wrote %q", made)
	}

	calls, asked := 0, false
	got, err := run(root, WithStop(func() error {
		calls++
		if made := names(root); !asked && len(made) > 0 {
			t.Errorf("the stop is first asked after %q was written", made)
		}
		asked = true
		return nil
	}))
	if err != nil || calls < 2 {
		t.Fatalf("Run = %v, the stop was asked %d times, want once before each write", err, calls)
	}
	if !reflect.DeepEqual(got.PerDep, want.PerDep) {
		t.Errorf("a stop that says no changes the result:\n%v\nwant\n%v", got.PerDep, want.PerDep)
	}
}

func TestRun_StoppedBeforeItsOnlyKindOfFile(t *testing.T) {
	for name, source := range map[string]map[string]string{
		"skill":       {".apm/skills/s/SKILL.md": "---\nname: s\ndescription: d\n---\ns\n", ".apm/skills/s/ref/a.md": "a\n"},
		"agent":       {".apm/agents/a.agent.md": "---\nname: a\ndescription: d\n---\na\n"},
		"instruction": {".apm/instructions/i.instructions.md": "---\napplyTo: '**/*.go'\n---\ni\n"},
		"prompt":      {".apm/prompts/p.prompt.md": "---\ndescription: d\n---\np\n"},
		"hook":        {".apm/hooks/h.json": `{"hooks":{"Stop":[{"type":"command","command":"echo h"}]}}`},
	} {
		for _, target := range []string{"claude", "codex", "copilot", "antigravity"} {
			t.Run(name+"/"+target, func(t *testing.T) {
				root := t.TempDir()
				writeFiles(t, root, source)
				before := treePaths(t, root)
				stopped := errors.New("stopped")
				_, err := Run([]string{target}, root, &manifest.Manifest{}, nil, nil, root, &Managed{Root: root}, WithStop(func() error { return stopped }))
				if !errors.Is(err, stopped) {
					t.Errorf("Run = %v, want the error of the stop", err)
				}
				if after := treePaths(t, root); !slices.Equal(after, before) {
					t.Errorf("a stopped Run left %q, want %q", after, before)
				}
			})
		}
	}
}

func treePaths(t *testing.T, root string) (paths []string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}
