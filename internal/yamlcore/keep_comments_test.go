package yamlcore

import (
	"testing"

	"go.yaml.in/yaml/v4"
)

const commentedList = `top:
  apm:
    # about one
    -   one   # first

    # about two
    - git: two
      # its ref

      ref: v1
    # about three
    - git: three
      # inside three
    # after the list
  other: 1
`

func scalarItem(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func TestSpliceSequenceElement_CommentsStayWithTheirElement(t *testing.T) {
	for _, c := range []struct {
		name string
		op   SeqOp
		idx  int
		node *yaml.Node
		want string
	}{
		{"set keeps the comment of the next element", SeqSet, 0, scalarItem("new"),
			"    # about one\n    - new\n\n    # about two\n    - git: two\n      # its ref\n\n      ref: v1\n    # about three\n    - git: three\n      # inside three\n    # after the list\n"},
		{"set replaces an element over its own blank line", SeqSet, 1, scalarItem("new"),
			"    # about one\n    -   one   # first\n\n    # about two\n    - new\n    # about three\n    - git: three\n      # inside three\n    # after the list\n"},
		{"add goes after the comment inside the last element", SeqAdd, 0, scalarItem("new"),
			"    # about one\n    -   one   # first\n\n    # about two\n    - git: two\n      # its ref\n\n      ref: v1\n    # about three\n    - git: three\n      # inside three\n    - new\n    # after the list\n"},
		{"take removes an element and its own comments", SeqTake, 1, nil,
			"    # about one\n    -   one   # first\n\n    # about three\n    - git: three\n      # inside three\n    # after the list\n"},
		{"take leaves what follows the list", SeqTake, 2, nil,
			"    # about one\n    -   one   # first\n\n    # about two\n    - git: two\n      # its ref\n\n      ref: v1\n    # after the list\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, err := SafeLoad([]byte(commentedList))
			if err != nil {
				t.Fatal(err)
			}
			out, ok, err := SpliceSequenceElement([]byte(commentedList), doc, []string{"top", "apm"}, c.op, c.idx, c.node)
			if err != nil || !ok {
				t.Fatalf("ok %v, %v", ok, err)
			}
			if want := "top:\n  apm:\n" + c.want + "  other: 1\n"; string(out) != want {
				t.Errorf("got\n%s\nwant\n%s", out, want)
			}
		})
	}
}

func TestSpliceSequenceElement_TakenNodeKeepsOnlyItsOwnComments(t *testing.T) {
	doc, err := SafeLoad([]byte(commentedList))
	if err != nil {
		t.Fatal(err)
	}
	three := doc.Content[0].Content[1].Content[1].Content[2]
	three.Content[0].FootComment = "# inside three\n# after the list"
	if _, ok, err := SpliceSequenceElement([]byte(commentedList), doc, []string{"top", "apm"}, SeqTake, 2, three); err != nil || !ok {
		t.Fatalf("ok %v, %v", ok, err)
	}
	if three.HeadComment != "# about three" || three.Content[0].FootComment != "# inside three" {
		t.Errorf("head %q, foot %q", three.HeadComment, three.Content[0].FootComment)
	}
	if _, _, err := SpliceSequenceElement([]byte(commentedList), doc, []string{"top", "apm"}, SeqTake, 3, nil); err == nil {
		t.Error("an index past the end is an error")
	}
}

func TestPatchMappingPath_KeepsWhatFollowsTheValue(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"a comment after an empty list", "a:\n  apm: []   # none\n    # later\n  b: 1\n", "a:\n  apm:   # none\n    - new\n    # later\n  b: 1\n"},
		{"a comment after no value", "a:\n  apm: # none\n    # later\n", "a:\n  apm: # none\n    - new\n    # later\n"},
		{"a list at the indent of its key", "a:\n  apm:\n  - x\n  # later\n  b: 1\n", "a:\n  apm:\n    - x\n    - new\n  # later\n  b: 1\n"},
		{"brackets on two lines", "a:\n  apm: [\n  ]\n  b: 1\n", "a:\n  apm:\n    - new\n  b: 1\n"},
		{"the end of the file", "a:\n  apm: [\n    x\n  ]\n\n# the end\n", "a:\n  apm:\n    - x\n    - new\n\n# the end\n"},
		{"no newline at the end", "a:\n  apm: []", "a:\n  apm:\n    - new\n"},
		{"a missing key at the indent of the others", "a:\n    b: 1\n# the end\n", "a:\n    b: 1\n    apm:\n      - new\n# the end\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, err := SafeLoad([]byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			section := doc.Content[0].Content[1]
			at := findMappingKeyIndex(section, "apm")
			if at < 0 {
				at = len(section.Content)
				section.Content = append(section.Content, scalarItem("apm"), nil)
			}
			list := section.Content[at+1]
			if list == nil || list.Kind != yaml.SequenceNode {
				list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
				section.Content[at+1] = list
			}
			list.Style = 0
			list.Content = append(list.Content, scalarItem("new"))
			out, ok, err := PatchMappingPath([]byte(c.src), doc, []string{"a", "apm"})
			if err != nil || !ok || string(out) != c.want {
				t.Errorf("ok %v, %v\n%s\nwant\n%s", ok, err, out, c.want)
			}
		})
	}
}

func TestPatchMappingPath_NewKeyGoesWhereTheTreeHasIt(t *testing.T) {
	const src = "a: 1\n\n# about c\nc: 3\n"
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	root := doc.Content[0]
	root.Content = append(root.Content[:2:2], append([]*yaml.Node{scalarItem("b"), scalarItem("2x")}, root.Content[2:]...)...)
	out, ok, err := PatchMappingPath([]byte(src), doc, []string{"b"})
	if want := "a: 1\nb: 2x\n\n# about c\nc: 3\n"; err != nil || !ok || string(out) != want {
		t.Errorf("ok %v, %v\n%s\nwant\n%s", ok, err, out, want)
	}
}

func TestPatchMappingPath_ScalarKeepsItsCommentOnce(t *testing.T) {
	src := []byte("top:\n  apm: old # note\n  other: 1\n")
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}
	doc.Content[0].Content[1].Content[1].Value = "new"
	out, ok, err := PatchMappingPath(src, doc, []string{"top", "apm"})
	if want := "top:\n  apm: new # note\n  other: 1\n"; err != nil || !ok || string(out) != want {
		t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, want)
	}
}
