package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCopilotHook_BytesAreTheOracles(t *testing.T) {
	const hi = "{\n  \"version\": 1,\n  \"hooks\": {\n    \"sessionStart\": [\n      {\n        \"type\": \"command\",\n        \"bash\": \"echo hi\"\n      }\n    ]\n  }\n}\n"
	for _, tt := range []struct{ name, src, want string }{
		{"version", hi, hi},
		{"no version", `{"hooks": {"sessionStart": []}}`, "{\n  \"hooks\": {\n    \"sessionStart\": []\n  },\n  \"version\": 1\n}\n"},
		{"CRLF", strings.ReplaceAll(hi, "\n", "\r\n"), hi},
		{"indentation", strings.ReplaceAll(hi, "  ", "\t"), hi},
		{"compact", `{"version":1,"hooks":{"sessionStart":[{"type":"command","bash":"echo hi"}]}}`, hi},
		{"empty object", "{}\n", "{\n  \"hooks\": {},\n  \"version\": 1\n}\n"},
		{"no hooks", "{\"version\": 1}\n", "{\n  \"version\": 1,\n  \"hooks\": {}\n}\n"},
		{"not ASCII", "{\"version\": 1, \"hooks\": {}, \"a\": \"你 é 😀 \\u00e9 <&>\u2028\x7f\\/\"}",
			"{\n  \"version\": 1,\n  \"hooks\": {},\n  \"a\": \"\\u4f60 \\u00e9 \\ud83d\\ude00 \\u00e9 <&>\\u2028\\u007f/\"\n}\n"},
		{"numbers", `{"version": 1.0, "hooks": {}, "a": [10, 1e3, 1E+20, -0, -0.0, 12345678901234567890123, 1e-7, 1.10]}`,
			"{\n  \"version\": 1.0,\n  \"hooks\": {},\n  \"a\": [\n    10,\n    1000.0,\n    1e+20,\n    0,\n    -0.0,\n    12345678901234567890123,\n    1e-07,\n    1.1\n  ]\n}\n"},
		{"version true", `{"version": true, "hooks": {}}`, "{\n  \"version\": true,\n  \"hooks\": {}\n}\n"},
		{"key given twice", `{"version": 1, "a": 1, "hooks": {}, "a": 2}`, "{\n  \"version\": 1,\n  \"a\": 2,\n  \"hooks\": {}\n}\n"},
		{"events of other tools", `{"description": "d", "hooks": {"Stop": [], "UserPromptSubmit": [], "Foo": []}}`,
			"{\n  \"description\": \"d\",\n  \"hooks\": {\n    \"agentStop\": [],\n    \"userPromptSubmitted\": [],\n    \"Foo\": []\n  },\n  \"version\": 1\n}\n"},
		{"one event under two names", `{"hooks": {"PreToolUse": [{"a": 1}], "x": [], "preToolUse": [{"b": 2}]}}`,
			"{\n  \"hooks\": {\n    \"preToolUse\": [\n      {\n        \"a\": 1\n      },\n      {\n        \"b\": 2\n      }\n    ],\n    \"x\": []\n  },\n  \"version\": 1\n}\n"},
		{"events at the top level", `{"preToolUse": [{"bash": "a"}]}`,
			"{\n  \"hooks\": {\n    \"preToolUse\": [\n      {\n        \"bash\": \"a\"\n      }\n    ]\n  },\n  \"version\": 1\n}\n"},
	} {
		got, err := copilotHookBytes([]byte(tt.src))
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: %q, %v\nwant %q", tt.name, got, err, tt.want)
		}
	}
}

func TestCopilotHook_RefusedDocuments(t *testing.T) {
	for src, want := range map[string]string{
		"":                                       "not valid JSON",
		`{"hooks": `:                             "not valid JSON",
		`{"hooks": {}} x`:                        "not valid JSON",
		`{"hooks": {}, "a": NaN}`:                "not valid JSON",
		"\ufeff{}":                               "not valid JSON",
		"{\"a\": \"\xff\"}":                      "not valid UTF-8",
		`[1]`:                                    "the top level is not an object",
		`"x"`:                                    "the top level is not an object",
		`{"hooks": []}`:                          "'hooks' is not an object",
		`{"version": 2}`:                         "top-level version must equal 1",
		`{"version": null}`:                      "top-level version must equal 1",
		`{"version": "1"}`:                       "top-level version must equal 1",
		`{"hooks": {"a": {}}}`:                   `hook event "a" must contain a list`,
		`{"hooks": {"a": [1]}}`:                  `hook event "a" entry 0 must be an object`,
		`{"hooks": {"a": [{}, {"hooks": [1]}]}}`: `hook event "a" entry 1 handlers must be objects`,
		`{"hooks": {"a": [{"hooks": {}}]}}`:      `hook event "a" entry 0 handlers must be objects`,
	} {
		got, err := copilotHookBytes([]byte(src))
		var refused *copilotHookError
		if !errors.As(err, &refused) || err.Error() != want {
			t.Errorf("%q: %q, %v, want %q", src, got, err, want)
		}
	}
}

func TestRun_CopilotHookThatIsNoHookIsSkipped(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "apm_modules", "acme", "a")
	mkFile(t, mod, ".apm/hooks/bad.json", `{"version": 2, "hooks": {}}`)
	mkFile(t, mod, ".apm/hooks/good.json", `{"hooks": {}}`)
	m, resolved := depManifest("acme/a")
	result, err := Run([]string{"copilot"}, dir, m, resolved, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := result.PerDep["acme/a"].Files, []string{".github/hooks/a-good.json"}; !slices.Equal(got, want) {
		t.Errorf("deployed %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github", "hooks", "a-bad.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a-bad.json: %v, want not written", err)
	}
	if len(result.FailedBuckets) != 0 {
		t.Errorf("failed buckets %v, want none, so its old file is cleaned", result.FailedBuckets)
	}
	if n := result.CommandNotes; len(n) != 1 || n[0].Info || n[0].Text != "Skipped copilot hook bad.json: top-level version must equal 1." {
		t.Errorf("notes %+v, want one warning about bad.json", n)
	}
}

func TestRun_SharedCopilotHookIsNeverAdopted(t *testing.T) {
	dir := t.TempDir()
	for _, owner := range []string{"o1", "o2"} {
		mod := filepath.Join(dir, "apm_modules", owner, "tools")
		mkFile(t, mod, ".apm/hooks/same.json", "{\n  \"version\": 1,\n  \"hooks\": {}\n}\n")
		mkFile(t, mod, ".apm/hooks/diff.json", `{"hooks": {"`+owner+`": []}}`)
	}
	m, resolved := depManifest("o1/tools", "o2/tools")
	result, err := Run([]string{"copilot"}, dir, m, resolved, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	deployed := map[string]bool{}
	for _, s := range result.Shadowed {
		if s.DepKey != "o2/tools" || s.Same {
			t.Errorf("shadowed %+v, want o2/tools and not the same", s)
		}
		deployed[s.Name] = s.Deployed
	}
	if len(deployed) != 2 || !deployed["same"] || deployed["diff"] {
		t.Errorf("deployed %v, want same alone", deployed)
	}
}
