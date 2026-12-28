package deploy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const numberMark = "4242424242"

var mcpNumberFiles = map[string]struct{ rel, kind, field string }{
	"claude":      {".mcp.json", "remote", "oauth: {n: %s}"},
	"codex":       {".codex/config.toml", "stdio", "tools: {t: {n: %s}}"},
	"copilot":     {".github/mcp-config.json", "remote", "oauthScopes: [%s]"},
	"antigravity": {".agents/mcp_config.json", "stdio", "tools: {t: {n: %s}}"},
	"opencode":    {"opencode.json", "remote", "oauth: {n: %s}"},
}

func numberServer(t *testing.T, target, number string) []Primitive {
	t.Helper()
	f := mcpNumberFiles[target]
	return []Primitive{mcpPrim("s", mcpServerWith(t, f.kind, "{"+fmt.Sprintf(f.field, number)+"}"))}
}

func configWithNumber(t *testing.T, target, number string) string {
	t.Helper()
	dir := t.TempDir()
	if _, _, _, _, err := DeployMCPServers(dir, target, numberServer(t, target, numberMark), nil, nil, false); err != nil {
		t.Fatal(err)
	}
	content := fileText(t, dir, mcpNumberFiles[target].rel)
	if strings.Count(content, numberMark) != 1 {
		t.Fatalf("no place for the number in:\n%s", content)
	}
	return strings.Replace(content, numberMark, number, 1)
}

func putFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeployMCPServers_ComparesTheExactNumber(t *testing.T) {
	const both, jsonOnly, tomlOnly = "", "json", "toml"
	for _, tc := range []struct {
		inFile, declared, only string
		same                   bool
	}{
		{"1", "1", both, true},
		{"1", "1.0", both, true},
		{"1.0", "1", both, true},
		{"1e0", "1", both, true},
		{"100", "1.0e+2", both, true},
		{"0.5", "0.50", both, true},
		{"-0", "0", both, true},
		{"-0.0", "0", both, true},
		{"0", "0.0", both, true},
		{"1", "-1", both, false},
		{"1", "10", both, false},
		{"0.1", "0.01", both, false},
		{"9007199254740991", "9007199254740991", both, true},
		{"9007199254740992", "9007199254740993", both, false},
		{"9007199254740993", "9007199254740992", both, false},
		{"9007199254740993", "9007199254740993", both, true},
		{"-9007199254740993", "-9007199254740992", both, false},
		{"9223372036854775806", "9223372036854775807", both, false},
		{"9223372036854775807", "9223372036854775807", both, true},
		{"1e20", "100000000000000000000", jsonOnly, true},
		{"100000000000000000001", "1.0e+20", jsonOnly, false},
		{"18446744073709551616", "18446744073709551617", jsonOnly, false},
		{"123456789012345678901234567890", "123456789012345678901234567890", jsonOnly, true},
		{"0.12345678901234568", "0.12345678901234568", both, true},
		{"0.12345678901234568", "0.12345678901234566", both, false},
		{"0.12345678901234568000001", "0.12345678901234568", jsonOnly, false},
		{"1e400", "1", jsonOnly, false},
		{"1e99999999999999999999", "1", jsonOnly, false},
		{`"1"`, "1", both, false},
		{"true", "1", both, false},
		{"1979-05-27T07:32:00Z", "'1979-05-27T07:32:00Z'", tomlOnly, false},
		{"1979-05-27T07:32:00", "'1979-05-27T07:32:00'", tomlOnly, false},
		{"1979-05-27", "'1979-05-27'", tomlOnly, false},
		{"07:32:00", "'07:32:00'", tomlOnly, false},
		{"inf", "1", tomlOnly, false},
		{"0x10", "16", tomlOnly, true},
		{"1000000000000000128.0", "1000000000000000100", tomlOnly, false},
		{"1000000000000000128.0", "1000000000000000128", tomlOnly, true},
		{"1000000000000000100", "1000000000000000128.0", tomlOnly, false},
		{"1000000000000000128", "1000000000000000128.0", tomlOnly, true},
		{"1000000000000000128.0", "1000000000000000128.0", tomlOnly, true},
		{"9007199254740993.0", "9007199254740993", tomlOnly, false},
		{"9007199254740993.0", "9007199254740992", tomlOnly, true},
		{"-1000000000000000128.0", "-1000000000000000100", tomlOnly, false},
		{"1e18", "1000000000000000000", tomlOnly, true},
		{"0.1000000000000000055511151231257827", "0.1", tomlOnly, true},
		{"0.1", "0.10000000000000002", both, false},
		{"0.1", "0.1", both, true},
		{"1.0", "1.0", both, true},
		{"1e300", "1.0e+300", both, true},
		{"5e-324", "5.0e-324", both, true},
		{"1.7976931348623157e308", "1.7976931348623157e+308", both, true},
	} {
		for target, f := range mcpNumberFiles {
			if tc.only == jsonOnly && target == "codex" || tc.only == tomlOnly && target != "codex" {
				continue
			}
			t.Run(target+"/"+tc.inFile+" and "+tc.declared, func(t *testing.T) {
				prims, before := numberServer(t, target, tc.declared), configWithNumber(t, target, tc.inFile)
				deploy := func(recorded map[string]bool) (changed map[string]bool, diags []string, after string) {
					dir := t.TempDir()
					putFile(t, dir, f.rel, before)
					_, _, changed, diags, err := DeployMCPServers(dir, target, prims, recorded, nil, false)
					if err != nil {
						t.Fatal(err)
					}
					return changed, diags, fileText(t, dir, f.rel)
				}
				_, diags, after := deploy(nil)
				kept := slices.ContainsFunc(diags, func(d string) bool { return strings.HasPrefix(d, `keeping MCP server "s" in `+f.rel) })
				if kept == tc.same {
					t.Errorf("a server of the user's: kept with a warning = %v, %q", kept, diags)
				}
				if !tc.same && after != before {
					t.Errorf("a server of the user's was changed:\n%s", after)
				}
				if changed, _, after := deploy(map[string]bool{"s": true}); changed["s"] == tc.same {
					t.Errorf("a server the lock records: changed = %v\n%s", changed, after)
				}
			})
		}
	}
}

func TestDeployMCPServers_AFloatIsNotWrittenAgain(t *testing.T) {
	const floats = "0.1, 1.0, 1.0e+300, 1.0e+22, 1000000000000000128.0, 9007199254740993.0, 123456789012345680.0, 5.0e-324, 1.7976931348623157e+308, -0.0, 0.30000000000000004"
	for target, f := range mcpNumberFiles {
		t.Run(target, func(t *testing.T) {
			dir, prims := t.TempDir(), numberServer(t, target, "["+floats+", {n: ["+floats+"]}]")
			if target == "copilot" {
				prims = numberServer(t, target, floats+", {n: ["+floats+"]}")
			}
			if _, _, _, _, err := DeployMCPServers(dir, target, prims, nil, nil, false); err != nil {
				t.Fatal(err)
			}
			written := fileText(t, dir, f.rel)
			for _, recorded := range []map[string]bool{nil, {"s": true}} {
				_, _, changed, diags, err := DeployMCPServers(dir, target, prims, recorded, nil, false)
				if err != nil || len(changed) != 0 || len(diags) != 0 {
					t.Errorf("recorded %v: changed %v, %q, %v", recorded, changed, diags, err)
				}
				if got := fileText(t, dir, f.rel); got != written {
					t.Errorf("recorded %v:\n%s\nwant\n%s", recorded, got, written)
				}
			}
		})
	}
}

func TestMCPConfig_NumbersOfOtherServersStay(t *testing.T) {
	lists := map[string][]string{"in range": {"1", "1.0", "1e0", "9007199254740991", "9007199254740992", "9007199254740993", "-9007199254740993", "9223372036854775807",
		"18446744073709551616", "123456789012345678901234567890", "0.12345678901234567890123456789", "-0", "-0.0"}, "out of range": {"1e400"}}
	numberText := regexp.MustCompile(`-?\d[\d.eE+-]*`)
	for target, f := range mcpNumberFiles {
		if target == "codex" {
			continue
		}
		for name, numbers := range lists {
			t.Run(target+"/"+name, func(t *testing.T) {
				dir, list := t.TempDir(), strings.Join(numbers, ",")
				before := configWithNumber(t, target, `[`+list+`,{"deep":[`+list+`]}]`)
				putFile(t, dir, f.rel, `{"top":[`+list+`],`+before[1:])
				check := func(step string) {
					t.Helper()
					if !json.Valid([]byte(fileText(t, dir, f.rel))) {
						t.Fatalf("%s: no JSON", step)
					}
					if got, want := numberText.FindAllString(fileText(t, dir, f.rel), -1), slices.Repeat(numbers, 3); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
						t.Errorf("%s: numbers %q, want %q", step, got, want)
					}
				}
				dep := mcpServerWith(t, "stdio", "{}")
				dep.Name = "new"
				if _, _, _, _, err := DeployMCPServers(dir, target, []Primitive{mcpPrim("s", dep)}, nil, nil, false); err != nil {
					t.Fatal(err)
				}
				check("add")
				if removed, err := RemoveStaleMCPServers(dir, target, []string{"new"}); err != nil || len(removed) != 1 {
					t.Fatalf("%v, %v", removed, err)
				}
				check("remove")
			})
		}
	}
}

func TestMCPConfig_TOMLValuesOfOtherServersStay(t *testing.T) {
	values := "[1, 9007199254740993, -9007199254740993, 9223372036854775807, -9223372036854775808, 0xff, 1_000]"
	floats := "[1.0, 1e0, 0.12345678901234568, -0.0, 9007199254740992.0, 5e-324, 1.7976931348623157e308, inf, -inf, nan]"
	dates := "[1979-05-27T07:32:00Z, 1979-05-27T00:32:00.999999-07:00]"
	local := "d = 1979-05-27\nt = 07:32:00.5\ndt = 1979-05-27T07:32:00\n"
	dir, rel := t.TempDir(), ".codex/config.toml"
	putFile(t, dir, rel, "top = "+values+"\n[mcp_servers.mine]\ncommand = \"c\"\nints = "+values+"\nfloats = "+floats+"\ndates = "+dates+"\n"+local+"[mcp_servers.mine.deep]\nints = "+values+"\n")
	mine := func() string {
		t.Helper()
		var doc map[string]any
		if err := toml.Unmarshal([]byte(fileText(t, dir, rel)), &doc); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%#v\n%v\n%v", doc["top"], doc["mcp_servers"].(map[string]any)["mine"], doc["mcp_servers"].(map[string]any)["new"] != nil)
	}
	before := mine()
	dep := mcpServerWith(t, "stdio", "{}")
	dep.Name = "new"
	if _, _, _, _, err := DeployMCPServers(dir, "codex", []Primitive{mcpPrim("s", dep)}, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := mine(); got != strings.TrimSuffix(before, "false")+"true" {
		t.Errorf("add:\n%s\nwant\n%s", got, before)
	}
	if _, err := RemoveStaleMCPServers(dir, "codex", []string{"new"}); err != nil {
		t.Fatal(err)
	}
	if got := mine(); got != before {
		t.Errorf("remove:\n%s\nwant\n%s", got, before)
	}
}
