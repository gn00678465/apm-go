package main

import (
	"strings"
	"testing"
)

func TestMCPInstallForce_PreservesInsideAndTailComments(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "indented list",
			src: strings.Join([]string{
				"name: p",
				"version: 1.0.0",
				"targets: [claude]",
				"dependencies:",
				"    mcp:",
				"        # above a",
				"        - name: a",
				"          # inside a",
				"          registry: false",
				"          transport: stdio",
				"          command: a    # tail a",
				"",
				"        # above b",
				"        - name: b",
				"          # inside b",
				"          registry: false",
				"          transport: stdio",
				"          command: b    # tail b",
				"        # end of list",
				"    apm: []",
				"",
			}, "\n"),
		},
		{
			name: "compact list",
			src: strings.Join([]string{
				"name: p",
				"version: 1.0.0",
				"targets: [claude]",
				"dependencies:",
				"  mcp:",
				"  # above a",
				"  - name: a",
				"    # inside a",
				"    registry: false",
				"    transport: stdio",
				"    command: a    # tail a",
				"  # above b",
				"  - name: b",
				"    # inside b",
				"    registry: false",
				"    transport: stdio",
				"    command: b    # tail b",
				"  # end of list",
				"  apm: []",
				"",
			}, "\n"),
		},
		{
			name: "CRLF",
			src: strings.Join([]string{
				"name: p",
				"version: 1.0.0",
				"targets: [claude]",
				"dependencies:",
				"    mcp:",
				"        # above a",
				"        - name: a",
				"          # inside a",
				"          registry: false",
				"          transport: stdio",
				"          command: a    # tail a",
				"",
				"        # above b",
				"        - name: b",
				"          # inside b",
				"          registry: false",
				"          transport: stdio",
				"          command: b    # tail b",
				"        # end of list",
				"    apm: []",
				"",
			}, "\r\n"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chdirTemp(t)
			writeTestFile(t, "apm.yml", tc.src)
			stdout, stderr, code := runCompileCLI(t, "install", "--mcp", "b", "--force", "--url", "https://example.com/mcp")
			if code != 0 {
				t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			got := readFileT(t, "apm.yml")
			for _, c := range []string{"# above a", "# inside a", "# tail a", "# above b", "# inside b", "# tail b", "# end of list"} {
				if n := strings.Count(got, c); n != 1 {
					t.Errorf("comment %q appeared %d times, want 1:\n%s", c, n, got)
				}
			}
			if !strings.Contains(got, "url: https://example.com/mcp") {
				t.Errorf("replaced URL missing:\n%s", got)
			}
		})
	}
}

func TestMCPInstallForce_PreservesFlowMappingTrailingComment(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "url replacement",
			args: []string{"install", "--mcp", "b", "--force", "--url", "https://example.com/mcp"},
		},
		{
			name: "url with headers block mapping",
			args: []string{"install", "--mcp", "b", "--force", "--url", "https://example.com/mcp", "--header", "X-Test=1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chdirTemp(t)
			src := strings.Join([]string{
				"name: p",
				"version: 1.0.0",
				"targets: [claude]",
				"dependencies:",
				"  mcp:",
				"    - {name: b, registry: false, transport: stdio, command: b} # keep",
				"",
			}, "\n")
			writeTestFile(t, "apm.yml", src)
			stdout, stderr, code := runCompileCLI(t, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			got := readFileT(t, "apm.yml")
			if !strings.Contains(got, "transport: http") {
				t.Errorf("missing transport: http:\n%s", got)
			}
			if n := strings.Count(got, "# keep"); n != 1 {
				t.Errorf("comment # keep appeared %d times, want 1:\n%s", n, got)
			}
		})
	}
}
