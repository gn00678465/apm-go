package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type virtualOracleCase struct {
	ID      string          `json:"id"`
	Ref     string          `json:"ref"`
	Content json.RawMessage `json:"content"`
}

func (c virtualOracleCase) bytes(t *testing.T) []byte {
	t.Helper()
	var text string
	if err := json.Unmarshal(c.Content, &text); err == nil {
		return []byte(text)
	}
	var raw []byte
	var ints []int
	if err := json.Unmarshal(c.Content, &ints); err != nil {
		t.Fatalf("%s: content is neither a string nor bytes: %v", c.ID, err)
	}
	for _, b := range ints {
		raw = append(raw, byte(b))
	}
	return raw
}

func TestVirtualPackageManifest_IsTheOracles(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "virtual_oracle", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []virtualOracleCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			parts := strings.SplitN(c.Ref, "/", 3)
			want, err := os.ReadFile(filepath.Join("testdata", "virtual_oracle", c.ID+".apm.yml"))
			if err != nil {
				t.Fatal(err)
			}
			got := VirtualPackageManifest(parts[0]+"/"+parts[1], parts[2], c.bytes(t))
			if string(got) != string(want) {
				t.Errorf("apm.yml =\n%q\nwant the Oracle's\n%q", got, want)
			}
		})
	}
}

func TestPyYAMLSafeDumpStrings_IsPyYAMLs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "virtual_oracle", "styles.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n")), "\n")
	for _, line := range lines {
		var pair [2]string
		if err := json.Unmarshal([]byte(line), &pair); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if got := PyYAMLSafeDumpStrings([][2]string{{"k", pair[0]}}); got != pair[1] {
			t.Errorf("value %q: got\n%q\nwant PyYAML's\n%q", pair[0], got, pair[1])
		}
	}
}

func TestPackageModuleDir(t *testing.T) {
	for _, tc := range []struct{ repo, host, vpath, alias, want string }{
		{"acme/tools", "", "", "", "acme/tools"},
		{"acme/tools", "", "skills/x", "", "acme/tools/skills/x"},
		{"acme/tools", "", ".github/prompts/review.prompt.md", "", "acme/tools-review"},
		{"acme/tools", "", ".github/agents/helper.agent.md", "mine", "mine"},
		{"org/project/repo", "dev.azure.com", "x/a.instructions.md", "", "org/project/repo-a"},
		{"group/sub/repo", "gitlab.com", "a.instructions.md", "", "group/repo-a"},
		{"acme/tools", "", `.github\prompts\review.prompt.md`, "", "acme/tools-review"},
		{"acme/tools", "", `.github/prompts/q\..\review.prompt.md`, "", "acme/tools-review"},
		{"acme/tools", "", `.github/prompts/q\..\..\..\x.prompt.md`, "", "acme/tools-x"},
	} {
		if got := PackageModuleDir(tc.repo, tc.host, tc.vpath, tc.alias); got != tc.want {
			t.Errorf("PackageModuleDir(%q, %q, %q, %q) = %q, want %q", tc.repo, tc.host, tc.vpath, tc.alias, got, tc.want)
		}
	}
}

func TestModuleDirIn_RegistryPathIsADirectory(t *testing.T) {
	for _, tc := range []struct{ source, repo, host, vpath, alias, dir, name string }{
		{"registry", "acme/tools", "", "in/x.prompt.md", "", "acme/tools/in/x.prompt.md", "tools-x.prompt.md"},
		{"registry", "acme/tools", "github.com", "x.agent.md", "", "acme/tools/x.agent.md", "tools-x.agent.md"},
		{"registry", "acme/tools", "", "x.instructions.md", "mine", "mine", "tools-x.instructions.md"},
		{"registry", "acme/tools", "", "skills/x", "", "acme/tools/skills/x", "tools-x"},
		{"", "acme/tools", "", "in/x.prompt.md", "", "acme/tools-x", "tools-x"},
		{"git", "acme/tools", "", "x.agent.md", "", "acme/tools-x", "tools-x"},
		{"git", "acme/tools", "", "skills/x", "", "acme/tools/skills/x", "tools-x"},
	} {
		if got := ModuleDirIn(tc.source, tc.repo, tc.host, tc.vpath, tc.alias); got != tc.dir {
			t.Errorf("%+v is in %q", tc, got)
		}
		if got := VirtualDisplayName(tc.source, tc.repo, tc.vpath); got != tc.name {
			t.Errorf("%+v is named %q", tc, got)
		}
	}
	if got := ModuleDirIn("registry", "acme/tools", "", "", ""); got != "acme/tools" {
		t.Errorf("the whole registry package is in %q", got)
	}
}

func TestVirtualFileAPMPath(t *testing.T) {
	for vpath, want := range map[string]string{
		".github/prompts/review.prompt.md":             ".apm/prompts/review.prompt.md",
		".github/instructions/testing.instructions.md": ".apm/instructions/testing.instructions.md",
		"agents/helper.agent.md":                       ".apm/agents/helper.agent.md",
		"skills/x":                                     "",
		`.github\prompts\review.prompt.md`:             ".apm/prompts/review.prompt.md",
		`.github/prompts/q\..\..\..\review.prompt.md`:  ".apm/prompts/review.prompt.md",
	} {
		if got := VirtualFileAPMPath(vpath); got != want {
			t.Errorf("VirtualFileAPMPath(%q) = %q, want %q", vpath, got, want)
		}
	}
}
