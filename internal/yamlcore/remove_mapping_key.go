package yamlcore

import (
	"bytes"

	"go.yaml.in/yaml/v4"
)

func RemoveMappingKey(src []byte, doc *yaml.Node, path []string) (out []byte, ok bool, err error) {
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
		if idx == -1 || cur.Content[idx].Line == 0 {
			return nil, false, nil
		}
		isLast := i == len(path)-1
		if isLast {
			frames = append(frames, pathFrame{mapping: cur, keyIdx: idx})
			return removeKeySpan(src, frames)
		}
		valNode := cur.Content[idx+1]
		if valNode.Kind != yaml.MappingNode {
			return nil, false, nil
		}
		frames = append(frames, pathFrame{mapping: cur, keyIdx: idx})
		cur = valNode
	}
	return nil, false, nil
}

func removeKeySpan(src []byte, frames []pathFrame) ([]byte, bool, error) {
	level := len(frames) - 1
	f := frames[level]
	keyNode := f.mapping.Content[f.keyIdx]

	start, _ := commentAbove(src, keyNode.Line, indentLimit(f.keyIdx, keyNode.Column-1))
	end := spanEndOffset(src, frames, level)
	if end < start {
		return nil, false, nil
	}

	var buf bytes.Buffer
	buf.Write(src[:start])
	buf.Write(src[end:])
	return buf.Bytes(), true, nil
}
