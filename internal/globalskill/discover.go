package globalskill

import (
	"cmp"
	"io/fs"
	"os"
	"path"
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
	return openedPackage{res: FetchResult{Dir: root}}.discover(src, declared...)
}

func (p openedPackage) discover(src Source, declared ...string) []SkillCandidate {
	var tree fs.FS = os.DirFS(p.res.Dir)
	if p.root != nil {
		tree = p.root.FS()
		if src.Subpath != "" {
			var err error
			tree, err = fs.Sub(tree, src.Subpath)
			if err != nil {
				return nil
			}
		}
	}
	isSkill := func(sub string) bool {
		name := path.Join(sub, "SKILL.md")
		if p.root == nil {
			if _, err := archive.ResolveIn(p.res.Dir, name); err != nil {
				return false
			}
		}
		info, err := fs.Stat(tree, name)
		return err == nil && info.Mode().IsRegular()
	}
	var out []SkillCandidate
	if isSkill("") {
		name, _ := SkillNameFromSource(src)
		out = append(out, SkillCandidate{Name: name, IsRoot: true})
	}
	seen := map[string]bool{}
	for _, dir := range []string{".apm/skills", "skills", ""} {
		entries, err := fs.ReadDir(tree, path.Join(".", dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || dir == "" && strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := path.Join(dir, e.Name())
			if !seen[sub] && isSkill(sub) {
				seen[sub] = true
				out = append(out, SkillCandidate{Name: e.Name(), Subpath: sub})
			}
		}
	}
	for _, sub := range declared {
		if sub != "." && !seen[sub] && isSkill(sub) {
			seen[sub] = true
			out = append(out, SkillCandidate{Name: path.Base(sub), Subpath: sub})
		}
	}
	slices.SortStableFunc(out, func(a, b SkillCandidate) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Subpath, b.Subpath))
	})
	return out
}
