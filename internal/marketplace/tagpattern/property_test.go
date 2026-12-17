package tagpattern

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func TestRenderExtractRoundTripProperty(t *testing.T) {
	patterns := []string{"v{version}", "{version}", "{name}-v{version}", "release/{version}", "{name}@{version}"}
	names := []string{"pkg", "my-tool", "a1"}
	rng := rand.New(rand.NewPCG(1, 10))
	for i := 0; i < 500; i++ {
		p := patterns[rng.IntN(len(patterns))]
		name := names[rng.IntN(len(names))]
		version := strconv.Itoa(rng.IntN(65536)) + "." + strconv.Itoa(rng.IntN(65536)) + "." + strconv.Itoa(rng.IntN(65536))
		if _, err := Validate(p, "packages[0].tag_pattern"); err != nil {
			t.Fatalf("case %d: Validate(%q) failed: %v", i, p, err)
		}
		tag := RenderTag(p, name, version)
		got, ok := ExtractVersion(Compile(p, name), tag)
		if !ok || got != version {
			t.Fatalf("case %d: round trip for (%q, %q, %q) got (%q, %v)", i, p, name, version, got, ok)
		}
	}
}

func TestValidateRejectsMalformedProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 20))
	for i := 0; i < 200; i++ {
		count := rng.IntN(4)
		extra := rng.IntN(2) == 1
		p := "v" + strings.Repeat("{version}", count)
		if extra {
			p = "{other}" + p
		}
		_, err := Validate(p, "ctx")
		wantOK := count == 1 && !extra
		if (err == nil) != wantOK {
			t.Fatalf("case %d: Validate(%q) err=%v, wantOK=%v", i, p, err, wantOK)
		}
	}
}
