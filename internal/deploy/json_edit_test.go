package deploy

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func editorOf(t *testing.T, text string) *jsonEdit {
	t.Helper()
	e, err := newJSONEdit([]byte(text))
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return e
}

func objectOf(t *testing.T, text string) any {
	t.Helper()
	v, err := decodeOrderedJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestJSONEdit_InsertFollowsTheFilesLayout(t *testing.T) {
	for name, tt := range map[string]struct{ in, want string }{
		"two spaces": {"{\n  \"e\": [\n    {\n      \"a\": 1\n    }\n  ]\n}\n",
			"{\n  \"e\": [\n    {\n      \"a\": 1\n    },\n    {\n      \"k\": [\n        \"\\u4f60\"\n      ]\n    }\n  ]\n}\n"},
		"tabs and CRLF": {"{\r\n\t\"e\": [\r\n\t\t1\r\n\t]\r\n}",
			"{\r\n\t\"e\": [\r\n\t\t1,\r\n\t\t{\r\n\t\t\t\"k\": [\r\n\t\t\t\t\"\\u4f60\"\r\n\t\t\t]\r\n\t\t}\r\n\t]\r\n}"},
		"one line":    {`{"e":[1]}`, `{"e":[1, {"k": ["\u4f60"]}]}`},
		"empty array": {"{\n    \"e\": []\n}", "{\n    \"e\": [\n        {\n            \"k\": [\n                \"\\u4f60\"\n            ]\n        }\n    ]\n}"},
	} {
		e := editorOf(t, tt.in)
		if err := e.insert(e.find("e"), nil, objectOf(t, `{"k":["你"]}`)); err != nil {
			t.Fatal(err)
		}
		if string(e.data) != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", name, e.data, tt.want)
		}
	}
}

func TestJSONEdit_InsertThenRemoveGivesTheSameBytes(t *testing.T) {
	for _, in := range []string{
		`{}`, "{ }\n", "{\n}\n", `{"e":[]}`, `{"e":[ ]}`, "{\n  \"e\": [\n  ]\n}", "\ufeff{\n  \"e\": []\n}",
		`{"e":[1,2],"x":"a,]}\"["}`, "{\"x\": 1,\n \"e\": [ {\"a\":1},\n {\"b\":\"你\"} ]}", "{\r\n\t\"e\": [\r\n\t\t1\r\n\t]\r\n}\r\n",
		"\n\n   {\n     \"a\": {\"e\": 1}\n   }   \n",
	} {
		e := editorOf(t, in)
		added := false
		if e.find("e") == nil {
			added = true
			name := "e"
			if err := e.insert(e.root, &name, []any{}); err != nil {
				t.Fatal(err)
			}
		}
		n := len(e.find("e").parts)
		for range 3 {
			if err := e.insert(e.find("e"), nil, objectOf(t, `{"k":{"l":[1,"b"]}}`)); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(e.find("e").parts); got != n+3 {
			t.Fatalf("%q: %d items, want %d", in, got, n+3)
		}
		for i := n + 2; i >= n; i-- {
			if err := e.remove(e.find("e"), i); err != nil {
				t.Fatal(err)
			}
		}
		if added {
			i, _ := e.root.member("e")
			if err := e.remove(e.root, i); err != nil {
				t.Fatal(err)
			}
		}
		if string(e.data) != in {
			t.Errorf("got %q, want %q", e.data, in)
		}
	}
}

func TestJSONEdit_RemoveKeepsTheOtherItems(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 500 {
		n := 1 + r.IntN(5)
		items := make([]string, n)
		for i := range items {
			items[i] = strings.Repeat(" ", r.IntN(3)) + []string{`1`, `"]"`, `{"a":[]}`, "[\n]", "null"}[r.IntN(5)] + strings.Repeat("\n", r.IntN(2))
		}
		e := editorOf(t, `{"e":[`+strings.Join(items, ",")+`]}`)
		drop := r.IntN(n)
		var want []any
		for i, p := range e.find("e").parts {
			if i != drop {
				v, err := e.decode(p.value)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, v)
			}
		}
		if err := e.remove(e.find("e"), drop); err != nil {
			t.Fatal(err)
		}
		got, err := e.decode(e.find("e"))
		if err != nil || canonicalJSON(got) != canonicalJSON(append([]any{}, want...)) {
			t.Fatalf("%v: got %s, want %s", items, canonicalJSON(got), canonicalJSON(want))
		}
	}
}

func TestJSONEdit_RefusesWhatIsNoJSON(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "not valid JSON (line 1 column 1: ",
		"{ bad":             "not valid JSON (line 1 column 3: ",
		"{\n  // c\n}":      "not valid JSON (line 2 column 3: ",
		"{\"a\": \"\xff\"}": "not valid UTF-8",
	} {
		if _, err := newJSONEdit([]byte(in)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}
