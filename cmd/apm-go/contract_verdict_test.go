package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/ux"
)

func TestContractVerdict(t *testing.T) {
	const plain = "basis: b\n-- exit --\n0\n-- stdout --\n + ok\n-- stderr --\n"
	const known = "basis: b\nknown: P01\nissue: 217\n-- exit --\n0\n-- stdout --\n + ok\n-- stderr --\n-- got-exit --\n1\n-- got-stdout --\n x no\n"
	const undecided = "undecided: q\n-- got-exit --\n0\n-- got-stdout --\n + ok\n-- got-stderr --\n"
	good := map[string]string{"exit": "0\n", "stdout": " + ok\n", "stderr": ""}
	bad := map[string]string{"exit": "1\n", "stdout": " x no\n", "stderr": ""}
	other := map[string]string{"exit": "1\n", "stdout": " x other\n", "stderr": ""}
	moved := map[string]string{"exit": "0\n", "stdout": "", "stderr": " + ok\n"}
	for _, tc := range []struct {
		name, record string
		actual       map[string]string
		want         string
	}{
		{"want matches", plain, good, ""},
		{"another line", plain, bad, "輸出和情境檔不同"},
		{"another stream", plain, moved, "輸出和情境檔不同"},
		{"known still there", known, bad, ""},
		{"known is fixed", known, good, "P01 (issue #217) looks fixed; remove the known marker"},
		{"known changed", known, other, "neither the wanted output nor the one recorded for P01 (issue #217)"},
		{"undecided still there", undecided, good, ""},
		{"undecided changed", undecided, bad, "還沒有判定，輸出卻變了"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseContractRecord(tc.record)
			if err != nil {
				t.Fatal(err)
			}
			err = r.verdict(tc.actual)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("verdict = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestContractRecordRefusals(t *testing.T) {
	for _, tc := range []struct{ name, record, want string }{
		{"want without a basis", "-- exit --\n0\n", "want needs a basis"},
		{"known without an id", "basis: b\nknown: \n", "known needs an id"},
		{"issue without known", "basis: b\nissue: 217\n", "issue needs a known line"},
		{"known without got", "basis: b\nknown: P01\n-- exit --\n0\n", "known needs got"},
		{"got without known", "basis: b\n-- exit --\n0\n-- got-exit --\n1\n", "got needs known or undecided"},
		{"undecided with want", "undecided: q\n-- exit --\n0\n-- got-exit --\n0\n", "no want"},
		{"got equal to want", "basis: b\nknown: P01\n-- exit --\n0\n-- got-exit --\n0\n", "got-exit equals want"},
		{"a clean scenario breaks a rule", "basis: b\nbreaks: 1\n-- exit --\n0\n", "may break a rule"},
		{"a misspelt section", "basis: b\n-- stdot --\n", "unknown section"},
		{"a misspelt header", "bases: b\n", "unknown header"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseContractRecord(tc.record); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestContractRules(t *testing.T) {
	event := func(kind ux.OutputKind, stream string) []ux.OutputEvent {
		return []ux.OutputEvent{{Kind: kind, Stream: stream, Text: "text"}}
	}
	dirs := func(names ...string) map[string]bool {
		out := map[string]bool{}
		for _, n := range names {
			out[n] = true
		}
		return out
	}
	const usage = "Usage: apm-go x\nTry 'apm-go x --help' for help.\n\nError: no\n"
	for _, tc := range []struct {
		name string
		o    contractObservation
		want []string
	}{
		{"a clean success", contractObservation{result: contractResult{stdout: " + ok\n", events: event(ux.OutputSuccess, "stdout")}}, nil},
		{"an error line with exit 0", contractObservation{result: contractResult{stdout: " x no\n"}}, args("1")},
		{"an indented error line with exit 0", contractObservation{result: contractResult{stdout: "|   x no\n"}}, args("1")},
		{"an error line on a terminal", contractObservation{result: contractResult{screen: " [#f85149 bold]x[/] [#f85149]no[/]\n"}}, args("1")},
		{"a usage error", contractObservation{result: contractResult{exit: 2, stderr: usage}}, nil},
		{"exit 2 without usage", contractObservation{result: contractResult{exit: 2, stdout: " x no\n"}}, args("2")},
		{"exit 2 with a basis", contractObservation{exit2: "b", result: contractResult{exit: 2, stdout: " x no\n"}}, nil},
		{"warnings only", contractObservation{warningsOnly: true, result: contractResult{exit: 1, stdout: " x no\n"}}, args("3")},
		{"a list on stderr", contractObservation{result: contractResult{events: event(ux.OutputList, "stderr")}}, args("4")},
		{"pack --json on stderr", contractObservation{argv: args("pack", "--json"), result: contractResult{events: event(ux.OutputInfo, "stderr")}}, nil},
		{"pack --json on stdout", contractObservation{argv: args("pack", "--json"), result: contractResult{events: event(ux.OutputInfo, "stdout")}}, args("4")},
		{"a failure leaves a copy", contractObservation{result: contractResult{exit: 1}, after: dirs("p/a")}, args("5")},
		{"a failure removes a copy", contractObservation{result: contractResult{exit: 1}, before: dirs("p/a")}, args("5")},
		{"a later failure keeps a copy", contractObservation{keepsCopies: "b", result: contractResult{exit: 1}, after: dirs("p/a")}, nil},
		{"a success keeps a copy", contractObservation{after: dirs("p/a")}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := brokenRules(tc.o)
			var got []string
			for rule := range broken {
				got = append(got, rule)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("broken = %v, want %v", broken, tc.want)
			}
		})
	}
}

func TestContractOwnRaces(t *testing.T) {
	const reader = "  github.com/charmbracelet/ultraviolet.(*TerminalReader).streamData()\n      reader.go:90\n"
	const apm = "  github.com/apm-go/apm/internal/ux.emit()\n      printer.go:184\n"
	report := func(write, read string) string {
		return "==================\nWARNING: DATA RACE\nWrite at 0x1 by goroutine 8:\n" + write + "\nPrevious read at 0x1 by goroutine 6:\n" + read +
			"\nGoroutine 8 (running) created at:\n" + apm + "==================\n"
	}
	for _, tc := range []struct {
		name, log string
		want      int
	}{
		{"no race", "", 0},
		{"both accesses in the terminal reader", report(reader, reader), 0},
		{"one access in apm-go", report(reader, apm), 1},
		{"both accesses in apm-go", report(apm, apm), 1},
		{"apm-go above the terminal reader", report(reader, reader+apm), 1},
		{"one of each", report(reader, reader) + report(apm, reader), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownRaces(tc.log); len(got) != tc.want {
				t.Errorf("ownRaces = %q, want %d", got, tc.want)
			}
		})
	}
}
