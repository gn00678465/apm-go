package yamlcore

import (
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestSpliceSequenceElement_RemovedElementTakesItsOwnComments(t *testing.T) {
	const block = "# about one\n    - one # first\n    # about two\n    - git: two\n      # inside two\n    # about three\n    - three\n    # after the list\n"
	for _, c := range []struct {
		name, src string
		idx       int
		want      string
	}{
		{"first of a block list", "apm:\n    " + block, 0, "apm:\n    # about two\n    - git: two\n      # inside two\n    # about three\n    - three\n    # after the list\n"},
		{"middle of a block list", "apm:\n    " + block, 1, "apm:\n    # about one\n    - one # first\n    # about three\n    - three\n    # after the list\n"},
		{"last of a block list", "apm:\n    " + block, 2, "apm:\n    # about one\n    - one # first\n    # about two\n    - git: two\n      # inside two\n    # after the list\n"},
		{"a blank line ends the comments of an element", "apm:\n  # the list\n\n  # about one\n  - one\n\n  # a note\n\n  - two\n", 1,
			"apm:\n  # the list\n\n  # about one\n  - one\n\n  # a note\n\n"},
		{"the comment inside the element above stays", "apm:\n  - git: one\n    # inside one\n  - two\n", 1, "apm:\n  - git: one\n    # inside one\n"},
		{"text of the element above that looks like a comment", "apm:\n  - git: |\n      # text\n  - two\n", 1, "apm:\n  - git: |\n      # text\n"},
		{"the only element", "apm: # why\n  # the list\n\n  # about one\n  - one # first\n  # after\nmcp: 1\n", 0,
			"apm: [] # why\n  # the list\n\n  # after\nmcp: 1\n"},
		{"a tag beside the key", "apm: !!seq # why\n  # about one\n  - one\n  # about two\n  - two\n", 0, "apm: !!seq # why\n  # about two\n  - two\n"},
		{"a tag below the key", "apm:\n  !!seq # why\n  - one\n  - two\n", 1, "apm:\n  !!seq # why\n  - one\n"},
		{"a tag in its long form", "apm: !<tag:yaml.org,2002:seq>\n  - one\n  - two\n", 1, "apm: !<tag:yaml.org,2002:seq>\n  - one\n"},
		{"the only element of a tagged list", "apm: !!seq # why\n  - one\nmcp: 1\n", 0, "apm: [] # why\nmcp: 1\n"},
		{"tagged elements", "apm:\n  - !!map # one\n    git: one\n    refs: !!seq\n    - a\n    # in one\n    - !!str b\n  -\n    !!map\n    git: !!str\n      two\n  - !!str three\n", 1,
			"apm:\n  - !!map # one\n    git: one\n    refs: !!seq\n    - a\n    # in one\n    - !!str b\n  - !!str three\n"},
		{"a tagged flow list", "apm: !!seq [!!str one, !!map {git: two}, three] # why\n", 1, "apm: !!seq [!!str one, three] # why\n"},
		{"keys with a question mark", "apm:\n  - ? git\n    # in one\n    : one\n    ref: x\n  - ? git # two\n    : two\n", 0, "apm:\n  - ? git # two\n    : two\n"},
		{"the only element of a list with a question mark", "a: 1\n? apm # why\n: # list\n  - one\n? mcp\n: 1\n", 0, "a: 1\n? apm # why\n: [] # list\n? mcp\n: 1\n"},
		{"document markers", "--- # start\napm:\n  - one\n  - two\n... # end\n# after\n", 1, "--- # start\napm:\n  - one\n... # end\n# after\n"},
		{"the only element before the end marker", "---\napm:\n  - one\n...\n# after\n", 0, "---\napm: []\n...\n# after\n"},
		{"line breaks of YAML 1.1", "a: 'x\u2028y' # n\u0085b: 1\napm:\n  - one # \u2029\n  - two\n", 1, "a: 'x\u2028y' # n\u0085b: 1\napm:\n  - one # \u2029\n"},
		{"a text that keeps its blank lines, then the element", "apm:\n  - git: |+\n      one\n\n  # about two\n  - two\n \t\n\nmcp: 1\n", 1, "apm:\n  - git: |+\n      one\n\nmcp: 1\n"},
		{"a text that keeps its blank lines, then a note of the list", "apm:\n  - git: |+\n      one\n\n      \n   # a note\n\n  - two\n", 0, "apm:\n\n      \n   # a note\n\n  - two\n"},
		{"the same text in the element itself", "apm:\n  - >+ # in one\n    one\n\n      # text\n\n   # a note\n\n  - two\n", 0, "apm:\n\n   # a note\n\n  - two\n"},
		{"the same text deep in the last field", "apm:\n  - two\n  - git: one\n    refs:\n      - a\n      - k: |+\n          b\n\n        # a note\nmcp: 1\n", 1, "apm:\n  - two\n\n        # a note\nmcp: 1\n"},
		{"the same text in a field that is not the last", "apm:\n  - two\n  - git: |+\n      one\n\n    # in one\n    ref: x\n    # in one too\n\n    # a note\n", 1, "apm:\n  - two\n\n    # a note\n"},
		{"the same text in the only element", "apm:\n  - |+\n    one\n\n   # a note\n\nmcp: 1\n", 0, "apm: []\n\n   # a note\n\nmcp: 1\n"},
		{"the same text in two elements", "apm:\n  - |+\n    one\n\n  - |+\n    two\n\n   # a note\n\n  - three\n", 1, "apm:\n  - |+\n    one\n\n   # a note\n\n  - three\n"},
		{"flow, first", "apm: [one, two, three] # why\n", 0, "apm: [two, three] # why\n"},
		{"flow, middle", "apm:   [ one,  two , three ]   # why\n", 1, "apm:   [ one, three ]   # why\n"},
		{"flow, last", "apm: [one, two, 'th]r,ee'] # why\n", 2, "apm: [one, two] # why\n"},
		{"flow, the only one", "apm: [ one ]   # why\n", 0, "apm: []   # why\n"},
		{"flow with maps", "apm: [{git: a, ref: \"x, ]\"}, {git: b}]\n", 0, "apm: [{git: b}]\n"},
		{"flow on lines, first", "apm: [\n  # about one\n  one, # first\n  # about two\n  two, # second\n  three # third\n]\n", 0,
			"apm: [\n  # about two\n  two, # second\n  three # third\n]\n"},
		{"flow on lines, last", "apm: [\n  # about one\n  one, # first\n  # about two\n  two # second\n]\n", 1, "apm: [\n  # about one\n  one, # first\n]\n"},
		{"flow, the first beside the bracket", "apm: [one, # first\n  # about two\n  two]\n", 0, "apm: [\n  # about two\n  two]\n"},
		{"flow, the last beside the bracket", "apm: [one, # first\n  # about two\n  two]\n", 1, "apm: [one, # first\n  ]\n"},
		{"flow, a line of two keeps its comments", "apm: [\n  # both\n  one, two, # both too\n  three\n]\n", 0, "apm: [\n  # both\n  two, # both too\n  three\n]\n"},
		{"flow, the second of a line of two", "apm: [\n  # both\n  one, two, # both too\n  three\n]\n", 1, "apm: [\n  # both\n  one, # both too\n  three\n]\n"},
		{"flow, the only one with a note of the list", "apm: [\n  # the list\n\n  # about one\n  one\n]\n", 0, "apm: [\n  # the list\n\n]\n"},
	} {
		for _, crlf := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, CRLF %v", c.name, crlf), func(t *testing.T) {
				src, want := c.src, c.want
				if crlf {
					src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
				}
				for _, op := range []SeqOp{SeqRemove, SeqTake} {
					doc, err := SafeLoad([]byte(src))
					if err != nil {
						t.Fatal(err)
					}
					out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"apm"}, op, c.idx, nil)
					if err != nil || !ok || string(out) != want {
						t.Errorf("op %d: ok %v, %v, got\n%q\nwant\n%q", op, ok, err, out, want)
					}
				}
			})
		}
	}
}

func TestPatchMappingPath_ATextThatKeepsItsBlankLinesStaysAsItIs(t *testing.T) {
	const list = "a:\n  - |+\n    x\n\n"
	for _, tc := range []struct{ name, src, want string }{
		{"a new key below it", list + "# about z\nz: 1\n", list + "b: 1\n\n# about z\nz: 1\n"},
		{"it is written again", "a: 1\n\n\n# about b\nb: 1\n", list + "# about b\nb: 1\n"},
		{"it fills an empty key", "a: # why\n\n\n# about b\nb: 1\n", "a: # why\n  - |+\n    x\n\n# about b\nb: 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := SafeLoad([]byte(tc.want))
			if err != nil {
				t.Fatal(err)
			}
			before, err := SafeLoad([]byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			path, root := []string{"a"}, before.Content[0]
			if strings.HasPrefix(tc.src, list) {
				path = []string{"b"}
				one := func(value string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value} }
				root.Content = slices.Insert(root.Content, 2, one("b"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"})
			} else {
				root.Content[1] = cloneNode(doc.Content[0].Content[1])
			}
			out, ok, err := PatchMappingPath([]byte(tc.src), before, path)
			if err != nil || !ok || string(out) != tc.want {
				t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, tc.want)
			}
		})
	}
}

func TestRemoveMappingKey_TheTextAboveDoesNotGrow(t *testing.T) {
	src := "a:\n  - |+\n    x\nb: 1\n\n# about c\nc: 1\n"
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out, ok, err := RemoveMappingKey([]byte(src), doc, []string{"b"})
	if want := "a:\n  - |+\n    x\n# about c\nc: 1\n"; err != nil || !ok || string(out) != want {
		t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, want)
	}
}

func TestRemoveMappingKey_TakesTheCommentsAboveTheKey(t *testing.T) {
	src := "a: 1\n\n# about b\nb: # why\n  # inside\n  c: 1\n# about d\nd: 2\n"
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	out, ok, err := RemoveMappingKey([]byte(src), doc, []string{"b"})
	if want := "a: 1\n\n# about d\nd: 2\n"; err != nil || !ok || string(out) != want {
		t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, want)
	}
}

var noteText = regexp.MustCompile(`# note \d+,`)

type ownedText struct {
	owner        int
	text         string
	leadingComma bool
}

const listNote = -1

type listWriter struct {
	r     *rand.Rand
	in    string
	parts []ownedText
	notes int
	below string
}

func (w *listWriter) pick(options ...string) string { return options[w.r.Intn(len(options))] }

func (w *listWriter) maybe(n int) bool { return w.r.Intn(n) == 0 }

func (w *listWriter) add(owner int, format string, args ...any) {
	w.parts = append(w.parts, ownedText{owner: owner, text: fmt.Sprintf(format, args...)})
}

func (w *listWriter) comment(owner int) string {
	w.notes++
	return fmt.Sprintf("# note %d, of [%d]: {x", w.notes, owner)
}

func (w *listWriter) value(i int) string {
	quote := w.pick("", "'", "\"")
	return fmt.Sprintf("%s%sp%d%s", w.pick("", "", "", "!!str "), quote, i, quote)
}

func (w *listWriter) tail(i int) string {
	return w.pick("", "", "  ", " ", "\t") + w.pick("", " "+w.comment(i))
}

func (w *listWriter) quotedLines(deep string) string {
	return w.pick(
		fmt.Sprintf("\"one\n%s# two\n\n%s  - three, ] \\\" }\"", deep, deep),
		fmt.Sprintf("'one: ''\n%s# two\n%s- three'", deep, deep),
		fmt.Sprintf("one\n%s  two#x\n%s three", deep, deep),
	)
}

func (w *listWriter) flowMap(i int, deep, low string) string {
	return w.pick("", "", "", "!!map ") + w.pick(
		fmt.Sprintf("{? git : p%d, ref: 'a, ]'}", i),
		fmt.Sprintf("{git: p%d,\n%sref: \"x # }\"}", i, low),
		fmt.Sprintf("{git: p%d, %s\n%s%s\n\n%s  skills: [x, y] %s\n%s}", i, w.comment(i), low, w.comment(i), deep, w.comment(i), low),
		fmt.Sprintf("{git: p%d\n%s, note: 'a\n%s  # b'\n%s}", i, low, deep, deep),
		fmt.Sprintf("{\"git\":p%d, a b: , c}", i),
	)
}

func (w *listWriter) blockElement(i int) {
	w.below = w.in + "    "
	dash := w.in + "-" + w.pick(" ", "   ")
	deep := strings.Repeat(" ", len(dash))
	low := w.pick(w.in, w.in+" ", deep)
	inside := func() string {
		return w.pick("", "", "\n", low+w.comment(i)+"\n", low+w.comment(i)+"\n\n", "\n"+low+w.comment(i)+"\n", w.in+"\t"+w.comment(i)+"\n")
	}
	start, mapStart := dash, dash
	if w.maybe(4) {
		start = w.in + "-" + w.tail(i) + "\n" + inside() + deep
		mapStart = w.pick(start, w.in+"- !!map"+w.tail(i)+"\n"+inside()+deep, start+"!!map"+w.tail(i)+"\n"+deep)
	}
	field := func(text string) string { return deep + text + "\n" }
	switch w.r.Intn(5) {
	case 0:
		w.add(i, "%s%s%s\n", start, w.value(i), w.tail(i))
	case 4:
		w.below = w.in
		w.add(i, "%s%s%s\n%s  p%d\n\n%s  # text\n", start, w.pick("|+", ">+", "|-"), w.pick("", " "+w.comment(i)), deep, i, deep)
	case 1:
		w.add(i, "%s%s%s\n", start, w.flowMap(i, deep, w.in+" "), w.tail(i))
	default:
		text := mapStart + w.pick("git", "git", "? git"+w.tail(i)+"\n"+inside()+deep) + fmt.Sprintf(": p%d%s\n", i, w.tail(i))
		for range w.r.Intn(4) {
			text += inside()
			w.notes++
			key := fmt.Sprintf("k%d: ", w.notes)
			w.below = w.in + "    "
			switch w.r.Intn(6) {
			case 0:
				text += field(key + "v1" + w.tail(i))
			case 1:
				w.below = w.in
				text += field(fmt.Sprintf("%s%s%s\n%s  # text\n\n%s  - text", key, w.pick("|", ">", "|-", ">-", "|2", "|+", ">+", "|2+"), w.pick("", " "+w.comment(i)), deep, deep))
			case 2:
				text += field(key + w.quotedLines(deep))
			case 3:
				text += field(key + w.flowMap(i, deep, w.in+" "))
			case 4:
				list := deep + w.pick("", "  ")
				text += field(fmt.Sprintf("%s%s\n%s- a\n%s%s- b", key, w.pick("", "!!seq"), list, inside(), list))
			default:
				text += field(key)
			}
		}
		w.add(i, "%s", text)
	}
	for w.maybe(4) {
		w.add(i, "%s%s\n", w.pick(w.in+" ", deep, w.in+"\t"), w.comment(i))
	}
}

func (w *listWriter) blockList(n int) {
	loose := true
	w.below = w.in + "    "
	for i := range n {
		if w.maybe(3) {
			w.add(listNote, "%s%s\n", w.pick(w.in, "\n"+w.in, "\n"+w.below, "\n"+w.below+"\t"), w.comment(listNote))
			w.add(listNote, "%s\n", w.pick("", " "))
			loose = true
		}
		for w.maybe(3) {
			at := w.in
			if loose {
				at = w.pick(w.in, w.below+" ")
			}
			w.add(i, "%s%s\n", at, w.comment(i))
			loose = true
		}
		w.blockElement(i)
		loose = false
		if w.maybe(4) {
			w.add(listNote, "\n")
			loose = true
		}
	}
	if w.maybe(3) {
		w.add(listNote, "%s%s\n", w.pick(w.in, "\n"+w.below+"  "), w.comment(listNote))
	}
}

func (w *listWriter) flowValue(i int) string {
	if w.maybe(3) {
		return w.value(i)
	}
	if w.maybe(4) {
		return w.quotedLines(w.in)
	}
	return w.flowMap(i, w.in+"  ", w.in)
}

func (w *listWriter) flowList(n int) {
	leading := w.maybe(4)
	w.add(listNote, "%s\n", w.pick("", " "+w.comment(listNote)))
	for i := range n {
		if w.maybe(3) {
			w.add(listNote, "%s%s\n\n", w.in, w.comment(listNote))
		}
		for w.maybe(3) {
			w.add(i, "%s%s\n", w.pick(w.in, "", w.in+"  "), w.comment(i))
		}
		w.add(i, "%s", w.in)
		if leading && i > 0 {
			w.parts = append(w.parts, ownedText{i, ", ", true})
		}
		w.add(i, "%s", w.flowValue(i))
		switch last := i == n-1; {
		case leading || last && w.maybe(2):
			w.add(i, "%s\n", w.tail(i))
		case w.maybe(3):
			w.add(i, "%s\n", w.tail(i))
			for w.maybe(3) {
				w.add(listNote, "%s%s\n", w.in, w.comment(listNote))
			}
			if w.maybe(2) {
				w.add(i, "%s,%s\n", w.in, w.pick("", "  "))
			} else {
				w.add(listNote, "%s", w.in)
				w.add(i, ", ")
				w.add(listNote, "%s\n", w.comment(listNote))
			}
		default:
			w.add(i, "%s,%s\n", w.pick("", " "), w.tail(i))
		}
		if w.maybe(4) {
			w.add(listNote, "\n")
		}
	}
}

func (w *listWriter) text(drop []int) string {
	var b strings.Builder
	first := 0
	for slices.Contains(drop, first) {
		first++
	}
	for _, part := range w.parts {
		if !slices.Contains(drop, part.owner) && !(part.leadingComma && part.owner == first) {
			b.WriteString(part.text)
		}
	}
	return b.String()
}

func TestRemoveSequenceElements_RandomListsLoseOnlyWhatTheElementOwns(t *testing.T) {
	r := rand.New(rand.NewSource(85))
	refused, rebuilt, stopped, blank, kept := 0, 0, 0, 0, 0
	lines := func(text string) string {
		return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool { return strings.TrimSpace(line) == "" }), "\n")
	}
	for run := range 20000 {
		w := &listWriter{r: r}
		n := 2 + r.Intn(3)
		key := w.pick("", "", "---\n", "--- # start\n") + "name: x\n" + w.pick("apm:", "apm:", "apm: !!seq", "? apm\n:", "? apm # key\n: !!seq")
		end := ""
		if w.maybe(2) {
			w.in = w.pick("  ", "      ")
			key += " ["
			w.flowList(n)
			end = w.pick("", "  ") + "]" + w.pick("", " # closed") + "\n"
		} else {
			w.in = w.pick("", "  ", "    ")
			key += w.pick("", " # the key", "   # the key: x") + "\n"
			w.blockList(n)
		}
		end += "# about mcp\nmcp: 1\n" + w.pick("", "", "...\n", "... # end\n# after\n")
		var drop []int
		for i := range n {
			if r.Intn(3) == 0 && len(drop) < n-1 {
				drop = append(drop, i)
			}
		}
		if len(drop) == 0 {
			drop = []int{r.Intn(n)}
		}
		src, want := key+w.text(nil)+end, key+w.text(drop)+end
		if r.Intn(3) == 0 {
			src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
		}
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			if refused++; refused > 2000 {
				t.Fatalf("run %d: %v\n%s", run, err, src)
			}
			continue
		}
		r.Shuffle(len(drop), func(i, j int) { drop[i], drop[j] = drop[j], drop[i] })
		expected := cloneNode(doc)
		seq := expected.Content[0].Content[3]
		for _, i := range slices.Backward(slices.Sorted(slices.Values(drop))) {
			seq.Content = slices.Delete(seq.Content, i, i+1)
		}
		if run%50 == 0 {
			again, ok, err := rebuildSequence([]byte(src), cloneNode(expected), []string{"apm"}, nil, SafeDump)
			if err != nil || ok && !holds(again, expected) {
				t.Fatalf("run %d, drop %v: written again as another list: %v\n%s\ngot\n%s", run, drop, err, src, again)
			}
			if !ok {
				stopped++
			}
			for _, part := range w.parts {
				for _, note := range noteText.FindAllString(part.text, -1) {
					if ok && strings.Count(string(again), note) != 1 {
						t.Fatalf("run %d, drop %v: written again, %q is not there once\n%s\ngot\n%s", run, drop, note, src, again)
					}
				}
			}
		}
		out, ok, err := RemoveSequenceElements([]byte(src), doc, []string{"apm"}, drop)
		if err == nil && !holds([]byte(want), expected) {
			if !ok {
				kept++
				continue
			}
			if lines(string(out)) == lines(want) {
				blank++
			} else {
				rebuilt++
			}
			for _, part := range w.parts {
				for _, note := range noteText.FindAllString(part.text, -1) {
					if strings.Contains(string(out), note) == slices.Contains(drop, part.owner) {
						t.Fatalf("run %d, drop %v: %q\n%s\ngot\n%s", run, drop, note, src, out)
					}
				}
			}
			if !holds(out, expected) {
				t.Fatalf("run %d, drop %v: another list\n%s\ngot\n%s", run, drop, src, out)
			}
			continue
		}
		if err != nil || !ok || string(out) != want {
			t.Fatalf("run %d, drop %v: ok %v, %v\n%s\ngot\n%s\nwant\n%s", run, drop, ok, err, src, out, want)
		}
		if !holds(out, expected) {
			t.Fatalf("run %d, drop %v: another list\n%s\ngot\n%s", run, drop, src, out)
		}
	}
	if rebuilt > 100 || stopped > 100 || kept > 10 {
		t.Errorf("%d lists were written again, %d could not be, %d were left as they were", rebuilt, stopped, kept)
	}
	if blank < 100 {
		t.Errorf("only %d lists lost the blank lines that another text would have taken", blank)
	}
}

func TestSpliceSequenceElement_ANoteBelowATextThatKeepsItsBlankLinesStays(t *testing.T) {
	const above = "apm:\n  - git: one\n    note: |+\n      text\n"
	const note = "\n \n     # a note\n"
	for _, tc := range []struct {
		name, src, want string
		op              SeqOp
	}{
		{"add", above + note + "mcp: 1\n", above + "\n \n  - new\n\n     # a note\nmcp: 1\n", SeqAdd},
		{"add, with nothing below", above + "\n", above + "\n  - new\n", SeqAdd},
		{"add, with the next key below", above + "\nmcp: 1\n", above + "\n  - new\nmcp: 1\n", SeqAdd},
		{"add below another text", strings.Replace(above, "|+", "|-", 1) + note, strings.Replace(above, "|+", "|-", 1) + "  - new\n" + note, SeqAdd},
		{"add a text that keeps its blank lines", "apm:\n  - |+\n    one\n\n \n   # a note\n", "apm:\n  - |+\n    one\n\n \n  - |+\n      two\n\n   # a note\n", SeqAdd},
		{"add such a text below another one", "apm:\n  - one\n\n\n# end\n", "apm:\n  - one\n  - |+\n      two\n\n# end\n", SeqAdd},
		{"set such a text", "apm:\n  - one\n\n\n  - two\n", "apm:\n  - |+\n      two\n\n  - two\n", SeqSet},
		{"set", above + note + "  - two\n", "apm:\n  - new\n" + note + "  - two\n", SeqSet},
	} {
		for _, crlf := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, CRLF %v", tc.name, crlf), func(t *testing.T) {
				src, want := tc.src, tc.want
				if crlf {
					src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
				}
				doc, err := SafeLoad([]byte(src))
				if err != nil {
					t.Fatal(err)
				}
				added := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "new"}
				if strings.Contains(tc.name, "such a text") || strings.Contains(tc.name, "a text that keeps") {
					added.Value, added.Style = "two\n\n", yaml.LiteralStyle
				}
				out, ok, err := SpliceSequenceElement([]byte(src), doc, []string{"apm"}, tc.op, 0, added)
				if err != nil || !ok || string(out) != want {
					t.Errorf("ok %v, %v, got\n%q\nwant\n%q", ok, err, out, want)
				}
			})
		}
	}
}

func TestRemoveSequenceElements_ElementsOnOneLineKeepTheOthers(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	bare := strings.NewReplacer(" ", "", "\n", "", ",", "")
	for run := range 5000 {
		n := 1 + r.Intn(4)
		texts := make([]string, n)
		var list strings.Builder
		for i := range n {
			texts[i] = fmt.Sprintf(pick("p%d", "'p%d, ]'", "{git: p%d, ref: x}", "[p%d, x]"), i)
			list.WriteString(pick("", " ", "\n  ") + texts[i])
			if i < n-1 || r.Intn(3) == 0 {
				list.WriteString(pick("", " ", "\n  ") + "," + pick(" ", " ", "\n", "\n\n  "))
			}
		}
		src := "apm: {list: [" + list.String() + pick("", " ", "\n  ") + "], z: 1} # end\n"
		drop := []int{r.Intn(n)}
		if other := r.Intn(n); other != drop[0] {
			drop = append(drop, other)
		}
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, src)
		}
		out, ok, err := RemoveSequenceElements([]byte(src), doc, []string{"apm", "list"}, drop)
		want := src
		for _, i := range drop {
			want = strings.Replace(want, texts[i], "", 1)
		}
		if err != nil || !ok || bare.Replace(string(out)) != bare.Replace(want) {
			t.Fatalf("run %d, drop %v: ok %v, %v\n%s\ngot\n%s", run, drop, ok, err, src, out)
		}
		if left, err := SafeLoad(out); err != nil || len(left.Content[0].Content[1].Content[1].Content) != n-len(drop) {
			t.Fatalf("run %d, drop %v: %v\n%s\ngot\n%s", run, drop, err, src, out)
		}
	}
}

func TestRemoveSequenceElements_TextBeforeTheElementDoesNotGrow(t *testing.T) {
	for name, src := range map[string]string{
		"a blank line after the element": "a:\n  - |+\n    x\n  - b\n\nz: 1 # z\n",
		"a comment after the element":    "a:\n  - |\n    x\n  - b\n\n    # note\n\n  - c\nz: 1 # z\n",
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := SafeLoad([]byte(src))
			if err != nil {
				t.Fatal(err)
			}
			want := cloneNode(doc)
			list := want.Content[0].Content[1]
			list.Content = append(list.Content[:1:1], list.Content[2:]...)
			out, ok, err := RemoveSequenceElements([]byte(src), doc, []string{"a"}, []int{1})
			if err != nil || !ok {
				t.Fatalf("ok %v, %v", ok, err)
			}
			if got, err := SafeLoad(out); err != nil || !SameValue(got, want) {
				t.Errorf("%v; the list is another one:\n%s", err, out)
			}
			for _, comment := range []string{"# note", "# z"} {
				if strings.Count(string(out), comment) != strings.Count(src, comment) {
					t.Errorf("%q is not there once:\n%s", comment, out)
				}
			}
		})
	}
}

func TestRebuildSequence_StopsWhenAnotherValueWouldHaveToChange(t *testing.T) {
	src := []byte("apm:\n  - one\n  - two\nmcp: 1\n")
	want, err := SafeLoad([]byte("apm:\n  - one\nmcp: 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if out, ok, err := RebuildSequence(src, want, []string{"apm"}); ok || err != nil || out != nil {
		t.Errorf("ok %v, %v, got\n%s", ok, err, out)
	}
}

func TestRebuildSequence_KeepsTheCommentsOfTheListAndOfANewElement(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"an empty list", "apm: []\n# end\n", "apm:\n  # of new\n  - new\n# end\n"},
		{"a comment with the same text", "apm: [one] # of new\n", "apm: # of new\n  - one\n  # of new\n  - new\n"},
		{"a comment on the section's line", "s: !!map # note\n  ? apm\n  : [one,\n     two]\n", "s: !!map # note\n  apm:\n    - one\n    - two\n    # of new\n    - new\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := SafeLoad([]byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			path := []string{"apm"}
			if tc.src[0] == 's' {
				path = []string{"s", "apm"}
			}
			seq, _ := locateSequence(want, path)
			seq.Style &^= yaml.FlowStyle
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "new", HeadComment: "# of new"})
			out, ok, err := RebuildSequence([]byte(tc.src), want, path)
			if err != nil || !ok || string(out) != tc.want {
				t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, tc.want)
			}
		})
	}
}
