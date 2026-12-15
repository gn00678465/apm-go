package manifest

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

func modelActionsSpans(s string) [][]int {
	var spans [][]int
	for from := 0; ; {
		rel := strings.Index(s[from:], "${{")
		if rel < 0 {
			return spans
		}
		start := from + rel
		end := -1
		for i := start + 4; i < len(s); i++ {
			if s[i-1:i+1] == "}}" && strings.Count(s[start+3:i], "'")%2 == 0 {
				end = i + 1
				break
			}
		}
		if end < 0 {
			return spans
		}
		spans = append(spans, []int{start, end})
		from = end
	}
}

func maskSpans(s string, spans [][]int) string {
	b := []byte(s)
	for _, sp := range spans {
		for i := sp[0]; i < sp[1]; i++ {
			b[i] = '#'
		}
	}
	return string(b)
}

var actionsSpanTokens = []string{"${{", "${{", "}}", "}}", "}", "{", "$", "${", "'", "''", "x", " ", "\n", "é", "${A}", "${env:A}", "${B_1}", "${input:i}"}

func actionsSpanInput(r *rand.Rand) string {
	var b strings.Builder
	for n := r.Intn(14); n > 0; n-- {
		b.WriteString(actionsSpanTokens[r.Intn(len(actionsSpanTokens))])
	}
	return b.String()
}

func checkActionsSpans(t *testing.T, s string) {
	t.Helper()
	want := modelActionsSpans(s)
	if got := ActionsSpans(s); !reflect.DeepEqual(got, want) && len(got)+len(want) > 0 {
		t.Fatalf("ActionsSpans(%q) = %v, want %v: an expression runs from ${{ to the first }} after an even number of single quotes, and a ${{ with no such }} ends the scan", s, got, want)
	}

	var wantExprs, gotExprs, gotEnvs []string
	for _, sp := range want {
		wantExprs = append(wantExprs, s[sp[0]:sp[1]])
	}
	for _, p := range RecognizePlaceholders(s) {
		switch p.Type {
		case PlaceholderActions:
			gotExprs = append(gotExprs, p.Raw)
		case PlaceholderEnv:
			gotEnvs = append(gotEnvs, p.Raw)
		}
	}
	if !reflect.DeepEqual(gotExprs, wantExprs) {
		t.Fatalf("RecognizePlaceholders(%q) expressions = %q, want %q", s, gotExprs, wantExprs)
	}
	wantEnvs := EnvVarRe.FindAllString(maskSpans(s, want), -1)
	if !reflect.DeepEqual(gotEnvs, wantEnvs) {
		t.Fatalf("RecognizePlaceholders(%q) variables = %q, want %q: a variable is one outside every expression", s, gotEnvs, wantEnvs)
	}

	out := ReplaceEnvOutsideActions(s, "$${$1}")
	var claudeForm strings.Builder
	last := 0
	for _, loc := range EnvVarRe.FindAllStringIndex(maskSpans(s, want), -1) {
		if strings.HasPrefix(s[loc[0]:], "${env:") {
			claudeForm.WriteString(s[last : loc[0]+2])
			last = loc[0] + len("${env:")
		}
	}
	claudeForm.WriteString(s[last:])
	if out != claudeForm.String() {
		t.Fatalf("ReplaceEnvOutsideActions(%q) = %q, want %q: each ${env:VAR} outside an expression written as ${VAR}, every other byte kept", s, out, claudeForm.String())
	}
	var outExprs []string
	outSpans := modelActionsSpans(out)
	for _, sp := range outSpans {
		outExprs = append(outExprs, out[sp[0]:sp[1]])
	}
	if !reflect.DeepEqual(outExprs, wantExprs) {
		t.Fatalf("ReplaceEnvOutsideActions(%q) = %q has expressions %q, want %q: writing ${env:VAR} as ${VAR} keeps each expression as declared", s, out, outExprs, wantExprs)
	}
	if regexpEnvPrefixed(maskSpans(out, outSpans)) {
		t.Fatalf("ReplaceEnvOutsideActions(%q) = %q still has a ${env:VAR} outside an expression", s, out)
	}
	if again := ReplaceEnvOutsideActions(out, "$${$1}"); again != out {
		t.Fatalf("ReplaceEnvOutsideActions is not idempotent: %q -> %q -> %q", s, out, again)
	}
	if !regexpEnvPrefixed(maskSpans(s, want)) && out != s {
		t.Fatalf("ReplaceEnvOutsideActions(%q) = %q, want the value unchanged: it has no ${env:VAR} outside an expression", s, out)
	}
}

func regexpEnvPrefixed(s string) bool {
	for _, m := range EnvVarRe.FindAllString(s, -1) {
		if strings.HasPrefix(m, "${env:") {
			return true
		}
	}
	return false
}

func TestActionsSpans_PropertyFirstCloseOutsideQuotes(t *testing.T) {
	r := rand.New(rand.NewSource(20261216))
	for i := 0; i < 30000; i++ {
		checkActionsSpans(t, actionsSpanInput(r))
	}
}

func TestActionsSpans_ConstructedHistories(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want [][]int
	}{
		{"${{}}", [][]int{{0, 5}}},
		{"${{ '}}' }}", [][]int{{0, 11}}},
		{"${{ 'a''b}}' }}x", [][]int{{0, 15}}},
		{"${{ ' }} ${{ x }}", nil},
		{"${{ x }}${{ y }}", [][]int{{0, 8}, {8, 16}}},
		{"$${{ x }}}", [][]int{{1, 9}}},
		{"${{{ x }}", [][]int{{0, 9}}},
		{"${{ ${{ x }} }}", [][]int{{0, 12}}},
		{"${{ x }", nil},
		{"${{ '${input:x}}}", nil},
		{"a ${{ x }} ${{ y", [][]int{{2, 10}}},
		{"${{\n'}}\n'\n}}", [][]int{{0, 12}}},
	} {
		if got := ActionsSpans(tc.in); !reflect.DeepEqual(got, tc.want) && len(got)+len(tc.want) > 0 {
			t.Errorf("ActionsSpans(%q) = %v, want %v", tc.in, got, tc.want)
		}
		checkActionsSpans(t, tc.in)
	}
}
