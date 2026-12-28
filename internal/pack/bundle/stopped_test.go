package bundle

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
)

func TestPrepare_StoppedPrintsNoWarning(t *testing.T) {
	const secret = `{"mcpServers":{"mine":{"command":"own","env":{"API_TOKEN":"secret-value"}}}}`
	for name, dir := range map[string]string{"a dependency": "dep", "the project": "proj"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			project := filepath.Join(base, "proj")
			mustWriteFile(t, filepath.Join(project, ".apm", "agents", "foo.md"), "content")
			mustWriteFile(t, filepath.Join(base, "dep", ".apm", "agents", "bar.md"), "content")
			mustWriteFile(t, filepath.Join(base, dir, ".mcp.json"), secret)
			opts := baseOpts(t, project, filepath.Join(project, "build"))
			opts.Deps = []DepSource{{Name: "dep", InstallPath: filepath.Join(base, "dep")}}

			var whole bytes.Buffer
			if _, err := Prepare(&whole, opts); err != nil || whole.Len() == 0 {
				t.Fatalf("without an interrupt: %v and %q, want a warning", err, whole.String())
			}
			stopped := errors.New("stopped")
			opts.Stopped = func() error { return stopped }
			var out bytes.Buffer
			if _, err := Prepare(&out, opts); !errors.Is(err, stopped) || out.Len() > 0 {
				t.Errorf("Prepare = %v and printed %q, want the stop and nothing", err, out.String())
			}
		})
	}
}
