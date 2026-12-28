package main

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

type declaredEntry struct{ Name, Source, Ref string }

func declaredEntries(t *testing.T, content string) []declaredEntry {
	t.Helper()
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, content)
		}
	}
	var written struct{ Marketplaces []declaredEntry }
	fatal(yamllib.Unmarshal([]byte(content), &written))
	var raw struct{ Marketplaces yamllib.Node }
	fatal(yamllib.Unmarshal([]byte(content), &raw))
	declared, err := marketplace.ParseDeclarations(&raw.Marketplaces, nil)
	fatal(err)
	for i, e := range written.Marketplaces {
		fatal(declared.RequireDeclared(e.Name))
		source, err := marketplace.ParseDeclaration(raw.Marketplaces.Content[i])
		fatal(err)
		if source.Name != e.Name || e.Ref != "" && source.Kind() != marketplace.KindLocal && source.Ref != e.Ref {
			t.Fatalf("entry %d is read as %+v, want %+v\n%s", i, source, e, content)
		}
	}
	return written.Marketplaces
}

func editMarketplaces(t *testing.T, content string, m projectMarketplace) (string, bool) {
	t.Helper()
	doc, err := parseProjectMarketplaces([]byte(content))
	if err != nil {
		t.Fatalf("%v\n%s", err, content)
	}
	edited, replaced, err := m.addTo([]byte(content), doc)
	if err != nil {
		t.Fatalf("%v\n%s", err, content)
	}
	return string(edited), replaced
}

func TestAddToMarketplaces_EveryLayout(t *testing.T) {
	const added, pinned = "  - name: new\n    source: o/r\n", "  - name: new\n    source: o/r\n    ref: v1\n"
	fresh, tagged := projectMarketplace{"new", "o/r", ""}, projectMarketplace{"new", "o/r", "v1"}
	for _, c := range []struct {
		name          string
		before, after string
		entry         projectMarketplace
	}{
		{"no key", "name: p\n", "name: p\nmarketplaces:\n" + added, fresh},
		{"no key, with a ref", "name: p\n", "name: p\nmarketplaces:\n" + pinned, tagged},
		{"no last line break", "name: p", "name: p\nmarketplaces:\n" + strings.TrimSuffix(added, "\n"), fresh},
		{"no value", "marketplaces:\nname: p\n", "marketplaces:\n" + added + "name: p\n", fresh},
		{"no value and no last line break", "name: p\nmarketplaces:", "name: p\nmarketplaces:\n" + strings.TrimSuffix(added, "\n"), fresh},
		{"no value, a comment", "marketplaces: # ours\n\nname: p\n", "marketplaces: # ours\n" + added + "\nname: p\n", fresh},
		{"null", "marketplaces: ~\nname: p\n", "marketplaces:\n" + added + "name: p\n", fresh},
		{"empty list", "marketplaces: []\nname: p\n", "marketplaces:\n" + added + "name: p\n", fresh},
		{"list in the middle", "marketplaces:\n  - name: a\n    source: o/a\n\n# deps\nname: p\n", "marketplaces:\n  - name: a\n    source: o/a\n" + added + "\n# deps\nname: p\n", fresh},
		{"list at the end", "name: p\nmarketplaces:\n- name: a\n  source: o/a", "name: p\nmarketplaces:\n- name: a\n  source: o/a\n- name: new\n  source: o/r", fresh},
		{"flow list", "marketplaces: [{name: a, source: o/a}] # ours\nname: p\n", "marketplaces: [{name: a, source: o/a}, {name: new, source: o/r}] # ours\nname: p\n", fresh},
		{"flow list in its own layout", "marketplaces:   [ {name: a,source:  'o/a'} , {source: o/b, name: \"b\"} ]   # ours\nname: p\n", "marketplaces:   [ {name: a,source:  'o/a'} , {source: o/b, name: \"b\"}, {name: new, source: o/r} ]   # ours\nname: p\n", fresh},
		{"flow list in its own layout, the same name", "marketplaces:   [ {name: a,source:  'o/a'} , {name: new,source: o/b} ]   # ours\nname: p\n", "marketplaces:   [ {name: a,source:  'o/a'} , {name: new, source: o/r} ]   # ours\nname: p\n", fresh},
		{"flow list on several lines", "marketplaces: [\n  # one\n  {name: a, source: o/a}, # two\n  {name: b, source: o/b} # three\n]\nname: p\n", "marketplaces: [\n  # one\n  {name: a, source: o/a}, # two\n  {name: b, source: o/b}, {name: new, source: o/r} # three\n]\nname: p\n", fresh},
		{"flow list, the same name", "marketplaces: [{name: a, source: o/a}, {name: NEW, source: o/b, ref: v0}]\nname: p\n", "marketplaces: [{name: a, source: o/a}, {name: new, source: o/r}]\nname: p\n", fresh},
		{"flow entry in a list", "marketplaces:\n  - {name: new, source: o/b} # why\n  - name: a\n    source: o/a\n", "marketplaces:\n  - {name: new, source: o/r} # why\n  - name: a\n    source: o/a\n", fresh},
		{"document marks", "---\nname: p\n...\n", "---\nname: p\nmarketplaces:\n" + added + "...\n", fresh},
		{"byte order mark", "\ufeffname: p\n", "\ufeffname: p\nmarketplaces:\n" + added, fresh},
		{"byte order mark before the key", "\ufeffmarketplaces:\n  - name: new\n    source: o/b\n", "\ufeffmarketplaces:\n" + added, fresh},
		{"other values keep their bytes", "name:   'p'\nx:  [1,2 , 3]\nmarketplaces:\n  -   name:   \"a\"\n      source:   'o/a'   # why\n", "name:   'p'\nx:  [1,2 , 3]\nmarketplaces:\n  -   name:   \"a\"\n      source:   'o/a'   # why\n" + added, fresh},
		{"new source", "marketplaces:\n  # one\n  - name:   \"NEW\"   # two\n    # three\n    source:   'o/b'   # four\n    ref: v0 # five\n  # six\n  - name: a\n    source: o/a\n", "marketplaces:\n  # one\n  - name:   \"new\"   # two\n    # three\n    source:   'o/r'   # four\n    ref: v1 # five\n  # six\n  - name: a\n    source: o/a\n", tagged},
		{"new ref", "marketplaces:\n  - name: new # one\n    source: o/r # two\n  # three\n  - name: a\n    source: o/a\n", "marketplaces:\n  - name: new # one\n    source: o/r # two\n    ref: v1\n  # three\n  - name: a\n    source: o/a\n", tagged},
		{"ref goes away", "marketplaces:\n  # one\n  - name: new # two\n    source: o/b # three\n    # four\n    ref: v0 # five\n  # six\n  - name: a\n    source: o/a\n", "marketplaces:\n  # one\n  # four\n  # five\n  - name: new # two\n    source: o/r # three\n  # six\n  - name: a\n    source: o/a\n", fresh},
		{"ref first", "marketplaces:\n  - ref: v0\n    name: new\n    source: o/r\n", "marketplaces:\n" + added, fresh},
		{"empty ref stays", "marketplaces:\n  - name: new\n    source: o/r\n    ref:\n", "marketplaces:\n  - name: new\n    source: o/r\n    ref:\n", fresh},
		{"empty ref gets a value", "marketplaces:\n  - name: new\n    source: o/r\n    ref: # none\n", "marketplaces:\n  - name: new\n    source: o/r\n    ref: v1 # none\n", tagged},
		{"same entry", "marketplaces:\n  -   source: \"o/r\"\n      name: 'new'\n", "marketplaces:\n  -   source: \"o/r\"\n      name: 'new'\n", fresh},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, crlf := range []bool{false, true} {
				before, after := c.before, c.after
				if crlf && strings.Contains(before, "\n") {
					before, after = strings.ReplaceAll(before, "\n", "\r\n"), strings.ReplaceAll(after, "\n", "\r\n")
				}
				if got, _ := editMarketplaces(t, before, c.entry); got != after {
					t.Errorf("CRLF %v\nfrom %q\n got %q\nwant %q", crlf, before, got, after)
				}
			}
		})
	}
}

func TestAddToMarketplaces_ANameThatIsAFieldName(t *testing.T) {
	for _, name := range []string{"ref", "REF", "name", "source"} {
		for _, layout := range []struct{ before, after string }{
			{"  - name: %s\n    source: o/a\n    ref: main\n", "  - name: %s\n    source: o/r\n"},
			{"  - source: o/a\n    name: %s\n    ref: main\n", "  - source: o/r\n    name: %s\n"},
			{"  - ref: main\n    source: o/a\n    name: %s\n", "  - source: o/r\n    name: %s\n"},
			{"  - {name: %s, source: o/a, ref: main}\n", "  - {name: %s, source: o/r}\n"},
			{"  - {source: o/a, name: %s, ref: main}\n", "  - {source: o/r, name: %s}\n"},
			{"  [{name: %s, source: o/a, ref: main}]\n", "  [{name: %s, source: o/r}]\n"},
			{"  [{source: o/a, name: %s, ref: main}]\n", "  [{source: o/r, name: %s}]\n"},
		} {
			for _, written := range []string{name, strings.ToUpper(name)} {
				before, after := "marketplaces:\n"+fmt.Sprintf(layout.before, written), "marketplaces:\n"+fmt.Sprintf(layout.after, name)
				doc, err := parseProjectMarketplaces([]byte(before))
				if err != nil {
					t.Fatal(err)
				}
				if got, _, err := (projectMarketplace{name, "o/r", ""}).addTo([]byte(before), doc); err != nil || string(got) != after {
					t.Errorf("from %q\n got %q, %v\nwant %q", before, got, err, after)
				}
			}
		}
	}
}

func TestAddToMarketplaces_ARefThatReadsAsNull(t *testing.T) {
	for _, old := range []string{"null", "Null", "NULL", "~", "", "!!null null"} {
		for _, ref := range []string{"null", "Null", "NULL"} {
			for _, layout := range []string{"marketplaces:\n  - name: new\n    source: %s\n    ref: %s\n", "marketplaces:\n  - {name: new, source: %s, ref: %s}\n", "marketplaces: [{ref: %[2]s, name: new, source: %[1]s}]\n"} {
				for _, source := range []string{"o/r", "o/a"} {
					before := fmt.Sprintf(layout, source, old)
					after, _ := editMarketplaces(t, before, projectMarketplace{"new", "o/r", ref})
					if got, want := declaredEntries(t, after), []declaredEntry{{"new", "o/r", ref}}; !slices.Equal(got, want) {
						t.Errorf("from %q\n  to %q\nread as %v, want %v", before, after, got, want)
					}
				}
			}
		}
		before := fmt.Sprintf("marketplaces:\n  - name: new\n    source: o/r\n    ref: %s\n", old)
		if after, _ := editMarketplaces(t, before, projectMarketplace{"new", "o/r", ""}); after != before {
			t.Errorf("no ref given: %q becomes %q", before, after)
		}
	}
}

func TestAddToMarketplaces_RefusesWhatChangesAnotherValue(t *testing.T) {
	for _, content := range []string{
		"name: p\nx: |\n  text",
		"marketplaces: [{name: new, # why\n  source: o/b}]\n",
	} {
		doc, err := parseProjectMarketplaces([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if edited, _, err := (projectMarketplace{"new", "o/r", "v1"}).addTo([]byte(content), doc); err == nil || !strings.Contains(err.Error(), "Add the entry by hand.") {
			t.Errorf("%q becomes %q, %v", content, edited, err)
		}
	}
}

func TestAddToMarketplaces_AWindowsPathAndOtherScripts(t *testing.T) {
	sources := []string{"/srv/\u6587\u4ef6/my shop", "/srv/a: b #c", "~/\U0001f600"}
	if runtime.GOOS == "windows" {
		sources = append(sources, `C:\Users\me\shop`)
	}
	for _, source := range sources {
		got, _ := editMarketplaces(t, "name: p\n", projectMarketplace{"new", source, ""})
		doc, err := yamlcore.SafeLoad([]byte(got))
		if err != nil {
			t.Fatal(err)
		}
		if entry := mappingField(doc.Content[0], "marketplaces").Content[0]; mappingField(entry, "source").Value != source {
			t.Errorf("%q is written as\n%s", source, got)
		}
		if strings.Contains(got, `\u`) {
			t.Errorf("%q is written with escapes:\n%s", source, got)
		}
	}
}

func TestAddToMarketplacesKeepsEveryOtherByteProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(1228, 8))
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }
	comments := 0
	comment := func(indent string) string {
		if rng.IntN(3) > 0 {
			return ""
		}
		comments++
		return fmt.Sprintf("%s# note %d\n", indent, comments)
	}
	trailing := func() string {
		if rng.IntN(3) > 0 {
			return ""
		}
		comments++
		return fmt.Sprintf(" # note %d", comments)
	}
	fieldNames, refused := []string{"name", "source", "ref", "REF"}, 0
	quoted := func(v string) string { return pick(v, "'"+v+"'", `"`+v+`"`, " "+v) }
	type entry struct {
		name, source, ref, text string
		fields                  []string
	}
	for i := range 4000 {
		comments = 0
		indent := pick("", "  ", "    ")
		var entries []entry
		rng.Shuffle(len(fieldNames), func(a, b int) { fieldNames[a], fieldNames[b] = fieldNames[b], fieldNames[a] })
		doubled := ""
		for n := range rng.IntN(4) {
			e := entry{name: fmt.Sprintf("m%d", n), source: fmt.Sprintf("o/r%d", n)}
			if taken := func(o entry) bool { return strings.EqualFold(o.name, fieldNames[n]) }; rng.IntN(3) == 0 && !slices.ContainsFunc(entries, taken) {
				e.name = fieldNames[n]
			}
			inner := indent + "  "
			e.fields = []string{"name: " + quoted(e.name), "source: " + quoted(e.source)}
			switch rng.IntN(4) {
			case 0, 1:
				e.ref = pick("v1", "main", "a/b", "1e3")
				e.fields = append(e.fields, "ref: "+quoted(e.ref))
			case 2:
				e.fields = append(e.fields, "ref: "+pick("null", "Null", "~", ""))
			}
			if doubled == "" && rng.IntN(20) == 0 {
				again := e.fields[rng.IntN(len(e.fields))]
				doubled, _, _ = strings.Cut(again, ":")
				e.fields = append(e.fields, again)
			}
			rng.Shuffle(len(e.fields), func(a, b int) { e.fields[a], e.fields[b] = e.fields[b], e.fields[a] })
			if rng.IntN(5) == 0 {
				e.text = indent + "- {" + strings.Join(e.fields, ", ") + "}" + trailing() + "\n"
			} else {
				e.text = indent + "- " + e.fields[0] + trailing() + "\n"
				for _, f := range e.fields[1:] {
					e.text += comment(inner) + inner + f + trailing() + "\n"
				}
			}
			e.text = comment(indent) + e.text
			entries = append(entries, e)
		}
		flow := len(entries) > 0 && rng.IntN(4) == 0
		if flow {
			for n := range entries {
				e := &entries[n]
				e.text = "{" + pick("", " ") + strings.Join(e.fields, pick(",", " , ", ", ")) + "}"
			}
		}
		head := pick("", "---\n", "\ufeff") + comment("") + "name:  'p'\n" + pick("", "\n") + "x: [1,2 ,3]" + trailing() + "\n"
		if len(entries) > 0 {
			head += comment("") + "marketplaces:"
			if !flow {
				head += trailing() + "\n"
			}
		}
		tail := pick("", "\n", "\n\n") + pick("", comment("")+"dependencies:\n  apm: [ ]\n", "z: |\n  text\n\n")
		var texts []string
		for _, e := range entries {
			texts = append(texts, e.text)
		}
		list := strings.Join(texts, "")
		if flow {
			separator := pick(",", ", ", " ,\n  ")
			list = pick(" ", "   ") + "[" + pick("", " ") + strings.Join(texts, separator) + pick("", " ", "\n") + "]" + trailing() + "\n"
		}
		before := head + list + tail
		if rng.IntN(4) == 0 && !strings.HasPrefix(strings.TrimLeft(tail, "\n"), "z: |") {
			before = strings.TrimRight(before, "\n")
		}
		crlf := rng.IntN(3) == 0
		if crlf {
			before = strings.ReplaceAll(before, "\n", "\r\n")
		}
		name := pick("new", "m0", "M0", "m1", "M2", "ref", "Ref", "name", "source")
		m := projectMarketplace{name, pick("o/r0", "https://git.example/o/x", "/srv/shop"), pick("", "", "v1", "017", "1e3", "null", "Null")}
		at := slices.IndexFunc(entries, func(e entry) bool { return strings.EqualFold(e.name, name) })

		if doubled != "" {
			refused++
			if _, err := parseProjectMarketplaces([]byte(before)); err == nil || !strings.Contains(err.Error(), "it has the key '"+doubled+"' more than once") {
				t.Fatalf("case %d: %v, want a refusal of the second %s\n%s", i, err, doubled, before)
			}
			continue
		}
		after, replaced := editMarketplaces(t, before, m)
		fail := func(why string) {
			t.Fatalf("case %d: %s\nadd %q\nfrom %q\n  to %q", i, why, m, before, after)
		}
		if replaced != (at >= 0) {
			fail("replaced is wrong")
		}
		var want []declaredEntry
		for _, e := range entries {
			want = append(want, declaredEntry{e.name, e.source, e.ref})
		}
		if entry := (declaredEntry{m.name, m.source, m.ref}); at >= 0 {
			want[at] = entry
		} else {
			want = append(want, entry)
		}
		if got := declaredEntries(t, after); !slices.Equal(got, want) {
			fail(fmt.Sprintf("read as %v, want %v", got, want))
		}
		if again, _ := editMarketplaces(t, after, m); again != after {
			fail("the same entry again changes the file")
		}
		for n := range comments {
			note := fmt.Sprintf("# note %d", n+1)
			count := func(text string) int { return strings.Count(text+"\n", note+"\n") + strings.Count(text, note+"\r\n") }
			if count(after) != count(before) {
				fail("lost or doubled " + note)
			}
		}
		if strings.HasSuffix(before, "\n") != strings.HasSuffix(after, "\n") {
			fail("the end of the file changed")
		}
		if crlf && strings.Count(after, "\n") != strings.Count(after, "\r\n") {
			fail("mixed line breaks")
		}
		rest := after
		for n, e := range entries {
			if n == at {
				continue
			}
			text := strings.TrimRight(e.text, "\n")
			if crlf {
				text = strings.ReplaceAll(text, "\n", "\r\n")
			}
			_, below, found := strings.Cut(rest, text)
			if !found {
				fail("changed or moved " + e.name)
			}
			rest = below
		}
		if at >= 0 {
			text := strings.TrimRight(entries[at].text, "\n")
			if crlf {
				text = strings.ReplaceAll(text, "\n", "\r\n")
			}
			above, below, _ := strings.Cut(before, text)
			if !strings.HasPrefix(after, above) || !strings.HasSuffix(after, below) {
				fail("a changed entry changed other bytes")
			}
		}
		if at < 0 {
			prefix := 0
			for prefix < len(before) && before[prefix] == after[prefix] {
				prefix++
			}
			if kept := before[prefix:]; !strings.HasSuffix(after, kept) {
				fail("an added entry changed other bytes")
			}
		}
	}
	if refused < 100 {
		t.Errorf("%d files with a field given twice, want 100 or more", refused)
	}
}
