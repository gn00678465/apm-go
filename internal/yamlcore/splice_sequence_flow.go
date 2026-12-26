package yamlcore

import "go.yaml.in/yaml/v4"

func RebuildSequenceValueDropping(src []byte, doc *yaml.Node, path []string, drop []int) (out []byte, ok bool, err error) {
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

	cur := root
	var seq *yaml.Node
	for i, key := range path {
		idx := findMappingKeyIndex(cur, key)
		if idx == -1 || cur.Content[idx].Line == 0 {
			return nil, false, nil
		}
		valNode := cur.Content[idx+1]
		if i == len(path)-1 {
			if valNode.Kind != yaml.SequenceNode {
				return nil, false, nil
			}
			seq = valNode
			break
		}
		if valNode.Kind != yaml.MappingNode {
			return nil, false, nil
		}
		cur = valNode
	}
	if seq == nil {
		return nil, false, nil
	}

	if len(drop) > 0 {
		dropSet := make(map[int]bool, len(drop))
		for _, i := range drop {
			dropSet[i] = true
		}
		keep := make([]*yaml.Node, 0, len(seq.Content))
		for i, el := range seq.Content {
			if dropSet[i] {
				continue
			}
			keep = append(keep, el)
		}
		seq.Content = keep
	}

	return PatchMappingPath(src, doc, path)
}
