package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
		{"not ASCII", "{\"version\": 1, \"hooks\": {}, \"a\": \"你 é 😀 \\u00e9 <&>\u2028\x7f\\/\uffff\"}",
			"{\n  \"version\": 1,\n  \"hooks\": {},\n  \"a\": \"\\u4f60 \\u00e9 \\ud83d\\ude00 \\u00e9 <&>\\u2028\\u007f/\\uffff\"\n}\n"},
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
		got, err := copilotHookBytes([]byte(tt.src), newHookRewriter("copilot", Primitive{}))
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: %q, %v\nwant %q", tt.name, got, err, tt.want)
		}
	}
}

func TestCopilotHook_PreservesNumbersWhoseFloatValueDiffers(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"decimal above 2^53", `{"hooks":{"PreToolUse":[{"matcher":"A","hooks":[{"type":"command","command":"echo A","timeout":9007199254740993.0}]}]}}`,
			"{\n  \"hooks\": {\n    \"preToolUse\": [\n      {\n        \"matcher\": \"A\",\n        \"hooks\": [\n          {\n            \"type\": \"command\",\n            \"command\": \"echo A\",\n            \"timeout\": 9007199254740993.0\n          }\n        ]\n      }\n    ]\n  },\n  \"version\": 1\n}\n"},
		{"negative decimal above 2^53", `{"hooks":{},"n":-9007199254740993.0}`,
			"{\n  \"hooks\": {},\n  \"n\": -9007199254740993.0,\n  \"version\": 1\n}\n"},
		{"high precision decimal", `{"hooks":{},"n":1.0000000000000001}`,
			"{\n  \"hooks\": {},\n  \"n\": 1.0000000000000001,\n  \"version\": 1\n}\n"},
		{"overflow exponent", `{"hooks":{},"n":1e400}`,
			"{\n  \"hooks\": {},\n  \"n\": 1e400,\n  \"version\": 1\n}\n"},
		{"underflow exponent", `{"hooks":{},"n":1e-400}`,
			"{\n  \"hooks\": {},\n  \"n\": 1e-400,\n  \"version\": 1\n}\n"},
		{"integer above 2^53", `{"hooks":{},"n":9007199254740993}`,
			"{\n  \"hooks\": {},\n  \"n\": 9007199254740993,\n  \"version\": 1\n}\n"},
		{"lossless decimal", `{"hooks":{},"n":1.50}`,
			"{\n  \"hooks\": {},\n  \"n\": 1.5,\n  \"version\": 1\n}\n"},
		{"lossless exponent", `{"hooks":{},"n":1e3}`,
			"{\n  \"hooks\": {},\n  \"n\": 1000.0,\n  \"version\": 1\n}\n"},
	} {
		got, err := copilotHookBytes([]byte(tt.src), newHookRewriter("copilot", Primitive{}))
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: %q, %v\nwant %q", tt.name, got, err, tt.want)
		}
	}
}

func TestChangedCopilotHooks_DistinguishesPrecisionBeyondFloat64(t *testing.T) {
	old := []byte(`{"version":1,"hooks":{"preToolUse":[{"matcher":"A","hooks":[{"type":"command","command":"echo A","timeout":9007199254740992.0}]}]}}`)
	now := []byte(`{"version":1,"hooks":{"preToolUse":[{"matcher":"A","hooks":[{"type":"command","command":"echo A","timeout":9007199254740993.0}]}]}}`)
	changed := ChangedCopilotHooks(HookEntry{Config: ".github/hooks/app-h.json", File: "h.json"}, now, old)
	if len(changed) != 1 {
		t.Fatalf("changed = %d, want 1", len(changed))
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
		`{"hooks":{"Stop":[],"agentStop":1}}`:    `hook event "agentStop" must contain a list`,
		`{"hooks": {"a": [1]}}`:                  `hook event "a" entry 0 must be an object`,
		`{"hooks": {"a": [{}, {"hooks": [1]}]}}`: `hook event "a" entry 1 handlers must be objects`,
		`{"hooks": {"a": [{"hooks": {}}]}}`:      `hook event "a" entry 0 handlers must be objects`,
	} {
		got, err := copilotHookBytes([]byte(src), newHookRewriter("copilot", Primitive{}))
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

func symlink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("this account cannot make a symlink: %v", err)
		}
		t.Fatal(err)
	}
}

func checkCopilotHookStaysInside(t *testing.T, link func(t *testing.T, link, target string), linkRel, targetRel string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	mkFile(t, filepath.Join(project, "apm_modules", "acme", "a"), ".apm/hooks/h.json", `{"hooks": {}}`)
	mkFile(t, filepath.Join(root, "outside"), "a-h.json", "the user's file\n")
	link(t, filepath.Join(project, filepath.FromSlash(linkRel)), filepath.Join(root, filepath.FromSlash(targetRel)))
	before := deployTree(t, filepath.Join(root, "outside"))

	m, resolved := depManifest("acme/a")
	result, err := Run([]string{"copilot"}, project, m, resolved, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := deployTree(t, filepath.Join(root, "outside")); !reflect.DeepEqual(got, before) {
		t.Errorf("outside changed: %v, want %v", got, before)
	}
	if d := result.PerDep["acme/a"]; d != nil && len(d.Files) != 0 {
		t.Errorf("recorded %v, want nothing", d.Files)
	}
	if !result.FailedBuckets["acme/a"] {
		t.Errorf("failed buckets %v, want acme/a", result.FailedBuckets)
	}
	if len(result.Diags) != 1 || !strings.HasPrefix(result.Diags[0], "deploy h to copilot failed: ") {
		t.Errorf("diagnostics %q, want the failed hook alone", result.Diags)
	}
}

func TestRun_CopilotHookIsNotWrittenThroughASymlink(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		checkCopilotHookStaysInside(t, symlink, ".github/hooks", "outside")
	})
	t.Run("file", func(t *testing.T) {
		checkCopilotHookStaysInside(t, symlink, ".github/hooks/a-h.json", "outside/a-h.json")
	})
	t.Run("dangling file", func(t *testing.T) {
		checkCopilotHookStaysInside(t, symlink, ".github/hooks/a-h.json", "outside/new.json")
	})
}
