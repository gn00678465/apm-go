package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/semver"
	"github.com/apm-go/apm/internal/yamlcore"
)

const configSchemaVersion = 1

type ConfigError struct {
	Path  string
	Line  int
	Field string
	Err   error
}

func (e *ConfigError) Error() string {
	loc := e.Path
	if e.Line > 0 {
		loc = fmt.Sprintf("%s:%d", e.Path, e.Line)
	}
	if e.Field == "" {
		return fmt.Sprintf("%s: %v", loc, e.Err)
	}
	return fmt.Sprintf("%s: %s: %v", loc, e.Field, e.Err)
}

func (e *ConfigError) Unwrap() error { return e.Err }

type ConfigStore struct {
	paths Paths
}

func NewConfigStore(p Paths) ConfigStore { return ConfigStore{paths: p} }

func NewConfig() Config {
	return Config{Skills: map[SkillID]SkillConfig{}, Targets: map[projector.TargetKey]TargetConfig{}}
}

func (s ConfigStore) Load() (Config, error) {
	file := s.paths.ConfigFile()
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return NewConfig(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", file, err)
	}
	return parseConfig(file, data)
}

func (s ConfigStore) Save(cfg Config) error {
	file := s.paths.ConfigFile()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("refusing to write %s: %w", file, err)
	}
	doc, current, err := existingConfigDocument(file)
	if err != nil {
		return err
	}
	if current != nil && sameConfig(*current, cfg) {
		return nil
	}
	mergeConfig(doc.Content[0], cfg)
	data, err := yamlcore.SafeDump(doc)
	if err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}
	if _, err := parseConfig(file, data); err != nil {
		return fmt.Errorf("refusing to write %s: %w", file, err)
	}
	return writeRootFile(s.paths, configFileName, data)
}

func existingConfigDocument(file string) (*yaml.Node, *Config, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{mappingNode()}}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", file, err)
	}
	current, err := parseConfig(file, data)
	if err != nil {
		return nil, nil, fmt.Errorf("refusing to overwrite %s: %w", file, err)
	}
	doc, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, nil, &ConfigError{Path: file, Err: err}
	}
	return doc, &current, nil
}

func parseConfig(file string, data []byte) (Config, error) {
	doc, err := yamlcore.SafeLoad(data)
	if err != nil {
		return Config{}, &ConfigError{Path: file, Err: err}
	}
	p := configParser{file: file}
	cfg, err := p.document(doc)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, &ConfigError{Path: file, Err: err}
	}
	return cfg, nil
}

type configParser struct {
	file string
}

func (p configParser) fail(n *yaml.Node, field string, format string, args ...any) error {
	return &ConfigError{Path: p.file, Line: n.Line, Field: field, Err: fmt.Errorf(format, args...)}
}

type yamlPair struct {
	key, value *yaml.Node
}

func (p configParser) pairs(n *yaml.Node, field string) ([]yamlPair, error) {
	if isNull(n) {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, p.fail(n, field, "want a mapping")
	}
	out := make([]yamlPair, 0, len(n.Content)/2)
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
			return nil, p.fail(k, field, "keys must be strings")
		}
		if seen[k.Value] {
			return nil, p.fail(k, field, "key %q appears twice", k.Value)
		}
		seen[k.Value] = true
		out = append(out, yamlPair{key: k, value: n.Content[i+1]})
	}
	return out, nil
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null"
}

func (p configParser) str(n *yaml.Node, field string) (string, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
		return "", p.fail(n, field, "want a string")
	}
	return n.Value, nil
}

func (p configParser) boolean(n *yaml.Node, field string) (bool, error) {
	var b bool
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!bool" || n.Decode(&b) != nil {
		return false, p.fail(n, field, "want true or false")
	}
	return b, nil
}

func (p configParser) strings(n *yaml.Node, field string) ([]string, error) {
	if isNull(n) {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, p.fail(n, field, "want a list")
	}
	var out []string
	for i, item := range n.Content {
		s, err := p.str(item, fmt.Sprintf("%s[%d]", field, i))
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (p configParser) text(n *yaml.Node, field string, dst interface{ UnmarshalText([]byte) error }) error {
	s, err := p.str(n, field)
	if err != nil {
		return err
	}
	if err := dst.UnmarshalText([]byte(s)); err != nil {
		return p.fail(n, field, "%v", err)
	}
	return nil
}

func (p configParser) document(doc *yaml.Node) (Config, error) {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return Config{}, p.fail(doc, "", "want one YAML document")
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return Config{}, p.fail(doc.Content[0], "", "want a mapping")
	}
	top, err := p.pairs(doc.Content[0], "")
	if err != nil {
		return Config{}, err
	}
	cfg := NewConfig()
	version := ""
	for _, kv := range top {
		switch kv.key.Value {
		case "schema_version":
			if kv.value.Kind != yaml.ScalarNode || kv.value.ShortTag() != "!!int" {
				return Config{}, p.fail(kv.value, "schema_version", "want an integer")
			}
			version = kv.value.Value
		case "skills":
			if err := p.skills(kv.value, cfg.Skills); err != nil {
				return Config{}, err
			}
		case "targets":
			if err := p.targets(kv.value, cfg.Targets); err != nil {
				return Config{}, err
			}
		case "scenarios":
			if !isNull(kv.value) && kv.value.Kind != yaml.MappingNode {
				return Config{}, p.fail(kv.value, "scenarios", "want a mapping")
			}
		default:
			return Config{}, p.fail(kv.key, "", "unknown key %q", kv.key.Value)
		}
	}
	if version != fmt.Sprint(configSchemaVersion) {
		return Config{}, &SchemaVersionError{Path: p.file, Version: version, Want: configSchemaVersion}
	}
	return cfg, nil
}

func (p configParser) skills(n *yaml.Node, out map[SkillID]SkillConfig) error {
	entries, err := p.pairs(n, "skills")
	if err != nil {
		return err
	}
	for _, kv := range entries {
		var id SkillID
		if err := p.text(kv.key, "skills", &id); err != nil {
			return err
		}
		sk, err := p.skill(id, kv.value)
		if err != nil {
			return err
		}
		out[id] = sk
	}
	return nil
}

func (p configParser) skill(id SkillID, n *yaml.Node) (SkillConfig, error) {
	field := "skills." + string(id)
	if n.Kind != yaml.MappingNode {
		return SkillConfig{}, p.fail(n, field, "want a mapping")
	}
	entries, err := p.pairs(n, field)
	if err != nil {
		return SkillConfig{}, err
	}
	sk := SkillConfig{Kind: KindSkill, Name: string(id), Enabled: true}
	hasSource := false
	for _, kv := range entries {
		f := field + "." + kv.key.Value
		switch kv.key.Value {
		case "kind":
			err = p.text(kv.value, f, &sk.Kind)
		case "name":
			sk.Name, err = p.str(kv.value, f)
		case "enabled":
			sk.Enabled, err = p.boolean(kv.value, f)
		case "tags":
			sk.Tags, err = p.strings(kv.value, f)
		case "source":
			hasSource = true
			sk.Source, err = p.source(kv.value, f)
		default:
			err = p.fail(kv.key, field, "unknown key %q", kv.key.Value)
		}
		if err != nil {
			return SkillConfig{}, err
		}
	}
	if !hasSource {
		return SkillConfig{}, p.fail(n, field, "source is missing")
	}
	return sk, nil
}

func (p configParser) source(n *yaml.Node, field string) (Source, error) {
	if n.Kind != yaml.MappingNode {
		return Source{}, p.fail(n, field, "want a mapping")
	}
	entries, err := p.pairs(n, field)
	if err != nil {
		return Source{}, err
	}
	var src Source
	for _, kv := range entries {
		f := field + "." + kv.key.Value
		switch kv.key.Value {
		case "type":
			err = p.text(kv.value, f, &src.Type)
		case "ref":
			src.Ref, err = p.str(kv.value, f)
		case "subpath":
			src.Subpath, err = p.str(kv.value, f)
		case "branch":
			src.Branch, err = p.str(kv.value, f)
		case "version":
			src.Version, err = p.str(kv.value, f)
		default:
			err = p.fail(kv.key, field, "unknown key %q", kv.key.Value)
		}
		if err != nil {
			return Source{}, err
		}
	}
	return src, nil
}

func (p configParser) targets(n *yaml.Node, out map[projector.TargetKey]TargetConfig) error {
	entries, err := p.pairs(n, "targets")
	if err != nil {
		return err
	}
	for _, kv := range entries {
		var key projector.TargetKey
		if err := p.text(kv.key, "targets", &key); err != nil {
			return err
		}
		tc, err := p.target(key, kv.value)
		if err != nil {
			return err
		}
		out[key] = tc
	}
	return nil
}

func (p configParser) target(key projector.TargetKey, n *yaml.Node) (TargetConfig, error) {
	field := "targets." + string(key)
	if n.Kind != yaml.MappingNode {
		return TargetConfig{}, p.fail(n, field, "want a mapping")
	}
	entries, err := p.pairs(n, field)
	if err != nil {
		return TargetConfig{}, err
	}
	tc := TargetConfig{Enabled: true}
	for _, kv := range entries {
		f := field + "." + kv.key.Value
		switch kv.key.Value {
		case "enabled":
			tc.Enabled, err = p.boolean(kv.value, f)
		case "skills":
			var names []string
			names, err = p.strings(kv.value, f)
			for i, name := range names {
				var id SkillID
				if err = id.UnmarshalText([]byte(name)); err != nil {
					err = p.fail(kv.value.Content[i], fmt.Sprintf("%s[%d]", f, i), "%v", err)
					break
				}
				tc.Skills = append(tc.Skills, id)
			}
		case "override_skills_dir":
			tc.OverrideSkillsDir, err = p.str(kv.value, f)
		default:
			err = p.fail(kv.key, field, "unknown key %q", kv.key.Value)
		}
		if err != nil {
			return TargetConfig{}, err
		}
	}
	return tc, nil
}

func (c Config) Validate() error {
	ids := sortedKeys(c.Skills)
	byID := map[string]SkillID{}
	byName := map[string]SkillID{}
	for _, id := range ids {
		sk := c.Skills[id]
		field := "skills." + string(id)
		if _, err := ParseSkillID(string(id)); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		if other, dup := byID[strings.ToLower(string(id))]; dup {
			return fmt.Errorf("%s: skill ids %q and %q differ only in case", field, other, id)
		}
		byID[strings.ToLower(string(id))] = id
		if sk.Kind != KindSkill {
			return fmt.Errorf("%s.kind: unknown kind %q: only %q is supported", field, sk.Kind, KindSkill)
		}
		if err := checkDirName(sk.Name); err != nil {
			return fmt.Errorf("%s.name: invalid name %q: %w", field, sk.Name, err)
		}
		if other, dup := byName[strings.ToLower(sk.Name)]; dup {
			return fmt.Errorf("%s.name: %q is also the name of skill %q", field, sk.Name, other)
		}
		byName[strings.ToLower(sk.Name)] = id
		var t SourceType
		if err := t.UnmarshalText([]byte(sk.Source.Type)); err != nil {
			return fmt.Errorf("%s.source.type: %w", field, err)
		}
		if strings.TrimSpace(sk.Source.Ref) == "" {
			return fmt.Errorf("%s.source.ref: must not be empty", field)
		}
		if err := checkSubpath(sk.Source.Subpath); err != nil {
			return fmt.Errorf("%s.source.subpath: %w", field, err)
		}
		if err := checkSourceVersion(sk.Source); err != nil {
			return fmt.Errorf("%s.source.version: %w", field, err)
		}
	}
	for _, key := range projector.TargetKeys() {
		tc, ok := c.Targets[key]
		if !ok {
			continue
		}
		seen := map[SkillID]bool{}
		for _, id := range tc.Skills {
			if _, ok := c.Skills[id]; !ok {
				return fmt.Errorf("targets.%s.skills: %q is not a skill under skills", key, id)
			}
			if seen[id] {
				return fmt.Errorf("targets.%s.skills: %q is listed twice", key, id)
			}
			seen[id] = true
		}
	}
	for key := range c.Targets {
		if !slices.Contains(projector.TargetKeys(), key) {
			return fmt.Errorf("targets: unknown target %q", key)
		}
	}
	return nil
}

func checkSubpath(s string) error {
	if s == "" {
		return nil
	}
	if strings.Contains(s, "\\") || strings.HasPrefix(s, "/") || strings.Contains(s, ":") {
		return fmt.Errorf("%q must be a relative path with '/' separators", s)
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%q must not have empty, '.' or '..' components", s)
		}
	}
	if path.Clean(s) != s {
		return fmt.Errorf("%q is not a clean path", s)
	}
	return nil
}

func sortedKeys[K ~string, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sameConfig(a, b Config) bool {
	if len(a.Skills) != len(b.Skills) || len(a.Targets) != len(b.Targets) {
		return false
	}
	for id, sk := range a.Skills {
		if other, ok := b.Skills[id]; !ok || !sameSkill(sk, other) {
			return false
		}
	}
	for k, tc := range a.Targets {
		if other, ok := b.Targets[k]; !ok || !sameTarget(tc, other) {
			return false
		}
	}
	return true
}

func sameSkill(a, b SkillConfig) bool {
	return a.Kind == b.Kind && a.Name == b.Name && a.Enabled == b.Enabled &&
		slices.Equal(a.Tags, b.Tags) && a.Source == b.Source
}

func sameTarget(a, b TargetConfig) bool {
	return a.Enabled == b.Enabled && slices.Equal(a.Skills, b.Skills) && a.OverrideSkillsDir == b.OverrideSkillsDir
}

func mergeConfig(root *yaml.Node, cfg Config) {
	p := configParser{}
	version := lookupOrAppend(root, "schema_version")
	*version = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(configSchemaVersion), HeadComment: version.HeadComment, LineComment: version.LineComment, FootComment: version.FootComment}
	mergeSection(lookupOrAppend(root, "skills"), sortedKeys(cfg.Skills), func(id SkillID, n *yaml.Node) bool {
		got, err := p.skill(id, n)
		return err == nil && sameSkill(got, cfg.Skills[id])
	}, func(id SkillID) *yaml.Node { return skillNode(cfg.Skills[id]) })
	var keys []projector.TargetKey
	for _, k := range projector.TargetKeys() {
		if _, ok := cfg.Targets[k]; ok {
			keys = append(keys, k)
		}
	}
	mergeSection(lookupOrAppend(root, "targets"), keys, func(k projector.TargetKey, n *yaml.Node) bool {
		got, err := p.target(k, n)
		return err == nil && sameTarget(got, cfg.Targets[k])
	}, func(k projector.TargetKey) *yaml.Node { return targetNode(cfg.Targets[k]) })
}

func lookupOrAppend(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
	m.Content = append(m.Content, strNode(key), v)
	return v
}

func mergeSection[K ~string](sec *yaml.Node, want []K, same func(K, *yaml.Node) bool, build func(K) *yaml.Node) {
	if sec.Kind != yaml.MappingNode {
		*sec = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: sec.HeadComment, LineComment: sec.LineComment, FootComment: sec.FootComment}
	}
	wanted := map[K]bool{}
	for _, k := range want {
		wanted[k] = true
	}
	changed := false
	var content []*yaml.Node
	present := map[K]bool{}
	for i := 0; i+1 < len(sec.Content); i += 2 {
		k, v := K(sec.Content[i].Value), sec.Content[i+1]
		if !wanted[k] {
			changed = true
			continue
		}
		present[k] = true
		if !same(k, v) {
			v = build(k)
			changed = true
		}
		content = append(content, sec.Content[i], v)
	}
	for _, k := range want {
		if !present[k] {
			content = append(content, strNode(string(k)), build(k))
			changed = true
		}
	}
	sec.Content = content
	if changed {
		sec.Style &^= yaml.FlowStyle
	}
}

func mappingNode(kv ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: kv}
}

func strNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func boolNode(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(b)}
}

func flowStrings[S ~string](items []S) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, s := range items {
		n.Content = append(n.Content, strNode(string(s)))
	}
	return n
}

func skillNode(sk SkillConfig) *yaml.Node {
	n := mappingNode(
		strNode("kind"), strNode(string(sk.Kind)),
		strNode("name"), strNode(sk.Name),
		strNode("enabled"), boolNode(sk.Enabled),
	)
	if len(sk.Tags) > 0 {
		n.Content = append(n.Content, strNode("tags"), flowStrings(sk.Tags))
	}
	src := mappingNode(strNode("type"), strNode(string(sk.Source.Type)), strNode("ref"), strNode(sk.Source.Ref))
	if sk.Source.Subpath != "" {
		src.Content = append(src.Content, strNode("subpath"), strNode(sk.Source.Subpath))
	}
	if sk.Source.Branch != "" {
		src.Content = append(src.Content, strNode("branch"), strNode(sk.Source.Branch))
	}
	if sk.Source.Version != "" {
		src.Content = append(src.Content, strNode("version"), strNode(sk.Source.Version))
	}
	n.Content = append(n.Content, strNode("source"), src)
	return n
}

func targetNode(tc TargetConfig) *yaml.Node {
	n := mappingNode(
		strNode("enabled"), boolNode(tc.Enabled),
		strNode("skills"), flowStrings(tc.Skills),
	)
	if tc.OverrideSkillsDir != "" {
		n.Content = append(n.Content, strNode("override_skills_dir"), strNode(tc.OverrideSkillsDir))
	}
	return n
}

func checkSourceVersion(src Source) error {
	if src.Version == "" {
		return nil
	}
	if src.Type != SourceRegistry {
		return fmt.Errorf("only a registry source takes a version; a %s source has none", src.Type)
	}
	if _, err := semver.Satisfies("0.0.0", src.Version); err != nil {
		return fmt.Errorf("%q is no version or version range: %w", src.Version, err)
	}
	return nil
}
