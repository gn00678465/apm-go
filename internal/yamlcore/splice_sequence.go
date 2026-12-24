package yamlcore

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// SeqOp identifies which element-level edit SpliceSequenceElement performs.
type SeqOp int

const (
	// SeqAdd inserts newNode as a new element at the tail of the sequence.
	// idx is ignored.
	SeqAdd SeqOp = iota
	// SeqRemove deletes the element at idx. newNode is ignored.
	SeqRemove
	// SeqSet replaces the element at idx with newNode.
	SeqSet
	SeqTake
)

// SpliceSequenceElement performs a surgical, element-level edit (add/
// remove/set) of a block-style YAML sequence located at the dotted mapping
// key path within doc (e.g. []string{"marketplace", "packages"}), splicing
// the change into the original src bytes so every other byte of src is
// preserved verbatim -- including hand-authored comments and formatting on
// every untouched element, per-element inline/leading comments, and any
// unrelated content elsewhere in the document.
//
// This is deliberately narrower than yamlcore.PatchMappingPath, which only
// knows how to replace an entire mapping key's value span: PatchMappingPath
// re-serializing marketplace.packages as a whole would rewrite every
// existing entry's hand formatting, which `apm marketplace package
// add/remove/set` must not do (see design.md's "陣列元素編輯策略").
// SpliceSequenceElement instead locates the byte span of just the one
// element being touched, using each element node's parsed Line/Column.
//
// doc must be the unmutated *yaml.Node tree produced by SafeLoad(src) --
// unlike PatchMappingPath, callers must NOT pre-append newNode into the
// sequence's Content themselves; SpliceSequenceElement renders newNode
// itself (via SafeDump) when splicing it in.
//
// Returns ok=false (with err=nil) when the located value is not a
// block-style sequence (flow style, wrong node kind, or the path does not
// resolve at all) -- callers must fall back to a full-value replace (e.g.
// PatchMappingPath replacing the whole sequence, with a warning about lost
// formatting) rather than a full-document re-encode. An out-of-range idx
// for Remove/Set, or a nil newNode for Add/Set, is caller misuse and
// returns a non-nil error instead.
func SpliceSequenceElement(src []byte, doc *yaml.Node, path []string, op SeqOp, idx int, newNode *yaml.Node) (out []byte, ok bool, err error) {
	seq, ok := locateSequence(doc, path)
	if !ok {
		return nil, false, nil
	}

	switch op {
	case SeqAdd:
		return spliceAdd(src, seq, newNode)
	case SeqRemove:
		return spliceRemove(src, seq, idx)
	case SeqSet:
		return spliceSet(src, seq, idx, newNode)
	case SeqTake:
		return spliceTake(src, seq, idx, newNode)
	default:
		return nil, false, fmt.Errorf("yamlcore: unknown SeqOp %d", op)
	}
}

// locateSequence walks doc via path the same way PatchMappingPath does
// (every segment except the last must step through a block mapping key),
// resolving the final segment to a node that must be a block-style
// (non-flow) SequenceNode. It returns that sequence node, and ok=false when
// the path doesn't resolve this way.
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
			if valNode.Kind != yaml.SequenceNode || valNode.Style&yaml.FlowStyle != 0 {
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

func elementSpan(src []byte, seq *yaml.Node, i int) (start, end int) {
	start = lineStartOffset(src, dashLine(src, seq, i))
	if i+1 < len(seq.Content) {
		end = lineStartOffset(src, dashLine(src, seq, i+1))
	} else {
		end = elementContentEnd(src, seq, i)
	}
	return start, end
}

func dashIndent(seq *yaml.Node) int {
	return seq.Column - 1
}

// lineBytes returns the raw bytes of the given 1-based source line
// (including its line terminator, if present), and whether that line
// exists in src at all -- false once line is past the last line src has.
func lineBytes(src []byte, line int) ([]byte, bool) {
	start := lineStartOffset(src, line)
	if start >= len(src) {
		return nil, false
	}
	end := lineStartOffset(src, line+1)
	return src[start:end], true
}

// lineIsDashAt reports whether source line (1-based) begins with exactly
// indent spaces followed by a '-' byte -- i.e. this line itself carries a
// block sequence item's "-" marker at the given (0-based) column.
func lineIsDashAt(src []byte, line, indent int) bool {
	b, ok := lineBytes(src, line)
	if !ok || len(b) <= indent {
		return false
	}
	for i := 0; i < indent; i++ {
		if b[i] != ' ' {
			return false
		}
	}
	return b[indent] == '-'
}

func dashLine(src []byte, seq *yaml.Node, i int) int {
	for line := seq.Content[i].Line; line > 0; line-- {
		if lineIsDashAt(src, line, dashIndent(seq)) {
			return line
		}
	}
	return seq.Content[i].Line
}

func elementContentEnd(src []byte, seq *yaml.Node, i int) int {
	line := dashLine(src, seq, i) + 1
	end := line
	for ; ; line++ {
		b, ok := lineBytes(src, line)
		if !ok {
			return lineStartOffset(src, end)
		}
		text := bytes.TrimSpace(b)
		if len(text) == 0 {
			continue
		}
		if len(b)-len(bytes.TrimLeft(b, " ")) <= dashIndent(seq) {
			return lineStartOffset(src, end)
		}
		end = line + 1
	}
}

func commentAbove(src []byte, line int) (start int, text string) {
	var lines []string
	for ; line > 1; line-- {
		b, _ := lineBytes(src, line-1)
		if b = bytes.TrimSpace(b); len(b) == 0 || b[0] != '#' {
			break
		}
		lines = append(lines, string(b))
	}
	slices.Reverse(lines)
	return lineStartOffset(src, line), strings.Join(lines, "\n")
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
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}

func spliceAdd(src []byte, seq *yaml.Node, newNode *yaml.Node) ([]byte, bool, error) {
	if len(seq.Content) == 0 {
		// No existing element to derive the indent/dash style from.
		return nil, false, nil
	}
	if newNode == nil {
		return nil, false, fmt.Errorf("yamlcore: SpliceSequenceElement add requires a non-nil newNode")
	}
	indent := dashIndent(seq)
	item, err := renderSequenceItem(newNode, indent)
	if err != nil {
		return nil, false, err
	}
	var fragment []byte
	if newNode.HeadComment != "" {
		for line := range strings.SplitSeq(newNode.HeadComment, "\n") {
			fragment = append(fragment, strings.Repeat(" ", indent)+line+"\n"...)
		}
	}
	fragment = matchLineEndings(src, append(fragment, item...))

	insertAt := elementContentEnd(src, seq, len(seq.Content)-1)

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

func spliceRemove(src []byte, seq *yaml.Node, idx int) ([]byte, bool, error) {
	if idx < 0 || idx >= len(seq.Content) {
		return nil, false, fmt.Errorf("yamlcore: sequence index %d out of range (length %d)", idx, len(seq.Content))
	}
	start, end := elementSpan(src, seq, idx)
	if end < start {
		return nil, false, nil
	}

	var buf bytes.Buffer
	buf.Write(src[:start])
	buf.Write(src[end:])
	return buf.Bytes(), true, nil
}

func spliceTake(src []byte, seq *yaml.Node, idx int, taken *yaml.Node) ([]byte, bool, error) {
	if idx < 0 || idx >= len(seq.Content) {
		return nil, false, fmt.Errorf("yamlcore: sequence index %d out of range (length %d)", idx, len(seq.Content))
	}
	start, comment := commentAbove(src, dashLine(src, seq, idx))
	end := elementContentEnd(src, seq, idx)
	if taken != nil {
		taken.HeadComment = comment
		dropCommentsOutside(taken, src[start:end])
	}
	return slices.Concat(src[:start], src[end:]), true, nil
}

func dropCommentsOutside(n *yaml.Node, element []byte) {
	var inside []string
	for line := range strings.SplitSeq(n.FootComment, "\n") {
		if bytes.Contains(element, []byte(line)) {
			inside = append(inside, line)
		}
	}
	n.FootComment = strings.TrimSpace(strings.Join(inside, "\n"))
	for _, child := range n.Content {
		dropCommentsOutside(child, element)
	}
}

func spliceSet(src []byte, seq *yaml.Node, idx int, newNode *yaml.Node) ([]byte, bool, error) {
	if idx < 0 || idx >= len(seq.Content) {
		return nil, false, fmt.Errorf("yamlcore: sequence index %d out of range (length %d)", idx, len(seq.Content))
	}
	if newNode == nil {
		return nil, false, fmt.Errorf("yamlcore: SpliceSequenceElement set requires a non-nil newNode")
	}
	start, end := lineStartOffset(src, dashLine(src, seq, idx)), elementContentEnd(src, seq, idx)
	dropCommentsOutside(newNode, src[start:end])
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
