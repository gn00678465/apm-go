package security

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestScanTextASCIIAlwaysCleanProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(401, 402))
	for i := 0; i < 300; i++ {
		n := rng.IntN(128)
		buf := make([]byte, n)
		for j := range buf {
			buf[j] = byte(rng.IntN(128))
		}
		s := string(buf)
		if findings := ScanText(s, "ascii.md"); len(findings) != 0 {
			t.Fatalf("case %d: ASCII input produced %d findings", i, len(findings))
		}
		if stripped := StripDangerous(s); stripped != s {
			t.Fatalf("case %d: StripDangerous altered pure ASCII input", i)
		}
	}
}

func TestStripDangerousRemovesCriticalAndWarningIdempotentlyProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(501, 502))
	criticalRunes := []rune{0xE0001, 0xE0041, 0xE007F, 0x202A, 0x202E, 0x2066, 0x2069, 0xE0100, 0xE01EF}
	warningRunes := []rune{0x200B, 0x200C, 0x200D, 0x2060, 0x00AD, 0x200E, 0x200F, 0xFEFF, 0xFFF9}
	infoRunes := []rune{0x00A0, 0x2000, 0x3000, 0xFE0F}
	benignRunes := []rune{'a', 'Z', '0', ' ', '\n', '中', '文'}

	for i := 0; i < 250; i++ {
		var sb strings.Builder
		if rng.IntN(3) == 0 {
			sb.WriteRune(0xFEFF)
		}
		length := 5 + rng.IntN(40)
		for j := 0; j < length; j++ {
			switch rng.IntN(5) {
			case 0:
				sb.WriteRune(criticalRunes[rng.IntN(len(criticalRunes))])
			case 1:
				sb.WriteRune(warningRunes[rng.IntN(len(warningRunes))])
			case 2:
				sb.WriteRune(infoRunes[rng.IntN(len(infoRunes))])
			case 3:
				sb.WriteString("\U0001F469\u200D\U0001F680")
			default:
				sb.WriteRune(benignRunes[rng.IntN(len(benignRunes))])
			}
		}

		input := sb.String()
		cleaned := StripDangerous(input)
		findings := ScanText(cleaned, "cleaned.md")
		hasCrit, counts := Classify(findings)
		if hasCrit || counts[SeverityCritical] != 0 || counts[SeverityWarning] != 0 {
			t.Fatalf("case %d: StripDangerous left critical=%d warning=%d", i, counts[SeverityCritical], counts[SeverityWarning])
		}
		if StripDangerous(cleaned) != cleaned {
			t.Fatalf("case %d: StripDangerous is not idempotent", i)
		}
	}
}

func TestScanPolicyVerdictProperty(t *testing.T) {
	critContent := "hello\u202Eworld"
	warnContent := "hello\u200Bworld"
	cleanContent := "hello world"

	policies := []ScanPolicy{
		BlockPolicy,
		WarnPolicy,
		ReportPolicy,
		{OnCritical: OnCriticalBlock, ForceOverrides: false},
	}

	for _, p := range policies {
		for _, force := range []bool{false, true} {
			wantBlock := p.OnCritical == OnCriticalBlock && !(p.ForceOverrides && force)
			if got := p.EffectiveBlock(force); got != wantBlock {
				t.Fatalf("EffectiveBlock(%+v, force=%v) = %v, want %v", p, force, got, wantBlock)
			}
		}

		vCrit := (SecurityGate{}).ScanText(critContent, "c.md", p)
		if !vCrit.HasCritical || vCrit.CriticalCount != 1 {
			t.Fatalf("expected 1 critical finding, got %+v", vCrit)
		}
		if vCrit.ShouldBlock != (p.OnCritical == OnCriticalBlock) {
			t.Fatalf("ScanText(crit, %+v).ShouldBlock = %v, want %v", p, vCrit.ShouldBlock, p.OnCritical == OnCriticalBlock)
		}

		vWarn := (SecurityGate{}).ScanText(warnContent, "w.md", p)
		if vWarn.HasCritical || vWarn.WarningCount != 1 || vWarn.ShouldBlock {
			t.Fatalf("warning-only content must not block: %+v", vWarn)
		}

		vClean := (SecurityGate{}).ScanText(cleanContent, "ok.md", p)
		if vClean.HasCritical || vClean.CriticalCount != 0 || vClean.WarningCount != 0 || vClean.ShouldBlock {
			t.Fatalf("clean content produced findings: %+v", vClean)
		}
	}
}

func TestScanFilesNeverFollowsSymlinksProperty(t *testing.T) {
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "evil.md")
	if err := os.WriteFile(secretPath, []byte("bad\u202Etext"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "clean.md"), []byte("clean text"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "link.md")
	if err := os.Symlink(secretPath, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable on Windows without privilege: %v", err)
		}
		t.Fatal(err)
	}

	verdict := (SecurityGate{}).ScanFiles(root, BlockPolicy, false)
	if verdict.FilesScanned != 1 || verdict.HasCritical || verdict.ShouldBlock {
		t.Fatalf("ScanFiles followed symlink outside root: %+v", verdict)
	}
}
