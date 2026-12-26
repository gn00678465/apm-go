package globalskill

import (
	"cmp"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
)

type SkillCandidate struct {
	Name    string
	Subpath string
	IsRoot  bool
}

func DiscoverPackageSkills(root string, src Source, declared ...string) []SkillCandidate {
	var out []SkillCandidate
	if isPackageSkill(root, "") {
		name, _ := SkillNameFromSource(src)
		out = append(out, SkillCandidate{Name: name, IsRoot: true})
	}
	seen := map[string]bool{}
	for _, dir := range []string{".apm/skills", "skills", ""} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || dir == "" && strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := path.Join(dir, e.Name())
			if !seen[sub] && isPackageSkill(root, sub) {
				seen[sub] = true
				out = append(out, SkillCandidate{Name: e.Name(), Subpath: sub})
			}
		}
	}
	for _, sub := range declared {
		if sub != "." && !seen[sub] && isPackageSkill(root, sub) {
			seen[sub] = true
			out = append(out, SkillCandidate{Name: path.Base(sub), Subpath: sub})
		}
	}
	slices.SortStableFunc(out, func(a, b SkillCandidate) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Subpath, b.Subpath))
	})
	return out
}

func isPackageSkill(root, sub string) bool {
	rel, err := archive.ResolveIn(root, path.Join(sub, "SKILL.md"))
	if err != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil && info.Mode().IsRegular()
}
