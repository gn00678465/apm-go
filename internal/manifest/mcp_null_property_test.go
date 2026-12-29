package manifest

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

type nullTestValue struct {
	yaml   string
	isNull bool
	want   string
}

var nullTestValues = []nullTestValue{
	{yaml: "null", isNull: true, want: ""},
	{yaml: "NULL", isNull: true, want: ""},
	{yaml: "Null", isNull: true, want: ""},
	{yaml: "~", isNull: true, want: ""},
	{yaml: "", isNull: true, want: ""},
	{yaml: `"null"`, isNull: false, want: "null"},
	{yaml: `'~'`, isNull: false, want: "~"},
	{yaml: `""`, isNull: false, want: ""},
	{yaml: "echo", isNull: false, want: "echo"},
	{yaml: "v1.0.0", isNull: false, want: "v1.0.0"},
}

func TestParseMCPEntry_NullScalarsAndMaps_Property(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	pickVal := func() nullTestValue {
		return nullTestValues[rng.Intn(len(nullTestValues))]
	}
	writeField := func(b *strings.Builder, key string, v nullTestValue) {
		b.WriteString("    ")
		b.WriteString(key)
		b.WriteString(":")
		if v.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(v.yaml)
		}
		b.WriteByte('\n')
	}

	for i := 0; i < 400; i++ {
		nameVal := pickVal()
		transportVal := pickVal()
		typeVal := pickVal()
		cmdVal := pickVal()
		urlVal := pickVal()
		verVal := pickVal()
		regVal := pickVal()
		envA := pickVal()
		envB := pickVal()
		hdrA := pickVal()
		hdrB := pickVal()
		extraVal := pickVal()
		enabledNull := rng.Intn(2) == 0

		var b strings.Builder
		b.WriteString("name: proj\nversion: 1.0.0\ndependencies:\n  mcp:\n  - name:")
		if nameVal.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(nameVal.yaml)
		}
		b.WriteByte('\n')
		writeField(&b, "transport", transportVal)
		writeField(&b, "type", typeVal)
		writeField(&b, "command", cmdVal)
		writeField(&b, "url", urlVal)
		writeField(&b, "version", verVal)
		if rng.Intn(2) == 0 {
			writeField(&b, "registry", regVal)
		} else {
			b.WriteString("    registry: false\n")
		}
		b.WriteString("    env:\n      A:")
		if envA.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(envA.yaml)
		}
		b.WriteString("\n      B:")
		if envB.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(envB.yaml)
		}
		b.WriteByte('\n')
		b.WriteString("    headers:\n      X-A:")
		if hdrA.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(hdrA.yaml)
		}
		b.WriteString("\n      X-B:")
		if hdrB.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(hdrB.yaml)
		}
		b.WriteByte('\n')
		b.WriteString("    extra:\n      timeout:")
		if extraVal.yaml != "" {
			b.WriteByte(' ')
			b.WriteString(extraVal.yaml)
		}
		b.WriteByte('\n')
		if enabledNull {
			b.WriteString("    enabled: null\n")
		}

		doc, err := yamlcore.SafeLoad([]byte(b.String()))
		if err != nil {
			t.Fatalf("case %d SafeLoad failed for:\n%s\nerr=%v", i, b.String(), err)
		}
		root := doc.Content[0]
		var entryNode = root.Content[5].Content[1].Content[0]
		dep, err := ParseMCPEntry(entryNode)
		if err != nil {
			t.Fatalf("case %d ParseMCPEntry failed for:\n%s\nerr=%v", i, b.String(), err)
		}

		wantName := nameVal.want
		if nameVal.isNull {
			wantName = ""
		}
		if dep.Name != wantName {
			t.Fatalf("case %d Name=%q, want %q\n%s", i, dep.Name, wantName, b.String())
		}
		wantTransport := transportVal.want
		if wantTransport == "" {
			wantTransport = typeVal.want
		}
		if dep.Transport != wantTransport {
			t.Fatalf("case %d Transport=%q, want %q\n%s", i, dep.Transport, wantTransport, b.String())
		}
		if dep.Command != cmdVal.want {
			t.Fatalf("case %d Command=%q, want %q\n%s", i, dep.Command, cmdVal.want, b.String())
		}
		if dep.URL != urlVal.want {
			t.Fatalf("case %d URL=%q, want %q\n%s", i, dep.URL, urlVal.want, b.String())
		}
		if dep.Version != verVal.want {
			t.Fatalf("case %d Version=%q, want %q\n%s", i, dep.Version, verVal.want, b.String())
		}
		if strings.Contains(b.String(), "    registry: false\n") {
			if dep.Registry != false {
				t.Fatalf("case %d Registry=%#v, want false\n%s", i, dep.Registry, b.String())
			}
		} else if regVal.isNull {
			if dep.Registry != nil {
				t.Fatalf("case %d Registry=%#v, want nil for null registry\n%s", i, dep.Registry, b.String())
			}
		} else if dep.Registry != regVal.want {
			t.Fatalf("case %d Registry=%#v, want %q\n%s", i, dep.Registry, regVal.want, b.String())
		}

		wantEnv := map[string]string{}
		var wantEnvOrder []string
		if !envA.isNull {
			wantEnv["A"] = envA.want
			wantEnvOrder = append(wantEnvOrder, "A")
		}
		if !envB.isNull {
			wantEnv["B"] = envB.want
			wantEnvOrder = append(wantEnvOrder, "B")
		}
		if !reflect.DeepEqual(dep.Env, wantEnv) || !reflect.DeepEqual(dep.EnvOrder, wantEnvOrder) {
			t.Fatalf("case %d Env=%v order=%v, want %v order=%v\n%s", i, dep.Env, dep.EnvOrder, wantEnv, wantEnvOrder, b.String())
		}

		wantHdr := map[string]string{}
		var wantHdrOrder []string
		if !hdrA.isNull {
			wantHdr["X-A"] = hdrA.want
			wantHdrOrder = append(wantHdrOrder, "X-A")
		}
		if !hdrB.isNull {
			wantHdr["X-B"] = hdrB.want
			wantHdrOrder = append(wantHdrOrder, "X-B")
		}
		if !reflect.DeepEqual(dep.Headers, wantHdr) || !reflect.DeepEqual(dep.HeaderOrder, wantHdrOrder) {
			t.Fatalf("case %d Headers=%v order=%v, want %v order=%v\n%s", i, dep.Headers, dep.HeaderOrder, wantHdr, wantHdrOrder, b.String())
		}

		if extraVal.isNull {
			if dep.Field("timeout") != nil {
				t.Fatalf("case %d extra timeout=%v, want omitted for null\n%s", i, dep.Field("timeout"), b.String())
			}
		} else if f := dep.Field("timeout"); f == nil || f.Value != extraVal.want {
			t.Fatalf("case %d extra timeout=%v, want %q\n%s", i, f, extraVal.want, b.String())
		}

		if enabledNull {
			if dep.Enabled == nil || dep.Enabled.ShortTag() != "!!null" {
				t.Fatalf("case %d Enabled=%v, want !!null preserved\n%s", i, dep.Enabled, b.String())
			}
		} else if dep.Enabled != nil {
			t.Fatalf("case %d Enabled=%v, want nil\n%s", i, dep.Enabled, b.String())
		}
	}
}

func TestValidateMCP_NullCommandAndURLRejected(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"stdio command null", "transport: stdio\n      command: null\n", "requires 'command'"},
		{"stdio command tilde", "transport: stdio\n      command: ~\n", "requires 'command'"},
		{"stdio command empty", "transport: stdio\n      command:\n", "requires 'command'"},
		{"http url null", "transport: http\n      url: null\n", "requires 'url'"},
		{"http url tilde", "transport: http\n      url: ~\n", "requires 'url'"},
		{"http url empty", "transport: http\n      url:\n", "requires 'url'"},
		{"name null in error", "name: null\n      transport: http\n      url: null\n", `MCP transport "http" requires 'url'`},
		{"transport null", "transport: null\n      command: echo\n", "requires 'transport'"},
		{"type null", "type: null\n      command: echo\n", "requires 'transport'"},
		{"quoted null command accepted", "transport: stdio\n      command: \"null\"\n", ""},
		{"quoted tilde command accepted", "transport: stdio\n      command: '~'\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix := "    - name: s\n      registry: false\n      "
			if strings.HasPrefix(tc.yaml, "name:") {
				prefix = "    - registry: false\n      "
			}
			src := "name: ex\nversion: 1.0.0\ndependencies:\n  mcp:\n" + prefix + tc.yaml
			doc, err := yamlcore.SafeLoad([]byte(src))
			if err != nil {
				t.Fatalf("SafeLoad: %v", err)
			}
			_, _, err = ParseManifest(doc)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}
