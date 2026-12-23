package yamlcore

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func scalar(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func applyTo(t *testing.T, src string, change func(root *yaml.Node)) string {
	t.Helper()
	load := func() *yaml.Node {
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	after := load()
	change(after.Content[0])
	out, err := ApplyTree([]byte(src), load(), after)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func valueOf(n *yaml.Node, path ...string) *yaml.Node {
	for _, key := range path {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				n = n.Content[i+1]
				break
			}
		}
	}
	return n
}

func dropKey(n *yaml.Node, key string) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = append(n.Content[:i], n.Content[i+2:]...)
			return
		}
	}
}

func appendTo(path ...string) func(*yaml.Node) {
	return func(root *yaml.Node) {
		seq := valueOf(root, path...)
		seq.Content = append(seq.Content, scalar("new"))
		seq.Style &^= yaml.FlowStyle
	}
}

func TestApplyTree(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
		change          func(root *yaml.Node)
	}{
		{"nothing", "a:   1 # x\n\n\n", "a:   1 # x\n\n\n", func(*yaml.Node) {}},
		{"a document start and end", "---\n# top\na:   1\nl:\n- x # it\n...\n", "---\n# top\na:   1\nl:\n- x # it\n- new\n...\n", appendTo("l")},
		{"a new key before a document end", "---\na:   1\n...\n", "---\na:   1\nb: new\n...\n", func(root *yaml.Node) {
			root.Content = append(root.Content, scalar("b"), scalar("new"))
		}},
		{"a new key after a comment at the end", "a:   1\n\n# end\n", "a:   1\n\n# end\nb: new\n", func(root *yaml.Node) {
			root.Content = append(root.Content, scalar("b"), scalar("new"))
		}},
		{"a new key in the middle", "a:   1 # x\n\n# about c\nc: 3\n", "a:   1 # x\nb: new\n\n# about c\nc: 3\n", func(root *yaml.Node) {
			root.Content = append(root.Content[:2:2], append([]*yaml.Node{scalar("b"), scalar("new")}, root.Content[2:]...)...)
		}},
		{"a key taken out", "a:   1\nb:\n  # deep\n  c: 2\n\n# about d\nd:   4\n", "a:   1\n\n# about d\nd:   4\n", func(root *yaml.Node) { dropKey(root, "b") }},
		{"the first key of an item taken out", "l:\n  - a: 1\n    b:   2 # b\n", "l:\n  - b:   2 # b\n", func(root *yaml.Node) {
			dropKey(valueOf(root, "l").Content[0], "a")
		}},
		{"the first key of an item with a comment after it", "l:\n  - a: 1\n    # about b\n    b:   2\n", "l:\n  -\n    # about b\n    b:   2\n", func(root *yaml.Node) {
			dropKey(valueOf(root, "l").Content[0], "a")
		}},
		{"a deep comment stays with its item", "l:\n  - a: 1\n    # in a\n  # after\n\nz: 1\n", "l:\n  - a: 1\n    # in a\n  - new\n  # after\n\nz: 1\n", appendTo("l")},
		{"a dash on its own line", "l:\n  -\n    a: 1 # x\nz:   1\n", "l:\n  -\n    a: 1 # x\n  - new\nz:   1\n", appendTo("l")},
		{"a quoted key", "\"l\" : [] # none\nz:   1\n", "\"l\" : # none\n  - new\nz:   1\n", appendTo("l")},
		{"a list in brackets over several lines", "l: [ a, 'b',\n  \"c]\" ] # all\nz:   1\n", "l: # all\n  - a\n  - 'b'\n  - \"c]\"\n  - new\nz:   1\n", appendTo("l")},
		{"a list in brackets stays in brackets", "l: [ a, b ] # all\nz:   1\n", "l: [a] # all\nz:   1\n", func(root *yaml.Node) {
			l := valueOf(root, "l")
			l.Content = l.Content[:1]
		}},
		{"a null written out", "l: ~ # none\nz:   1\n", "l: # none\n  - new\nz:   1\n", func(root *yaml.Node) {
			root.Content[1] = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{scalar("new")}}
		}},
		{"characters of more than one byte", "é: 'ü' # ö\nl:\n  - 'ä' # ö\n", "é: 'ü' # ö\nl:\n  - 'ß' # ö\n", func(root *yaml.Node) {
			valueOf(root, "l").Content[0].Value = "ß"
		}},
		{"the last item of a list taken out", "l: # all\n  - a # it\nz:   1\n", "l: [] # all\nz:   1\n", func(root *yaml.Node) { valueOf(root, "l").Content = nil }},
		{"an item another list takes", "l:\n    # it\n    - a:   1 # x\n\n      b: 2\nm:\n- c   # y\n", "l: []\nm:\n- c   # y\n# it\n- a:   1 # x\n\n  b: 2\n", func(root *yaml.Node) {
			l, m := valueOf(root, "l"), valueOf(root, "m")
			m.Content = append(m.Content, l.Content[0])
			l.Content = nil
		}},
		{"a mapping in braces is written again", "{a: 1, l: [x]}\n", "{a: 1, l: [x, new]}\n", func(root *yaml.Node) {
			l := valueOf(root, "l")
			l.Content = append(l.Content, scalar("new"))
		}},
		{"a value over several lines is written again", "a:   1 # x\nb: one\n  two\n", "a: 1 # x\nb: new\n", func(root *yaml.Node) { valueOf(root, "b").Value = "new" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := applyTo(t, tc.src, tc.change); got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
			if got := applyTo(t, crlf(tc.src), tc.change); got != crlf(tc.want) {
				t.Errorf("CRLF: got\n%q\nwant\n%q", got, crlf(tc.want))
			}
		})
	}
}
