package globalskill

import (
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func groupConfig() Config {
	src := Source{Type: SourceGit, Ref: "https://example.com/r"}
	cfg := NewConfig()
	for _, id := range []SkillID{"a", "b", "c"} {
		cfg.Skills[id] = SkillConfig{Kind: KindSkill, Name: string(id), Enabled: true, Source: src}
	}
	cfg.Groups = map[GroupID]GroupConfig{"go-dev": {Skills: []SkillID{"b", "a"}}, "empty": {}}
	cfg.Targets[projector.TargetClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"go-dev", "empty"}, Skills: []SkillID{"c", "a"}, Exclude: []SkillID{"b"}}
	cfg.Targets[projector.TargetCodex] = TargetConfig{Enabled: false, Groups: []GroupID{"go-dev"}}
	return cfg
}

func TestConfigStore_GroupsRoundTrip(t *testing.T) {
	s := NewConfigStore(testPaths(t))
	want := groupConfig()
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load(Save(c)) =\n%+v\nwant\n%+v", got, want)
	}
	first := readConfigFile(t, s.paths)
	for _, line := range []string{"go-dev:", "skills: [b, a]", "empty:", "skills: []", "groups: [go-dev, empty]", "exclude: [b]"} {
		if !strings.Contains(first, line) {
			t.Errorf("the file lacks %q:\n%s", line, first)
		}
	}
	if n := strings.Count(first, "exclude:"); n != 1 {
		t.Errorf("the file has %d exclude lists, want the one that holds a skill:\n%s", n, first)
	}
}

func TestConfigStore_EachGroupEditIsSavedOnceAndKept(t *testing.T) {
	edit := func(c *Config, fn func(*TargetConfig)) {
		tc := c.Targets[projector.TargetClaude]
		fn(&tc)
		c.Targets[projector.TargetClaude] = tc
	}
	for name, change := range map[string]func(*Config){
		"delete one group": func(c *Config) {
			delete(c.Groups, "empty")
			edit(c, func(tc *TargetConfig) { tc.Groups = []GroupID{"go-dev"} })
		},
		"delete every group": func(c *Config) {
			c.Groups = nil
			for k, tc := range c.Targets {
				tc.Groups = nil
				c.Targets[k] = tc
			}
		},
		"rename the empty group": func(c *Config) {
			delete(c.Groups, "empty")
			c.Groups["vacant"] = GroupConfig{}
			edit(c, func(tc *TargetConfig) { tc.Groups = []GroupID{"go-dev", "vacant"} })
		},
		"rename an empty group no target has": func(c *Config) {
			delete(c.Groups, "empty")
			c.Groups["vacant"] = GroupConfig{}
			edit(c, func(tc *TargetConfig) { tc.Groups = []GroupID{"go-dev"} })
		},
		"change the members": func(c *Config) { c.Groups["go-dev"] = GroupConfig{Skills: []SkillID{"b", "a", "c"}} },
		"empty a group":      func(c *Config) { c.Groups["go-dev"] = GroupConfig{} },
		"change one target's groups alone": func(c *Config) {
			edit(c, func(tc *TargetConfig) { tc.Groups = []GroupID{"empty", "go-dev"} })
		},
		"drop one target's groups": func(c *Config) { edit(c, func(tc *TargetConfig) { tc.Groups = nil }) },
		"add to exclude alone": func(c *Config) {
			tc := c.Targets[projector.TargetCodex]
			tc.Exclude = []SkillID{"a"}
			c.Targets[projector.TargetCodex] = tc
		},
		"empty exclude": func(c *Config) { edit(c, func(tc *TargetConfig) { tc.Exclude = nil }) },
	} {
		t.Run(name, func(t *testing.T) {
			s := NewConfigStore(testPaths(t))
			if err := s.Save(groupConfig()); err != nil {
				t.Fatal(err)
			}
			before := readConfigFile(t, s.paths)
			want := groupConfig()
			change(&want)
			if err := s.Save(want); err != nil {
				t.Fatal(err)
			}
			saved := readConfigFile(t, s.paths)
			if saved == before {
				t.Fatalf("Save did not write the change:\n%s", saved)
			}
			got, err := s.Load()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Load(Save(c)) =\n%+v\nwant\n%+v", got, want)
			}
			if err := s.Save(got); err != nil {
				t.Fatal(err)
			}
			if again := readConfigFile(t, s.paths); again != saved {
				t.Errorf("a second Save changed the file:\n%s\nwant\n%s", again, saved)
			}
		})
	}
}

func TestConfigStore_AConfigWithoutGroupsNamesNone(t *testing.T) {
	p := testPaths(t)
	const file = `schema_version: 1
skills:
  a:
    kind: skill
    name: a
    enabled: true
    source:
      type: git
      ref: r
targets:
  claude:
    enabled: true
    skills: [a]
`
	writeConfig(t, p, file)
	s := NewConfigStore(p)
	cfg, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if tc := cfg.Targets[projector.TargetClaude]; cfg.Groups != nil || tc.Groups != nil || tc.Exclude != nil {
		t.Errorf("Load() = %+v, want nil groups and exclude", cfg)
	}
	cfg.Targets[projector.TargetCodex] = TargetConfig{Enabled: true, Skills: []SkillID{"a"}}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	want := file + `  codex:
    enabled: true
    skills: [a]
`
	if got := readConfigFile(t, p); got != want {
		t.Errorf("Save wrote\n%s\nwant\n%s", got, want)
	}
}

func TestConfigStore_GroupsMayBeEmptyAndOverlapAHandWrittenSkill(t *testing.T) {
	p := testPaths(t)
	const file = `schema_version: 1
skills:
  a: {source: {type: git, ref: r}}
groups:
  web: {}
  box: {skills: []}
  go: {skills: [a]} # by hand
targets:
  claude: {groups: [go, web], skills: [a]}
`
	writeConfig(t, p, file)
	s := NewConfigStore(p)
	cfg, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[GroupID]GroupConfig{"web": {}, "box": {}, "go": {Skills: []SkillID{"a"}}}
	if !reflect.DeepEqual(cfg.Groups, want) {
		t.Errorf("groups = %+v, want %+v", cfg.Groups, want)
	}
	if got := cfg.Targets[projector.TargetClaude].Skills; !reflect.DeepEqual(got, []SkillID{"a"}) {
		t.Errorf("the hand-written skills became %v", got)
	}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if got := readConfigFile(t, p); got != file {
		t.Errorf("Save(Load()) changed the file:\n%s", got)
	}
}

func TestConfigStore_TheExampleGroupsLoadOnceUncommented(t *testing.T) {
	text := exampleConfig(t)
	head, tail, ok := strings.Cut(text, "# groups:\n")
	if !ok {
		t.Fatal("testdata/config_example.yaml shows no groups")
	}
	groups, _, _ := strings.Cut(tail, "# targets:\n")
	p := testPaths(t)
	writeConfig(t, p, head+"groups:\n"+strings.ReplaceAll(groups, "# ", ""))
	cfg, err := NewConfigStore(p).Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := (GroupConfig{Skills: []SkillID{"anti-slop", "release-notes"}}); !reflect.DeepEqual(cfg.Groups["go-dev"], want) {
		t.Errorf("groups.go-dev = %+v, want %+v", cfg.Groups["go-dev"], want)
	}
}
