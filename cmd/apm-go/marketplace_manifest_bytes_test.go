package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallOfAPluginChangesOnlyItsEntry(t *testing.T) {
	const head = "# mine\nname:   p # the name\nversion: 1.0.0\n\ntargets: [ claude ]\n\n"
	const tail = "\n# the end\nscripts:\n    build:  \"go build\"   # odd\n"
	const object = "- git: https://git.example.com:8443/acme/demo\n  path: plugins/x.y\n  ref: REF\n  skills:\n    - greet\n"
	const inBraces = "{git: 'https://git.example.com:8443/acme/demo', path: plugins/x.y, ref: REF, skills: [greet]}"
	indented := func(entry, by string) string {
		return by + strings.ReplaceAll(strings.TrimSuffix(entry, "\n"), "\n", "\n"+by) + "\n"
	}
	for _, tt := range []struct{ name, src, want string }{
		{name: "a list with comments", src: "dependencies:   # what we use\n  apm: # list\n    # first\n    -   ./one   # it\n\n    # after the list\n",
			want: "dependencies:   # what we use\n  apm: # list\n    # first\n    -   ./one   # it\n" + indented(object, "    ") + "\n    # after the list\n"},
		{name: "a list at the indentation of its key", src: "dependencies:\n  apm:\n  - ./one\n  mcp: []   # none\n",
			want: "dependencies:\n  apm:\n  - ./one\n" + indented(object, "  ") + "  mcp: []   # none\n"},
		{name: "an empty section", src: "dependencies:   # nothing yet\n",
			want: "dependencies:   # nothing yet\n  apm:\n" + indented(object, "    ")},
		{name: "an empty list", src: "dependencies:\n  apm: ~   # nothing yet\n  mcp:\n",
			want: "dependencies:\n  apm:   # nothing yet\n" + indented(object, "    ") + "  mcp:\n"},
		{name: "an empty list on its own line", src: "dependencies:\n  apm:\n    []\n  mcp:\n",
			want: "dependencies:\n  apm:\n" + indented(object, "    ") + "  mcp:\n"},
		{name: "a list with a tag", src: "dependencies:\n  apm: !!seq\n    - ./one\n",
			want: "dependencies:\n  apm: !!seq\n    - ./one\n" + indented(object, "    ")},
		{name: "no section", src: "", want: ""},
		{name: "a section in braces", src: "dependencies: {apm: ~, mcp: null}   # both\n",
			want: "dependencies: {apm: [" + inBraces + "], mcp: null}   # both\n"},
	} {
		for _, ending := range []string{"\n", "\r\n"} {
			t.Run(tt.name+map[string]string{"\n": "", "\r\n": " with CRLF"}[ending], func(t *testing.T) {
				root := remotesOn(t, "https://git.example.com:8443/")
				remote := newPluginRemote(t, filepath.Join(root, "a"))
				gitCmd(t, remote.dir, "tag", "v2.0.0")
				catalog := filepath.Join(t.TempDir(), "catalog")
				offer := func(ref string) {
					writeTestFile(t, filepath.Join(catalog, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","skills":["./.apm/skills/greet"],"source":{"source":"url","url":"https://git.example.com:8443/acme/demo.git","path":"plugins/x.y","ref":"`+ref+`"}}]}`)
				}
				offer("v1.0.0")
				wantRun(t, 0, "marketplace", "add", catalog, "--name", "shop")
				writeTestFile(t, "one/apm.yml", "name: one\nversion: 1.0.0\n")
				crlf := func(text string) string { return strings.ReplaceAll(text, "\n", ending) }
				writeTestFile(t, "apm.yml", crlf(head+tt.src+tail))
				want := head + tt.want + tail
				if tt.src == "" {
					want = head + tail + "dependencies:\n  apm:\n" + indented(object, "    ")
				}
				holds := func(what, ref string) {
					t.Helper()
					if got, want := readTestFile(t, "apm.yml"), crlf(strings.ReplaceAll(want, "REF", ref)); got != want {
						t.Errorf("%s wrote\n%q\nwant\n%q", what, got, want)
					}
				}
				wantRun(t, 0, "install", "demo@shop")
				holds("install demo@shop", "v1.0.0")
				wantRun(t, 0, "install", "demo@shop")
				holds("the same command again", "v1.0.0")
				wantRun(t, 0, "install")
				holds("install", "v1.0.0")
				wantRun(t, 0, "install", "--frozen")
				holds("install --frozen", "v1.0.0")
				offer("v2.0.0")
				wantRun(t, 0, "install", "demo@shop")
				holds("install demo@shop with another ref", "v2.0.0")
				wantRun(t, 0, "update")
				holds("update", "v2.0.0")
				wantRun(t, 0, "uninstall", "demo@shop")
				if got := readTestFile(t, "apm.yml"); strings.Contains(got, "acme/demo") || !strings.HasPrefix(got, crlf(head)) || !strings.Contains(got, crlf(tail)) {
					t.Errorf("uninstall demo@shop wrote\n%q", got)
				}
			})
		}
	}
}
