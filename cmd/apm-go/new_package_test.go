package main

import (
	"strings"
	"testing"

	yamllib "go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

func packageTexts(texts ...string) []newPackage {
	packages := make([]newPackage, len(texts))
	for i, text := range texts {
		packages[i].text = text
	}
	return packages
}

func TestEntryOfAResolvedPluginReadsBackAsTheSamePackage(t *testing.T) {
	for _, tt := range []struct {
		source, dir, ref string
		skills           []string
		want             string
	}{
		{source: "acme/demo", dir: "tools/x", ref: "v1", want: "github.com/acme/demo/tools/x#v1\n"},
		{source: "https://github.com/acme/demo", ref: "v1", want: "github.com/acme/demo#v1\n"},
		{source: "https://github.com/acme/demo", dir: "tools/x", ref: "v1", want: "git: https://github.com/acme/demo\npath: tools/x\nref: v1\n"},
		{source: "github.com/acme/demo", dir: "tools/x.y", want: "git: https://github.com/acme/demo\npath: tools/x.y\n"},
		{source: "git@github.com:acme/demo", want: "git: git@github.com:acme/demo.git\n"},
		{source: "ssh://alice@git.example.com:2222/acme/demo", ref: "v1", want: "git: ssh://alice@git.example.com:2222/acme/demo.git\nref: v1\n"},
		{source: "https://gitlab.com/acme/team/demo", want: "git: https://gitlab.com/acme/team/demo\n"},
		{source: "git.example.com:8443/acme/demo", skills: []string{"a", "b"}, want: "git: https://git.example.com:8443/acme/demo\nskills:\n    - a\n    - b\n"},
		{source: "https://art.example.com/artifactory/github/acme/demo", want: "git: https://art.example.com/artifactory/github/acme/demo\n"},
	} {
		t.Run(tt.source+" "+tt.dir, func(t *testing.T) {
			ref, err := manifest.ParseDepString(tt.source)
			if err != nil {
				t.Fatal(err)
			}
			ref.VirtualPath, ref.VirtualType, ref.Reference = tt.dir, manifest.VirtualTypeOf(tt.dir), tt.ref
			entry := newPackageFor(ref.ToCanonical(""), ref, true).entry(tt.skills)
			text, err := yamllib.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if string(text) != tt.want {
				t.Errorf("entry:\n%s\nwant:\n%s", text, tt.want)
			}
			root, err := yamlcore.SafeLoad([]byte("name: p\nversion: 1.0.0\ndependencies:\n  apm:\n    - " + strings.ReplaceAll(string(text), "\n", "\n      ")))
			if err != nil {
				t.Fatal(err)
			}
			deps, _, err := manifest.ParseManifest(root)
			if err != nil {
				t.Fatal(err)
			}
			got := deps.ParsedDeps[0]
			if deploy.CanonicalDepKey(got) != deploy.CanonicalDepKey(ref) || hostLabel(got) != hostLabel(ref) || got.Reference != ref.Reference || got.CloneURL("github.com") != ref.CloneURL("github.com") {
				t.Errorf("the entry reads back as %s %s, want %s %s", got.CloneURL("github.com"), got.Reference, ref.CloneURL("github.com"), ref.Reference)
			}
		})
	}
}
