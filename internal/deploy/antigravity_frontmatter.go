package deploy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/apm-go/apm/internal/yamlcore"
	"go.yaml.in/yaml/v4"
)

const agyAgentSkipped = "Antigravity CLI will not load this agent."

func antigravityAgentNotes(deployed, file, pkg string) []CommandNote {
	content, err := os.ReadFile(deployed)
	if err != nil || !utf8.Valid(content) {
		return nil
	}
	return antigravityNotesOf(content, file, pkg)
}

func antigravityNotesOf(content []byte, file, pkg string) []CommandNote {
	id := printableASCII(file)
	if pkg != "" {
		id = printableASCII(pkg) + "/" + id
	}
	var text string
	block, found := agyFrontmatter(content)
	if !found {
		text = fmt.Sprintf("Antigravity agent '%s' has no frontmatter; %s "+
			"Fix: start the file with frontmatter that sets 'name' and 'description'.", id, agyAgentSkipped)
	} else {
		hasName, hasDesc, ok := agyAgentFields(block)
		switch {
		case !ok || hasName && hasDesc:
			return nil
		case !hasName && !hasDesc:
			text = fmt.Sprintf("Antigravity agent '%s' has no name or description in its frontmatter; %s "+
				"Fix: add 'name' and 'description' to the frontmatter.", id, agyAgentSkipped)
		case !hasName:
			text = fmt.Sprintf("Antigravity agent '%s' has no name in its frontmatter; %s "+
				"Fix: add 'name' to the frontmatter.", id, agyAgentSkipped)
		default:
			text = fmt.Sprintf("Antigravity agent '%s' has no description in its frontmatter; %s "+
				"Fix: add 'description' to the frontmatter.", id, agyAgentSkipped)
		}
	}
	return []CommandNote{{Package: printableASCII(pkg), Text: text, phase: phaseAgents}}
}

func agyFrontmatter(content []byte) ([]byte, bool) {
	text := strings.TrimSpace(strings.TrimPrefix(string(content), "\ufeff"))
	if !strings.HasPrefix(text, "---") {
		return nil, false
	}
	lines := strings.Split(text, "\n")
	open := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "---" })
	if open < 0 {
		return nil, false
	}
	lines = lines[open:]
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "---" {
			continue
		}
		block := strings.Join(lines[1:i], "\n")
		if strings.TrimSpace(block) == "" {
			return nil, false
		}
		return []byte(block), true
	}
	return nil, false
}

func agyAgentFields(block []byte) (hasName, hasDesc, ok bool) {
	doc, err := yamlcore.SafeLoad(block)
	if errors.Is(err, io.EOF) {
		return false, false, true
	}
	if err != nil || len(doc.Content) == 0 {
		return false, false, false
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return false, false, true
	}
	if root.Kind != yaml.MappingNode {
		return false, false, false
	}
	type keyID struct {
		kind  yaml.Kind
		value string
	}
	seen := map[keyID]bool{}
	for i := 0; i < len(root.Content); i += 2 {
		id := keyID{root.Content[i].Kind, root.Content[i].Value}
		if seen[id] {
			return false, false, false
		}
		seen[id] = true
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, val := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Value != "name" && key.Value != "description" {
			continue
		}
		if val.Kind != yaml.ScalarNode {
			return false, false, false
		}
		set := val.Tag != "!!null" && val.Value != ""
		if val.Value == "\n" {
			if v, found := valueWithoutFinalBlankLine(block, key.Value); found && v == "" {
				set = false
			}
		}
		if key.Value == "name" {
			hasName = set
		} else {
			hasDesc = set
		}
	}
	return hasName, hasDesc, true
}

func valueWithoutFinalBlankLine(block []byte, name string) (string, bool) {
	cut := strings.LastIndexByte(string(block), '\n')
	if cut < 0 || cut+1 == len(block) || strings.Trim(string(block[cut+1:]), " ") != "" {
		return "", false
	}
	doc, err := yamlcore.SafeLoad(block[:cut+1])
	if err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return "", false
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if key := root.Content[i]; key.Kind == yaml.ScalarNode && key.Value == name {
			return root.Content[i+1].Value, true
		}
	}
	return "", false
}
