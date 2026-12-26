package main

import (
	"archive/zip"
	"fmt"
	"maps"
	"strings"
	"testing"
)

func TestPackStopsAtASourceItCannotReadWhileItCollects(t *testing.T) {
	for _, rel := range []string{".mcp.json", "hooks.json", ".apm/hooks/h.json", "hooks/h.json", "plugin.json"} {
		t.Run(rel, func(t *testing.T) {
			b := newBundlePackBox(t)
			b.write(rel, "{\"name\": \"demo\"}")
			b.succeeds("pack")
			before := b.tree()
			release := holdUnreadable(t, b.path(rel))
			res := b.run("pack")
			release()
			if name := rel[strings.LastIndex(rel, "/")+1:]; res.code != 1 || !strings.Contains(res.text(), name) {
				t.Errorf("exit %d, want 1 and %s named\n%s", res.code, name, res.text())
			}
			if after := b.tree(); !maps.Equal(after, before) {
				t.Errorf("the old output changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestPackCountsTheFilesItWrote(t *testing.T) {
	t.Parallel()
	b := newBundlePackBox(t)
	b.write("hooks.json", `{"hooks": {}}`)
	b.write(".mcp.json", `{"mcpServers": {"s": {"command": "c"}}}`)
	res := b.succeeds("pack", "--archive")
	r, err := zip.OpenReader(b.path(bundleDirRel + ".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if want := fmt.Sprintf("Packed %d file(s)", len(r.File)-1); !strings.Contains(res.text(), want) {
		t.Errorf("want %q, the files of the archive without its lock:\n%s", want, res.text())
	}
}
