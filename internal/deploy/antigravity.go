package deploy

import (
	"fmt"
	"path"
)

type antigravityAdapter struct{}

func (a *antigravityAdapter) Name() string { return "antigravity" }

func (a *antigravityAdapter) DeployRoots() []string { return []string{".agents/"} }

func (a *antigravityAdapter) SupportedTypes() []PrimitiveType {
	return []PrimitiveType{TypeInstructions, TypeAgents, TypeSkills, TypeHooks}
}

func (a *antigravityAdapter) checkInstruction(p Primitive, deployDir string) error {
	return checkFileDest(antigravityRulePath(p), deployDir)
}

func antigravityRulePath(p Primitive) string {
	if p.DepKey == "" {
		return fmt.Sprintf(".agents/rules/%s.md", p.Name)
	}
	return path.Join(antigravityBundleDir(p.DepKey), "rules", p.Name+".md")
}

func (a *antigravityAdapter) filePath(p Primitive) string {
	switch {
	case p.Type != TypeAgents:
		return ""
	case p.DepKey == "":
		return fmt.Sprintf(".agents/agents/%s/agent.md", p.Name)
	}
	return path.Join(antigravityBundleDir(p.DepKey), "agents", p.Name, "agent.md")
}

func (a *antigravityAdapter) skillRoot(p Primitive) string {
	if p.DepKey == "" {
		return sharedSkillRoot
	}
	return path.Join(antigravityBundleDir(p.DepKey), "skills")
}

func (a *antigravityAdapter) DeployPrimitive(p Primitive, projectDir string) ([]string, error) {
	switch p.Type {
	case TypeSkills:
		return deploySkillTo(p, projectDir, a.skillRoot(p))
	case TypeInstructions:
		return deployRule(p, projectDir, antigravityRulePath(p), antigravityRule)
	case TypeAgents:
		return deployFileToPath(p, a.filePath(p), projectDir)
	default:
		return nil, nil
	}
}
