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
	return spliceSequenceElement(src, doc, path, op, idx, newNode, SafeDump)
}

func SpliceSequenceElementCompact(src []byte, doc *yaml.Node, path []string, op SeqOp, idx int, newNode *yaml.Node) (out []byte, ok bool, err error) {
	return spliceSequenceElement(src, doc, path, op, idx, newNode, SafeDumpManifest)
}

func spliceSequenceElement(src []byte, doc *yaml.Node, path []string, op SeqOp, idx int, newNode *yaml.Node, dump dumpFunc) (out []byte, ok bool, err error) {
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
		out, ok, err = spliceAdd(src, seq, newNode, dump)
	case SeqSet:
		out, ok, err = spliceSet(src, seq, idx, newNode, dump)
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

func renderSequenceItem(item *yaml.Node, indent int, dump dumpFunc) ([]byte, error) {
	bare := *item
	bare.HeadComment = ""
	rendered, err := dump(&bare)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSuffix(string(rendered), "\n")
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

func spliceAdd(src []byte, seq *yaml.Node, newNode *yaml.Node, dump dumpFunc) ([]byte, bool, error) {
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
	item, err := renderSequenceItem(newNode, indent, dump)
	if err != nil {
		return nil, false, err
	}
	fragment := matchLineEndings(src, item)

	items, ok := l.items(seq)
	if !ok {
		return nil, false, nil
	}
	insertAt := items[len(items)-1].end
	return insertBelow(src, insertAt, seq, newNode, fragment), true, nil
}

func spliceSet(src []byte, seq *yaml.Node, idx int, newNode *yaml.Node, dump dumpFunc) ([]byte, bool, error) {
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
	rest := belowKeptLines(src, end, newNode)
	inside := l.comments(start, end)
	for _, child := range newNode.Content {
		eachComment(child, func(comment *string) {
			*comment = keepLines(*comment, &inside)
		})
	}
	newNode.LineComment = keepLines(newNode.LineComment, &inside)
	newNode.FootComment = keepLines(newNode.FootComment, &inside)
	newNode.HeadComment = keepLines(newNode.HeadComment, &inside)
	fragment, err := renderSequenceItem(newNode, dashIndent(seq), dump)
	if err != nil {
		return nil, false, err
	}
	fragment = matchLineEndings(src, fragment)

	var buf bytes.Buffer
	buf.Write(src[:start])
	buf.Write(fragment)
	buf.Write(src[rest:])
	return buf.Bytes(), true, nil
}
