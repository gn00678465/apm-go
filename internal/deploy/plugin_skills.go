package deploy

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func collectPluginSkills(t sourceTree, m *pluginManifest) (prims []Primitive, empty []string, err error) {
	for _, rel := range decodeStringOrList(m.Skills) {
		abs, ok := resolvePluginPath(t.dir, rel)
		if !ok {
			continue
		}
		rel = path.Clean(filepath.ToSlash(rel))
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			empty = append(empty, rel)
			continue
		}
		isSkill, err := t.hasSkillMD(rel)
		if err != nil {
			return nil, nil, err
		}
		if !isSkill {
			held, err := collectSkills(t, rel)
			if err != nil {
				return nil, nil, err
			}
			if len(held) == 0 {
				empty = append(empty, rel)
			}
			prims = append(prims, held...)
			continue
		}
		if err := t.checkSkill(rel); err != nil {
			return nil, nil, err
		}
		prims = append(prims, Primitive{Name: filepath.Base(abs), Type: TypeSkills, Source: t.source(), DepKey: t.depKey, SrcPath: abs})
	}
	return prims, empty, nil
}

func pluginSkillNotes(t sourceTree) []CommandNote {
	m, err := loadPluginManifest(t)
	if m == nil || err != nil {
		return nil
	}
	_, empty, _ := collectPluginSkills(t, m)
	var notes []CommandNote
	for _, rel := range empty {
		notes = append(notes, CommandNote{DepKey: t.depKey, phase: phasePrompts, Text: fmt.Sprintf(
			"Plugin skills entry '%s' has no SKILL.md at its root or in any immediate subdirectory; nothing under it will deploy or be selectable with --skill. Declare each skill directory, or place skills one level below the declared container.", rel)})
	}
	return notes
}

func PluginSkills(dir string) ([]string, bool) {
	t := sourceTree{dir: dir, depKey: "plugin"}
	if m, err := loadPluginManifest(t); m == nil || err != nil {
		return nil, false
	}
	prims, err := collectDependency(t)
	if err != nil {
		return nil, false
	}
	names := []string{}
	for _, p := range prims {
		if p.Type == TypeSkills && !slices.Contains(names, p.Name) {
			names = append(names, p.Name)
		}
	}
	return names, true
}

func DeclaredPluginSkills(dir string) (subpaths, notes []string) {
	t := sourceTree{dir: dir, depKey: "plugin"}
	m, err := loadPluginManifest(t)
	if m == nil || err != nil {
		return nil, nil
	}
	prims, _, _ := collectPluginSkills(t, m)
	for _, p := range prims {
		if rel, err := filepath.Rel(dir, cmp.Or(p.Origin, p.SrcPath)); err == nil && !strings.HasPrefix(rel, "..") {
			subpaths = append(subpaths, filepath.ToSlash(rel))
		}
	}
	for _, n := range pluginSkillNotes(t) {
		notes = append(notes, n.Text)
	}
	return subpaths, notes
}
