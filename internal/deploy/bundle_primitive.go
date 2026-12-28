package deploy

import (
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

type filePlacer interface {
	filePath(p Primitive) string
}

type BundlePrimitive struct {
	Rel    string
	target string
	file   string
	prim   Primitive
}

func BundlePrimitiveOf(target, rel string) (p BundlePrimitive, ok bool) {
	kind, below, _ := strings.Cut(rel, "/")
	dir, file := path.Split(below)
	p = BundlePrimitive{target: target, file: file}
	switch kind {
	case "agents":
		p.prim = Primitive{Type: TypeAgents, Name: extractAgentName(file)}
	case "commands":
		p.prim = Primitive{Type: TypePrompts, Name: extractPromptName(pluginCommandPromptName(file))}
	}
	if p.prim.Name == "" {
		return p, false
	}
	p.prim.Name = dir + p.prim.Name
	if placer, takes := Adapters[target].(filePlacer); takes {
		p.Rel = placer.filePath(p.prim)
	}
	return p, true
}

func (p BundlePrimitive) Render(content []byte, pkg string) ([]byte, []CommandNote, error) {
	name := path.Base(p.prim.Name)
	_, commander := Adapters[p.target].(promptCommander)
	var notes []CommandNote
	var err error
	switch {
	case p.prim.Type == TypePrompts && isWorkflow(content):
		return nil, nil, errors.New("it is a Copilot App workflow, which no target takes")
	case p.prim.Type == TypePrompts && commander:
		if err := checkCommandName(p.prim.Name); err != nil {
			return nil, nil, err
		}
		content, notes, err = convertPromptToCommand(name, p.target, content, nil)
	case p.target == "codex":
		content = codexAgentOf(content, name).bytes()
	case utf8.Valid(content):
		content = oracleText(content)
		switch p.target {
		case "opencode":
			notes = opencodeNotesOf(content, p.file, pkg)
		case "antigravity":
			notes = antigravityNotesOf(content, p.file, pkg)
		}
	}
	for i := range notes {
		notes[i].Package = pkg
	}
	return content, notes, err
}
