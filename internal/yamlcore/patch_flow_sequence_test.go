package yamlcore

import (
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestPatchFlowSequence(t *testing.T) {
	text := func(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
	add := func(list *yaml.Node) { list.Content = append(list.Content, text("new")) }
	setLast := func(list *yaml.Node) { list.Content[len(list.Content)-1] = text("new") }
	for _, c := range []struct {
		name, src, want string
		change          func(list *yaml.Node)
	}{
		{"add", "a:\n  b:  [ 'x' ,y ]  # why\nc:  1\n", "a:\n  b:  [ 'x' ,y, new ]  # why\nc:  1\n", add},
		{"change one", "a:\n  b:  [ 'x' ,y ]  # why\nc:  1\n", "a:\n  b:  [ 'x' ,new ]  # why\nc:  1\n", setLast},
		{"add to a list on several lines", "a:\n  b: [\n    x, # one\n    y # two\n  ]\n", "a:\n  b: [\n    x, # one\n    y, new # two\n  ]\n", add},
		{"in a flow mapping", "a: {b: [x ,y], c:  1}\n", "a: {b: [x ,y, new], c:  1}\n", add},
		{"a comment inside the element", "a:\n  b: [x, [y, # why\n    z]]\n", "", setLast},
		{"an empty list", "a:\n  b: []\n", "", add},
		{"a block list", "a:\n  b:\n    - x\n", "", add},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, err := SafeLoad([]byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			c.change(nodeAt(doc, []string{"a", "b"}))
			out, ok := PatchFlowSequence([]byte(c.src), doc, []string{"a", "b"})
			if ok != (c.want != "") || ok && string(out) != c.want {
				t.Errorf("got %q, %v\nwant %q", out, ok, c.want)
			}
		})
	}
}
