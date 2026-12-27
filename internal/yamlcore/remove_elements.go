package yamlcore

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"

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
	want := cloneNode(doc)
	left, _ := locateSequence(want, path)
	out := src
	var owned []string
	for _, idx := range slices.Backward(indices) {
		left.Content = slices.Delete(left.Content, idx, idx+1)
	}
	steps := [][]int{indices}
	if isFlow(seq) {
		steps = nil
		for _, idx := range slices.Backward(indices) {
			steps = append(steps, []int{idx})
		}
	}
	for _, step := range steps {
		var comments []string
		if out, comments, ok = cutElements(out, path, step, taken, want); !ok {
			return rebuildSequence(src, want, path, nil, SafeDump)
		}
		owned = append(owned, comments...)
	}
	if len(left.Content) == 0 && !isFlow(seq) {
		out, _, _ = emptySequence(out, path)
	}
	if holds(out, want) {
		return out, true, nil
	}
	return rebuildSequence(src, want, path, owned, SafeDump)
}

func isFlow(n *yaml.Node) bool {
	return n.Style&yaml.FlowStyle != 0
}

func holds(src []byte, want *yaml.Node) bool {
	doc, err := SafeLoad(src)
	return err == nil && SameValue(doc, want)
}

func SameValue(a, b *yaml.Node) bool {
	return a.Kind == b.Kind && a.ShortTag() == b.ShortTag() && (a.Value == b.Value || a.ShortTag() == "!!null") && slices.EqualFunc(a.Content, b.Content, SameValue)
}

func cloneNode(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = cloneNode(child)
	}
	return &c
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

func cutElements(src []byte, path []string, indices []int, taken, want *yaml.Node) (out []byte, owned []string, ok bool) {
	doc, err := SafeLoad(src)
	if err != nil {
		return nil, nil, false
	}
	seq, ok := locateSequence(doc, path)
	if !ok {
		return nil, nil, false
	}
	l := &layout{src: src}
	seq = l.untagged(seq)
	var cuts []span
	if isFlow(seq) {
		cuts, ok = l.flowCuts(seq, indices[0])
	} else {
		var items []element
		if items, ok = l.items(seq); ok {
			for _, idx := range indices {
				cuts = append(cuts, items[idx].span)
			}
			if len(indices) < len(items) && !holds(cut(src, cuts), want) {
				for i := range cuts {
					cuts[i].end = afterBlankLines(src, cuts[i].end)
				}
			}
		}
	}
	if !ok {
		return nil, nil, false
	}
	for _, cut := range cuts {
		owned = append(owned, l.comments(cut.start, cut.end)...)
	}
	if taken != nil {
		giveComments(taken, seq.Content[indices[0]], owned, len(l.comments(cuts[0].start, min(cuts[0].end, l.valueStart(cuts[0].start)))))
	}
	return cut(src, cuts), owned, true
}

func afterBlankLines(src []byte, at int) int {
	for at < len(src) && len(bytes.TrimSpace(src[at:lineEnd(src, at)])) == 0 {
		at = nextLine(src, at)
	}
	return at
}

func (l *layout) valueStart(at int) int {
	return lineStart(l.src, l.gap(at))
}

func cut(src []byte, cuts []span) []byte {
	var out []byte
	at := 0
	for _, c := range cuts {
		out = append(out, src[at:c.start]...)
		at = c.end
	}
	return append(out, src[at:]...)
}

func (l *layout) flowCuts(n *yaml.Node, idx int) ([]span, bool) {
	open, ok := nodeOffset(l.src, n)
	if !ok {
		return nil, false
	}
	elements, end, ok := l.flow(n, open)
	if !ok || idx >= len(elements) {
		return nil, false
	}
	cuts := l.elementCuts(elements, open, idx)
	if len(elements) == 1 {
		rest := span{open + 1, end - 1}
		if len(bytes.TrimSpace(cut(l.src[:rest.end], cuts)[rest.start:])) == 0 {
			return []span{rest}, true
		}
	}
	return cuts, true
}

func (l *layout) elementCuts(elements []element, open, idx int) []span {
	src, e := l.src, elements[idx]
	first, last := lineStart(src, e.start), lineEnd(src, e.end)
	floor, previousComma := nextLine(src, open), -1
	besidePrevious := false
	if idx > 0 {
		previous := elements[idx-1]
		floor = nextLine(src, previous.end)
		besidePrevious = previous.end > first
		previousComma = previous.comma
	}
	besideNext := idx+1 < len(elements) && elements[idx+1].start < last

	main := e.span
	var comma []span
	switch {
	case e.comma >= 0 && e.comma < last:
		main.end = e.comma + 1
		if besidePrevious {
			main.start = previousComma + 1
		}
	case previousComma >= first && (e.comma < 0 || !besidePrevious):
		main.start = previousComma
	case e.comma >= 0:
		comma = []span{l.commaCut(e.comma)}
		if besidePrevious {
			main.start = previousComma + 1
		}
	}
	switch {
	case besidePrevious:
		return append([]span{main}, comma...)
	case besideNext:
		main.end = elements[idx+1].start
		return []span{main}
	}
	rest := bytes.TrimSpace(src[main.end:last])
	toLineEnd := len(rest) == 0 || rest[0] == '#'
	fromLineStart := len(bytes.TrimSpace(src[first:main.start])) == 0
	switch {
	case fromLineStart && toLineEnd:
		main = span{commentAbove(src, first, floor, math.MaxInt), nextLine(src, main.end)}
	case fromLineStart:
		if above := commentAbove(src, first, floor, math.MaxInt); above < first {
			return append([]span{{above, first}, main}, comma...)
		}
	case toLineEnd:
		main.start -= len(src[first:main.start]) - len(bytes.TrimRight(src[first:main.start], " \t"))
		main.end = last
		if last > 0 && src[last-1] == '\r' {
			main.end--
		}
	}
	return append([]span{main}, comma...)
}

func (l *layout) commaCut(at int) span {
	after := at + 1
	for after < len(l.src) && (l.src[after] == ' ' || l.src[after] == '\t') {
		after++
	}
	if end := lineEnd(l.src, at); len(bytes.TrimSpace(l.src[after:end])) == 0 {
		return span{lineStart(l.src, at), nextLine(l.src, at)}
	}
	return span{at, after}
}

func giveComments(taken, original *yaml.Node, owned []string, above int) {
	head, inside := owned[:above], slices.Clone(owned[above:])
	lost := slices.Clone(inside)
	eachComment(original, func(comment *string) {
		*comment = keepLines(*comment, &lost)
	})
	eachComment(taken, func(comment *string) {
		*comment = keepLines(*comment, &inside)
	})
	taken.HeadComment = strings.Join(slices.DeleteFunc(append(append(slices.Clone(head), lost...), taken.HeadComment), func(s string) bool { return s == "" }), "\n")
}

func eachComment(n *yaml.Node, visit func(comment *string)) {
	visit(&n.HeadComment)
	visit(&n.LineComment)
	visit(&n.FootComment)
	for _, child := range n.Content {
		eachComment(child, visit)
	}
}

func keepLines(comment string, owned *[]string) string {
	var kept []string
	for line := range strings.SplitSeq(comment, "\n") {
		if i := slices.Index(*owned, strings.TrimSpace(line)); i >= 0 {
			*owned = slices.Delete(*owned, i, i+1)
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func RebuildSequence(src []byte, want *yaml.Node, path []string) ([]byte, bool, error) {
	return rebuildSequence(src, want, path, nil, SafeDump)
}

func RebuildSequenceCompact(src []byte, want *yaml.Node, path []string) ([]byte, bool, error) {
	return rebuildSequence(src, want, path, nil, SafeDumpManifest)
}

func rebuildSequence(src []byte, want *yaml.Node, path []string, owned []string, dump dumpFunc) ([]byte, bool, error) {
	seq, ok := locateSequence(want, path)
	if !ok {
		return patchMappingPath(src, want, path, dump)
	}
	before, err := SafeLoad(src)
	if err != nil {
		return nil, false, err
	}
	kept := without(documentComments(src), owned)
	kept = append(kept, without(nodeComments(want), nodeComments(before))...)
	if len(owned) > 0 {
		left := slices.Clone(kept)
		eachComment(want, func(comment *string) {
			*comment = keepLines(*comment, &left)
		})
	}
	for try := 0; ; try++ {
		out, ok, err := patchMappingPath(src, want, path, dump)
		if err != nil || !ok {
			return nil, false, err
		}
		written := documentComments(out)
		lost, twice := without(kept, written), without(written, kept)
		switch {
		case len(lost) == 0 && (len(twice) == 0 || try == 4):
			return out, true, nil
		case try == 4:
			return nil, false, nil
		case len(lost) > 0 && isFlow(seq) && len(seq.Content) > 0:
			seq.Style &^= yaml.FlowStyle
			continue
		case len(lost) > 0:
			comment := &sequenceKey(want, path).FootComment
			if len(seq.Content) > 0 {
				comment = &seq.Content[0].HeadComment
			}
			*comment = strings.TrimSpace(strings.Join(lost, "\n") + "\n" + *comment)
		}
		for _, n := range []*yaml.Node{sequenceKey(want, path), seq} {
			eachComment(n, func(comment *string) {
				*comment = strings.Join(without(strings.Split(*comment, "\n"), twice), "\n")
			})
		}
	}
}

func sequenceKey(doc *yaml.Node, path []string) *yaml.Node {
	cur, at := doc.Content[0], 0
	for i, key := range path {
		if i > 0 {
			cur = cur.Content[at+1]
		}
		at = findMappingKeyIndex(cur, key)
	}
	return cur.Content[at]
}

func nodeComments(n *yaml.Node) (comments []string) {
	eachComment(n, func(comment *string) {
		for line := range strings.Lines(*comment) {
			if line = strings.TrimSpace(line); line != "" {
				comments = append(comments, line)
			}
		}
	})
	return comments
}

func without(comments, removed []string) []string {
	comments = slices.Clone(comments)
	for _, comment := range removed {
		if i := slices.Index(comments, comment); i >= 0 {
			comments = slices.Delete(comments, i, i+1)
		}
	}
	return comments
}

func documentComments(src []byte) (comments []string) {
	doc, err := SafeLoad(src)
	if err != nil {
		return nil
	}
	for at := 0; at < len(src); at++ {
		if src[at] != '#' {
			continue
		}
		if end := lineEnd(src, at); holds(slices.Concat(src[:at+1], src[end:]), doc) {
			comments = append(comments, string(bytes.TrimSpace(src[at:end])))
			at = end
		}
	}
	return comments
}
