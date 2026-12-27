package yamlcore

import (
	"bytes"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

func patchFlowMapping(src []byte, path []string, value *yaml.Node, at int, dump dumpFunc) ([]byte, bool) {
	last := len(path) - 1
	mapping, ok := originalMapping(src, path[:last])
	if !ok {
		return nil, false
	}
	l := &layout{src: src}
	open, ok := nodeOffset(src, mapping)
	if !ok || src[open] != '{' {
		return nil, false
	}
	pairs, end, ok := l.flow(mapping, open)
	if !ok {
		return nil, false
	}
	i := findMappingKeyIndex(mapping, path[last])
	if i < 0 {
		text, ok := flowText(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[last]}, value}}, dump)
		if !ok {
			return nil, false
		}
		return insertFlow(src, pairs, span{open + 1, end - 1}, at, text[1:len(text)-1]), true
	}
	if old := mapping.Content[i+1]; len(old.Content) > 0 {
		return l.patchFlowSequence(old, value, dump)
	}
	return l.fillInline(pairs[i/2], mapping.Content[i+1], value, dump)
}

func originalMapping(src []byte, path []string) (*yaml.Node, bool) {
	doc, err := SafeLoad(src)
	if err != nil {
		return nil, false
	}
	mapping := doc.Content[0]
	for _, key := range path {
		i := findMappingKeyIndex(mapping, key)
		if i < 0 {
			return nil, false
		}
		mapping = mapping.Content[i+1]
	}
	return mapping, mapping.Kind == yaml.MappingNode
}

func fillEmptyValue(src []byte, path []string, value *yaml.Node, dump dumpFunc) ([]byte, bool) {
	last := len(path) - 1
	mapping, ok := originalMapping(src, path[:last])
	if !ok || value.Kind == yaml.ScalarNode {
		return nil, false
	}
	i := findMappingKeyIndex(mapping, path[last])
	if i < 0 || !isEmpty(mapping.Content[i+1]) {
		return nil, false
	}
	l := &layout{src: src}
	pairs, ok := l.pairs(mapping, mapping.Column-1)
	if !ok || pairs[i/2].colon < 0 {
		return nil, false
	}
	pair := pairs[i/2]
	if isFlow(value) || len(value.Content) == 0 || len(l.comments(pair.value.start, pair.value.end)) > 0 {
		return l.fillInline(pair, mapping.Content[i+1], value, dump)
	}
	bare := *value
	bare.HeadComment, bare.LineComment, bare.FootComment = "", "", ""
	body, err := renderKeyValue(&yaml.Node{Kind: yaml.ScalarNode, Value: path[last]}, &bare, mapping.Column-1, dump)
	if err != nil {
		return nil, false
	}
	body = matchLineEndings(src, body[bytes.IndexByte(body, '\n')+1:])
	below, old := nextLine(src, pair.colon), pair.value
	if old.start < below {
		below = nextLine(src, max(pair.colon, old.end))
	}
	if src[below-1] != '\n' {
		body = append(matchLineEndings(src, []byte("\n")), body...)
	}
	if old.start > pair.colon+1 && old.start < below {
		old.start--
	}
	rest := span{below, belowKeptLines(src, below, value)}
	switch {
	case old.end == 0:
		return replace(src, rest, string(body)), true
	case old.start < below:
		return replace(replace(src, rest, string(body)), old, ""), true
	}
	return replace(replace(src, old, ""), rest, string(body)), true
}

func isEmpty(n *yaml.Node) bool {
	tag := n.ShortTag()
	return tag == "!!null" || len(n.Content) == 0 && n.Value == "" && (tag == "!!seq" || tag == "!!map")
}

func (l *layout) fillInline(pair element, old, value *yaml.Node, dump dumpFunc) ([]byte, bool) {
	text, ok := flowText(value, dump)
	if !ok {
		return nil, false
	}
	switch {
	case pair.colon < 0:
		return replace(l.src, span{pair.end, pair.end}, ": "+text), true
	case pair.value.end == 0:
		return replace(l.src, span{pair.colon + 1, pair.colon + 1}, " "+text), true
	case old.Kind == value.Kind && len(l.comments(pair.value.start, pair.value.end)) > 0:
		inside := bytes.IndexByte(l.src[pair.value.start:], text[0]) + pair.value.start + 1
		return replace(l.src, span{inside, inside}, text[1:len(text)-1]), true
	}
	return replace(l.src, pair.value, text), true
}

func (l *layout) patchFlowSequence(old, value *yaml.Node, dump dumpFunc) ([]byte, bool) {
	open, ok := nodeOffset(l.src, old)
	if !ok || l.src[open] != '[' || value.Kind != yaml.SequenceNode || len(value.Content) < len(old.Content) {
		return nil, false
	}
	elements, end, ok := l.flow(old, open)
	if !ok {
		return nil, false
	}
	out := l.src
	if added := value.Content[len(old.Content):]; len(added) > 0 {
		text, ok := flowText(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: added}, dump)
		if !ok {
			return nil, false
		}
		out = insertFlow(out, elements, span{open + 1, end - 1}, len(elements), text[1:len(text)-1])
	}
	for i, e := range slices.Backward(elements) {
		if SameValue(old.Content[i], value.Content[i]) {
			continue
		}
		text, ok := flowText(value.Content[i], dump)
		if !ok || len(l.comments(e.start, e.end)) > 0 {
			return nil, false
		}
		out = replace(out, e.span, text)
	}
	return out, true
}

func insertFlow(src []byte, elements []element, inside span, at int, text string) []byte {
	switch {
	case len(elements) == 0:
		if len(bytes.TrimSpace(src[inside.start:inside.end])) == 0 {
			return replace(src, inside, text)
		}
		return replace(src, span{inside.start, inside.start}, text)
	case at == 0:
		return replace(src, span{elements[0].start, elements[0].start}, text+", ")
	}
	previous := elements[at-1]
	if previous.comma < 0 {
		return replace(src, span{previous.end, previous.end}, ", "+text)
	}
	if at < len(elements) {
		text += ","
	}
	return replace(src, span{previous.comma + 1, previous.comma + 1}, " "+text)
}

func replace(src []byte, at span, text string) []byte {
	return slices.Concat(src[:at.start], []byte(text), src[at.end:])
}

func flowText(n *yaml.Node, dump dumpFunc) (string, bool) {
	bare := cloneNode(n)
	bare.HeadComment, bare.LineComment, bare.FootComment = "", "", ""
	setFlow(bare)
	out, err := dump(bare)
	text := strings.TrimRight(string(out), "\n")
	return text, err == nil && text != "" && !strings.Contains(text, "\n")
}

func setFlow(n *yaml.Node) {
	if n.Kind != yaml.ScalarNode {
		n.Style |= yaml.FlowStyle
	}
	for _, child := range n.Content {
		setFlow(child)
	}
}
