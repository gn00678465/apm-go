package marketplace

import (
	"slices"
	"strings"
	"testing"
)

func TestPluginSkillsReadsTheListOfAnEntry(t *testing.T) {
	for _, c := range []struct{ skills, want, refused string }{
		{skills: ``},
		{skills: `,"skills":null`},
		{skills: `,"skills":[]`},
		{skills: `,"skills":"./skills/xlsx"`, want: "./skills/xlsx"},
		{skills: `,"skills":["./skills/xlsx","skills/docx/"]`, want: "./skills/xlsx ./skills/docx"},
		{skills: `,"skills":["./"]`, want: "./"},
		{skills: `,"skills":""`, refused: "an empty path"},
		{skills: `,"skills":["./a"," "]`, refused: "an empty path"},
		{skills: `,"skills":[1]`, refused: "has to be a path or a list of paths, got [1]"},
		{skills: `,"skills":{"a":1}`, refused: "has to be a path or a list of paths"},
		{skills: `,"skills":["../a"]`, refused: "'skills': "},
		{skills: `,"skills":["./a/%2e%2e/b"]`, refused: "'skills': "},
	} {
		plugins, problems := parseManifestPlugins([]byte(`[{"name":"p","source":"./"` + c.skills + `}]`))
		if len(plugins) != 1 {
			t.Fatalf("%s: %v", c.skills, problems)
		}
		got, err := pluginSkills(&plugins[0])
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) || !strings.Contains(err.Error(), `plugin "p"`) {
				t.Errorf("%s: error %v, want %q", c.skills, err, c.refused)
			}
			continue
		}
		if err != nil || !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("%s = %v, %v, want %s", c.skills, got, err, c.want)
		}
	}
}
