package globalskill

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestParseSkillID(t *testing.T) {
	for _, ok := range []string{"anti-slop", "owner--repo--skill", "a.b_c-1", "Skill9"} {
		if _, err := ParseSkillID(ok); err != nil {
			t.Errorf("ParseSkillID(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "trail.", "a/b", `a\b`, "a b", "con", "NUL.txt", "lpt1", "ü"} {
		if _, err := ParseSkillID(bad); err == nil {
			t.Errorf("ParseSkillID(%q) = nil, want an error", bad)
		}
	}
}

func TestParseDigest(t *testing.T) {
	good := "sha256-" + strings.Repeat("ab", 32)
	if _, err := projector.ParseDigest(good); err != nil {
		t.Errorf("projector.ParseDigest(%q) = %v", good, err)
	}
	for _, bad := range []string{"", "sha256-", "sha256:" + strings.Repeat("ab", 32), "sha256-" + strings.Repeat("AB", 32), "sha256-" + strings.Repeat("a", 63), "sha256-" + strings.Repeat("g", 64)} {
		if _, err := projector.ParseDigest(bad); err == nil {
			t.Errorf("projector.ParseDigest(%q) = nil, want an error", bad)
		}
	}
}

func TestProjectionKeyText(t *testing.T) {
	k := ProjectionKey{Target: projector.TargetAntigravity, Skill: "anti-slop"}
	b, err := k.MarshalText()
	if err != nil || string(b) != "antigravity:anti-slop" {
		t.Fatalf("MarshalText = %q, %v", b, err)
	}
	var back ProjectionKey
	if err := back.UnmarshalText(b); err != nil || back != k {
		t.Fatalf("UnmarshalText(%q) = %+v, %v", b, back, err)
	}
	for _, bad := range []string{"claude", "gemini:x", "claude:", "claude:a/b"} {
		if err := back.UnmarshalText([]byte(bad)); err == nil {
			t.Errorf("UnmarshalText(%q) = nil, want an error", bad)
		}
	}
}

func TestEnumsRejectUnknownValues(t *testing.T) {
	var m projector.Mode
	if err := m.UnmarshalText([]byte("hardlink")); err == nil {
		t.Error("Mode accepted hardlink")
	}
	var k Kind
	if err := k.UnmarshalText([]byte("agent")); err == nil {
		t.Error("Kind accepted agent")
	}
	var st SourceType
	if err := st.UnmarshalText([]byte("local")); err == nil {
		t.Error("SourceType accepted local")
	}
}

func TestPaths(t *testing.T) {
	if _, err := NewPaths(filepath.Join("rel", "global")); err == nil {
		t.Error("NewPaths accepted a relative root")
	}
	home := t.TempDir()
	p, err := NewPaths(DefaultRoot(home))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".apm", "global"); p.Root() != want {
		t.Errorf("Root() = %s, want %s", p.Root(), want)
	}
	rev := projector.Digest("sha256-" + strings.Repeat("0", 64))
	if got, want := p.ObjectDir("anti-slop", rev), filepath.Join(home, ".apm", "global", "objects", "anti-slop", string(rev)); got != want {
		t.Errorf("ObjectDir = %s, want %s", got, want)
	}
	if got := ObjectPath("anti-slop", rev); got != "objects/anti-slop/"+string(rev) {
		t.Errorf("ObjectPath = %s", got)
	}
	for name, got := range map[string]string{"config.yaml": p.ConfigFile(), "state.json": p.StateFile(), "state.lock": p.LockFile(), "staging": p.StagingDir()} {
		if got != filepath.Join(p.Root(), name) {
			t.Errorf("%s path = %s", name, got)
		}
	}
}
