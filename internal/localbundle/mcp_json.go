package localbundle

import (
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/pack/bundle"
	"go.yaml.in/yaml/v4"
)

func mcpDependencyFromJSON(name string, v bundle.JSONValue) (*manifest.MCPDependency, error) {
	entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		scalarNode("!!str", "name"), scalarNode("!!str", name),
		scalarNode("!!str", "registry"), scalarNode("!!bool", "false"),
	}}
	for _, f := range v.O {
		if !slices.Contains([]string{"name", "registry", "extra"}, f.Key) {
			entry.Content = append(entry.Content, scalarNode("!!str", f.Key), jsonNode(f.Val))
		}
	}
	return manifest.ParseMCPEntry(entry)
}

func jsonNode(v bundle.JSONValue) *yaml.Node {
	switch v.Kind {
	case bundle.KindString:
		return scalarNode("!!str", v.S)
	case bundle.KindBool:
		return scalarNode("!!bool", strconv.FormatBool(v.B))
	case bundle.KindNumber:
		if strings.ContainsAny(v.N.String(), ".eE") {
			return scalarNode("!!float", v.N.String())
		}
		return scalarNode("!!int", v.N.String())
	case bundle.KindArray:
		out := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range v.A {
			out.Content = append(out.Content, jsonNode(item))
		}
		return out
	case bundle.KindObject:
		out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, f := range v.O {
			out.Content = append(out.Content, scalarNode("!!str", f.Key), jsonNode(f.Val))
		}
		return out
	}
	return scalarNode("!!null", "null")
}

func scalarNode(tag, value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value, Style: yaml.TaggedStyle}
}
