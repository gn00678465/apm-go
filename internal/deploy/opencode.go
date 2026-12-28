package deploy

import "fmt"

type opencodeAdapter struct{}

func (a *opencodeAdapter) Name() string { return "opencode" }

func (a *opencodeAdapter) DeployRoots() []string { return []string{".opencode/", ".agents/"} }

func (a *opencodeAdapter) SupportedTypes() []PrimitiveType {
	return []PrimitiveType{TypeAgents, TypeCommands, TypeSkills, TypePrompts}
}

func (a *opencodeAdapter) filePath(p Primitive) string {
	if p.Type == TypeAgents {
		return fmt.Sprintf(".opencode/agents/%s.md", p.Name)
	}
	return a.commandPath(p.Name)
}

func (a *opencodeAdapter) commandPath(name string) string {
	return fmt.Sprintf(".opencode/commands/%s.md", name)
}

func (a *opencodeAdapter) skillRoot(Primitive) string {
	return sharedSkillRoot
}

func (a *opencodeAdapter) DeployPrimitive(p Primitive, projectDir string) ([]string, error) {
	switch p.Type {
	case TypeSkills:
		return deploySkillTo(p, projectDir, a.skillRoot(p))
	case TypeAgents:
		return deployFileToPath(p, a.filePath(p), projectDir)
	case TypeCommands:
		return deployFileToPath(p, a.filePath(p), projectDir)
	case TypePrompts:
		files, _, err := deployPromptCommand(p, projectDir, a.filePath(p), a.Name())
		return files, err
	default:
		return nil, nil
	}
}
