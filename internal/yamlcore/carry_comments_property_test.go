package yamlcore

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func strMapItem(pairs ...string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(pairs); i += 2 {
		n.Content = append(n.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: pairs[i]},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: pairs[i+1]},
		)
	}
	return n
}

func extractCommentTokens(src string) []string {
	var tokens []string
	for line := range strings.SplitSeq(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if idx := strings.Index(line, "#"); idx >= 0 {
			tokens = append(tokens, strings.TrimSpace(line[idx:]))
		}
	}
	return tokens
}

func TestCarryItemComments_PropertyPreservesAllCommentsAndValues(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	keys := []string{"name", "source", "version", "ref", "command", "url", "transport", "subdir"}
	commentID := 0
	nextComment := func() string {
		commentID++
		return fmt.Sprintf("# c%d", commentID)
	}
	maybeComment := func(p float64) string {
		if rng.Float64() < p {
			return nextComment()
		}
		return ""
	}
	buildEntry := func(subset []string, withComments, flow bool) ([]string, []string) {
		var pairs []string
		var lines []string
		for i, k := range subset {
			v := fmt.Sprintf("v%d", rng.Intn(5))
			pairs = append(pairs, k, v)
			if withComments && !flow {
				if i > 0 {
					if hc := maybeComment(0.45); hc != "" {
						lines = append(lines, "      "+hc)
					}
				}
				prefix := "    - "
				if i > 0 {
					prefix = "      "
				}
				lc := maybeComment(0.5)
				if lc != "" {
					lines = append(lines, fmt.Sprintf("%s%s: %s %s", prefix, k, v, lc))
				} else {
					lines = append(lines, fmt.Sprintf("%s%s: %s", prefix, k, v))
				}
			}
		}
		if withComments && flow {
			var parts []string
			for i := 0; i+1 < len(pairs); i += 2 {
				parts = append(parts, fmt.Sprintf("%s: %s", pairs[i], pairs[i+1]))
			}
			line := "    - {" + strings.Join(parts, ", ") + "}"
			if lc := maybeComment(0.75); lc != "" {
				line += " " + lc
			}
			lines = append(lines, line)
		}
		if withComments {
			if fc := maybeComment(0.35); fc != "" {
				lines = append(lines, "      "+fc)
			}
		}
		return pairs, lines
	}

	for run := range 300 {
		useCRLF := run%5 == 0
		useCompact := run%3 == 0
		useFlow := run%4 == 0
		oldPerm := rng.Perm(len(keys))
		oldCount := 1 + rng.Intn(5)
		oldKeys := make([]string, oldCount)
		for i := range oldCount {
			oldKeys[i] = keys[oldPerm[i]]
		}
		newPerm := rng.Perm(len(keys))
		newCount := 1 + rng.Intn(5)
		newKeys := make([]string, newCount)
		for i := range newCount {
			newKeys[i] = keys[newPerm[i]]
		}
		if run%7 == 0 {
			newKeys[0] = oldKeys[0]
		}

		_, itemLines := buildEntry(oldKeys, true, useFlow)
		newPairs, _ := buildEntry(newKeys, false, false)

		above := "    # above-target"
		after := "    # after-target"
		tail := "    # end-of-list"
		src := strings.Join(append(append([]string{
			"root:",
			"  items:",
			"    # first-note",
			"    - name: first",
			"      source: s0 # first-tail",
			"",
			above,
		}, itemLines...),
			"",
			after,
			"    - name: last",
			"      source: s9 # last-tail",
			tail,
			"other: 1",
			""), "\n")
		if useCRLF {
			src = strings.ReplaceAll(src, "\n", "\r\n")
		}

		wantComments := extractCommentTokens(src)
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatalf("run %d: load failed: %v\n%s", run, err, src)
		}
		oldItem := doc.Content[0].Content[1].Content[1].Content[1]
		newItem := strMapItem(newPairs...)
		if run%11 == 0 {
			newItem = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "bare"}
		} else if run%13 == 0 {
			newItem.Content = append(newItem.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tags"},
				&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle, Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "x"},
				}},
			)
		}

		CarryItemComments(oldItem, newItem)
		spliceFn := SpliceSequenceElement
		if useCompact {
			spliceFn = SpliceSequenceElementCompact
		}
		out, ok, err := spliceFn([]byte(src), doc, []string{"root", "items"}, SeqSet, 1, newItem)
		if err != nil || !ok {
			t.Fatalf("run %d: splice ok=%v err=%v\n%s", run, ok, err, src)
		}
		outStr := string(out)
		gotComments := extractCommentTokens(outStr)
		wantSorted := slices.Clone(wantComments)
		gotSorted := slices.Clone(gotComments)
		slices.Sort(wantSorted)
		slices.Sort(gotSorted)
		if !slices.Equal(wantSorted, gotSorted) {
			t.Fatalf("run %d: comment multiset mismatch\nwant: %v\ngot:  %v\nsrc:\n%s\nout:\n%s", run, wantSorted, gotSorted, src, outStr)
		}
		if useCRLF {
			if strings.Count(outStr, "\r\n") != strings.Count(outStr, "\n") {
				t.Fatalf("run %d: mixed line endings:\n%q", run, outStr)
			}
		}
		reparsed, err := SafeLoad(out)
		if err != nil {
			t.Fatalf("run %d: output invalid YAML: %v\n%s", run, err, outStr)
		}
		gotItem := reparsed.Content[0].Content[1].Content[1].Content[1]
		if !SameValue(gotItem, newItem) {
			t.Fatalf("run %d: item semantic value changed\nsrc:\n%s\nout:\n%s", run, src, outStr)
		}
	}
}

func TestCarryItemComments_DuplicateCommentAboveAndInside(t *testing.T) {
	src := "items:\n  # same\n  - name: b\n    # same\n    source: ./b\n  # end\n"
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	oldItem := doc.Content[0].Content[1].Content[0]
	newItem := strMapItem("name", "b", "source", "./b", "tags", "x")
	CarryItemComments(oldItem, newItem)
	out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got := extractCommentTokens(string(out)); !slices.Equal(got, []string{"# same", "# same", "# end"}) {
		t.Fatalf("got comments %v\nout:\n%s", got, out)
	}
	lines := strings.Split(string(out), "\n")
	aboveDash := strings.TrimSpace(lines[1])
	insideDash := strings.TrimSpace(lines[3])
	if aboveDash != "# same" || insideDash != "# same" {
		t.Fatalf("expected # same both above and inside dash, got:\n%s", out)
	}
}

func TestCarryItemComments_NestedMappingAndBlockSeq(t *testing.T) {
	src := strings.Join([]string{
		"items:",
		"  - name: b",
		"    registry: false",
		"    env: # env-line",
		"      # above-a",
		"      A: '1' # a-tail",
		"      # above-b",
		"      B: '2' # b-tail",
		"    args: # args-line",
		"      # above-arg",
		"      - server.js # arg-tail",
		"  # end",
		"",
	}, "\n")
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	oldItem := doc.Content[0].Content[1].Content[0]
	newItem := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "b"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "registry"},
			{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "env"},
			strMapItem("A", "2"),
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "args"},
			{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "server.js"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "extra.js"},
			}},
		},
	}
	CarryItemComments(oldItem, newItem)
	out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	want := extractCommentTokens(src)
	got := extractCommentTokens(string(out))
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("comment mismatch\nwant: %v\ngot:  %v\nout:\n%s", want, got, out)
	}
}

func TestCarryItemComments_KeyLineCommentOnFlowAndBlockScalar(t *testing.T) {
	src := strings.Join([]string{
		"items:",
		"  - name: a",
		"    tags: # tags-key-line",
		"      # inside-tag",
		"      - x # x-tail",
		"    note: | # note-val-line",
		"      hello",
		"  # after",
		"",
	}, "\n")
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	oldItem := doc.Content[0].Content[1].Content[0]
	newItem := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "a"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tags"},
			{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle, Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "x"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "y"},
			}},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "note"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "world\n", Style: yaml.LiteralStyle},
		},
	}
	CarryItemComments(oldItem, newItem)
	out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	want := extractCommentTokens(src)
	got := extractCommentTokens(string(out))
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("comment mismatch\nwant: %v\ngot:  %v\nout:\n%s", want, got, out)
	}
}

func TestCarryItemComments_FlowMappingAndSequenceToBlock(t *testing.T) {
	t.Run("flow mapping with trailing line comment", func(t *testing.T) {
		src := "items:\n  - {name: a, source: ./a} # keep\n"
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		oldItem := doc.Content[0].Content[1].Content[0]
		newItem := strMapItem("name", "a", "source", "./a", "version", "1.0.0")
		CarryItemComments(oldItem, newItem)
		out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
		if err != nil || !ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if got := strings.Count(string(out), "# keep"); got != 1 {
			t.Fatalf("expected # keep once, got %d:\n%s", got, out)
		}
		reparsed, err := SafeLoad(out)
		if err != nil {
			t.Fatalf("invalid yaml: %v\n%s", err, out)
		}
		if !SameValue(reparsed.Content[0].Content[1].Content[0], newItem) {
			t.Fatalf("value changed:\n%s", out)
		}
	})

	t.Run("flow mapping to block mapping ending with nested block map", func(t *testing.T) {
		src := "items:\n  - {name: b, transport: stdio, command: b} # keep\n"
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		oldItem := doc.Content[0].Content[1].Content[0]
		newItem := &yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "b"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "headers"},
				strMapItem("X", "1"),
			},
		}
		CarryItemComments(oldItem, newItem)
		out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
		if err != nil || !ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if got := strings.Count(string(out), "# keep"); got != 1 {
			t.Fatalf("expected # keep once, got %d:\n%s", got, out)
		}
	})

	t.Run("flow sequence with trailing line comment to block sequence", func(t *testing.T) {
		src := "items:\n  - [a, b] # keep\n"
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		oldItem := doc.Content[0].Content[1].Content[0]
		newItem := &yaml.Node{
			Kind: yaml.SequenceNode,
			Tag:  "!!seq",
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "a"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "b"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "c"},
			},
		}
		CarryItemComments(oldItem, newItem)
		out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"items"}, SeqSet, 0, newItem)
		if err != nil || !ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if got := strings.Count(string(out), "# keep"); got != 1 {
			t.Fatalf("expected # keep once, got %d:\n%s", got, out)
		}
	})
}
