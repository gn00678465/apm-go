package manifest

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

type MCPField struct {
	Name  string
	Value *yaml.Node
}

var mcpFieldAliases = map[string]string{
	"name": "name", "transport": "transport", "type": "transport", "command": "command", "args": "args", "env": "env", "url": "url",
	"headers": "headers", "registry": "registry", "version": "version", "enabled": "enabled", "extra": "extra",
	"id": "", "environment": "env", "serverUrl": "url", "httpUrl": "url",
	"http_headers": "headers", "env_http_headers": "headers", "bearer_token_env_var": "headers",
}

func MCPFieldAlias(name string) (modeled string, reserved bool) {
	modeled, reserved = mcpFieldAliases[name]
	return modeled, reserved
}

func (m *MCPDependency) Field(name string) *yaml.Node {
	for _, f := range m.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

func (m *MCPDependency) setField(name string, value *yaml.Node) {
	field := MCPField{name, pyyaml11Value(value)}
	if i := slices.IndexFunc(m.Fields, func(f MCPField) bool { return f.Name == name }); i >= 0 {
		m.Fields[i] = field
		return
	}
	m.Fields = append(m.Fields, field)
}

func (m *MCPDependency) checkFields() error {
	cwd := m.Field("cwd")
	if cwd == nil {
		return nil
	}
	if cwd.Kind != yaml.ScalarNode || cwd.Tag != "!!str" {
		return fmt.Errorf("MCP server %q: 'cwd' must be a string, not %s", m.Name, NodeKind(cwd))
	}
	if slices.Contains(strings.FieldsFunc(cwd.Value, func(r rune) bool { return r == '/' || r == '\\' }), "..") {
		return fmt.Errorf("MCP server %q: 'cwd' must not contain a '..' part", m.Name)
	}
	return nil
}

func NodeKind(n *yaml.Node) string {
	switch n.Kind {
	case yaml.SequenceNode:
		return "a list"
	case yaml.MappingNode:
		return "a mapping"
	}
	switch n.ShortTag() {
	case "!!int", "!!float":
		return "a number"
	case "!!bool":
		return "a boolean"
	case "!!null":
		return "null"
	}
	return "a string"
}

func mcpEntryLabel(entry *yaml.Node) string {
	for i := 0; i+1 < len(entry.Content); i += 2 {
		if entry.Content[i].Value == "name" {
			if entry.Content[i+1].ShortTag() == "!!null" {
				return ""
			}
			return entry.Content[i+1].Value
		}
	}
	return ""
}

func stringMap(field string, v *yaml.Node) (map[string]string, []string, error) {
	if v.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("'%s' must be a mapping, not %s", field, NodeKind(v))
	}
	out := map[string]string{}
	var order []string
	for i := 0; i+1 < len(v.Content); i += 2 {
		key, value := v.Content[i].Value, v.Content[i+1]
		if value.Kind != yaml.ScalarNode {
			return nil, nil, fmt.Errorf("'%s' value of %q must be a string, not %s", field, key, NodeKind(value))
		}
		if value.ShortTag() == "!!null" {
			continue
		}
		out[key] = value.Value
		order = append(order, key)
	}
	return out, order, nil
}

func stringList(field string, v *yaml.Node) ([]string, error) {
	if v.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("'%s' must be a list, not %s", field, NodeKind(v))
	}
	out := []string{}
	for i, item := range v.Content {
		if item.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("'%s' item %d must be a string, not %s", field, i+1, NodeKind(item))
		}
		out = append(out, item.Value)
	}
	return out, nil
}
