package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/semver"
)

const unreachableFixture = "    - name: tool\n      source: example.invalid/owner/tool\n      ref: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n" +
	"    - name: other\n      source: example.invalid/owner/other\n      ref: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"

func runMarketplaceRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := runMarketplaceCmd(t, args...)
	if err != nil {
		out = strings.TrimSuffix(out, "Error: "+err.Error()+"\n")
	}
	return out, err
}

func TestMarketplaceAuthoring_UnreachableRemote_WholeReasonOnOneLine(t *testing.T) {
	const stderr = "warning: redirecting\nfatal: unable to access 'https://bob:s3cret@example.invalid/owner/repo.git/': Could not resolve host: example.invalid (a reason that does not fit in sixty characters)\n"
	reason := func(name string) string {
		return "git ls-remote https://example.invalid/owner/" + name + ".git: unable to access 'https://example.invalid/owner/repo.git/': Could not resolve host: example.invalid (a reason that does not fit in sixty characters)\n"
	}
	tests := []struct {
		args []string
		exit int
		want string
	}{
		{[]string{"check"}, 1, " x tool: " + reason("tool") + " x other: " + reason("other") + " x 2 entries have issues\n"},
		{[]string{"outdated"}, 1, " x tool: " + reason("tool") + " x other: " + reason("other") + " x 2 package(s) could not be checked\n"},
		{[]string{"package", "update"}, 2, " x cannot update: package 'tool': " + reason("tool") + " x cannot update: package 'other': " + reason("other")},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			chdirTemp(t)
			writeCheckFixture(t, unreachableFixture)
			gitThatFails(t, stderr)

			out, err := runMarketplaceRoot(t, tt.args...)

			if exitCodeOf(err) != tt.exit || !isSilentExit(err) {
				t.Errorf("err = %v (exit %d), want a silent exit %d", err, exitCodeOf(err), tt.exit)
			}
			table, lines := "", out
			if i := strings.LastIndex(out, "╯\n"); i >= 0 {
				table, lines = out[:i], out[i+len("╯\n"):]
				if strings.Count(table, " cannot reach the remote ") != 2 || strings.Contains(table, "git ls-remote") {
					t.Errorf("the table does not hold the short text alone:\n%s", table)
				}
			}
			if lines != tt.want {
				t.Errorf("lines\n got %s\nwant %s", lines, tt.want)
			}
		})
	}
}

func TestMarketplaceOutdated_OnePackageNotChecked_FailsAndReportsTheOthers(t *testing.T) {
	const head = "    - name: gone\n      source: owner/gone\n      version: ^1.0.0\n    - name: tip\n      source: owner/tip\n      ref: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"
	gone := map[string]error{"owner/gone": errors.New("refused")}
	tests := []struct {
		name string
		tip  string
		want string
	}{
		{"nothing to update", strings.Repeat("a", 40), " x gone: refused\n x 1 package(s) could not be checked\n"},
		{"one to update", strings.Repeat("b", 40), " x gone: refused\n i 1 package(s) can be updated\n x 1 package(s) could not be checked\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chdirTemp(t)
			writeOutdatedFixture(t, head)
			withCannedRefLister(t, cannedRefLister{errs: gone, refs: map[string][]semver.TagInfo{"owner/tip": {updHead(tt.tip)}}})

			out, err := runMarketplaceRoot(t, "outdated")

			if exitCodeOf(err) != 1 || !isSilentExit(err) {
				t.Errorf("err = %v, want a silent exit 1", err)
			}
			if !strings.Contains(out, "│ tip ") || !strings.HasSuffix(out, "╯\n"+tt.want) {
				t.Errorf("output =\n%s\nwant the row of tip and the lines\n%s", out, tt.want)
			}
		})
	}
}

func TestMarketplaceOutdated_Offline_FailsForARemotePackage(t *testing.T) {
	chdirTemp(t)
	writeOutdatedFixture(t, "    - name: tool\n      source: owner/repo\n      version: ^1.0.0\n")

	out, err := runMarketplaceRoot(t, "outdated", "--offline")

	if exitCodeOf(err) != 1 || !strings.Contains(out, "│ No cached refs (offline) │") ||
		!strings.HasSuffix(out, "╯\n x tool: Offline mode: no cached refs for 'owner/repo' (package 'tool'). Run the command without --offline.\n x 1 package(s) could not be checked\n") {
		t.Errorf("exit %d, output =\n%s", exitCodeOf(err), out)
	}
}
