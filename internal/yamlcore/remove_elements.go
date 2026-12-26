package yamlcore

import (
	"bytes"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v4"
)

func RemoveSequenceElements(src []byte, doc *yaml.Node, path []string, indices []int) (out []byte, ok bool, err error) {
	return takeElements(src, doc, path, indices, nil)
}

func takeElements(src []byte, doc *yaml.Node, path []string, indices []int, taken *yaml.Node) ([]byte, bool, error) {
	seq, ok := locateSequence(doc, path)
	if !ok {
		return nil, false, nil
	}
	indices = slices.Compact(slices.Sorted(slices.Values(indices)))
	for _, idx := range indices {
		if idx < 0 || idx >= len(seq.Content) {
			return nil, false, fmt.Errorf("yamlcore: sequence index %d out of range (length %d)", idx, len(seq.Content))
		}
	}
	out := src
	if isFlow(seq) {
		left := *seq
		left.Content = slices.Clone(seq.Content)
		for _, idx := range slices.Backward(indices) {
			if out, ok = takeFlowElement(out, seq, idx, taken); !ok {
				return RebuildSequenceValueDropping(src, doc, path, indices)
			}
			left.Content = slices.Delete(left.Content, idx, idx+1)
		}
		if !holdsSequence(out, path, &left) {
			return RebuildSequenceValueDropping(src, doc, path, indices)
		}
		return out, true, nil
	}
	for _, idx := range slices.Backward(indices) {
		out = takeBlockElement(out, seq, idx, taken)
	}
	if len(indices) < len(seq.Content) {
		return out, true, nil
	}
	return emptySequence(out, path)
}

func isFlow(seq *yaml.Node) bool {
	return seq.Style&yaml.FlowStyle != 0
}

func holdsSequence(src []byte, path []string, want *yaml.Node) bool {
	doc, err := SafeLoad(src)
	if err != nil {
		return false
	}
	seq, ok := locateSequence(doc, path)
	return ok && SameValue(seq, want)
}

func SameValue(a, b *yaml.Node) bool {
	return a.Kind == b.Kind && a.ShortTag() == b.ShortTag() && a.Value == b.Value && slices.EqualFunc(a.Content, b.Content, SameValue)
}

func emptySequence(src []byte, path []string) ([]byte, bool, error) {
	doc, err := SafeLoad(src)
	if err != nil {
		return nil, false, err
	}
	cur := doc.Content[0]
	for i, key := range path {
		at := findMappingKeyIndex(cur, key)
		if at == -1 {
			return nil, false, nil
		}
		if i == len(path)-1 {
			cur.Content[at+1] = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
			break
		}
		cur = cur.Content[at+1]
	}
	return PatchMappingPath(src, doc, path)
}

func takeBlockElement(src []byte, seq *yaml.Node, idx int, taken *yaml.Node) []byte {
	start, comment := commentAbove(src, dashLine(src, seq, idx), indentLimit(idx, dashIndent(seq)))
	end := elementContentEnd(src, seq, idx)
	if taken != nil {
		taken.HeadComment = comment
		dropCommentsOutside(taken, src[start:end])
	}
	return slices.Concat(src[:start], src[end:])
}

type flowElement struct {
	start, end, comma int
}

func takeFlowElement(src []byte, seq *yaml.Node, idx int, taken *yaml.Node) ([]byte, bool) {
	open, ok := nodeOffset(src, seq)
	if !ok || src[open] != '[' {
		return nil, false
	}
	elements, closing, ok := flowElements(src, open)
	if !ok || idx >= len(elements) {
		return nil, false
	}
	e := elements[idx]
	lineStart := bytes.LastIndexByte(src[:e.start], '\n') + 1
	lineEnd := len(src)
	if i := bytes.IndexByte(src[e.end:], '\n'); i >= 0 {
		lineEnd = e.end + i
	}
	after := idx > 0 && elements[idx-1].end > lineStart
	before := idx+1 < len(elements) && elements[idx+1].start < lineEnd

	comment, kept := "", ""
	from, to := e.start, e.end
	switch {
	case after && e.comma >= 0:
		from, to = elements[idx-1].comma+1, e.comma+1
	case after:
		from = elements[idx-1].comma
	case before:
		to = elements[idx+1].start
	default:
		if e.comma >= 0 && e.comma < lineEnd {
			to = e.comma + 1
		}
		rest := bytes.TrimSpace(src[to:lineEnd])
		toLineEnd := len(rest) == 0 || rest[0] == '#'
		if toLineEnd {
			to = lineEnd - len(src[to:lineEnd]) + len(bytes.TrimRight(src[to:lineEnd], "\r"))
		}
		if indent := src[lineStart:e.start]; len(bytes.TrimSpace(indent)) == 0 {
			line := bytes.Count(src[:e.start], []byte("\n")) + 1
			from, comment = commentAbove(src, line, indentLimit(0, 0))
			if toLineEnd {
				to = min(lineEnd+1, len(src))
			} else {
				kept = string(indent)
			}
		}
	}
	if taken != nil {
		taken.HeadComment = comment
		dropCommentsOutside(taken, src[from:to])
	}
	if len(elements) == 1 && len(bytes.TrimSpace(slices.Concat(src[open+1:from], src[to:closing]))) == 0 {
		from, to, kept = open+1, closing, ""
	}
	return slices.Concat(src[:from], []byte(kept), src[to:]), true
}

func flowElements(src []byte, open int) (elements []flowElement, closing int, ok bool) {
	cur := flowElement{start: -1, comma: -1}
	depth, valueStart, afterJSON := 0, true, false
	for i := open + 1; i < len(src); i++ {
		c := src[i]
		switch {
		case bytes.IndexByte([]byte(" \t\r\n"), c) >= 0:
			continue
		case c == '#' && bytes.IndexByte([]byte(" \t\r\n"), src[i-1]) >= 0:
			for i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
			continue
		case c == ',' && depth == 0:
			cur.comma = i
			elements = append(elements, cur)
			cur = flowElement{start: -1, comma: -1}
			valueStart, afterJSON = true, false
			continue
		case c == ']' && depth == 0:
			if cur.start >= 0 {
				elements = append(elements, cur)
			}
			return elements, i, true
		}
		if cur.start < 0 {
			cur.start = i
		}
		switch {
		case (c == '\'' || c == '"') && valueStart:
			width := quotedWidth(src[i:])
			if width == 0 {
				return nil, 0, false
			}
			i += width - 1
			valueStart, afterJSON = false, true
		case c == '[' || c == '{':
			depth++
			valueStart, afterJSON = true, false
		case c == ']' || c == '}':
			depth--
			valueStart, afterJSON = false, true
		case c == ',':
			valueStart, afterJSON = true, false
		case c == ':' && (afterJSON || i+1 < len(src) && bytes.IndexByte([]byte(" \t\r\n,[]{}"), src[i+1]) >= 0):
			valueStart, afterJSON = true, false
		default:
			valueStart, afterJSON = false, false
		}
		cur.end = i + 1
	}
	return nil, 0, false
}
