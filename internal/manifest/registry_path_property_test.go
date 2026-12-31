package manifest

import (
	"math/rand"
	"path"
	"strings"
	"testing"
)

func TestParseDepDict_RegistryPathNamesADirectoryBelowThePackageProperty(t *testing.T) {
	const law = "the 'path:' of a registry entry names a directory strictly below the root of the package, whatever its name ends with, or is refused"
	r := rand.New(rand.NewSource(1004))
	parts := []string{"..", ".", "", "a", "b.c", "x.prompt.md", "x.agent.md", "x.instructions.md", "...", ".. ", "~", "~x", "C:", "%2e%2e", ".git", "é", "a b", "x."}
	plain := map[string]bool{"a": true, "b.c": true, "x.prompt.md": true, "x.agent.md": true, "x.instructions.md": true, "é": true, "a b": true}
	taken, refused, files := 0, 0, 0
	for range 40000 {
		var segments []string
		written := []string{"", "", "/", `\`, "//", " /", " "}[r.Intn(7)]
		for n := 1 + r.Intn(3); n > 0; n-- {
			part := parts[r.Intn(len(parts))]
			segments = append(segments, part)
			written += part
			if n > 1 {
				written += []string{"/", `\`}[r.Intn(2)]
			}
		}
		written += []string{"", "", "/", " "}[r.Intn(4)]
		var want []string
		allowed := true
		for i, s := range segments {
			if s == "" {
				continue
			}
			if i == len(segments)-1 && s == ".. " {
				s = ".."
			}
			allowed = allowed && (plain[s] || (s == "~" || s == "~x") && len(want) > 0)
			want = append(want, s)
		}
		allowed = allowed && len(want) > 0
		d, err := parsedEntry(t, "id: acme/lib\nversion: 1.0.0\npath: '"+written+"'\n")
		if !allowed {
			refused++
			if err == nil {
				t.Fatalf("%s: %q was taken as %q", law, written, d.VirtualPath)
			}
			continue
		}
		taken++
		if err != nil {
			t.Fatalf("%s: %q was refused: %v", law, written, err)
		}
		p := strings.Join(want, "/")
		if strings.HasSuffix(p, ".md") {
			files++
		}
		if d.VirtualPath != p || path.Clean(p) != p || d.VirtualType != "subdirectory" || d.ModuleDir() != "acme/lib/"+p || d.IdentityKey() != "acme/lib/"+p {
			t.Fatalf("%s: %q is %+v in %q, want %q", law, written, *d, d.ModuleDir(), p)
		}
	}
	if taken < 2000 || refused < 2000 || files < 500 {
		t.Fatalf("the generated paths are one-sided: %d taken, %d refused, %d with the ending of a file", taken, refused, files)
	}
}
