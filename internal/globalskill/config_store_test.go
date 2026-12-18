package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func writeConfig(t *testing.T, p Paths, data string) {
	t.Helper()
	if err := os.MkdirAll(p.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ConfigFile(), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readConfigFile(t *testing.T, p Paths) string {
	t.Helper()
	data, err := os.ReadFile(p.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exampleConfig(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "config_example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestConfigStore_MissingFileIsEmptyConfig(t *testing.T) {
	cfg, err := NewConfigStore(testPaths(t)).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, NewConfig()) {
		t.Errorf("Load() = %+v, want an empty config", cfg)
	}
}

func TestConfigStore_ReadsSpecExample(t *testing.T) {
	p := testPaths(t)
	writeConfig(t, p, exampleConfig(t))
	cfg, err := NewConfigStore(p).Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Skills: map[SkillID]SkillConfig{
			"anti-slop": {Kind: KindSkill, Name: "anti-slop", Enabled: true, Tags: []string{"writing", "quality"},
				Source: Source{Type: SourceGit, Ref: "https://github.com/org/repo", Subpath: "skills/anti-slop", Branch: "main"}},
			"my-local-skill": {Kind: KindSkill, Name: "my-local-skill", Enabled: true, Tags: []string{"local"},
				Source: Source{Type: SourceLocalLink, Ref: "D:/Projects/my-skills/my-local-skill"}},
			"release-notes": {Kind: KindSkill, Name: "release-notes", Enabled: true,
				Source: Source{Type: SourceRegistry, Ref: "https://registry.example.com/org/release-notes", Version: "^1.2.0"}},
		},
		Targets: map[projector.TargetKey]TargetConfig{
			projector.TargetClaude:      {Enabled: true, Skills: []SkillID{"anti-slop"}},
			projector.TargetCodex:       {Enabled: true, Skills: []SkillID{"anti-slop", "release-notes"}},
			projector.TargetAntigravity: {Enabled: true, Skills: []SkillID{"my-local-skill"}},
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load() =\n%+v\nwant\n%+v", cfg, want)
	}
}

func TestConfigStore_SaveOfUnchangedConfigKeepsTheFile(t *testing.T) {
	p := testPaths(t)
	example := exampleConfig(t)
	writeConfig(t, p, example)
	s := NewConfigStore(p)
	cfg, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if got := readConfigFile(t, p); got != example {
		t.Errorf("Save(Load()) changed the file:\n%s\nwant\n%s", got, example)
	}
}

func TestConfigStore_RoundTrip(t *testing.T) {
	s := NewConfigStore(testPaths(t))
	want := Config{
		Skills: map[SkillID]SkillConfig{
			"b": {Kind: KindSkill, Name: "b-dir", Enabled: false, Source: Source{Type: SourceRegistry, Ref: "acme/b@1.2.0"}},
			"a": {Kind: KindSkill, Name: "a", Enabled: true, Tags: []string{"x", "true", "1"},
				Source: Source{Type: SourceGit, Ref: "https://example.com/r.git", Subpath: "s/a", Branch: "dev"}},
			"c": {Kind: KindSkill, Name: "c", Enabled: true, Source: Source{Type: SourceLocalCopy, Ref: "~/skills/c: odd # name"}},
		},
		Targets: map[projector.TargetKey]TargetConfig{
			projector.TargetCodex:       {Enabled: false, Skills: []SkillID{"b", "a"}, OverrideSkillsDir: "~/alt/skills"},
			projector.TargetAntigravity: {Enabled: true},
		},
	}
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
	if err := s.Save(got); err != nil {
		t.Fatal(err)
	}
	if second := readConfigFile(t, s.paths); second != first {
		t.Errorf("a second Save changed the file:\n%s\nwant\n%s", second, first)
	}
}

func TestConfigStore_SaveKeepsCommentsOfUntouchedEntriesAndGroups(t *testing.T) {
	p := testPaths(t)
	writeConfig(t, p, `# my global skills
schema_version: 1
skills:
  # pinned for the team
  keep:
    kind: skill
    name: keep
    enabled: true # do not turn off
    source: {type: git, ref: https://example.com/keep}
  change:
    kind: skill
    name: change
    enabled: true # will be rewritten
    source: {type: git, ref: https://example.com/change}
  drop:
    source: {type: git, ref: https://example.com/drop}
targets:
  claude:
    skills: [keep, change, drop] # all of them
groups:
  # for the team
  go-dev:
    skills: [keep] # stays
  other:
    skills: [drop] # goes with drop
`)
	s := NewConfigStore(p)
	cfg, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	ch := cfg.Skills["change"]
	ch.Enabled = false
	cfg.Skills["change"] = ch
	delete(cfg.Skills, "drop")
	cfg.Skills["added"] = SkillConfig{Kind: KindSkill, Name: "added", Enabled: true, Source: Source{Type: SourceLocalLink, Ref: "/src/added"}}
	cfg.Targets[projector.TargetClaude] = TargetConfig{Enabled: true, Skills: []SkillID{"keep", "change"}}
	cfg.Groups["other"] = GroupConfig{Skills: []SkillID{"change"}}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	got := readConfigFile(t, p)
	for _, want := range []string{"# my global skills", "# pinned for the team", "enabled: true # do not turn off", "# for the team", "skills: [keep] # stays", "added:"} {
		if !strings.Contains(got, want) {
			t.Errorf("saved file lost %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"drop", "# will be rewritten", "# all of them", "# goes with drop"} {
		if strings.Contains(got, gone) {
			t.Errorf("saved file still has %q:\n%s", gone, got)
		}
	}
	back, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, cfg) {
		t.Errorf("Load() after Save =\n%+v\nwant\n%+v", back, cfg)
	}
}

func TestConfigStore_RejectsBadFiles(t *testing.T) {
	const skill = "  a:\n    source: {type: git, ref: r}\n"
	for _, tt := range []struct {
		name, data, want string
		version          bool
	}{
		{"future schema", "schema_version: 2\nskills: {}\n", "schema_version", true},
		{"missing schema", "skills: {}\n", "schema_version", true},
		{"string schema", "schema_version: \"1\"\n", "want an integer", false},
		{"empty file", "", "YAML", false},
		{"not a mapping", "- 1\n", "want a mapping", false},
		{"unknown top key", "schema_version: 1\nskils: {}\n", `unknown key "skils"`, false},
		{"anchor", "schema_version: 1\nskills: &s {}\n", "anchors", false},
		{"unknown skill key", "schema_version: 1\nskills:\n  a:\n    sorce: {type: git, ref: r}\n", `unknown key "sorce"`, false},
		{"missing source", "schema_version: 1\nskills:\n  a:\n    name: a\n", "source is missing", false},
		{"unknown source type", "schema_version: 1\nskills:\n  a:\n    source: {type: svn, ref: r}\n", "unknown source type", false},
		{"empty ref", "schema_version: 1\nskills:\n  a:\n    source: {type: git, ref: ''}\n", "must not be empty", false},
		{"escaping subpath", "schema_version: 1\nskills:\n  a:\n    source: {type: git, ref: r, subpath: ../x}\n", "subpath", false},
		{"other kind", "schema_version: 1\nskills:\n  a:\n    kind: agent\n    source: {type: git, ref: r}\n", "unknown kind", false},
		{"bad id", "schema_version: 1\nskills:\n  a/b:\n    source: {type: git, ref: r}\n", "invalid skill id", false},
		{"bad name", "schema_version: 1\nskills:\n  a:\n    name: ../a\n    source: {type: git, ref: r}\n", "invalid name", false},
		{"same name", "schema_version: 1\nskills:\n" + skill + "  b:\n    name: A\n    source: {type: git, ref: r}\n", "also the name", false},
		{"ids differ in case", "schema_version: 1\nskills:\n" + skill + "  A:\n    name: other\n    source: {type: git, ref: r}\n", "differ only in case", false},
		{"enabled not bool", "schema_version: 1\nskills:\n  a:\n    enabled: yes\n    source: {type: git, ref: r}\n", "want true or false", false},
		{"unknown target", "schema_version: 1\nskills:\n" + skill + "targets:\n  gemini: {skills: [a]}\n", "unknown target", false},
		{"unknown target skill", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {skills: [b]}\n", "is not a skill", false},
		{"repeated target skill", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {skills: [a, a]}\n", "listed twice", false},
		{"duplicate key", "schema_version: 1\nskills:\n" + skill + skill, "appears twice", false},
		{"duplicate top-level key", "schema_version: 1\nschema_version: 1\n", "appears twice", false},
		{"duplicate skill field", "schema_version: 1\nskills:\n  a:\n    name: a\n    name: b\n    source: {type: git, ref: r}\n", "appears twice", false},
		{"duplicate source field", "schema_version: 1\nskills:\n  a:\n    source: {type: git, ref: r, ref: s}\n", "appears twice", false},
		{"duplicate target", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {skills: [a]}\n  claude: {skills: []}\n", "appears twice", false},
		{"duplicate target field", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {enabled: true, enabled: false}\n", "appears twice", false},
		{"scenarios", "schema_version: 1\nscenarios: {}\n", `unknown key "scenarios"`, false},
		{"groups not a mapping", "schema_version: 1\ngroups: [x]\n", "groups: want a mapping", false},
		{"group not a mapping", "schema_version: 1\ngroups:\n  g: [x]\n", "groups.g: want a mapping", false},
		{"unknown group key", "schema_version: 1\ngroups:\n  g: {name: x}\n", `unknown key "name"`, false},
		{"group key in another case", "schema_version: 1\ngroups:\n  g: {Skills: []}\n", `unknown key "Skills"`, false},
		{"duplicate group", "schema_version: 1\ngroups:\n  g: {}\n  g: {}\n", "appears twice", false},
		{"bad group name", "schema_version: 1\ngroups:\n  a/b: {}\n", "invalid group name", false},
		{"device group name", "schema_version: 1\ngroups:\n  nul: {}\n", "invalid group name", false},
		{"group names differ in case", "schema_version: 1\ngroups:\n  go: {}\n  Go: {}\n", "differ only in case", false},
		{"unknown group skill", "schema_version: 1\ngroups:\n  g: {skills: [b]}\n", "groups.g.skills: \"b\" is not a skill", false},
		{"repeated group skill", "schema_version: 1\nskills:\n" + skill + "groups:\n  g: {skills: [a, a]}\n", "groups.g.skills: \"a\" is listed twice", false},
		{"unknown target group", "schema_version: 1\ntargets:\n  claude: {groups: [g]}\n", "targets.claude.groups: \"g\" is not a group", false},
		{"target group in another case", "schema_version: 1\ngroups:\n  g: {}\ntargets:\n  claude: {groups: [G]}\n", "targets.claude.groups: \"G\" is not a group", false},
		{"repeated target group", "schema_version: 1\ngroups:\n  g: {}\ntargets:\n  claude: {groups: [g, g]}\n", "targets.claude.groups: \"g\" is listed twice", false},
		{"unknown excluded skill", "schema_version: 1\ntargets:\n  claude: {exclude: [b]}\n", "targets.claude.exclude: \"b\" is not a skill", false},
		{"repeated excluded skill", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {exclude: [a, a]}\n", "targets.claude.exclude: \"a\" is listed twice", false},
		{"skill enabled and excluded", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {skills: [a], exclude: [a]}\n", "is also in targets.claude.skills", false},
		{"top-level key in another case", "schema_version: 1\nSKILLS: {}\n", `unknown key "SKILLS"`, false},
		{"schema_version in another case", "SCHEMA_VERSION: 1\n", `unknown key "SCHEMA_VERSION"`, false},
		{"schema_version and a variant", "schema_version: 2\nSchema_Version: 1\n", `unknown key "Schema_Version"`, false},
		{"skill key in another case", "schema_version: 1\nskills:\n  a:\n    Name: b\n    source: {type: git, ref: r}\n", `unknown key "Name"`, false},
		{"source key in another case", "schema_version: 1\nskills:\n  a:\n    source: {type: git, ref: r, REF: s}\n", `unknown key "REF"`, false},
		{"target key in another case", "schema_version: 1\nskills:\n" + skill + "targets:\n  claude: {Enabled: false}\n", `unknown key "Enabled"`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, tt.data)
			_, err := NewConfigStore(p).Load()
			if err == nil {
				t.Fatal("Load() = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), p.ConfigFile()) {
				t.Errorf("Load() = %v, want an error naming %s with %q", err, p.ConfigFile(), tt.want)
			}
			var version *SchemaVersionError
			if errors.As(err, &version) != tt.version {
				t.Errorf("Load() = %v, *SchemaVersionError = %v, want %v", err, !tt.version, tt.version)
			}
		})
	}
}

func TestConfigStore_SaveRefusesInvalidConfigAndBadExistingFile(t *testing.T) {
	p := testPaths(t)
	s := NewConfigStore(p)
	bad := NewConfig()
	bad.Targets[projector.TargetClaude] = TargetConfig{Skills: []SkillID{"ghost"}}
	if err := s.Save(bad); err == nil {
		t.Fatal("Save accepted a target naming an unknown skill")
	}
	if _, err := os.Stat(p.ConfigFile()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Save wrote %s for an invalid config", p.ConfigFile())
	}
	writeConfig(t, p, "schema_version: 9\n")
	if err := s.Save(NewConfig()); err == nil {
		t.Fatal("Save overwrote a config of another schema_version")
	}
	if got := readConfigFile(t, p); got != "schema_version: 9\n" {
		t.Errorf("the refused Save changed the file to %q", got)
	}
}

func TestConfigStore_FailedSaveLeavesNoTemp(t *testing.T) {
	p := testPaths(t)
	if err := os.MkdirAll(filepath.Join(p.ConfigFile(), "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NewConfigStore(p).Save(NewConfig()); err == nil {
		t.Fatal("Save over a directory succeeded")
	}
	if left := staleTempFiles(t, p.Root()); len(left) != 0 {
		t.Errorf("the failed Save left %v", left)
	}
}

func TestConfigStore_ReadersNeverSeeAPartialFile(t *testing.T) {
	p := testPaths(t)
	s := NewConfigStore(p)
	small := NewConfig()
	big := NewConfig()
	for i := range 300 {
		id := SkillID("skill-" + strings.Repeat("a", i%40) + string(rune('a'+i%26)) + "-" + strings.Repeat("b", i/26))
		big.Skills[id] = SkillConfig{Kind: KindSkill, Name: string(id), Enabled: true, Tags: []string{"t"}, Source: Source{Type: SourceGit, Ref: "https://example.com/" + string(id)}}
	}
	if len(big.Skills) != 300 {
		t.Fatalf("built %d distinct skills, want 300", len(big.Skills))
	}
	if err := s.Save(small); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	var saved atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			c := small
			if i%2 == 0 {
				c = big
			}
			if err := s.Save(c); err == nil {
				saved.Add(1)
			} else if runtime.GOOS != "windows" {
				t.Errorf("Save: %v", err)
			}
		}
		stop.Store(true)
	}()
	reads := 0
	for !stop.Load() {
		cfg, err := s.Load()
		var cfgErr *ConfigError
		if errors.As(err, &cfgErr) {
			t.Fatalf("a reader saw a partial file: %v", err)
		}
		if err == nil {
			reads++
			if n := len(cfg.Skills); n != 0 && n != len(big.Skills) {
				t.Fatalf("a reader saw %d skills, want 0 or %d", n, len(big.Skills))
			}
		}
	}
	wg.Wait()
	if saved.Load() == 0 || reads == 0 {
		t.Fatalf("no overlap: %d saves, %d reads", saved.Load(), reads)
	}
}
