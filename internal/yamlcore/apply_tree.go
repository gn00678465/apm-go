package yamlcore

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

var errNoPatch = errors.New("the change cannot be made in place")

func ApplyTree(src []byte, before, after *yaml.Node) ([]byte, error) {
	if sameTree(before, after) {
		return src, nil
	}
	if out, err := patchTree(src, documentRoot(before), documentRoot(after)); err == nil {
		if got, err := SafeLoad(out); err == nil && sameTree(got, after) {
			return out, nil
		}
	}
	out, err := SafeDump(after)
	if err != nil {
		return nil, err
	}
	return matchLineEndings(src, out), nil
}

func patchTree(src []byte, b, a *yaml.Node) ([]byte, error) {
	if b.Kind != yaml.MappingNode || a.Kind != yaml.MappingNode || b.Style&yaml.FlowStyle != 0 || len(b.Content) == 0 {
		return nil, errNoPatch
	}
	p := &treePatcher{src: src}
	end := p.documentEnd()
	p.collectItems(b, end)
	if err := p.mapping(b, a, end, true); err != nil {
		return nil, err
	}
	return p.apply(0, len(src))
}

func documentRoot(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	return n
}

func sameTree(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.ShortTag() != b.ShortTag() || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameTree(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

type treeEdit struct {
	start, end int
	text       string
	line       bool
}

type treePatcher struct {
	src   []byte
	edits []treeEdit
	all   []sequenceItem
}

func (p *treePatcher) collectItems(b *yaml.Node, end int) {
	if b.Style&yaml.FlowStyle != 0 || len(b.Content) == 0 {
		return
	}
	switch b.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(b.Content); i += 2 {
			next := end
			if i+2 < len(b.Content) {
				next = p.lineStart(b.Content[i+2])
			}
			p.collectItems(b.Content[i+1], next)
		}
	case yaml.SequenceNode:
		items, err := p.items(b, end)
		if err != nil {
			return
		}
		p.all = append(p.all, items...)
		for _, it := range items {
			p.collectItems(it.node, it.end)
		}
	}
}

func (p *treePatcher) insertLines(at int, text string) {
	p.edits = append(p.edits, treeEdit{start: at, end: at, text: text, line: true})
}

func (p *treePatcher) replace(start, end int, text string) {
	p.edits = append(p.edits, treeEdit{start: start, end: end, text: text})
}

func (p *treePatcher) apply(start, end int) ([]byte, error) {
	edits := slices.Clone(p.edits)
	slices.SortStableFunc(edits, func(a, b treeEdit) int { return a.start - b.start })
	var out bytes.Buffer
	at := start
	for _, e := range edits {
		if e.start < at || e.end > end {
			return nil, errNoPatch
		}
		out.Write(p.src[at:e.start])
		text := string(matchLineEndings(p.src, []byte(e.text)))
		if e.line && out.Len() > 0 && out.Bytes()[out.Len()-1] != '\n' {
			out.Write(matchLineEndings(p.src, []byte("\n")))
		}
		out.WriteString(text)
		at = e.end
	}
	out.Write(p.src[at:end])
	return out.Bytes(), nil
}

func (p *treePatcher) documentEnd() int {
	end := p.contentEnd(0, len(p.src), 0)
	last := end - 1
	if last < 0 {
		return len(p.src)
	}
	start := bytes.LastIndexByte(p.src[:last], '\n') + 1
	if strings.TrimRight(string(p.src[start:end]), " \r\n") == "..." {
		return start
	}
	return len(p.src)
}

func (p *treePatcher) contentEnd(start, end, indent int) int {
	for end > start {
		line := bytes.LastIndexByte(p.src[:end-1], '\n') + 1
		if line < start {
			return end
		}
		text := strings.TrimRight(string(p.src[line:end]), " \t\r\n")
		body := strings.TrimLeft(text, " \t")
		if body != "" && (body[0] != '#' || len(text)-len(body) > indent) {
			return end
		}
		end = line
	}
	return end
}

func (p *treePatcher) offset(n *yaml.Node) (int, error) {
	off, ok := nodeOffset(p.src, n)
	if !ok {
		return 0, errNoPatch
	}
	return off, nil
}

func (p *treePatcher) lineStart(n *yaml.Node) int { return lineStartOffset(p.src, n.Line) }

func (p *treePatcher) afterKey(key *yaml.Node) (int, error) {
	off, err := p.offset(key)
	if err != nil {
		return 0, err
	}
	width := len(key.Value)
	if key.Style != 0 {
		width = quotedWidth(p.src[off:])
	}
	rest := p.src[min(off+width, len(p.src)):]
	spaces := len(rest) - len(bytes.TrimLeft(rest, " "))
	if width == 0 || spaces == len(rest) || rest[spaces] != ':' {
		return 0, errNoPatch
	}
	return off + width + spaces + 1, nil
}

func samePlace(a, b *yaml.Node) bool {
	return a.Line > 0 && a.Line == b.Line && a.Column == b.Column
}

func (p *treePatcher) mapping(b, a *yaml.Node, end int, root bool) error {
	indent := b.Content[0].Column - 1
	pairs := len(b.Content) / 2
	pairEnd := func(i int) int {
		if i+1 < pairs {
			return p.lineStart(b.Content[2*i+2])
		}
		return end
	}
	kept := -1
	keep := make([]bool, pairs)
	at := func() int {
		if root && kept == pairs-1 {
			return end
		}
		return p.contentEnd(p.lineStart(b.Content[2*kept]), pairEnd(kept), indent)
	}
	for j := 0; j+1 < len(a.Content); j += 2 {
		key, value := a.Content[j], a.Content[j+1]
		i := kept + 1
		for i < pairs && !samePlace(b.Content[2*i], key) {
			i++
		}
		if i == pairs {
			if key.Line > 0 || kept < 0 {
				return errNoPatch
			}
			text, err := p.newPair(key, value, indent)
			if err != nil {
				return err
			}
			p.insertLines(at(), text)
			continue
		}
		kept, keep[i] = i, true
		if err := p.value(b.Content[2*i], b.Content[2*i+1], value, pairEnd(i)); err != nil {
			return err
		}
	}
	for i, k := range keep {
		if k {
			continue
		}
		if err := p.dropPair(b, i, pairEnd(i), indent); err != nil {
			return err
		}
	}
	return nil
}

func (p *treePatcher) dropPair(b *yaml.Node, i, end, indent int) error {
	key := b.Content[2*i]
	line := p.lineStart(key)
	last := p.contentEnd(line, end, indent)
	start, err := p.offset(key)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(p.src[line:start])) == 0 {
		p.replace(line, last, "")
		return nil
	}
	if 2*i+2 >= len(b.Content) {
		return errNoPatch
	}
	next, err := p.offset(b.Content[2*i+2])
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(p.src[last:next])) == 0 {
		p.replace(start, next, "")
	} else {
		p.replace(line+len(bytes.TrimRight(p.src[line:start], " ")), last, "\n")
	}
	return nil
}

func (p *treePatcher) value(key, b, a *yaml.Node, end int) error {
	switch {
	case sameTree(b, a):
		return nil
	case b.Kind == yaml.ScalarNode && a.Kind == yaml.ScalarNode:
		return p.scalar(b, a)
	case b.Style&yaml.FlowStyle == 0 && len(b.Content) > 0 && b.Kind == a.Kind:
		if b.Kind == yaml.MappingNode {
			return p.mapping(b, a, end, false)
		}
		return p.sequence(key, b, a, end)
	case b.Style&yaml.FlowStyle != 0 || b.ShortTag() == "!!null":
		return p.flowValue(key, b, a)
	}
	return errNoPatch
}

func (p *treePatcher) scalar(b, a *yaml.Node) error {
	start, width, text, ok := scalarEdit(p.src, b, a.Value)
	if !ok {
		return errNoPatch
	}
	p.replace(start, start+width, string(text))
	return nil
}

func (p *treePatcher) flowValue(key, b, a *yaml.Node) error {
	colon, err := p.afterKey(key)
	if err != nil {
		return err
	}
	stop := colon
	if b.Kind == yaml.ScalarNode {
		if b.Value != "" {
			start, err := p.offset(b)
			if err != nil {
				return err
			}
			stop = start + len(b.Value)
		}
	} else {
		start, err := p.offset(b)
		if err != nil {
			return err
		}
		if stop = flowEnd(p.src, start); stop < 0 {
			return errNoPatch
		}
		if a.Style&yaml.FlowStyle != 0 || len(a.Content) == 0 {
			if text, ok := inlineFlow(a); ok {
				p.replace(start, stop, text)
				return nil
			}
		}
		if bytes.IndexByte(p.src[colon:start], '#') >= 0 {
			return errNoPatch
		}
	}
	block := *a
	block.Style &^= yaml.FlowStyle
	text, err := p.newPair(key, withoutComments(&block), key.Column-1)
	if err != nil {
		return err
	}
	_, lines, found := strings.Cut(text, "\n")
	if !found || lines == "" {
		return errNoPatch
	}
	p.replace(colon, stop, "")
	next := len(p.src)
	if i := bytes.IndexByte(p.src[stop:], '\n'); i >= 0 {
		next = stop + i + 1
	}
	p.insertLines(next, lines)
	return nil
}

func (p *treePatcher) newPair(key, value *yaml.Node, indent int) (string, error) {
	if !p.holdsMoved(value) {
		text, err := renderKeyValue(withoutComments(key), value, indent, SafeDump)
		return string(text), err
	}
	var out strings.Builder
	name, err := renderKeyValue(withoutComments(key), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}, indent, SafeDump)
	if err != nil {
		return "", err
	}
	out.Write(name)
	step := 1
	if value.Kind == yaml.MappingNode {
		step = 2
	}
	for i := 0; i+step-1 < len(value.Content); i += step {
		var text string
		if step == 2 {
			text, err = p.newPair(value.Content[i], value.Content[i+1], indent+2)
		} else {
			text, err = p.newItem(value.Content[i], indent+2)
		}
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	return out.String(), nil
}

func (p *treePatcher) holdsMoved(value *yaml.Node) bool {
	for _, c := range value.Content {
		if value.Kind == yaml.SequenceNode && slices.ContainsFunc(p.all, func(it sequenceItem) bool { return takenFrom(c, it.node) }) || p.holdsMoved(c) {
			return true
		}
	}
	return false
}

func withoutComments(n *yaml.Node) *yaml.Node {
	c := *n
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	return &c
}

func inlineFlow(n *yaml.Node) (string, bool) {
	out, err := SafeDump(withoutComments(n))
	text := strings.TrimRight(string(out), "\n")
	return text, err == nil && !strings.Contains(text, "\n")
}

func flowEnd(src []byte, start int) int {
	depth := 0
	for i := start; i < len(src); i++ {
		switch c := src[i]; c {
		case '[', '{':
			depth++
		case ']', '}':
			if depth--; depth == 0 {
				return i + 1
			}
		case '\'', '"':
			if prev := src[i-1]; !bytes.ContainsRune([]byte(" \t\n[{,:"), rune(prev)) {
				continue
			}
			for i++; i < len(src) && src[i] != c; i++ {
				if c == '"' && src[i] == '\\' {
					i++
				}
			}
		case '#':
			if bytes.IndexByte([]byte(" \t\n"), src[i-1]) < 0 {
				continue
			}
			for i < len(src) && src[i] != '\n' {
				i++
			}
		}
	}
	return -1
}

type sequenceItem struct {
	node                            *yaml.Node
	indent                          int
	head, dash, start, content, end int
}

func (p *treePatcher) items(seq *yaml.Node, end int) ([]sequenceItem, error) {
	indent := seq.Column - 1
	items := make([]sequenceItem, len(seq.Content))
	for i, el := range seq.Content {
		line := el.Line
		for line >= seq.Line && !lineIsDashAt(p.src, line, indent) {
			line--
		}
		start, err := p.offset(el)
		if err != nil || line < seq.Line {
			return nil, errNoPatch
		}
		items[i] = sequenceItem{node: el, start: start, dash: lineStartOffset(p.src, line), indent: indent}
	}
	previous := lineStartOffset(p.src, seq.Line)
	for i := range items {
		it := &items[i]
		if it.end = end; i+1 < len(items) {
			it.end = items[i+1].dash
		}
		it.content = p.contentEnd(it.dash, it.end, indent)
		it.head = it.dash
		if i == 0 {
			previous = 0
		}
		for it.head > previous {
			line := bytes.LastIndexByte(p.src[:it.head-1], '\n') + 1
			text := string(p.src[line:it.head])
			if strings.TrimLeft(text, " ") == "" || len(text)-len(strings.TrimLeft(text, " ")) != indent || text[indent] != '#' {
				break
			}
			it.head = line
		}
		previous = it.content
	}
	return items, nil
}

func (p *treePatcher) sequence(key, b, a *yaml.Node, end int) error {
	items, err := p.items(b, end)
	if err != nil {
		return err
	}
	used := make([]bool, len(items))
	last := -1
	for _, el := range a.Content {
		i := last + 1
		for i < len(items) && !takenFrom(el, items[i].node) && !(el.Line == 0 && el.Kind == yaml.ScalarNode && sameTree(el, items[i].node)) {
			i++
		}
		if i == len(items) {
			text, err := p.newItem(el, items[0].indent)
			if err != nil {
				return err
			}
			after := items[len(items)-1]
			if last >= 0 {
				after = items[last]
			}
			p.insertLines(after.content, text)
			continue
		}
		last, used[i] = i, true
		if err := p.item(items[i], el); err != nil {
			return err
		}
	}
	for i, it := range items {
		if !used[i] {
			p.replace(it.head, it.content, "")
		}
	}
	if len(a.Content) == 0 {
		colon, err := p.afterKey(key)
		if err != nil {
			return err
		}
		p.replace(colon, colon, " []")
	}
	return nil
}

func takenFrom(el, b *yaml.Node) bool {
	if el.Kind == b.Kind {
		return samePlace(el, b)
	}
	if el.Kind == yaml.MappingNode && b.Kind == yaml.ScalarNode {
		return el.Line == 0 && len(el.Content) > 1 && samePlace(el.Content[1], b)
	}
	return el.Kind == yaml.ScalarNode && b.Kind == yaml.MappingNode && valueAt(b, el) >= 0
}

func valueAt(b, value *yaml.Node) int {
	for i := 1; i < len(b.Content); i += 2 {
		if samePlace(b.Content[i], value) {
			return i
		}
	}
	return -1
}

func (p *treePatcher) newItem(el *yaml.Node, indent int) (string, error) {
	for _, it := range p.all {
		if !takenFrom(el, it.node) {
			continue
		}
		q := &treePatcher{src: p.src}
		if err := q.item(it, el); err != nil {
			return "", err
		}
		out, err := q.apply(it.head, it.content)
		if err != nil {
			return "", err
		}
		text := strings.TrimRight(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") + "\n"
		return shiftLines(text, indent-it.indent), nil
	}
	text, err := renderSequenceItem(el, indent)
	return string(text), err
}

func shiftLines(text string, by int) string {
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		switch {
		case strings.TrimSpace(line) == "":
		case by > 0:
			lines[i] = strings.Repeat(" ", by) + line
		case by < 0:
			spaces := len(line) - len(strings.TrimLeft(line, " "))
			lines[i] = line[min(spaces, -by):]
		}
	}
	return strings.Join(lines, "")
}

func (p *treePatcher) item(it sequenceItem, el *yaml.Node) error {
	if sameTree(it.node, el) {
		return nil
	}
	mark := len(p.edits)
	if p.itemInPlace(it, el) == nil {
		return nil
	}
	p.edits = p.edits[:mark]
	whole := *el
	whole.HeadComment, whole.FootComment = "", ""
	text, err := renderSequenceItem(&whole, it.node.Column-3)
	if err != nil {
		return err
	}
	p.replace(it.start, it.content, strings.TrimLeft(string(text), " ")[2:])
	return nil
}

func (p *treePatcher) itemInPlace(it sequenceItem, el *yaml.Node) error {
	b := it.node
	switch {
	case b.Kind == yaml.ScalarNode && el.Kind == yaml.ScalarNode:
		return p.scalar(b, el)
	case b.Kind == yaml.ScalarNode && el.Kind == yaml.MappingNode:
		start, width, text, ok := scalarEdit(p.src, b, el.Content[1].Value)
		if !ok {
			return errNoPatch
		}
		p.replace(start, start, el.Content[0].Value+": ")
		if el.Content[1].Value != b.Value {
			p.replace(start, start+width, string(text))
		}
		for i := 2; i+1 < len(el.Content); i += 2 {
			pair, err := renderKeyValue(el.Content[i], el.Content[i+1], b.Column-1, SafeDump)
			if err != nil {
				return err
			}
			p.insertLines(it.content, string(pair))
		}
		return nil
	case b.Kind == yaml.MappingNode && el.Kind == yaml.ScalarNode:
		i := valueAt(b, el)
		if i < 0 || b.Style&yaml.FlowStyle != 0 {
			return errNoPatch
		}
		key, err := p.offset(b.Content[i-1])
		if err != nil {
			return err
		}
		value, err := p.offset(b.Content[i])
		if err != nil {
			return err
		}
		if b.Content[i-1].Line != b.Content[i].Line {
			return errNoPatch
		}
		only := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{b.Content[i-1], el}}
		if err := p.mapping(b, only, it.end, false); err != nil {
			return err
		}
		p.replace(key, value, "")
		return nil
	case b.Kind == yaml.MappingNode && b.Style&yaml.FlowStyle != 0:
		text, ok := inlineFlow(el)
		stop := flowEnd(p.src, it.start)
		if !ok || stop < 0 {
			return errNoPatch
		}
		p.replace(it.start, stop, text)
		return nil
	case b.Kind == yaml.MappingNode:
		return p.mapping(b, el, it.end, false)
	}
	return errNoPatch
}
