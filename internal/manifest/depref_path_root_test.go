package manifest

import (
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestDependencyPath_LeadingSeparatorsAreDropped(t *testing.T) {
	for _, tc := range []struct{ path, inString, inObject string }{
		{"pkg", "pkg", "pkg"},
		{"/pkg", "pkg", "pkg"},
		{"///pkg/sub", "pkg/sub", "pkg/sub"},
		{"/prompts/x.prompt.md", "prompts/x.prompt.md", "prompts/x.prompt.md"},
		{"/", "", ""},
		{`\pkg`, "refused", "pkg"},
		{`\\pkg`, "refused", "pkg"},
		{`/\pkg`, "refused", "pkg"},
		{" /pkg", "refused", "pkg"},
	} {
		parse := func(form string) string {
			var d *DependencyReference
			var err error
			if form == "string" {
				d, err = ParseDepString("acme/mono/" + tc.path)
			} else {
				doc, loadErr := yamlcore.SafeLoad([]byte("git: " + form + "\npath: '" + tc.path + "'\n"))
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				d, err = ParseDepDict(doc.Content[0], 0)
			}
			switch {
			case err != nil:
				return "refused"
			case (d.VirtualType == "file") != (d.VirtualPath == "prompts/x.prompt.md"):
				return "type " + d.VirtualType
			}
			return d.VirtualPath
		}
		inParent := tc.inObject
		if inParent == "" {
			inParent = "refused"
		}
		for form, want := range map[string]string{"string": tc.inString, "acme/mono": tc.inObject, "parent": inParent} {
			if got := parse(form); got != want {
				t.Errorf("%s with path %q: %q, want %q", form, tc.path, got, want)
			}
		}
	}
}
