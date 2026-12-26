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

func TestPatchMappingPath_FillingAnEmptyKeyChangesNothingElse(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	empties := []string{"", "~", "null", "Null", "NULL", "[]", "[ ]", "[\n    ]"}
	for run := range 5000 {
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
		empty := empties[r.Intn(len(empties))]
		gap := func() string { return pick("", " ", "\n", "\n    ", " # note, ] }: x\n  ", "\n\n  # note 'x\n  ") }
		end := pick("", " ", "  ")
		comment := pick("", " # why: [x]", "   # why")
		path := []string{section, key}
		var before, after, want string
		switch r.Intn(4) {
		case 0:
			before = section + ": {" + gap() + pick("", other+": [x],"+pick(" ", gap()), "\""+other+"\": ~ ,"+pick(" ", gap())) + key + ":"
			after = pick("", " ", "\n   ", " # keep this\n  ") + pick("", ","+pick("", gap()), ", \"x\": {a: 1}"+gap()) + "}" + comment + "\n"
			if empty != "" {
				before += pick(" ", "   ", "\n     ")
			} else {
				inline = " " + inline
			}
			want = before + inline + after
		case 1:
			first := pick("", other+": [x]"+pick("", " ", " # keep\n  "))
			before, empty, after = section+": {"+gap()+first, "", pick("", gap())+"}"+comment+"\n"
			switch {
			case first != "":
				at := len(before) - len(first) + len(other+": [x]")
				want = before[:at] + ", " + key + ": " + inline + before[at:] + after
			case strings.Contains(before+strings.TrimSuffix(after, comment+"\n"), "#"):
				want = section + ": {" + key + ": " + inline + strings.TrimPrefix(before, section+": {") + after
			default:
				want = section + ": {" + key + ": " + inline + "}" + comment + "\n"
			}
		case 2:
			path = path[:1]
			empty = pick("", "~", "null", "{\n  }", "{}")
			before, after = section+":", end+comment+"\n"+pick("", "  # below\n", "\n    # below\n")
			want = before + after[:strings.IndexByte(after, '\n')+1] + "  " + key + ":\n    " + strings.ReplaceAll(body, "@", "    ") + after[strings.IndexByte(after, '\n')+1:]
		default:
			in := pick("  ", "    ")
			before = section + ":" + pick("", "  # deps") + "\n" + pick("", in+"# about\n", "\n") + pick("", in+other+":  [ x ]\n") + in + key + ":"
			after = end + comment + "\n" + pick("", in+"  # below\n", "\n"+in+"# below\n") + pick("", in+"z:   1 # z\n")
			want = before + after[:strings.IndexByte(after, '\n')+1] + in + "  " + strings.ReplaceAll(body, "@", in+"  ") + after[strings.IndexByte(after, '\n')+1:]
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
