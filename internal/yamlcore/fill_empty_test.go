package yamlcore

import (
	"math/rand"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func setChild(m *yaml.Node, key string, value *yaml.Node) {
	if i := findMappingKeyIndex(m, key); i >= 0 {
		m.Content[i+1] = value
		return
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

type emptyForm struct {
	text, filled, above string
}

func emptyForms(open, tag, end string) []emptyForm {
	forms := []emptyForm{{text: "~"}, {text: "null"}, {text: "Null"}, {text: "NULL"}, {text: "!!null"}, {text: "!!null ~"}, {text: "!!null\n        null"}}
	for _, inside := range []string{"", " ", "\n    "} {
		forms = append(forms, emptyForm{text: open + inside + end})
		for _, tag := range []string{tag, "!<tag:yaml.org,2002:" + strings.TrimPrefix(tag, "!!") + ">"} {
			forms = append(forms, emptyForm{tag + "  " + open + inside + end, tag + "  " + open + "@" + end, tag + " "})
		}
	}
	for _, note := range []string{" # why " + open + "x" + end + "\n        ", "\n\n    # why, " + end + " ~\n        "} {
		forms = append(forms,
			emptyForm{text: open + note + end, filled: open + "@" + note + end},
			emptyForm{text: tag + " " + open + note + end, filled: tag + " " + open + "@" + note + end},
			emptyForm{text: tag + note + open + " " + end, filled: tag + note + open + "@" + end},
			emptyForm{text: "!!null" + note + "~", filled: strings.TrimPrefix(note, " ") + open + "@" + end})
	}
	return forms
}

func TestPatchMappingPath_FillingAnEmptyKeyChangesNothingElse(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	lists, sections := append(emptyForms("[", "!!seq", "]"), emptyForm{}), append(emptyForms("{", "!!map", "}"), emptyForm{})
	for run := range 20000 {
		section, key, other := pick("dependencies", "devDependencies"), "apm", "mcp"
		inline, body := "[./lib]", "- ./lib\n"
		item := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "./lib"}
		if r.Intn(2) == 0 {
			key, other = other, key
			inline, body = "[{name: srv, args: ['a, b']}]", "- name: srv\n@  args: ['a, b']\n"
			item = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"}, {Kind: yaml.ScalarNode, Tag: "!!str", Value: "srv"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "args"}, {Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "a, b", Style: yaml.SingleQuotedStyle}}},
			}}
		}
		tag := pick("", "", "!!map ", "!<tag:yaml.org,2002:map>  ")
		form := lists[r.Intn(len(lists))]
		empty := form.text
		if form.filled == "" {
			form.filled = "[@]"
		}
		filled := strings.Replace(form.filled, "@", inline[1:len(inline)-1], 1)
		gap := func() string { return pick("", " ", "\n", "\n    ", " # note, ] }: x\n  ", "\n\n  # note 'x\n  ") }
		end := pick("", " ", "  ")
		comment := pick("", " # why: [x]", "   # why")
		path := []string{section, key}
		var before, after, want string
		switch r.Intn(4) {
		case 0:
			before = section + ": " + tag + "{" + gap() + pick("", other+": [x],"+pick(" ", gap()), "\""+other+"\": ~ ,"+pick(" ", gap())) + key + ":"
			after = pick("", " ", "\n   ", " # keep this\n  ") + pick("", ","+pick("", gap()), ", \"x\": {a: 1}"+gap()) + "}" + comment + "\n"
			if empty != "" {
				before += pick(" ", "   ", "\n     ")
			} else {
				filled = " " + filled
			}
			want = before + filled + after
		case 1:
			first := pick("", other+": [x]"+pick("", " ", " # keep\n  "))
			before, empty, after = section+": "+tag+"{"+gap()+first, "", pick("", gap())+"}"+comment+"\n"
			switch {
			case first != "":
				at := len(before) - len(first) + len(other+": [x]")
				want = before[:at] + ", " + key + ": " + inline + before[at:] + after
			case strings.Contains(before+strings.TrimSuffix(after, comment+"\n"), "#"):
				want = section + ": " + tag + "{" + key + ": " + inline + strings.TrimPrefix(before, section+": "+tag+"{") + after
			default:
				want = section + ": " + tag + "{" + key + ": " + inline + "}" + comment + "\n"
			}
		case 2:
			path = path[:1]
			form = sections[r.Intn(len(sections))]
			empty = form.text
			before, after = section+":", end+comment+"\n"+pick("", "  # below\n", "\n    # below\n")
			want = before + after[:strings.IndexByte(after, '\n')+1] + "  " + key + ":\n    " + strings.ReplaceAll(body, "@", "    ") + after[strings.IndexByte(after, '\n')+1:]
			filled = strings.Replace(form.filled, "@", key+": "+inline, 1)
		default:
			in := pick("  ", "    ")
			before = section + ":" + strings.TrimRight(" "+tag, " ") + pick("", "  # deps") + "\n" + pick("", in+"# about\n", "\n") + pick("", in+other+":  [ x ]\n") + in + key + ":"
			after = end + comment + "\n" + pick("", in+"  # below\n", "\n"+in+"# below\n") + pick("", in+"z:   1 # z\n")
			want = before + after[:strings.IndexByte(after, '\n')+1] + in + "  " + strings.ReplaceAll(body, "@", in+"  ") + after[strings.IndexByte(after, '\n')+1:]
		}
		if block := path[len(path)-1] == section || !strings.Contains(strings.SplitN(before, "\n", 2)[0], "{"); block && empty != "" {
			switch {
			case form.above != "":
				want = before + " " + form.above + want[len(before):]
			case strings.Contains(empty, "# why"):
				want = before + " " + filled + after
			}
		}
		if empty != "" && !strings.HasSuffix(before, " ") {
			before += " "
		}
		const head, tail = "name:   p\n\n", "\n# the end\nscripts:   {}  # none\n"
		src, want := head+before+empty+after+tail, head+want+tail
		if r.Intn(3) == 0 {
			src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
		}
		doc, err := SafeLoad([]byte(src))
		if err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, src)
		}
		root := doc.Content[0]
		list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{item}}
		at := findMappingKeyIndex(root, section)
		if parent := root.Content[at+1]; len(path) == 2 {
			setChild(parent, key, list)
		} else {
			value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setChild(value, key, list)
			setChild(root, section, value)
		}
		out, ok, err := PatchMappingPath([]byte(src), doc, path)
		if err != nil || !ok || string(out) != want {
			t.Fatalf("run %d: ok %v, %v\n%q\ngot\n%q\nwant\n%q", run, ok, err, src, out, want)
		}
	}
}

func TestPatchMappingPath_AnEmptyValueOnItsOwnLineLeavesNoBlankLine(t *testing.T) {
	for _, tt := range []struct{ empty, want string }{
		{"    []\n", "    - ./lib\n"},
		{"      []  \n", "    - ./lib\n"},
		{"    [\n    ]\n", "    - ./lib\n"},
		{"    ~\n", "    - ./lib\n"},
		{"    []   # none\n", "    - ./lib\n       # none\n"},
		{"    # about\n    []\n", "    - ./lib\n    # about\n"},
		{"    !!seq\n    []\n", "    !!seq\n    - ./lib\n"},
		{"    !!seq []\n", "    !!seq\n    - ./lib\n"},
	} {
		for _, ending := range []string{"\n", "\r\n"} {
			for _, tail := range []string{"", "\n", "  mcp: []\n", "\n# the end\nscripts: {}\n"} {
				file := func(value string) string {
					return strings.ReplaceAll("name: p\ndependencies:\n  apm:\n"+value+tail, "\n", ending)
				}
				doc, err := SafeLoad([]byte(file(tt.empty)))
				if err != nil {
					t.Fatal(err)
				}
				dependencies := doc.Content[0].Content[3]
				setChild(dependencies, "apm", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "./lib"}}})
				out, ok, err := PatchMappingPath([]byte(file(tt.empty)), doc, []string{"dependencies", "apm"})
				if want := file(tt.want); err != nil || !ok || string(out) != want {
					t.Errorf("%q: ok %v, %v\ngot\n%q\nwant\n%q", file(tt.empty), ok, err, out, want)
				}
			}
		}
	}
}

func TestPatchMappingPath_AListInBracesChangesOnlyTheElement(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	gap := func() string { return pick("", " ", "\n    ", " # note, ] [ }: x\n  ", "\n\n  # note 'x\n  ") }
	elements := []string{"./a", "'./a'", "!!str ./a", "{git: ./a, skills: [x]}", "!!map {git: ./a}", "!<tag:yaml.org,2002:map> {git: ./a}"}
	for run := range 10000 {
		n, set := 1+r.Intn(3), r.Intn(2) == 0
		at := r.Intn(n)
		var src, want strings.Builder
		both := func(text string) { src.WriteString(text); want.WriteString(text) }
		both("name:   p\ndependencies: " + pick("", "!!map ", "!!map # deps {[\n  ", "!<tag:yaml.org,2002:map>  ") + "{" + gap() + pick("", "mcp: !!seq [x] ,"+pick(" ", gap())))
		both("apm:" + pick(" ", "\n  ") + pick("", "!!seq ", "!!seq # list [\n  ", "!<tag:yaml.org,2002:seq>  ") + "[" + gap())
		for i := range n {
			element := elements[r.Intn(len(elements))]
			src.WriteString(element)
			if set && i == at {
				element = "./new"
			}
			want.WriteString(element)
			if i < n-1 {
				both(gap() + "," + pick(" ", gap()))
			}
		}
		if comma := r.Intn(4) == 0; comma {
			both(gap() + ",")
			if !set {
				want.WriteString(" ./new")
			}
		} else if !set {
			want.WriteString(", ./new")
		}
		both(gap() + "]" + gap() + pick("", ", x: ~"+gap()) + "}  # end\nscripts:   {}\n")
		text, expected := src.String(), want.String()
		if r.Intn(3) == 0 {
			text, expected = strings.ReplaceAll(text, "\n", "\r\n"), strings.ReplaceAll(expected, "\n", "\r\n")
		}
		doc, err := SafeLoad([]byte(text))
		if err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, text)
		}
		section := doc.Content[0].Content[3]
		list := section.Content[findMappingKeyIndex(section, "apm")+1]
		item := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "./new"}
		if set {
			list.Content[at] = item
		} else {
			list.Content = append(list.Content, item)
		}
		out, ok, err := PatchMappingPath([]byte(text), doc, []string{"dependencies", "apm"})
		if err != nil || !ok || string(out) != expected {
			t.Fatalf("run %d: ok %v, %v\n%s\ngot\n%s\nwant\n%s", run, ok, err, text, out, expected)
		}
	}
}

func TestPatchMappingPath_AListWrittenAgainKeepsItsTag(t *testing.T) {
	const src = "dependencies: !!map # section\n  apm: !!seq [./a, ./b] # why\n  mcp: !!seq []\n"
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	list := doc.Content[0].Content[1].Content[1]
	list.Style &^= yaml.FlowStyle
	list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "./new"})
	out, ok, err := PatchMappingPath([]byte(src), doc, []string{"dependencies", "apm"})
	if want := "dependencies: !!map # section\n  apm: !!seq # why\n    - ./a\n    - ./b\n    - ./new\n  mcp: !!seq []\n"; err != nil || !ok || string(out) != want {
		t.Errorf("ok %v, %v, got\n%s\nwant\n%s", ok, err, out, want)
	}
}

func TestPatchMappingPath_ANewSectionGoesBeforeTheEndMarker(t *testing.T) {
	for _, end := range []string{"...\n", "... # end\n# after\n", "..."} {
		src := []byte("---\nname: x\n" + end)
		want, err := SafeLoad(src)
		if err != nil {
			t.Fatal(err)
		}
		text := func(value string) *yaml.Node {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
		}
		list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{text("./lib")}}
		section := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{text("apm"), list}}
		want.Content[0].Content = append(want.Content[0].Content, text("dependencies"), section)
		out, ok, err := PatchMappingPath(src, want, []string{"dependencies"})
		if err != nil || !ok || string(out) != "---\nname: x\ndependencies:\n  apm:\n    - ./lib\n"+end {
			t.Errorf("ok %v, %v, got\n%s", ok, err, out)
		}
	}
}
