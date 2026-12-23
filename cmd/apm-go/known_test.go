package main

import (
	"fmt"
	"testing"
)

type knownIssue struct {
	id    string
	issue int
	got   string
}

func (k knownIssue) String() string {
	if k.issue == 0 {
		return k.id
	}
	return fmt.Sprintf("%s (issue #%d)", k.id, k.issue)
}

func knownVerdict(got, want string, known *knownIssue) string {
	switch {
	case known == nil && got == want:
		return ""
	case known == nil:
		return fmt.Sprintf("got:\n%s\nwant:\n%s", got, want)
	case known.got == want:
		return fmt.Sprintf("the known value of %s is the wanted one; remove the known marker", known)
	case got == known.got:
		return ""
	case got == want:
		return fmt.Sprintf("%s looks fixed; remove the known marker", known)
	}
	return fmt.Sprintf("got:\n%s\nwant:\n%s\nor, until %s is fixed:\n%s", got, want, known, known.got)
}

func checkKnown(t *testing.T, what, got, want string, known *knownIssue) {
	t.Helper()
	if verdict := knownVerdict(got, want, known); verdict != "" {
		t.Errorf("%s: %s", what, verdict)
	}
}

func TestKnownVerdict(t *testing.T) {
	known := &knownIssue{id: "P00", issue: 1, got: "wrong"}
	for _, tc := range []struct {
		name, got string
		known     *knownIssue
		pass      bool
	}{
		{"right without a marker", "right", nil, true},
		{"wrong without a marker", "wrong", nil, false},
		{"the recorded wrong value", "wrong", known, true},
		{"fixed with the marker left", "right", known, false},
		{"another wrong value", "other", known, false},
		{"a marker that records the right value", "right", &knownIssue{id: "P00", got: "right"}, false},
	} {
		if verdict := knownVerdict(tc.got, "right", tc.known); (verdict == "") != tc.pass {
			t.Errorf("%s: verdict %q, want pass=%v", tc.name, verdict, tc.pass)
		}
	}
}
