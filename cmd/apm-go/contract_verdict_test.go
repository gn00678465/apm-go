package main

import (
	"maps"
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
		{"any-order without a basis", "basis: b\nany-order: a, b\n-- stdout --\n│ a │\n│ b │\n", "need each other"},
		{"any-order-basis alone", "basis: b\nany-order-basis: o\n-- stdout --\n│ a │\n│ b │\n", "need each other"},
		{"any-order with one row", "basis: b\nany-order: a\nany-order-basis: o\n-- stdout --\n│ a │\n│ b │\n", "two or more rows"},
		{"any-order with a row that is not there", "basis: b\nany-order: a, c\nany-order-basis: o\n-- stdout --\n│ a │\n│ b │\n", "two or more rows"},
		{"any-order with a row between", "basis: b\nany-order: a, c\nany-order-basis: o\n-- stdout --\n│ a │\n│ b │\n│ c │\n", "two or more rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseContractRecord(tc.record); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestContractAnyOrder(t *testing.T) {
	const orphan = " ! 1 orphaned package(s) found (not in resolved dependency graph):\n !   - acme/stray\n"
	for _, id := range []string{"deps/list/warning", "added/deps-list-dot-apm", "added/deps-list-dot-github-and-dot-apm"} {
		r, err := loadContractRecord(id)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.anyOrder) != 2 {
			t.Fatalf("%s: any-order = %q, want two rows", id, r.anyOrder)
		}
		lines := strings.SplitAfter(r.want["stdout"], "\n")
		first, _ := tableRows(lines, r.anyOrder)
		one, two := lines[first], lines[first+1]
		accepted := ""
		if r.known != nil {
			accepted = "looks fixed; remove the known marker"
		}
		for _, tc := range []struct {
			name     string
			old, new string
			accept   bool
		}{
			{"as recorded", "", "", true},
			{"the other order", one + two, two + one, true},
			{"a row missing", one + two, two, false},
			{"a row twice", one + two, two + one + one, false},
			{"one row in place of the other", one + two, two + two, false},
			{"a row too many", one + two, two + one + strings.Replace(one, "acme/", "acmf/", 1), false},
			{"a changed cell", one + two, two + strings.Replace(one, " - ", " 9 ", 1), false},
			{"a row above the header", lines[1] + lines[2] + lines[3] + one + two, one + lines[1] + lines[2] + lines[3] + two, false},
			{"the title changed", "APM Dependencies", "APM dependencies", false},
			{"the orphan lines before the table", "", orphan, false},
		} {
			t.Run(id+"/"+tc.name, func(t *testing.T) {
				actual := maps.Clone(r.want)
				text := actual["stdout"]
				switch {
				case tc.new == orphan:
					text = orphan + strings.Replace(text, orphan, "", 1)
				case tc.old != "":
					text = strings.Replace(text, tc.old, tc.new, 1)
					if text == actual["stdout"] {
						t.Fatal("the case changes nothing")
					}
				}
				actual["stdout"] = text
				want := "-- stdout --"
				if tc.accept {
					want = accepted
				}
				err := r.verdict(actual)
				if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
					t.Errorf("verdict = %v, want %q", err, want)
				}
			})
		}
	}
	unmarked, err := parseContractRecord("basis: b\n-- stdout --\n│ a │\n│ b │\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := unmarked.verdict(map[string]string{"stdout": "│ b │\n│ a │\n"}); err == nil {
		t.Error("a scenario with no any-order passes with its rows in another order")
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
