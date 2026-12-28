package bundle

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Component is one (source, outputRel) pair collected from a package,
// mirroring Python's (Path, str) tuples in _collect_apm_components/
// _collect_root_plugin_components/_collect_bare_skill
// (plugin_exporter.py:86-166). Source is an absolute filesystem path;
// OutputRel is the bundle-relative POSIX output path.
type Component struct {
	Source    string
	OutputRel string
}

type collection struct {
	dir, prefix string
	flat        bool
	rename      func(string) string
}

func collectAll(root string, collections []collection) ([]Component, error) {
	var out []Component
	for _, c := range collections {
		found, err := c.collect(filepath.Join(root, c.dir))
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	return out, nil
}

func CollectAPMComponents(apmDir string) ([]Component, error) {
	return collectAll(apmDir, []collection{
		{dir: "agents", prefix: "agents", flat: true},
		{dir: "skills", prefix: "skills"},
		{dir: "prompts", prefix: "commands", rename: renamePrompt},
		{dir: "instructions", prefix: "instructions"},
		{dir: "commands", prefix: "commands"},
		{dir: "extensions", prefix: "extensions"},
	})
}

func CollectRootPluginComponents(root string) ([]Component, error) {
	return collectAll(root, []collection{
		{dir: "agents", prefix: "agents"},
		{dir: "skills", prefix: "skills"},
		{dir: "commands", prefix: "commands"},
		{dir: "instructions", prefix: "instructions"},
		{dir: "extensions", prefix: "extensions"},
	})
}

// CollectBareSkill detects a bare Claude skill (a SKILL.md at installPath's
// root with no .apm/skills or root skills/ already collected into existing)
// and maps the whole package directory into skills/{slug}/, mirroring
// _collect_bare_skill (plugin_exporter.py:132-166). slug prefers
// virtualPath (normalized), falling back to repoURL's last path segment,
// then the literal "skill". apm.yml/apm.lock.yaml/plugin.json are excluded;
// symlinked entries are skipped.
func CollectBareSkill(installPath, virtualPath, repoURL string, existing []Component) ([]Component, error) {
	skillMD := filepath.Join(installPath, "SKILL.md")
	info, err := os.Stat(skillMD)
	if err != nil || info.IsDir() {
		return nil, denied(err)
	}
	for _, c := range existing {
		if strings.HasPrefix(c.OutputRel, "skills/") {
			return nil, nil
		}
	}

	slug := normalizeBareSkillSlug(virtualPath)
	if slug == "" {
		if repoURL != "" {
			parts := strings.Split(repoURL, "/")
			slug = parts[len(parts)-1]
		} else {
			slug = "skill"
		}
	}

	excluded := map[string]bool{"apm.yml": true, "apm.lock.yaml": true, "plugin.json": true}
	entries, err := os.ReadDir(installPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", installPath, err)
	}
	var out []Component
	for _, e := range entries {
		if !e.Type().IsRegular() || excluded[e.Name()] {
			continue
		}
		out = append(out, Component{
			Source:    filepath.Join(installPath, e.Name()),
			OutputRel: "skills/" + slug + "/" + e.Name(),
		})
	}
	return out, nil
}

// normalizeBareSkillSlug mirrors _normalize_bare_skill_slug
// (plugin_exporter.py:71-78).
func normalizeBareSkillSlug(slug string) string {
	normalized := strings.Trim(strings.ReplaceAll(slug, "\\", "/"), "/")
	for strings.HasPrefix(normalized, "skills/") {
		normalized = strings.TrimLeft(normalized[len("skills/"):], "/")
	}
	if normalized == "skills" {
		return ""
	}
	return normalized
}

// renamePrompt strips the ".prompt" infix, mirroring _rename_prompt
// (plugin_exporter.py:64-68).
func renamePrompt(name string) string {
	if strings.HasSuffix(name, ".prompt.md") {
		return strings.TrimSuffix(name, ".prompt.md") + ".md"
	}
	return name
}

func (c collection) collect(srcDir string) ([]Component, error) {
	if ok, err := readableDir(srcDir); !ok {
		return nil, err
	}
	var out []Component
	err := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		if c.flat && d.IsDir() && p != srcDir {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		dir, base := path.Split(filepath.ToSlash(rel))
		if c.rename != nil {
			base = c.rename(base)
		}
		out = append(out, Component{Source: p, OutputRel: c.prefix + "/" + dir + base})
		return nil
	})
	return out, err
}

func denied(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return err
	}
	return nil
}

func readableDir(p string) (bool, error) {
	info, err := os.Stat(p)
	return err == nil && info.IsDir(), denied(err)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
