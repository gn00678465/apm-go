package yamlcore

import (
	"bytes"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"
)

type SeqOp int

const (
	SeqAdd SeqOp = iota
	SeqRemove
	SeqSet
	SeqTake
)

func SpliceSequenceElement(src []byte, doc *yaml.Node, path []string, op SeqOp, idx int, newNode *yaml.Node) (out []byte, ok bool, err error) {
	switch op {
	case SeqRemove:
		return takeElements(src, doc, path, []int{idx}, nil)
	case SeqTake:
		return takeElements(src, doc, path, []int{idx}, newNode)
	}
	seq, ok := locateSequence(doc, path)
	if !ok || isFlow(seq) {
		return nil, false, nil
	}

	switch op {
	case SeqAdd:
		out, ok, err = spliceAdd(src, seq, newNode)
	case SeqSet:
		out, ok, err = spliceSet(src, seq, idx, newNode)
	default:
		return nil, false, fmt.Errorf("yamlcore: unknown SeqOp %d", op)
	}
	if err != nil || !ok {
		return nil, false, err
	}
	want := cloneNode(doc)
	left, _ := locateSequence(want, path)
	if op == SeqAdd {
		left.Content = append(left.Content, newNode)
	} else {
		left.Content[idx] = newNode
	}
	if !holds(out, want) {
		return nil, false, nil
	}
	return out, true, nil
}

func locateSequence(doc *yaml.Node, path []string) (seq *yaml.Node, ok bool) {
	if len(path) == 0 {
		return nil, false
	}
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, false
	}

	cur := root
	for i, key := range path {
		keyIdx := findMappingKeyIndex(cur, key)
		if keyIdx == -1 || cur.Content[keyIdx].Line == 0 {
			return nil, false
		}
		valNode := cur.Content[keyIdx+1]
		isLast := i == len(path)-1
		if isLast {
			if valNode.Kind != yaml.SequenceNode {
				return nil, false
			}
			return valNode, true
		}
		if valNode.Kind != yaml.MappingNode {
			return nil, false
		}
		cur = valNode
	}
	return nil, false
}

func dashIndent(seq *yaml.Node) int {
	return seq.Column - 1
}

// renderSequenceItem renders item as a single block-sequence entry at the
// given indent (spaces before the "-" marker): "<indent>- key: value\n
// <indent+2>...\n" for a mapping item. It delegates the actual value
// rendering to SafeDump (dumping item as if it were its own document) and
// then prefixes the first rendered line with indent spaces + "- " and every
// continuation line with indent+2 spaces, matching the alignment
// hand-authored apm.yml packages[] entries use.
func renderSequenceItem(item *yaml.Node, indent int) ([]byte, error) {
	bare := *item
	bare.HeadComment = ""
	rendered, err := SafeDump(&bare)
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(rendered), "\n")
	lines := strings.Split(text, "\n")
	var above string
	if item.HeadComment != "" {
		for line := range strings.SplitSeq(item.HeadComment, "\n") {
			above += strings.Repeat(" ", indent) + strings.TrimSpace(line) + "\n"
		}
	}
	dashPrefix := strings.Repeat(" ", indent) + "- "
	contPrefix := strings.Repeat(" ", indent+2)
	for i, l := range lines {
		if l == "" {
			continue
		}
		if i == 0 {
			lines[i] = dashPrefix + l
		} else {
			lines[i] = contPrefix + l
		}
	}
	return []byte(above + strings.Join(lines, "\n") + "\n"), nil
}

func spliceAdd(src []byte, seq *yaml.Node, newNode *yaml.Node) ([]byte, bool, error) {
	if len(seq.Content) == 0 {
		// No existing element to derive the indent/dash style from.
		return nil, false, nil
	}
	if newNode == nil {
		return nil, false, fmt.Errorf("yamlcore: SpliceSequenceElement add requires a non-nil newNode")
	}
	l := &layout{src: src}
	seq = l.untagged(seq)
	indent := dashIndent(seq)
	item, err := renderSequenceItem(newNode, indent)
	if err != nil {
		return nil, false, err
	}
	fragment := matchLineEndings(src, item)

	items, ok := l.items(seq)
	if !ok {
		return nil, false, nil
	}
	insertAt := items[len(items)-1].end

	var buf bytes.Buffer
	buf.Write(src[:insertAt])
	if insertAt == len(src) && insertAt > 0 && src[insertAt-1] != '\n' {
		if usesCRLF(src) {
			buf.WriteString("\r\n")
		} else {
			buf.WriteByte('\n')
		}
	}
	buf.Write(fragment)
	buf.Write(src[insertAt:])
	return buf.Bytes(), true, nil
}

func spliceSet(src []byte, seq *yaml.Node, idx int, newNode *yaml.Node) ([]byte, bool, error) {
	if idx < 0 || idx >= len(seq.Content) {
		return nil, false, fmt.Errorf("yamlcore: sequence index %d out of range (length %d)", idx, len(seq.Content))
	}
	if newNode == nil {
		return nil, false, fmt.Errorf("yamlcore: SpliceSequenceElement set requires a non-nil newNode")
	}
	l := &layout{src: src}
	seq = l.untagged(seq)
	items, ok := l.items(seq)
	if !ok {
		return nil, false, nil
	}
	start, end := lineStart(src, items[idx].value.start), items[idx].end
	inside := l.comments(start, end)
	eachComment(newNode, func(comment *string) {
		*comment = keepLines(*comment, &inside)
	})
	fragment, err := renderSequenceItem(newNode, dashIndent(seq))
	if err != nil {
		return nil, false, err
	}
	fragment = matchLineEndings(src, fragment)

	var buf bytes.Buffer
	buf.Write(src[:start])
	buf.Write(fragment)
	buf.Write(src[end:])
	return buf.Bytes(), true, nil
}
