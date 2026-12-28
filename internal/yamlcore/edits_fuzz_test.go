package yamlcore

import (
	"fmt"
	"math/rand"
	"runtime/debug"
	"slices"
	"testing"

	"go.yaml.in/yaml/v4"
)

func sameTree(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.ShortTag() != b.ShortTag() || len(a.Content) != len(b.Content) || a.Value != b.Value && a.ShortTag() != "!!null" {
		return false
	}
	for i := range a.Content {
		if !sameTree(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

func nodeAt(doc *yaml.Node, path []string) *yaml.Node {
	n := doc.Content[0]
	for _, key := range path {
		for i := 0; ; i += 2 {
			if n.Content[i].Value == key {
				n = n.Content[i+1]
				break
			}
		}
	}
	return n
}

func eachPath(n *yaml.Node, path []string, visit func(path []string, n *yaml.Node)) {
	visit(path, n)
	seen := map[string]bool{}
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if key := n.Content[i].Value; !seen[key] {
			seen[key] = true
			eachPath(n.Content[i+1], append(slices.Clone(path), key), visit)
		}
	}
}

func scalars(n *yaml.Node) (all []*yaml.Node) {
	if n.Kind == yaml.ScalarNode {
		return []*yaml.Node{n}
	}
	for i, child := range n.Content {
		if n.Kind != yaml.MappingNode || i%2 == 1 {
			all = append(all, scalars(child)...)
		}
	}
	return all
}

func brokenEdit(src []byte) (loaded bool, edits int, problem string) {
	name := "SafeLoad"
	defer func() {
		if p := recover(); p != nil {
			problem = fmt.Sprintf("%s of %q: panic: %v\n%s", name, src, p, debug.Stack())
		}
	}()
	doc, err := SafeLoad(src)
	if err != nil {
		return false, 0, ""
	}
	load := func() *yaml.Node {
		again, _ := SafeLoad(src)
		return again
	}
	added := func() *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "added"} }
	try := func(edit string, change func(want *yaml.Node), run func(changed *yaml.Node) ([]byte, bool, error)) {
		if problem != "" {
			return
		}
		name = edit
		want, changed := load(), load()
		change(want)
		change(changed)
		out, ok, err := run(changed)
		if err != nil || !ok {
			return
		}
		edits++
		got, err := SafeLoad(out)
		if err != nil {
			problem = fmt.Sprintf("%s of %q cannot be read again: %v\n%q", name, src, err, out)
		} else if !sameTree(got, want) {
			problem = fmt.Sprintf("%s of %q gives another value:\n%q", name, src, out)
		}
	}
	eachPath(doc.Content[0], nil, func(path []string, n *yaml.Node) {
		switch n.Kind {
		case yaml.MappingNode:
			key := append(slices.Clone(path), "added")
			try(fmt.Sprintf("new key %q", key), func(want *yaml.Node) {
				m := nodeAt(want, path)
				m.Content = append(m.Content, added(), &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{added()}})
			}, func(changed *yaml.Node) ([]byte, bool, error) { return PatchMappingPath(src, changed, key) })
		case yaml.SequenceNode:
			for i := range n.Content {
				remove := func(want *yaml.Node) {
					seq := nodeAt(want, path)
					seq.Content = slices.Delete(seq.Content, i, i+1)
				}
				try(fmt.Sprintf("remove %q[%d]", path, i), remove, func(*yaml.Node) ([]byte, bool, error) {
					return RemoveSequenceElements(src, load(), path, []int{i})
				})
				try(fmt.Sprintf("take %q[%d]", path, i), remove, func(*yaml.Node) ([]byte, bool, error) {
					return SpliceSequenceElement(src, load(), path, SeqTake, i, added())
				})
				try(fmt.Sprintf("set %q[%d]", path, i), func(want *yaml.Node) { nodeAt(want, path).Content[i] = added() }, func(*yaml.Node) ([]byte, bool, error) {
					return SpliceSequenceElement(src, load(), path, SeqSet, i, added())
				})
			}
			grow := func(want *yaml.Node) {
				seq := nodeAt(want, path)
				seq.Content = append(seq.Content, added())
			}
			try(fmt.Sprintf("add to %q", path), grow, func(*yaml.Node) ([]byte, bool, error) {
				return SpliceSequenceElement(src, load(), path, SeqAdd, 0, added())
			})
			if len(path) > 0 {
				try(fmt.Sprintf("patch %q", path), grow, func(changed *yaml.Node) ([]byte, bool, error) { return PatchMappingPath(src, changed, path) })
				try(fmt.Sprintf("patch flow %q", path), grow, func(changed *yaml.Node) ([]byte, bool, error) {
					out, ok := PatchFlowSequence(src, changed, path)
					return out, ok, nil
				})
				try(fmt.Sprintf("rebuild %q", path), grow, func(changed *yaml.Node) ([]byte, bool, error) { return RebuildSequence(src, changed, path) })
			}
		}
		if len(path) == 0 {
			return
		}
		try(fmt.Sprintf("list in place of %q", path), func(want *yaml.Node) {
			*nodeAt(want, path) = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{added()}}
		}, func(changed *yaml.Node) ([]byte, bool, error) { return PatchMappingPath(src, changed, path) })
		try(fmt.Sprintf("remove key %q", path), func(want *yaml.Node) {
			m := nodeAt(want, path[:len(path)-1])
			for i := 0; i < len(m.Content); i += 2 {
				if m.Content[i].Value == path[len(path)-1] {
					m.Content = slices.Delete(m.Content, i, i+2)
					return
				}
			}
		}, func(*yaml.Node) ([]byte, bool, error) { return RemoveMappingKey(src, load(), path) })
	})
	for i := range scalars(doc) {
		try(fmt.Sprintf("replace scalar %d", i), func(want *yaml.Node) { *scalars(want)[i] = *added() }, func(*yaml.Node) ([]byte, bool, error) {
			out, ok := ReplaceScalarValue(src, scalars(load())[i], "added")
			return out, ok, nil
		})
	}
	return true, edits, problem
}

type documentWriter struct {
	r *rand.Rand
}

func (w documentWriter) pick(options ...string) string { return options[w.r.Intn(len(options))] }

func (w documentWriter) lineBreak() string {
	return w.pick("\n", "\n", "\r\n", "\r", "\u0085", "\u2028", "\u2029")
}

func (w documentWriter) gap(in string) string {
	return w.pick("", " ", " ", "\t", w.lineBreak()+in, " # c, ] }: x"+w.lineBreak()+in)
}

func (w documentWriter) tag(name string) string {
	return w.pick("", "!!"+name, "!!"+name, "!<tag:yaml.org,2002:"+name+">")
}

func (w documentWriter) value(in string, depth int) string {
	kind := w.r.Intn(6)
	if depth == 0 {
		kind = w.r.Intn(2)
	}
	switch kind {
	case 0:
		return w.pick("", " x", " 'y'", " \"z\"", " ~", " !!null", " !!str", " |+"+w.lineBreak()+in+"  t"+w.lineBreak(), " >-"+w.lineBreak()+in+"  t")
	case 1:
		return " " + w.tag("str") + w.pick(" ", " ", w.gap(in)) + "x"
	case 2:
		return " " + w.tag("seq") + w.gap(in) + "[" + w.gap(in) + w.pick("", "x"+w.gap(in), "x,"+w.gap(in)+w.tag("map")+" {a: b}"+w.gap(in)+",") + "]"
	case 3:
		return " " + w.tag("map") + w.gap(in) + "{" + w.gap(in) + w.pick("", "a:"+w.value(in, 0), "a: x,"+w.gap(in)+"b: "+w.tag("seq")+"[]") + "}"
	}
	entry, tag := func(i int) string { return "ab"[i:i+1] + ":" }, w.tag("map")
	if kind == 4 {
		entry, tag = func(int) string { return "-" }, w.tag("seq")
	}
	text := w.pick(" "+tag, " "+tag, w.lineBreak()+in+tag) + w.pick("", " ", " # c") + w.lineBreak()
	for i := range 1 + w.r.Intn(2) {
		text += w.pick("", "", in+"# c"+w.lineBreak(), w.lineBreak()) + in + entry(i) + w.value(in+w.pick(" ", "  "), depth-1) + w.pick("", " # c") + w.lineBreak()
	}
	return text
}

func (w documentWriter) document() []byte {
	text := w.pick("", "", "\ufeff", "---"+w.lineBreak(), "# c"+w.lineBreak())
	for _, key := range []string{"a", "b"}[:1+w.r.Intn(2)] {
		text += key + ":" + w.value(w.pick("  ", " "), 2) + w.pick("", " # c") + w.lineBreak()
	}
	src := []byte(text + w.pick("", "", "..."+w.lineBreak()))
	for range w.r.Intn(3) {
		at := w.r.Intn(len(src) + 1)
		end := min(at+w.r.Intn(3), len(src))
		piece := w.pick("", string([]byte{byte(w.r.Intn(256))}), w.lineBreak(), "!!map", "!!seq", "!<", ">", "!", "#", " ", "\t", "{", "}", "[", "]", ",", ":", "-", "?", "|+", "'", "\"")
		src = slices.Concat(src[:at], []byte(piece), src[end:])
	}
	return src
}

func TestEdits_AnyBytesGiveAFileThatReadsBack(t *testing.T) {
	const runs = 1500
	w := documentWriter{rand.New(rand.NewSource(5))}
	read, edited := 0, 0
	for run := range runs {
		loaded, edits, problem := brokenEdit(w.document())
		if problem != "" {
			t.Fatalf("run %d: %s", run, problem)
		}
		if loaded {
			read++
		}
		edited += edits
	}
	if read < runs/3 || edited < runs {
		t.Fatalf("%d of %d documents were read and %d edits made: too few to show anything", read, runs, edited)
	}
}

func FuzzEdits(f *testing.F) {
	for _, tag := range []string{"!!map", "!!seq", "!<tag:yaml.org,2002:map>"} {
		for _, lineBreak := range []string{"\n", "\r\n", "\r", "\u0085", "\u2028", "\u2029"} {
			body := "  b: [] # c"
			if tag == "!!seq" {
				body = "  - b # c"
			}
			f.Add([]byte("a: " + tag + lineBreak + body + lineBreak))
			f.Add([]byte("a: {b: " + tag + lineBreak + " {}, c: !!null # c" + lineBreak + " ~}"))
		}
	}
	f.Add([]byte("a: !<tag:yaml.org,2002:map\n  b: 1\n"))
	f.Add([]byte("a:\n  - |+\n    b\n\n  # c\n  - !!map {b: 'c'}\n...\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 300 {
			t.Skip("longer than a file these edits need")
		}
		if _, _, problem := brokenEdit(src); problem != "" {
			t.Fatal(problem)
		}
	})
}
