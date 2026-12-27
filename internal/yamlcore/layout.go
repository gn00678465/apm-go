package yamlcore

import (
	"bytes"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

type span struct {
	start, end int
}

type element struct {
	span
	colon, comma int
	value        span
}

type layout struct {
	src     []byte
	scalars []span
}

func (l *layout) node(n *yaml.Node, indent int) (s span, ok bool) {
	tagged := n.Style&yaml.TaggedStyle != 0
	quoted := n.Style & (yaml.SingleQuotedStyle | yaml.DoubleQuotedStyle | yaml.LiteralStyle | yaml.FoldedStyle)
	if n.Kind == yaml.ScalarNode && n.Value == "" && quoted == 0 && !tagged {
		return span{}, true
	}
	at, ok := nodeOffset(l.src, n)
	if !ok {
		return span{}, false
	}
	s = span{at, at}
	if tagged {
		s.end = tagEnd(l.src, at)
		if n.Kind == yaml.ScalarNode && n.Value == "" && quoted == 0 {
			return s, true
		}
		at = l.gap(s.end)
		n = l.untagged(n)
	}
	switch {
	case n.Kind == yaml.ScalarNode:
		s.end, ok = scalarEnd(l.src, n, at, indent)
		l.scalars = append(l.scalars, span{at, s.end})
	case isFlow(n):
		_, s.end, ok = l.flow(n, at)
	case n.Kind == yaml.MappingNode:
		var pairs []element
		if pairs, ok = l.pairs(n, n.Column-1); ok && len(pairs) > 0 {
			s.end = pairs[len(pairs)-1].end
		}
	default:
		var items []element
		if items, ok = l.items(n); ok && len(items) > 0 {
			s.end = items[len(items)-1].value.end
		}
	}
	return s, ok
}

func tagEnd(src []byte, at int) int {
	verbatim := bytes.HasPrefix(src[at:], []byte("!<"))
	for at < len(src) && !isBlank(src[at]) && breakWidth(src, at) == 0 && (verbatim || bytes.IndexByte([]byte(",]}"), src[at]) < 0) {
		if at++; verbatim && src[at-1] == '>' {
			break
		}
	}
	return at
}

func (l *layout) untagged(n *yaml.Node) *yaml.Node {
	at, ok := nodeOffset(l.src, n)
	if !ok || n.Style&yaml.TaggedStyle == 0 {
		return n
	}
	at = l.gap(tagEnd(l.src, at))
	c := *n
	c.Style &^= yaml.TaggedStyle
	c.Line = lineNumber(l.src, at)
	c.Column = utf8.RuneCount(l.src[lineStart(l.src, at):at]) + 1
	return &c
}

func (l *layout) settleTagComments(n *yaml.Node) {
	for i := 1; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		key, value := n.Content[i-1], n.Content[i]
		if value.Style&yaml.TaggedStyle == 0 || isFlow(value) || len(value.Content) == 0 {
			continue
		}
		at, ok := nodeOffset(l.src, value)
		if !ok {
			continue
		}
		comment := string(bytes.TrimSpace(l.src[tagEnd(l.src, at):lineEnd(l.src, at)]))
		first := value.Content[0]
		for len(first.Content) > 0 {
			first = first.Content[0]
		}
		if rest, found := strings.CutPrefix(first.LineComment, comment); found && comment != "" {
			key.LineComment, first.LineComment = comment, strings.TrimPrefix(rest, "\n")
		}
	}
	for _, child := range n.Content {
		l.settleTagComments(child)
	}
}

func scalarEnd(src []byte, n *yaml.Node, at, indent int) (end int, ok bool) {
	switch {
	case at >= len(src):
		return 0, false
	case n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0:
		width := quotedWidth(src[at:])
		return at + width, width > 0
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		return blockScalarEnd(src, at, indent), true
	}
	for _, c := range []byte(n.Value) {
		if isBlank(c) {
			continue
		}
		for at < len(src) && isBlank(src[at]) {
			at++
		}
		if at == len(src) || src[at] != c {
			return 0, false
		}
		at++
	}
	return at, true
}

func blockScalarEnd(src []byte, at, indent int) int {
	header, _, _ := strings.Cut(string(src[at:lineEnd(src, at)]), "#")
	end := at + len(strings.TrimRight(header, " \t\r"))
	width := 0
	if i := strings.IndexAny(header, "123456789"); i >= 0 {
		width, _ = strconv.Atoi(header[i : i+1])
		width += max(indent, 0)
	}
	for line := nextLine(src, at); line < len(src); line = nextLine(src, line) {
		text := src[line:lineEnd(src, line)]
		in := len(text) - len(bytes.TrimLeft(text, " "))
		if len(bytes.TrimSpace(text)) == 0 {
			continue
		}
		if width == 0 {
			width = max(in, indent+1)
		}
		if in < width {
			break
		}
		end = line + len(text)
	}
	return end
}

func (l *layout) flow(n *yaml.Node, at int) (elements []element, end int, ok bool) {
	if n.Kind == yaml.MappingNode && len(n.Content) > 0 {
		first, ok := nodeOffset(l.src, n.Content[0])
		if at >= len(l.src) || l.src[at] != '{' || ok && first == at {
			pairs, ok := l.pairs(n, at)
			if !ok {
				return nil, 0, false
			}
			return nil, pairs[0].end, true
		}
	}
	closing := byte('}')
	if n.Kind == yaml.SequenceNode {
		closing = ']'
	}
	if at++; n.Kind == yaml.SequenceNode {
		for _, child := range n.Content {
			value, ok := l.node(child, 0)
			if !ok || value.end == 0 {
				return nil, 0, false
			}
			elements = append(elements, element{span: value, colon: -1, value: value})
		}
	} else if elements, ok = l.pairs(n, 0); !ok {
		return nil, 0, false
	}
	for i := range elements {
		e := &elements[i]
		e.start, e.comma = l.gap(at), -1
		at = l.gap(e.end)
		if at < len(l.src) && l.src[at] == ',' {
			e.comma = at
			at++
		} else if i < len(elements)-1 {
			return nil, 0, false
		}
	}
	at = l.gap(at)
	if at >= len(l.src) || l.src[at] != closing {
		return nil, 0, false
	}
	return elements, at + 1, true
}

func (l *layout) pairs(n *yaml.Node, indent int) (pairs []element, ok bool) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, ok := l.node(n.Content[i], indent)
		if !ok || key.end == 0 {
			return nil, false
		}
		p := element{span: key, colon: -1, comma: -1}
		if at := l.gap(key.end); at < len(l.src) && l.src[at] == ':' {
			p.colon, p.end = at, at+1
		}
		if p.value, ok = l.node(n.Content[i+1], indent); !ok {
			return nil, false
		}
		p.end = max(p.end, p.value.end)
		pairs = append(pairs, p)
	}
	return pairs, true
}

func (l *layout) items(seq *yaml.Node) (items []element, ok bool) {
	indent := dashIndent(seq)
	line, floor := lineStartOffset(l.src, seq.Line), 0
	for i, child := range seq.Content {
		dash := line + indent
		if dash >= len(l.src) || l.src[dash] != '-' {
			return nil, false
		}
		start := dash
		if len(bytes.TrimSpace(l.src[line:dash])) == 0 {
			start = commentAbove(l.src, line, floor, math.MaxInt)
		} else if i > 0 {
			return nil, false
		}
		value, ok := l.node(child, indent)
		if !ok {
			return nil, false
		}
		value.start = dash
		value.end = max(value.end, dash+1)
		item := element{span: span{start, nextLine(l.src, value.end)}, colon: -1, comma: -1, value: value}
		for item.end < len(l.src) {
			comment := l.src[item.end:lineEnd(l.src, item.end)]
			text := bytes.TrimLeft(comment, " \t")
			if len(text) == 0 || text[0] != '#' || len(comment)-len(text) <= indent {
				break
			}
			item.end = nextLine(l.src, item.end)
		}
		items = append(items, item)
		floor = item.end
		line = lineStart(l.src, l.gap(value.end))
	}
	return items, true
}

func (l *layout) gap(at int) int {
	for at < len(l.src) {
		switch {
		case isBlank(l.src[at]):
			at++
		case breakWidth(l.src, at) > 0:
			at += breakWidth(l.src, at)
		case l.src[at] == '#':
			at = lineEnd(l.src, at)
		default:
			return at
		}
	}
	return at
}

func (l *layout) comments(from, to int) (comments []string) {
	for at := from; at < to; at++ {
		if i := slices.IndexFunc(l.scalars, func(s span) bool { return s.start <= at && at < s.end }); i >= 0 {
			at = l.scalars[i].end - 1
			if header := lineEnd(l.src, l.scalars[i].start); bytes.IndexByte([]byte("|>"), l.src[l.scalars[i].start]) >= 0 {
				if _, comment, found := strings.Cut(string(l.src[l.scalars[i].start:header]), "#"); found {
					comments = append(comments, "#"+strings.TrimRight(comment, " \t\r"))
				}
			}
		} else if l.src[at] == '#' {
			end := lineEnd(l.src, at)
			comments = append(comments, string(bytes.TrimSpace(l.src[at:end])))
			at = end
		}
	}
	return comments
}

func commentAbove(src []byte, line, floor, indent int) int {
	for line > floor {
		above := lineStart(src, line-1)
		text := bytes.TrimLeft(src[above:line], " \t")
		if above < floor || text[0] != '#' || line-above-len(text) > indent {
			break
		}
		line = above
	}
	return line
}

func isBlank(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func lineStart(src []byte, at int) int {
	for start := at; start > 0; start-- {
		for width := 1; width <= min(start, 3); width++ {
			if breakWidth(src, start-width) == width {
				return start
			}
		}
	}
	return 0
}

func lineEnd(src []byte, at int) int {
	for at < len(src) && breakWidth(src, at) == 0 {
		at++
	}
	return at
}

func nextLine(src []byte, at int) int {
	end := lineEnd(src, at)
	return end + breakWidth(src, end)
}

func lineNumber(src []byte, at int) int {
	line := 1
	for i := 0; i < at; i++ {
		if breakWidth(src, i) > 0 {
			line++
		}
	}
	return line
}

func breakWidth(src []byte, at int) int {
	switch {
	case at >= len(src):
		return 0
	case src[at] == '\n':
		return 1
	case src[at] == '\r':
		if at+1 < len(src) && src[at+1] == '\n' {
			return 0
		}
		return 1
	case src[at] < 0x80:
		return 0
	case bytes.HasPrefix(src[at:], []byte("\u0085")):
		return 2
	case bytes.HasPrefix(src[at:], []byte("\u2028")), bytes.HasPrefix(src[at:], []byte("\u2029")):
		return 3
	}
	return 0
}
