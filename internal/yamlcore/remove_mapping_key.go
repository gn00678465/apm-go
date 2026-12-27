package yamlcore

import (
	"math"
	"slices"

	"go.yaml.in/yaml/v4"
)

func RemoveMappingKey(src []byte, doc *yaml.Node, path []string) (out []byte, ok bool, err error) {
	if len(path) == 0 {
		return nil, false, nil
	}
	want := cloneNode(doc)
	cur, left := doc, want
	if cur.Kind == yaml.DocumentNode && len(cur.Content) > 0 {
		cur, left = cur.Content[0], left.Content[0]
	}

	var frames []pathFrame
	for i, key := range path {
		if cur.Kind != yaml.MappingNode {
			return nil, false, nil
		}
		idx := findMappingKeyIndex(cur, key)
		if idx == -1 || cur.Content[idx].Line == 0 {
			return nil, false, nil
		}
		frames = append(frames, pathFrame{mapping: cur, keyIdx: idx})
		if i == len(path)-1 {
			left.Content = slices.Delete(left.Content, idx, idx+2)
			break
		}
		cur, left = cur.Content[idx+1], left.Content[idx+1]
	}
	cuts, ok := pairCuts(src, frames)
	if !ok {
		return nil, false, nil
	}
	if out = cut(src, cuts); !holds(out, want) {
		last := &cuts[len(cuts)-1]
		last.end = afterBlankLines(src, last.end)
		if out = cut(src, cuts); !holds(out, want) {
			return nil, false, nil
		}
	}
	return out, true, nil
}

func pairCuts(src []byte, frames []pathFrame) ([]span, bool) {
	level := len(frames) - 1
	f := frames[level]
	l := &layout{src: src}
	mapping := l.untagged(f.mapping)
	if isFlow(mapping) {
		return l.flowCuts(mapping, f.keyIdx/2)
	}
	pairs, ok := l.pairs(mapping, mapping.Column-1)
	if !ok {
		return nil, false
	}
	floor, indent := 0, math.MaxInt
	if i := f.keyIdx / 2; i > 0 {
		floor, indent = nextLine(src, pairs[i-1].end), mapping.Column-1
	}
	start := commentAbove(src, lineStartOffset(src, mapping.Content[f.keyIdx].Line), floor, indent)
	end := spanEndOffset(src, frames, level)
	if end < start {
		return nil, false
	}
	return []span{{start, end}}, true
}
