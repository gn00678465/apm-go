package ux

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestSetTextFilter_AppliesToEveryLinePrinter(t *testing.T) {
	restore := SetTextFilter(func(s string) string { return strings.ReplaceAll(s, "SECRET", "...") })
	t.Cleanup(restore)
	print := map[string]func(w io.Writer){
		"Success":  func(w io.Writer) { Success(w, "%s", "a SECRET") },
		"Info":     func(w io.Writer) { Info(w, "%s", "a SECRET") },
		"Warn":     func(w io.Writer) { Warn(w, "%s", "a SECRET") },
		"Error":    func(w io.Writer) { Error(w, "%s", "a SECRET") },
		"Progress": func(w io.Writer) { Progress(w, "%s", "a SECRET") },
		"Plain":    func(w io.Writer) { Plain(w, "%s", "a SECRET") },
		"List":     func(w io.Writer) { List(w, []Item{{Text: "a SECRET"}}) },
		"Bullets":  func(w io.Writer) { BulletList(w, []Item{{Text: "a SECRET"}}) },
		"Tree":     func(w io.Writer) { Tree(w, TreeNode{Text: "a SECRET", Children: []TreeNode{{Text: "b SECRET"}}}) },
		"Section":  func(w io.Writer) { Section(w, "a SECRET") },
		"Box":      func(w io.Writer) { Box(w, "a SECRET", []string{"b SECRET"}) },
		"Panel":    func(w io.Writer) { Panel(w, "t", []string{"a SECRET"}) },
		"RichTree": func(w io.Writer) {
			RenderRichTree(w, RichNode{Label: "a SECRET", Children: []RichNode{{Label: "b SECRET"}}})
		},
		"Clack.Detail": func(w io.Writer) { NewClack(w).Detail("a SECRET") },
		"Clack.Line":   func(w io.Writer) { NewClack(w).Line("a SECRET") },
		"Clack.Embed":  func(w io.Writer) { NewClack(w).Embed("a SECRET\nb SECRET") },
		"Clack.Warn":   func(w io.Writer) { NewClack(w).Warn("%s", "a SECRET") },
		"Spinner":      func(w io.Writer) { (&Spin{w: w, text: "a SECRET"}).render("-") },
	}
	for name, printTo := range print {
		var buf bytes.Buffer
		printTo(&buf)
		if got := buf.String(); strings.Contains(got, "SECRET") || !strings.Contains(got, "a ...") {
			t.Errorf("%s printed %q", name, got)
		}
	}
	restore()
	var buf bytes.Buffer
	Info(&buf, "a SECRET")
	if !strings.Contains(buf.String(), "a SECRET") {
		t.Errorf("after restore Info printed %q", buf.String())
	}
}

func TestSetTextFilter_LeavesTextThatCanHoldADescription(t *testing.T) {
	t.Cleanup(SetTextFilter(func(s string) string { return strings.ReplaceAll(s, "SECRET", "...") }))
	for name, printTo := range map[string]func(w io.Writer){
		"Table": func(w io.Writer) { Table(w, []string{"H"}, [][]string{{"a SECRET"}}) },
		"RichTable": func(w io.Writer) {
			RenderRichTable(w, RichTable{Columns: []RichColumn{{Header: "H"}}, Rows: [][]string{{"a SECRET"}}}, 80)
		},
		"Diff":          func(w io.Writer) { Diff(w, "+a SECRET") },
		"Verbatim item": func(w io.Writer) { List(w, []Item{{Text: "a SECRET", Verbatim: true}}) },
		"Clack.Step":    func(w io.Writer) { NewClack(w).Step("q", "a SECRET") },
		"Clack.Note":    func(w io.Writer) { NewClack(w).Note("t", []string{"a SECRET"}) },
	} {
		var buf bytes.Buffer
		printTo(&buf)
		if got := buf.String(); !strings.Contains(got, "a SECRET") {
			t.Errorf("%s printed %q", name, got)
		}
	}
}
