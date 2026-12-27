package yamlcore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// oraclePath returns the path to a conformance oracle fixture.
// Tests skip if the conformance-kit is not available (e.g. CI without submodule).
func oraclePath(t *testing.T, rel string) string {
	t.Helper()
	// Walk up from the package dir to find the project root.
	// internal/yamlcore/ → project root is ../../
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..")

	candidates := []string{
		filepath.Join(root, "conformance-kit", "oracle", rel),
		filepath.Join(root, "..", "conformance-kit", "oracle", rel),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skipf("oracle fixture not found: %s (conformance-kit not available)", rel)
	return ""
}

func readOracle(t *testing.T, rel string) []byte {
	t.Helper()
	p := oraclePath(t, rel)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ── req-mf-020(b): reject anchors ──

func TestSafeLoad_RejectAnchor(t *testing.T) {
	tests := []struct {
		name  string
		input string
		errSS string // required substring in error
	}{
		{
			name:  "anchor on scalar",
			input: "name: &n p\nversion: \"1.0.0\"\n",
			errSS: "anchor",
		},
		{
			name:  "anchor on mapping",
			input: "top: &m\n  a: 1\n",
			errSS: "anchor",
		},
		{
			name:  "anchor on sequence",
			input: "items: &s\n  - a\n",
			errSS: "anchor",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeLoad([]byte(tt.input))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.errSS) {
				t.Errorf("error %q should contain %q", err.Error(), tt.errSS)
			}
		})
	}
}

// ── req-mf-020(b): reject aliases ──

func TestSafeLoad_RejectAlias(t *testing.T) {
	input := "name: &n p\nversion: \"1.0.0\"\ndescription: *n\n"
	_, err := SafeLoad([]byte(input))
	if err == nil {
		t.Fatal("expected error for alias, got nil")
	}
	if !strings.Contains(err.Error(), "anchor") && !strings.Contains(err.Error(), "alias") {
		t.Errorf("error %q should mention anchor or alias", err.Error())
	}
}

// ── req-mf-020(b): oracle fixture ──

func TestSafeLoad_RejectOracleAnchorAlias(t *testing.T) {
	data := readOracle(t, filepath.Join("manifest", "invalid-yaml-anchor-alias.yml"))
	_, err := SafeLoad(data)
	if err == nil {
		t.Fatal("expected error for oracle anchor/alias fixture, got nil")
	}
}

// ── req-mf-020(c): reject custom tags ──

func TestSafeLoad_RejectCustomTag(t *testing.T) {
	tests := []struct {
		name  string
		input string
		errSS string
	}{
		{
			name:  "local custom tag",
			input: "foo: !custom bar\n",
			errSS: "!custom",
		},
		{
			name:  "verbatim custom tag",
			input: "foo: !myapp/type val\n",
			errSS: "!myapp/type",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeLoad([]byte(tt.input))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.errSS) {
				t.Errorf("error %q should contain %q", err.Error(), tt.errSS)
			}
		})
	}
}

// ── req-mf-020(c): standard !! tags are permitted ──

func TestSafeLoad_AcceptStandardTags(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"explicit !!int", "val: !!int 42\n"},
		{"explicit !!float", "val: !!float 3.14\n"},
		{"explicit !!bool", "val: !!bool true\n"},
		{"explicit !!str", "val: !!str 42\n"},
		{"explicit !!timestamp", "val: !!timestamp 2026-01-01\n"},
		{"explicit !!binary", "val: !!binary aGVsbG8=\n"},
		{"explicit !!null", "val: !!null\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeLoad([]byte(tt.input))
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestSafeLoad_ATagEndsAtAnyLineBreak(t *testing.T) {
	for tag, body := range map[string]string{
		"!!map":                    "  one: 1\n  two: x\n",
		"!!seq":                    "  - 1\n  - x\n",
		"!<tag:yaml.org,2002:map>": "  one: 1\n  two: x\n",
		"!<tag:yaml.org,2002:seq>": "  - 1\n  - x\n",
	} {
		for _, note := range []string{"", " # why"} {
			want, err := SafeLoad([]byte("list: " + tag + note + "\n" + body + "after: 1\n"))
			if err != nil {
				t.Fatal(err)
			}
			for _, lineBreak := range []string{"\u0085", "\u2028", "\u2029", "\r", "\r\n"} {
				t.Run(fmt.Sprintf("%s%s%+q", tag, note, lineBreak), func(t *testing.T) {
					got, err := SafeLoad([]byte("list: " + tag + note + lineBreak + body + "after: 1\n"))
					if err != nil {
						t.Fatal(err)
					}
					if !sameTree(got, want) {
						t.Errorf("another value than with a line feed: %+v", got.Content[0].Content[1])
					}
					if comment := got.Content[0].Content[0].LineComment; comment != strings.TrimSpace(note) {
						t.Errorf("comment of the key = %q, want %q", comment, strings.TrimSpace(note))
					}
				})
			}
		}
	}
}

func TestTagEnd_StaysOnTheLineOfTheTag(t *testing.T) {
	for _, tag := range []string{"!!map", "!<tag:yaml.org,2002:map>", "!<tag:yaml.org,2002:map", "!<", "!"} {
		for _, rest := range []string{"", " x>", "\t>", "\n>", "\r\n>", "\r>", "\u0085>", "\u2028>", "\u2029>"} {
			src := "a: " + tag + rest
			if got, want := tagEnd([]byte(src), len("a: ")), len("a: "+tag); got != want {
				t.Errorf("tagEnd of %+q = %d, want %d", src, got, want)
			}
		}
	}
	for src, want := range map[string]int{"!!seq]": 5, "!!seq,": 5, "!!seq}": 5, "!<a,b]>x": 7, "!<a,b]>\u0085": 7} {
		if got := tagEnd([]byte(src), 0); got != want {
			t.Errorf("tagEnd of %+q = %d, want %d", src, got, want)
		}
	}
}

// ── req-mf-020(a)/(d): Node-level property assertions ──
// Full behavioral enforcement is in Phase 1 typed accessors.

func TestSafeLoad_ImplicitTagProperties(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantValue  string
		wantTagged bool
	}{
		{"implicit int", "val: 42\n", "42", false},
		{"explicit !!int", "val: !!int 42\n", "42", true},
		{"implicit bool", "val: true\n", "true", false},
		{"octal-looking not coerced", "val: 0755\n", "0755", false},
		{"yaml 1.2 octal", "val: 0o755\n", "0o755", false},
		{"implicit float", "val: 3.14\n", "3.14", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := SafeLoad([]byte(tt.input))
			if err != nil {
				t.Fatal(err)
			}
			// doc -> mapping -> value is Content[0].Content[1]
			val := node.Content[0].Content[1]
			if val.Value != tt.wantValue {
				t.Errorf("Value = %q, want %q", val.Value, tt.wantValue)
			}
			tagged := val.Style&yaml.TaggedStyle != 0
			if tagged != tt.wantTagged {
				t.Errorf("TaggedStyle = %v, want %v", tagged, tt.wantTagged)
			}
		})
	}
}

// ── multi-document rejection ──

func TestSafeLoad_RejectMultiDoc(t *testing.T) {
	tests := []struct {
		name  string
		input string
		errSS string
	}{
		{
			name:  "two documents",
			input: "name: p\n---\nname: q\n",
			errSS: "multi-document",
		},
		{
			name:  "anchor hidden in second doc",
			input: "name: p\n---\nname: &n q\n",
			errSS: "multi-document",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeLoad([]byte(tt.input))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.errSS) {
				t.Errorf("error %q should contain %q", err.Error(), tt.errSS)
			}
		})
	}
}

// ── req-mf-020: acceptance ──

func TestSafeLoad_AcceptValid(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"minimal", "name: p\nversion: \"1.0.0\"\n"},
		{"with x-* keys", "name: p\nx-acme: val\n"},
		{"empty doc", "{}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeLoad([]byte(tt.input))
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestSafeLoad_AcceptOracleFixtures(t *testing.T) {
	fixtures := []string{
		filepath.Join("manifest", "valid-minimal.yml"),
		filepath.Join("manifest", "x-extension-roundtrip.yml"),
		filepath.Join("lockfile", "round-trip-unknown-fields.yml"),
		filepath.Join("lockfile", "v1-git-only.yml"),
		filepath.Join("lockfile", "v2-with-registry.yml"),
	}
	for _, rel := range fixtures {
		t.Run(rel, func(t *testing.T) {
			data := readOracle(t, rel)
			_, err := SafeLoad(data)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

// ── req-ext-001, req-mf-006, req-cf-001: round-trip byte-equivalence ──

func TestRoundTrip_ByteExact(t *testing.T) {
	fixtures := []string{
		filepath.Join("manifest", "x-extension-roundtrip.yml"),
		filepath.Join("manifest", "valid-minimal.yml"),
		filepath.Join("lockfile", "round-trip-unknown-fields.yml"),
		filepath.Join("lockfile", "v1-git-only.yml"),
		filepath.Join("lockfile", "v2-with-registry.yml"),
	}
	for _, rel := range fixtures {
		t.Run(rel, func(t *testing.T) {
			src := readOracle(t, rel)
			node, err := SafeLoad(src)
			if err != nil {
				t.Fatal(err)
			}
			out, err := SafeDump(node)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != string(src) {
				t.Errorf("round-trip not byte-exact:\n  src len=%d\n  out len=%d", len(src), len(out))
				// Show first difference
				for i := 0; i < len(src) && i < len(out); i++ {
					if src[i] != out[i] {
						t.Errorf("  first diff at byte %d: src=%q out=%q", i, src[i], out[i])
						break
					}
				}
			}
		})
	}
}

// TestSafeDump_DoesNotWrapLongFlowContent guards against a real bug found
// against a hand-formatted apm.yml: yaml.NewEncoder applies WithV3Defaults(),
// which sets an 80-column line width, so re-dumping an untouched document
// containing flow-style entries wider than 80 columns split scalar values
// mid-token (e.g. a quoted string broken across two lines), corrupting
// content that was never touched by the caller's edit.
func TestSafeDump_DoesNotWrapLongFlowContent(t *testing.T) {
	src := []byte("dependencies:\n" +
		"  apm: [{git: \"https://github.com/getsentry/skills\", skills: [skill-writer]}, " +
		"{git: \"https://github.com/getsentry/skills\", skills: [skill-writer]}]\n")
	node, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := SafeDump(node)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "\n      ") || strings.Contains(string(out), "\n        ") {
		t.Errorf("SafeDump wrapped long flow content onto a continuation line:\n%s", out)
	}
	roundTripped, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("SafeDump output failed to re-parse: %v", err)
	}
	out2, err := SafeDump(roundTripped)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(out2) {
		t.Errorf("SafeDump is not idempotent on its own output")
	}
}

func TestSafeDumpManifest_OracleUnicodeScalarStyles(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"plain astral scalar", "author: 名😀<\n", "author: 名😀<\n"},
		{"quoted astral scalar with control", "author: \"😀\\x01\"\n", "author: \"😀\\x01\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := SafeLoad([]byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			out, err := SafeDumpManifest(node)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tt.want {
				t.Errorf("SafeDumpManifest = %q, want %q", out, tt.want)
			}
		})
	}
}

func TestAstralScalarNormalization_Guards(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{"non-quoted value", "author: plain\n", "author: plain\n"},
		{"unterminated quote", "author: \"unterminated\n", "author: \"unterminated\n"},
		{"quoted without astral escape", "author: \"plain\"\n", "author: \"plain\"\n"},
		{"invalid astral escape", `author: "\U00000041"` + "\n", `author: "\U00000041"` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeAstralScalarLine(tt.line); got != tt.want {
				t.Errorf("normalizeAstralScalarLine(%q) = %q, want %q", tt.line, got, tt.want)
			}
		})
	}

	for _, value := range []string{"-😀", "a: b", "a #b", "yes", "\\path"} {
		if plainScalarSafe(value) {
			t.Errorf("plainScalarSafe(%q) = true, want false", value)
		}
	}
	if got, changed := decodeAstralEscapes(`\U00000041`); changed || got != `\U00000041` {
		t.Errorf("decodeAstralEscapes(non-astral) = (%q, %v), want unchanged", got, changed)
	}
	if got := quotedScalarEnd(`"unterminated`); got != -1 {
		t.Errorf("quotedScalarEnd(unterminated) = %d, want -1", got)
	}
}

// Round-trip determinism: parse+dump twice must produce identical output.
func TestRoundTrip_Deterministic(t *testing.T) {
	src := readOracle(t, filepath.Join("manifest", "x-extension-roundtrip.yml"))

	node1, _ := SafeLoad(src)
	out1, _ := SafeDump(node1)

	node2, _ := SafeLoad(src)
	out2, _ := SafeDump(node2)

	if string(out1) != string(out2) {
		t.Error("round-trip is non-deterministic")
	}
}

// TestSafeLoad_RejectsExcessiveNesting covers M3: a pathologically deep
// document must be rejected rather than drive validateNode (or downstream
// typed accessors) into stack exhaustion.
func TestSafeLoad_RejectsExcessiveNesting(t *testing.T) {
	const depth = 500
	data := []byte(strings.Repeat("[", depth) + strings.Repeat("]", depth))
	_, err := SafeLoad(data)
	if err == nil {
		t.Fatal("SafeLoad accepted a pathologically deep document; want a depth rejection")
	}
	if !strings.Contains(err.Error(), "depth") {
		t.Errorf("SafeLoad error = %v, want it to mention the depth limit", err)
	}
}

// TestSafeLoad_AcceptsNormalNesting guards the depth cap against being so
// tight it rejects an ordinarily-nested document.
func TestSafeLoad_AcceptsNormalNesting(t *testing.T) {
	data := []byte(strings.Repeat("[", 20) + strings.Repeat("]", 20))
	if _, err := SafeLoad(data); err != nil {
		t.Errorf("SafeLoad rejected a 20-deep document: %v", err)
	}
}

// TestSafeLoad_NestingBoundary locks the exact depth boundary: a document at
// the cap is accepted, one level deeper is rejected.
func TestSafeLoad_NestingBoundary(t *testing.T) {
	atCap := []byte(strings.Repeat("[", maxNodeDepth) + strings.Repeat("]", maxNodeDepth))
	if _, err := SafeLoad(atCap); err != nil {
		t.Errorf("SafeLoad rejected a document at the cap (%d): %v", maxNodeDepth, err)
	}
	overCap := []byte(strings.Repeat("[", maxNodeDepth+1) + strings.Repeat("]", maxNodeDepth+1))
	if _, err := SafeLoad(overCap); err == nil {
		t.Errorf("SafeLoad accepted a document one level over the cap (%d)", maxNodeDepth+1)
	}
}
