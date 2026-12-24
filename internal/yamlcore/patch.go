package yamlcore

import (
	"bytes"
	"strings"

	"go.yaml.in/yaml/v4"
)

// pathFrame records one level of descent while walking a dotted mapping
// key path: the mapping node at that level, and the index (in
// mapping.Content) of the key that led one level deeper.
type pathFrame struct {
	mapping *yaml.Node
	keyIdx  int
}

// PatchMappingPath re-serializes only the value at the given dotted
// mapping key path within doc (e.g. []string{"dependencies", "mcp"}),
// splicing the change into the original src bytes so every other byte of
// src is preserved verbatim -- including hand-authored multi-line
// flow-style formatting elsewhere in the document that a full SafeDump
// re-encode cannot reproduce (SafeDump's Node model does not retain the
// original line-wrapping of untouched flow collections).
//
// doc must be the *yaml.Node tree produced by SafeLoad(src), possibly
// already mutated in place along path (e.g. via a find-or-create helper
// that appends to a sequence's Content). Newly created nodes are detected
// by Line == 0 (SafeLoad-parsed nodes always have Line >= 1).
//
// Only supports a document whose root, and every mapping named by path
// except the final segment, is a block-style YAML mapping -- the normal
// shape for apm.yml. Returns ok=false when this doesn't hold (or the walk
// hits anything unexpected); callers must fall back to a full SafeDump in
// that case.
func PatchMappingPath(src []byte, doc *yaml.Node, path []string) (out []byte, ok bool, err error) {
	return patchMappingPath(src, doc, path, SafeDump)
}

// PatchMappingPathCompact is PatchMappingPath with the rewritten block in
// the Oracle's PyYAML layout (SafeDumpManifest): a sequence is not indented
// under its key. It is for a block apm-go creates; a block whose existing
// items the user indented keeps that layout through PatchMappingPath.
func PatchMappingPathCompact(src []byte, doc *yaml.Node, path []string) (out []byte, ok bool, err error) {
	return patchMappingPath(src, doc, path, SafeDumpManifest)
}

type dumpFunc func(*yaml.Node) ([]byte, error)

func patchMappingPath(src []byte, doc *yaml.Node, path []string, dump dumpFunc) (out []byte, ok bool, err error) {
	if len(path) == 0 {
		return nil, false, nil
	}
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, false, nil
	}

	var frames []pathFrame
	cur := root
	for i, key := range path {
		idx := findMappingKeyIndex(cur, key)
		isLast := i == len(path)-1

		if idx == -1 || cur.Content[idx].Line == 0 {
			return insertMissingPath(src, root, frames, cur, path[i:], dump)
		}

		valNode := cur.Content[idx+1]
		if isLast {
			frames = append(frames, pathFrame{mapping: cur, keyIdx: idx})
			return replaceValueSpan(src, frames, valNode, dump)
		}
		if valNode.Kind != yaml.MappingNode {
			return nil, false, nil
		}
		frames = append(frames, pathFrame{mapping: cur, keyIdx: idx})
		cur = valNode
	}
	return nil, false, nil
}

func findMappingKeyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// spanEndOffset returns the byte offset where the span of frames[level]'s
// current key ends: the start of the next sibling key at that level, or
// (recursing up through frames) the next sibling of an ancestor's key, or
// len(src) if none exists at any level.
func spanEndOffset(src []byte, frames []pathFrame, level int) int {
	keyNode := frames[level].mapping.Content[frames[level].keyIdx]
	for l := level; l >= 0; l-- {
		f := frames[l]
		if f.keyIdx+2 < len(f.mapping.Content) {
			next := f.mapping.Content[f.keyIdx+2]
			return lineStartOffset(src, valueEndLine(src, keyNode, next.Line))
		}
	}
	lines := bytes.Count(bytes.TrimSuffix(src, []byte("\n")), []byte("\n")) + 1
	return lineStartOffset(src, valueEndLine(src, keyNode, lines+1))
}

// valueEndLine backs off from the next key's line over the blank lines and
// comment lines that sit at or left of the replaced key's column: those are
// the next key's leading comments, not part of the value being replaced.
// A comment indented deeper than the key belongs to the old value and is
// replaced with it.
func valueEndLine(src []byte, keyNode *yaml.Node, nextLine int) int {
	lines := strings.Split(string(src), "\n")
	keyIndent := keyNode.Column - 1
	end := nextLine
	for end-1 > keyNode.Line {
		line := lines[end-2] // 0-based index of line end-1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			end--
			continue
		}
		if strings.HasPrefix(trimmed, "#") && len(line)-len(strings.TrimLeft(line, " \t")) <= keyIndent {
			end--
			continue
		}
		break
	}
	return end
}

func lineStartOffset(src []byte, line int) int {
	if line <= 1 {
		return 0
	}
	count := 1
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			count++
			if count == line {
				return i + 1
			}
		}
	}
	return len(src)
}

func replaceValueSpan(src []byte, frames []pathFrame, valNode *yaml.Node, dump dumpFunc) ([]byte, bool, error) {
	level := len(frames) - 1
	f := frames[level]
	keyNode := f.mapping.Content[f.keyIdx]

	start := lineStartOffset(src, keyNode.Line)
	end := spanEndOffset(src, frames, level)
	if onOneLine(src, keyNode) {
		end = lineStartOffset(src, keyNode.Line+1)
	}
	if end < start {
		return nil, false, nil
	}

	indent := keyNode.Column - 1
	if indent < 0 {
		indent = 0
	}
	key := *keyNode
	if first, _, _ := strings.Cut(key.FootComment, "\n"); bytes.HasPrefix(bytes.TrimSpace(src[end:]), []byte(first)) {
		key.FootComment = ""
	}
	fragment, err := renderKeyValue(&key, valNode, indent, dump)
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

func onOneLine(src []byte, keyNode *yaml.Node) bool {
	for line := keyNode.Line + 1; ; line++ {
		b, ok := lineBytes(src, line)
		if !ok {
			return true
		}
		text := bytes.TrimSpace(b)
		if len(text) == 0 || text[0] == '#' {
			continue
		}
		indent := len(b) - len(bytes.TrimLeft(b, " "))
		return indent < keyNode.Column-1 || indent == keyNode.Column-1 && !bytes.ContainsAny(text[:1], "-]}")
	}
}

func insertMissingPath(src []byte, root *yaml.Node, frames []pathFrame, cur *yaml.Node, remaining []string, dump dumpFunc) ([]byte, bool, error) {
	idx := findMappingKeyIndex(cur, remaining[0])
	if idx == -1 {
		// The caller was supposed to have already created this key
		// in-memory (e.g. via a find-or-create helper) before calling us.
		return nil, false, nil
	}
	keyNode := cur.Content[idx]
	valNode := cur.Content[idx+1]

	var insertAt, indent int
	if len(frames) == 0 {
		indent = 0
		insertAt = len(src)
	} else {
		level := len(frames) - 1
		parentKeyNode := frames[level].mapping.Content[frames[level].keyIdx]
		indent = parentKeyNode.Column - 1 + 2
		insertAt = spanEndOffset(src, frames, level)
	}
	if first := cur.Content[0]; first.Line > 0 {
		indent = first.Column - 1
	}
	if idx > 0 && idx+2 < len(cur.Content) && cur.Content[idx-2].Line > 0 && cur.Content[idx+2].Line > 0 {
		insertAt = lineStartOffset(src, valueEndLine(src, cur.Content[idx-2], cur.Content[idx+2].Line))
	}
	if indent < 0 {
		indent = 0
	}

	fragment, err := renderKeyValue(keyNode, valNode, indent, dump)
	if err != nil {
		return nil, false, err
	}
	fragment = matchLineEndings(src, fragment)

	var buf bytes.Buffer
	buf.Write(src[:insertAt])
	if insertAt > 0 && src[insertAt-1] != '\n' {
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

// usesCRLF reports whether src's line endings are CRLF ("\r\n"), so a
// freshly rendered fragment (SafeDump/the yaml dumper always emits bare
// "\n") can be normalized to match instead of leaving a splice with mixed
// line endings inside an otherwise-CRLF document.
func usesCRLF(src []byte) bool {
	return bytes.Contains(src, []byte("\r\n"))
}

// matchLineEndings converts fragment's line endings to CRLF when src is a
// CRLF document. fragment is always LF-only coming out of renderKeyValue.
func matchLineEndings(src, fragment []byte) []byte {
	if !usesCRLF(src) {
		return fragment
	}
	return bytes.ReplaceAll(fragment, []byte("\n"), []byte("\r\n"))
}

// renderKeyValue renders "key: <value>\n" (or, for a multi-line block
// value, "key:\n  - item\n  ...\n") at the given indent (spaces),
// delegating the actual key/value/indent rendering rules to SafeDump
// itself (encoding a synthetic 1-pair mapping at indent 0) and then
// left-padding every output line by indent spaces.
//
// keyNode's LineComment and FootComment are re-attached to the rendered
// fragment so a comment on the key's own line (e.g. "mcp: # servers") or a
// trailing comment before the next sibling key (both land on keyNode, not
// valNode, per the yaml parser) survive instead of being silently dropped
// -- both fall inside the byte span this function's caller replaces.
// HeadComment is deliberately NOT carried over: it lives on lines strictly
// before the span being replaced, so it is already preserved verbatim in
// the untouched prefix bytes; re-adding it here would duplicate it.
//
// LineComment is appended manually (to the rendered fragment's first line)
// rather than set on the synthetic key node and left to the dumper: the
// dumper drops a key's LineComment when the value renders in flow style on
// the same line (verified against go.yaml.in/yaml/v4 v4.0.0-rc.6) --
// exactly the style dependencies.mcp/dependencies.apm normally use.
// FootComment does not have that failure mode, so it is still set directly
// on the synthetic key and left to the dumper.
func renderKeyValue(keyNode *yaml.Node, valNode *yaml.Node, indent int, dump dumpFunc) ([]byte, error) {
	syntheticKey := &yaml.Node{
		Kind:        yaml.ScalarNode,
		Value:       keyNode.Value,
		Tag:         "!!str",
		FootComment: keyNode.FootComment,
	}
	pair := &yaml.Node{
		Kind:    yaml.MappingNode,
		Tag:     "!!map",
		Content: []*yaml.Node{syntheticKey, valNode},
	}
	rendered, err := dump(pair)
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(rendered), "\n")
	lines := strings.Split(text, "\n")
	comment := keyNode.LineComment
	if comment == "" && len(lines) > 1 && valNode.Style&yaml.FlowStyle == 0 {
		comment = valNode.LineComment
	}
	if comment != "" && len(lines) > 0 {
		lines[0] += " " + comment
	}
	prefix := strings.Repeat(" ", indent)
	for i, l := range lines {
		if l == "" {
			continue
		}
		lines[i] = prefix + l
	}
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}
