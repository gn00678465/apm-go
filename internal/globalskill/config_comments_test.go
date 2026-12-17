package globalskill

import (
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type commentSection struct {
	name, entry, flow, block, rest string
	add, change, empty, other      func(*Config)
}

func commentSections() []commentSection {
	const skillA = "skills:\n  a: {source: {type: git, ref: r}}\n"
	skill := func(id string) SkillConfig {
		return SkillConfig{Kind: KindSkill, Name: id, Enabled: true, Source: Source{Type: SourceGit, Ref: "r"}}
	}
	addSkill := func(c *Config) { c.Skills["c"] = skill("c") }
	addTarget := func(c *Config) { c.Targets[tClaude] = TargetConfig{Enabled: true} }
	return []commentSection{
		{
			name: "skills", entry: "a", flow: "{source: {type: git, ref: r}}", block: "source:\n      type: git\n      ref: r", rest: "targets:\n  codex: {}\n",
			add: addSkill, other: addTarget,
			change: func(c *Config) { sk := skill("a"); sk.Enabled = false; c.Skills["a"] = sk },
			empty:  func(c *Config) { delete(c.Skills, "a") },
		},
		{
			name: "groups", entry: "g", flow: "{skills: [a]}", block: "skills: [a]", rest: skillA,
			add: func(c *Config) { c.Groups["n"] = GroupConfig{Skills: ids("a")} }, other: addSkill,
			change: func(c *Config) { c.Groups["g"] = GroupConfig{} },
			empty:  func(c *Config) { delete(c.Groups, "g") },
		},
		{
			name: "targets", entry: "codex", flow: "{skills: [a]}", block: "skills: [a]", rest: skillA,
			add: addTarget, other: addSkill,
			change: func(c *Config) { c.Targets[projector.TargetCodex] = TargetConfig{Enabled: false} },
			empty:  func(c *Config) { delete(c.Targets, projector.TargetCodex) },
		},
	}
}

func saveEdited(t *testing.T, file string, edits ...func(*Config)) string {
	t.Helper()
	s := NewConfigStore(testPaths(t))
	writeConfig(t, s.paths, file)
	for _, edit := range edits {
		want, err := s.Load()
		if err != nil {
			t.Fatalf("Load: %v\n%s", err, file)
		}
		if want.Groups == nil {
			want.Groups = map[GroupID]GroupConfig{}
		}
		edit(&want)
		if err := s.Save(want); err != nil {
			t.Fatalf("Save: %v\n%s", err, file)
		}
		got, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if got.Groups == nil {
			got.Groups = map[GroupID]GroupConfig{}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Load(Save(c)) =\n%+v\nwant\n%+v", got, want)
		}
		saved := readConfigFile(t, s.paths)
		if err := s.Save(got); err != nil {
			t.Fatal(err)
		}
		if again := readConfigFile(t, s.paths); again != saved {
			t.Errorf("a second Save changed the file:\n%s\nwant\n%s", again, saved)
		}
	}
	return readConfigFile(t, s.paths)
}

func wantCommentOn(t *testing.T, text, key string) {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasSuffix(line, " # keep") && strings.HasPrefix(line, key+":") && strings.Count(text, "# keep") == 1 {
			return
		}
	}
	t.Errorf("want # keep once, on the line of %q:\n%s", key, text)
}

func TestConfigStore_ACommentOnASectionKeyStaysThere(t *testing.T) {
	t.Parallel()
	for _, sec := range commentSections() {
		nothing := func(*Config) {}
		for form, value := range map[string]string{
			"{}":                       " {} # keep\n",
			"null":                     " null # keep\n",
			"nothing but the comment":  " # keep\n",
			"{} on the next line":      " # keep\n  {}\n",
			"flow":                     " {" + sec.entry + ": " + sec.flow + "} # keep\n",
			"flow on the next line":    " # keep\n  {" + sec.entry + ": " + sec.flow + "}\n",
			"block":                    " # keep\n  " + sec.entry + ":\n    " + sec.block + "\n",
			"block with a flow entry":  " # keep\n  " + sec.entry + ": " + sec.flow + "\n",
			"flow closed on last line": " {\n  " + sec.entry + ": " + sec.flow + "\n  } # keep\n",
		} {
			edits := map[string]func(*Config){"add": sec.add, "another section": sec.other}
			if strings.Contains(value, sec.entry+":") {
				edits["change"], edits["empty"] = sec.change, sec.empty
			}
			for what, edit := range edits {
				for order, file := range map[string]string{
					"first": "schema_version: 1\n" + sec.name + ":" + value + sec.rest,
					"last":  "schema_version: 1\n" + sec.rest + sec.name + ":" + value,
				} {
					t.Run(sec.name+" "+order+", "+form+", "+what, func(t *testing.T) {
						t.Parallel()
						plain := strings.Replace(file, " # keep", "", 1)
						for _, then := range []func(*Config){nothing, sec.add, sec.other} {
							got := saveEdited(t, file, edit, then)
							wantCommentOn(t, got, sec.name)
							if want := saveEdited(t, plain, edit, then); strings.Replace(got, " # keep", "", 1) != want {
								t.Errorf("the comment changed more than its line:\n%s\nwithout it\n%s", got, want)
							}
						}
					})
				}
			}
		}
	}
}

func TestConfigStore_ACommentOnAnEntryStaysWithIt(t *testing.T) {
	t.Parallel()
	for _, sec := range commentSections() {
		key, head := "  "+sec.entry, "schema_version: 1\n"+sec.rest+sec.name+":"
		forms := map[string]string{
			"flow":                  head + "\n" + key + ": " + sec.flow + " # keep\n",
			"flow on the next line": head + "\n" + key + ": # keep\n    " + sec.flow + "\n",
			"block":                 head + "\n" + key + ": # keep\n    " + sec.block + "\n",
			"in a flow section":     head + " {\n" + key + ": " + sec.flow + " # keep\n  }\n",
		}
		for form, file := range forms {
			t.Run(sec.name+", "+form, func(t *testing.T) {
				t.Parallel()
				for _, edits := range [][]func(*Config){{sec.add}, {sec.add, sec.other}} {
					wantCommentOn(t, saveEdited(t, file, edits...), key)
				}
				if got := saveEdited(t, file, sec.empty); strings.Contains(got, "# keep") {
					t.Errorf("the comment outlives its entry:\n%s", got)
				}
				if got := saveEdited(t, file, sec.change); strings.Contains(got, "# keep") {
					wantCommentOn(t, got, key)
				}
			})
		}
	}
	for name, edits := range map[string][]func(*Config){
		"another skill":     {commentSections()[0].add},
		"an earlier target": {func(c *Config) { c.Targets[tClaude] = TargetConfig{} }},
	} {
		t.Run("source and skills of an entry, "+name, func(t *testing.T) {
			t.Parallel()
			const file = "schema_version: 1\nskills:\n  a:\n    source: # keep\n      {type: git, ref: r}\ntargets:\n  codex:\n    skills: [a]\n"
			wantCommentOn(t, saveEdited(t, file, edits...), "    source")
			const list = "schema_version: 1\nskills:\n  a: {source: {type: git, ref: r}}\ntargets:\n  codex:\n    skills: # keep\n      [a]\n"
			wantCommentOn(t, saveEdited(t, list, edits...), "    skills")
		})
	}
}

func TestConfigStore_TwoCommentsOfOneSectionAreBothKept(t *testing.T) {
	const file = "schema_version: 1\nskills: # one\n  {a: {source: {type: git, ref: r}}} # two\n"
	for _, edit := range []func(*Config){commentSections()[0].add, commentSections()[0].other, commentSections()[0].empty} {
		if got := saveEdited(t, file, edit); !strings.Contains(got, "\nskills: ") || strings.Count(got, " # one # two\n") != 1 {
			t.Errorf("the comments are not both on their section:\n%s", got)
		}
	}
}
