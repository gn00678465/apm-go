package yamlcore

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

func CarryItemComments(oldItem, newItem *yaml.Node) {
	if oldItem == nil || newItem == nil {
		return
	}
	existing := nodeComments(newItem)
	carryNode(oldItem, newItem, &existing)
}

func carryNode(old, dst *yaml.Node, existing *[]string) {
	carryLines(&dst.HeadComment, old.HeadComment, existing, false)
	switch {
	case old.Kind == yaml.MappingNode && dst.Kind == yaml.MappingNode:
		carryLines(&dst.LineComment, old.LineComment, existing, false)
		carryLines(&dst.FootComment, old.FootComment, existing, false)
		carryMapping(old, dst, existing)
	case old.Kind == yaml.SequenceNode && dst.Kind == yaml.SequenceNode:
		carryLines(&dst.LineComment, old.LineComment, existing, false)
		carryLines(&dst.FootComment, old.FootComment, existing, false)
		carrySequence(old, dst, existing)
	case old.Kind == yaml.ScalarNode && dst.Kind == yaml.ScalarNode:
		carryLines(&dst.LineComment, old.LineComment, existing, false)
		carryLines(&dst.FootComment, old.FootComment, existing, false)
	default:
		var dropped []string
		collectLines(&dropped, old.LineComment, existing)
		for _, child := range old.Content {
			collectSubtreeLines(&dropped, child, existing)
		}
		collectLines(&dropped, old.FootComment, existing)
		if dst.Kind == yaml.MappingNode && len(dst.Content) >= 2 {
			appendRawLines(&dst.Content[len(dst.Content)-2].FootComment, dropped)
			return
		}
		if dst.Kind == yaml.ScalarNode && len(dropped) > 0 && dst.LineComment == "" && old.LineComment != "" {
			first, _, _ := strings.Cut(strings.TrimSpace(old.LineComment), "\n")
			if first != "" && slices.Contains(dropped, first) {
				dst.LineComment = first
				dropped = without(dropped, []string{first})
			}
		}
		appendRawLines(&dst.FootComment, dropped)
	}
}

func carryMapping(old, dst *yaml.Node, existing *[]string) {
	used := make([]bool, len(dst.Content)/2)
	var pending []string
	for i := 0; i+1 < len(old.Content); i += 2 {
		oldKey, oldVal := old.Content[i], old.Content[i+1]
		j := findUnusedMappingKey(dst, used, oldKey.Value)
		if j < 0 {
			collectSubtreeLines(&pending, oldKey, existing)
			collectSubtreeLines(&pending, oldVal, existing)
			continue
		}
		used[j/2] = true
		dstKey, dstVal := dst.Content[j], dst.Content[j+1]
		if len(pending) > 0 {
			prependRawLines(&dstKey.HeadComment, pending)
			pending = nil
		}
		carryLines(&dstKey.HeadComment, oldKey.HeadComment, existing, false)
		carryPairLineComments(oldKey, oldVal, dstKey, dstVal, existing)
		switch {
		case oldVal.Kind == yaml.MappingNode && dstVal.Kind == yaml.MappingNode:
			carryLines(&dstVal.HeadComment, oldVal.HeadComment, existing, false)
			carryLines(&dstVal.FootComment, oldVal.FootComment, existing, false)
			carryMapping(oldVal, dstVal, existing)
		case oldVal.Kind == yaml.SequenceNode && dstVal.Kind == yaml.SequenceNode:
			carryLines(&dstVal.HeadComment, oldVal.HeadComment, existing, false)
			carryLines(&dstVal.FootComment, oldVal.FootComment, existing, false)
			if isFlow(dstVal) {
				var inner []string
				for _, child := range oldVal.Content {
					collectSubtreeLines(&inner, child, existing)
				}
				appendRawLines(&dstKey.FootComment, inner)
			} else {
				carrySequence(oldVal, dstVal, existing)
			}
		case oldVal.Kind == yaml.ScalarNode && dstVal.Kind == yaml.ScalarNode:
			carryLines(&dstVal.HeadComment, oldVal.HeadComment, existing, false)
			carryLines(&dstVal.FootComment, oldVal.FootComment, existing, false)
		default:
			var inner []string
			collectLines(&inner, oldVal.HeadComment, existing)
			for _, child := range oldVal.Content {
				collectSubtreeLines(&inner, child, existing)
			}
			collectLines(&inner, oldVal.FootComment, existing)
			appendRawLines(&dstKey.FootComment, inner)
		}
		carryLines(&dstKey.FootComment, oldKey.FootComment, existing, false)
	}
	if len(pending) > 0 {
		if len(dst.Content) >= 2 {
			appendRawLines(&dst.Content[len(dst.Content)-2].FootComment, pending)
		} else {
			appendRawLines(&dst.FootComment, pending)
		}
	}
}

func carryPairLineComments(oldKey, oldVal, dstKey, dstVal *yaml.Node, existing *[]string) {
	var keyLines, valLines []string
	collectLines(&keyLines, oldKey.LineComment, existing)
	collectLines(&valLines, oldVal.LineComment, existing)
	if len(keyLines) == 0 && len(valLines) == 0 {
		return
	}
	if isBlockCollection(dstVal) {
		if dstKey.LineComment == "" && len(keyLines) > 0 {
			dstKey.LineComment = keyLines[0]
			keyLines = keyLines[1:]
		} else if dstKey.LineComment == "" && len(valLines) > 0 {
			dstKey.LineComment = valLines[0]
			valLines = valLines[1:]
		}
		appendRawLines(&dstKey.FootComment, keyLines)
		appendRawLines(&dstKey.FootComment, valLines)
		return
	}
	if dstVal.LineComment == "" && len(valLines) > 0 {
		dstVal.LineComment = valLines[0]
		valLines = valLines[1:]
	} else if dstVal.LineComment == "" && len(keyLines) > 0 {
		dstVal.LineComment = keyLines[0]
		keyLines = keyLines[1:]
	}
	appendRawLines(&dstKey.FootComment, keyLines)
	appendRawLines(&dstKey.FootComment, valLines)
}

func carrySequence(old, dst *yaml.Node, existing *[]string) {
	if isFlow(dst) {
		var inner []string
		for _, child := range old.Content {
			collectSubtreeLines(&inner, child, existing)
		}
		appendRawLines(&dst.FootComment, inner)
		return
	}
	used := make([]bool, len(dst.Content))
	var pending []string
	for _, oldEl := range old.Content {
		j := -1
		for k, dstEl := range dst.Content {
			if !used[k] && SameValue(oldEl, dstEl) {
				j = k
				break
			}
		}
		if j < 0 {
			collectSubtreeLines(&pending, oldEl, existing)
			continue
		}
		used[j] = true
		if len(pending) > 0 {
			prependRawLines(&dst.Content[j].HeadComment, pending)
			pending = nil
		}
		carryNode(oldEl, dst.Content[j], existing)
	}
	if len(pending) > 0 {
		if len(dst.Content) > 0 {
			last := dst.Content[len(dst.Content)-1]
			if last.Kind == yaml.MappingNode && len(last.Content) >= 2 {
				appendRawLines(&last.Content[len(last.Content)-2].FootComment, pending)
			} else {
				appendRawLines(&last.FootComment, pending)
			}
		} else {
			appendRawLines(&dst.FootComment, pending)
		}
	}
}

func isBlockCollection(n *yaml.Node) bool {
	return !isFlow(n) && (n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode)
}

func findUnusedMappingKey(m *yaml.Node, used []bool, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !used[i/2] && m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func collectSubtreeLines(out *[]string, n *yaml.Node, existing *[]string) {
	if n == nil {
		return
	}
	collectLines(out, n.HeadComment, existing)
	collectLines(out, n.LineComment, existing)
	for _, child := range n.Content {
		collectSubtreeLines(out, child, existing)
	}
	collectLines(out, n.FootComment, existing)
}

func collectLines(out *[]string, comment string, existing *[]string) {
	if comment == "" {
		return
	}
	for line := range strings.SplitSeq(comment, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if i := slices.Index(*existing, trimmed); i >= 0 {
			*existing = slices.Delete(*existing, i, i+1)
			continue
		}
		*out = append(*out, trimmed)
	}
}

func carryLines(dst *string, src string, existing *[]string, prepend bool) {
	var lines []string
	collectLines(&lines, src, existing)
	if len(lines) == 0 {
		return
	}
	if prepend {
		prependRawLines(dst, lines)
		return
	}
	appendRawLines(dst, lines)
}

func appendRawLines(dst *string, lines []string) {
	if len(lines) == 0 {
		return
	}
	joined := strings.Join(lines, "\n")
	if *dst == "" {
		*dst = joined
		return
	}
	*dst += "\n" + joined
}

func prependRawLines(dst *string, lines []string) {
	if len(lines) == 0 {
		return
	}
	joined := strings.Join(lines, "\n")
	if *dst == "" {
		*dst = joined
		return
	}
	*dst = joined + "\n" + *dst
}
