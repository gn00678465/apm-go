package yamlcore

import "testing"

func TestSafeDump_KeepsTheDocumentAndItsEmptyValues(t *testing.T) {
	doc, err := SafeLoad([]byte("n: 1\nempty:\nlist: [{a: , b, c: ''}, ~]\n"))
	if err != nil {
		t.Fatal(err)
	}
	before := cloneNode(doc)
	out, err := SafeDump(doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := "n: 1\nempty:\nlist: [{a: null, b: null, c: ''}, ~]\n"; string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if !SameValue(doc, before) || !holds(out, before) {
		t.Errorf("the document changed; written:\n%s", out)
	}
}
