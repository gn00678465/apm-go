package yamlcore

import (
	"fmt"
	"math/rand"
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

type ownedText struct {
	owner int
	text  string
}

func randomList(r *rand.Rand, n int) (key string, list []ownedText, end string) {
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	flow := r.Intn(2) == 0
	in := pick("", "  ", "    ")
	if flow {
		in = pick("  ", "      ")
	}
	notes := 0
	note := func(owner int, always bool) {
		for always || r.Intn(3) == 0 {
			always = false
			notes++
			list = append(list, ownedText{owner, fmt.Sprintf("%s# note %d, of [%d]\n", in, notes, owner)})
		}
	}
	key = "apm:" + pick("", " # the key", "   # the key: x") + "\n"
	if flow {
		key = "apm: ["
		list = append(list, ownedText{-1, pick("", " # the bracket") + "\n"})
	}
	for i := range n {
		if r.Intn(3) == 0 {
			note(-1, true)
			list = append(list, ownedText{-1, "\n"})
		}
		note(i, false)
		tail := pick("", "", " # end", "   # end, of ["+fmt.Sprint(i)+"]")
		name := pick("", "'", "\"")
		if flow {
			comma := ","
			if i == n-1 && r.Intn(2) == 0 {
				comma = ""
			}
			value := pick(name+"p"+fmt.Sprint(i)+name, fmt.Sprintf("{git: p%d, ref: 'a, ]'}", i), fmt.Sprintf("{git: p%d,\n%s  skills: [x, y]}", i, in))
			list = append(list, ownedText{i, in + value + comma + tail + "\n"})
		} else {
			dash := in + "-" + pick(" ", "   ")
			deep := strings.Repeat(" ", len(dash))
			switch r.Intn(3) {
			case 0:
				list = append(list, ownedText{i, fmt.Sprintf("%s%sp%d%s%s\n", dash, name, i, name, tail)})
			case 1:
				list = append(list, ownedText{i, fmt.Sprintf("%sgit: p%d%s\n%s# inside\n\n%sref: v1\n", dash, i, tail, deep, deep)})
			default:
				list = append(list, ownedText{i, fmt.Sprintf("%sgit: p%d\n%snote: |%s\n%s  # text\n%s# inside\n", dash, i, deep, "", deep, deep)})
			}
		}
		if r.Intn(4) == 0 {
			list = append(list, ownedText{-1, "\n"})
		}
	}
	if flow {
		end = pick("", "  ") + "]" + pick("", " # closed") + "\n"
	} else if r.Intn(3) == 0 {
		note(-1, true)
	}
	return key, list, end
}

func TestRemoveSequenceElements_RandomListsLoseOnlyWhatTheElementOwns(t *testing.T) {
	r := rand.New(rand.NewSource(85))
	for run := range 6000 {
		n := 2 + r.Intn(3)
		key, list, end := randomList(r, n)
		var drop []int
		for i := range n {
			if r.Intn(3) == 0 && len(drop) < n-1 {
				drop = append(drop, i)
			}
		}
		if len(drop) == 0 {
			drop = []int{r.Intn(n)}
		}
		src, want := "name: x\n"+key, "name: x\n"+key
		for _, part := range list {
			src += part.text
			if !slices.Contains(drop, part.owner) {
				want += part.text
			}
		}
		tail := end + "# about mcp\nmcp: 1\n"
		src, want = src+tail, want+tail
		if r.Intn(3) == 0 {
			src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
		}
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, src)
		}
		r.Shuffle(len(drop), func(i, j int) { drop[i], drop[j] = drop[j], drop[i] })
		out, ok, err := RemoveSequenceElements([]byte(src), doc, []string{"apm"}, drop)
		if err != nil || !ok || string(out) != want {
			t.Fatalf("run %d, drop %v: ok %v, %v\n%s\ngot\n%s\nwant\n%s", run, drop, ok, err, src, out, want)
		}
		left, err := SafeLoad(out)
		if err != nil {
			t.Fatal(err)
		}
		if seq := left.Content[0].Content[3]; seq.Kind != yaml.SequenceNode || len(seq.Content) != n-len(drop) {
			t.Fatalf("run %d: %d elements left of %d after %v\n%s", run, len(seq.Content), n, drop, out)
		}
	}
}
