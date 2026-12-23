package ux

import (
	"bytes"
	"os"
	"testing"
)

func TestOutputRecorderReportsTheStreamWritten(t *testing.T) {
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outWrite, errWrite
	var got []OutputEvent
	restore := SetOutputRecorderForTest(func(e OutputEvent) { got = append(got, e) })
	Error(os.Stderr, "failed %d", 1)
	WarnAt(os.Stderr, "  ", "careful")
	List(os.Stderr, []Item{{Text: "detail"}})
	SetConsoleStderr(true)
	Success(os.Stderr, "done")
	SetConsoleStderr(false)
	Table(os.Stdout, []string{"A"}, [][]string{{"1"}})
	RenderRichTree(os.Stdout, RichNode{Label: "root"})
	Plain(&bytes.Buffer{}, "elsewhere")
	restore()
	Info(os.Stdout, "not recorded")
	os.Stdout, os.Stderr = stdout, stderr
	outWrite.Close()
	errWrite.Close()

	want := []OutputEvent{
		{OutputError, "stdout", " x failed 1"},
		{OutputWarn, "stdout", "   ! careful"},
		{OutputList, "stderr", "  - detail"},
		{OutputSuccess, "stderr", " + done"},
		{OutputTable, "stdout", "╭───╮\n│ A │\n├───┤\n│ 1 │\n╰───╯"},
		{OutputRichTree, "stdout", "root"},
		{OutputPlain, "other", "elsewhere"},
	}
	if len(got) != len(want) {
		t.Fatalf("recorded %d outputs, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("output %d = %q, want %q", i, got[i], want[i])
		}
	}
	var out, errOut bytes.Buffer
	if _, err := out.ReadFrom(outRead); err != nil {
		t.Fatal(err)
	}
	if _, err := errOut.ReadFrom(errRead); err != nil {
		t.Fatal(err)
	}
	if want := " x failed 1\n   ! careful\n╭───╮\n│ A │\n├───┤\n│ 1 │\n╰───╯\nroot\n i not recorded\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
	if want := "  - detail\n + done\n"; errOut.String() != want {
		t.Errorf("stderr = %q, want %q", errOut.String(), want)
	}
}
