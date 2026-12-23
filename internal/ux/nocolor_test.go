package ux

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const colorChildEnv = "APM_GO_UX_COLOR_CHILD"

func init() {
	if os.Getenv(colorChildEnv) == "" {
		return
	}
	if !isTerminalFile(os.Stdout) || !isTerminalFile(os.Stderr) {
		os.Exit(3)
	}
	Init()
	Success(os.Stdout, "success line")
	Error(os.Stdout, "error line")
	Warn(os.Stderr, "warning line")
	Table(os.Stdout, []string{"name"}, [][]string{{"table cell"}})
	NewClack(os.Stderr).Note("note title", []string{"note body"})
	os.Exit(0)
}

var colorSGRRe = regexp.MustCompile(`\x1b\[(?:[0-9;:]*[;:])?(?:3[0-8]|4[0-8]|9[0-7]|10[0-7])(?:[;:][0-9;:]*)?m`)

func TestColorSGR(t *testing.T) {
	for text, want := range map[string]bool{
		"\x1b[32mx": true, "\x1b[1;31mx": true, "\x1b[38;5;2mx": true, "\x1b[97mx": true, "\x1b[48;2;1;2;3mx": true,
		"\x1b[mx": false, "\x1b[0mx": false, "\x1b[1mx": false, "\x1b[?25l": false, "\x1b[2J\x1b[32;5H": false, "x": false,
	} {
		if got := colorSGRRe.MatchString(text); got != want {
			t.Errorf("%q: colour %v, want %v", text, got, want)
		}
	}
}

func TestInvariant_NoColorRemovesColorOnATerminal(t *testing.T) {
	if !ptySupported {
		t.Skip("INV-6 opens a pseudo terminal on Linux and Windows alone")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		return slices.Contains([]string{"NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE", "TTY_FORCE", "TERM", "COLORTERM"}, key)
	})
	base = append(base, "TERM=xterm-256color", colorChildEnv+"=1")
	const colored, plain = "colour codes", "no colour codes"
	for _, tc := range []struct {
		name, want, known string
		env               []string
	}{
		{name: "unset", want: colored},
		{name: "empty", want: colored, env: []string{"NO_COLOR="}},
		{name: "1", want: plain, env: []string{"NO_COLOR=1"}},
		{name: "true", want: plain, env: []string{"NO_COLOR=true"}},
		{name: "yes", want: plain, known: colored, env: []string{"NO_COLOR=yes"}},
		{name: "0", want: plain, known: colored, env: []string{"NO_COLOR=0"}},
	} {
		t.Run("NO_COLOR "+tc.name, func(t *testing.T) {
			t.Parallel()
			out, code := runInPTY(t, append(slices.Clone(base), tc.env...), exe)
			if code != 0 {
				t.Fatalf("the child ended with exit %d\n%q", code, out)
			}
			for _, text := range []string{"success line", "error line", "warning line", "table cell", "note body"} {
				if !strings.Contains(out, text) {
					t.Errorf("the terminal did not show %q:\n%q", text, out)
				}
			}
			got := plain
			if colorSGRRe.MatchString(out) {
				got = colored
			}
			switch {
			case tc.known == "" && got != tc.want:
				t.Errorf("INV-6: %s, want %s\n%q", got, tc.want, out)
			case tc.known != "" && got == tc.want:
				t.Error("P27 looks fixed; remove the known marker")
			}
		})
	}
}
