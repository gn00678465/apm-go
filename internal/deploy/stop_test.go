package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

	calls := 0
	got, err := run(root, WithStop(func() error {
		calls++
		if made := names(root); len(made) > 0 {
			t.Errorf("the stop is asked after %q was written", made)
		}
		return nil
	}))
	if err != nil || calls != 1 {
		t.Fatalf("Run = %v, the stop was asked %d times, want once", err, calls)
	}
	if !reflect.DeepEqual(got.PerDep, want.PerDep) {
		t.Errorf("a stop that says no changes the result:\n%v\nwant\n%v", got.PerDep, want.PerDep)
	}
}
