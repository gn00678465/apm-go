package manifest

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/yamlcore"
)

// ── MCP validation tests (mf-012) ──

func TestValidateMCP_SelfDefined(t *testing.T) {
	tests := []struct {
		name    string
		mcp     MCPDependency
		wantErr string
	}{
		{
			name:    "missing transport",
			mcp:     MCPDependency{Registry: false},
			wantErr: "requires 'transport'",
		},
		{
			name:    "stdio missing command",
			mcp:     MCPDependency{Registry: false, Transport: "stdio"},
			wantErr: "requires 'command'",
		},
		{
			name:    "stdio command with spaces no args",
			mcp:     MCPDependency{Registry: false, Transport: "stdio", Command: "npx -y @some/server"},
			wantErr: "whitespace",
		},
		{
			name:    "http missing url",
			mcp:     MCPDependency{Registry: false, Transport: "http"},
			wantErr: "requires 'url'",
		},
		{
			name:    "sse missing url",
			mcp:     MCPDependency{Registry: false, Transport: "sse"},
			wantErr: "requires 'url'",
		},
		{
			name:    "streamable-http missing url",
			mcp:     MCPDependency{Registry: false, Transport: "streamable-http"},
			wantErr: "requires 'url'",
		},
		{
			name:    "unknown transport",
			mcp:     MCPDependency{Registry: false, Transport: "grpc"},
			wantErr: "unknown MCP transport",
		},
		{
			name:    "http url with embedded credentials",
			mcp:     MCPDependency{Name: "leaky", Registry: false, Transport: "http", URL: "https://user:pass@example.com/mcp"},
			wantErr: "embedded credentials",
		},
		{
			// A malformed URL that still embeds credentials must not slip
			// through just because it fails to parse -- fail closed, not
			// silently skip the guard (found in a follow-up codex review
			// round after the first credential check only fired on a
			// successful url.Parse).
			name:    "malformed url with embedded credentials",
			mcp:     MCPDependency{Name: "leaky-malformed", Registry: false, Transport: "http", URL: "https://user:pass@%zz"},
			wantErr: "embedded credentials",
		},
		{
			// No "@" present, so the coarse credential pre-check doesn't
			// fire here -- this exercises url.Parse's own error path
			// (invalid percent-encoding), confirming it fails closed too.
			name:    "malformed url without credentials",
			mcp:     MCPDependency{Name: "malformed", Registry: false, Transport: "http", URL: "https://%zz"},
			wantErr: "not a valid URL",
		},
		{
			// url.Parse accepts a bare relative string without error --
			// this must still be rejected as not a usable remote endpoint,
			// not silently persisted only to fail later at deploy time
			// (found by codex review).
			name:    "relative url (missing scheme/host)",
			mcp:     MCPDependency{Name: "relative", Registry: false, Transport: "http", URL: "example.com/mcp"},
			wantErr: "must be absolute",
		},
		{
			// Mirrors Python's _ALLOWED_URL_SCHEMES =
			// frozenset({"http", "https"}) (models/dependency/mcp.py:40,
			// 249): a literal URL with any other scheme must be rejected,
			// not silently persisted into apm.yml only to fail later at
			// deploy time.
			name:    "ftp scheme rejected",
			mcp:     MCPDependency{Name: "x", Registry: false, Transport: "http", URL: "ftp://example.com/mcp"},
			wantErr: "scheme",
		},
		{
			// WebSocket schemes are explicitly unsupported for MCP
			// transports too.
			name:    "ws scheme rejected",
			mcp:     MCPDependency{Name: "x", Registry: false, Transport: "sse", URL: "ws://example.com/mcp"},
			wantErr: "scheme",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateMCP(&tt.mcp)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q should contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}

// TestValidateMCP_RejectsNonHTTPSchemeNamingIt is a regression test (C9,
// live-CLI finding): `install --mcp --url ftp://...` used to be persisted
// verbatim into apm.yml with exit 0. Python restricts self-defined HTTP-like
// transports to _ALLOWED_URL_SCHEMES = frozenset({"http", "https"})
// (models/dependency/mcp.py:40,249); ValidateMCP must reject any other
// literal scheme and name it in the error, without echoing the rest of the
// URL (which could carry a query-embedded token, per the "never echoes
// secretish values" convention above).
func TestValidateMCP_RejectsNonHTTPSchemeNamingIt(t *testing.T) {
	m := &MCPDependency{Name: "api", Registry: false, Transport: "http", URL: "ftp://example.com/mcp?token=super-secret-value"}
	err := ValidateMCP(m)
	if err == nil {
		t.Fatal("expected an error for a non-http(s) literal URL scheme")
	}
	if !strings.Contains(err.Error(), "ftp") {
		t.Errorf("error = %v, want it to name the rejected scheme %q", err, "ftp")
	}
	if strings.Contains(err.Error(), "super-secret-value") {
		t.Errorf("error message leaked the raw value: %v", err)
	}
}

// TestValidateMCP_AcceptsHTTPAndHTTPSSchemes confirms the allowlist still
// accepts exactly the two schemes Python allows.
func TestValidateMCP_AcceptsHTTPAndHTTPSSchemes(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			m := &MCPDependency{Name: "x", Registry: false, Transport: "http", URL: scheme + "://example.com/mcp"}
			if err := ValidateMCP(m); err != nil {
				t.Errorf("ValidateMCP rejected an allowed scheme %q: %v", scheme, err)
			}
		})
	}
}

// TestValidateMCP_SchemeCheckSkippedForPlaceholderURL is a regression test
// (C9 design constraint): a placeholder-containing URL is not a literal
// value yet at declaration time, so it must skip scheme validation
// entirely -- same as it already skips the absolute-URL and malformed-parse
// checks above -- rather than being rejected because the placeholder
// substring happens to look like a non-http(s) scheme.
func TestValidateMCP_SchemeCheckSkippedForPlaceholderURL(t *testing.T) {
	m := &MCPDependency{Name: "x", Registry: false, Transport: "http", URL: "${MCP_URL}"}
	if err := ValidateMCP(m); err != nil {
		t.Errorf("ValidateMCP rejected a placeholder URL on scheme grounds: %v", err)
	}
}

// TestValidateMCP_NeverEchoesRawSecretishValues is a regression test
// (eighth codex review round): none of ValidateMCP's error messages may
// echo m.Command or m.URL verbatim -- a user could pass a shell command
// line or a query-embedded token there by mistake, and several error
// branches used to interpolate the raw value straight into the message.
func TestValidateMCP_NeverEchoesRawSecretishValues(t *testing.T) {
	cases := []struct {
		name string
		mcp  MCPDependency
	}{
		{
			name: "stdio command with whitespace",
			mcp:  MCPDependency{Name: "x", Registry: false, Transport: "stdio", Command: "run --token=super-secret-value"},
		},
		{
			name: "malformed url with query token",
			mcp:  MCPDependency{Name: "x", Registry: false, Transport: "http", URL: "https://example/%zz?token=super-secret-value"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMCP(&tc.mcp)
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "super-secret-value") {
				t.Errorf("error message leaked the raw value: %v", err)
			}
		})
	}
}

// TestValidateMCP_AllowsPlaceholderURLs is a regression test (ninth codex
// review round): the round-8 absolute-URL requirement was too broad -- it
// rejected legitimate mf-013 placeholder URLs that are resolved later, per
// target, not literal URLs at declaration time. translate-mode targets
// (e.g. Copilot) intentionally preserve a bare "${input:...}" value
// verbatim for runtime resolution; bake-mode targets resolve "${VAR}"/
// "${env:VAR}" via ResolvePlaceholders before ever reaching a target
// writer. Neither should be rejected by ValidateMCP's own absolute-URL
// check, which only makes sense once a value is a literal URL.
func TestValidateMCP_AllowsPlaceholderURLs(t *testing.T) {
	cases := []string{
		"${input:mcp-url}",
		"${MCP_URL}",
		"${env:MCP_URL}",
		"https://${input:host}/mcp",
		// mf-013 placeholders are resolved by plain, position-agnostic
		// substring substitution (manifest.ResolvePlaceholders), so they
		// can legitimately appear in the port or an IPv6-bracket host too
		// -- a round-10 fix that substituted every placeholder with a
		// fixed "x" token before re-parsing wrongly rejected exactly these
		// positions ("x" is not a valid port or IPv6 literal), found in a
		// further follow-up round.
		"https://example.com:${MCP_PORT}/mcp",
		"https://[${MCP_HOST}]/mcp",
	}
	for _, u := range cases {
		t.Run(u, func(t *testing.T) {
			m := &MCPDependency{Name: "x", Registry: false, Transport: "http", URL: u}
			if err := ValidateMCP(m); err != nil {
				t.Errorf("ValidateMCP rejected a legitimate placeholder URL %q: %v", u, err)
			}
		})
	}
}

// TestValidateMCP_RejectsMalformedLiteralPortionEvenWithPlaceholder is a
// regression test (tenth codex review round): round 9's fix blanket-skipped
// ALL URL parsing whenever any placeholder was present, so a malformed
// LITERAL portion unrelated to the placeholder -- e.g. a bad percent-escape
// in the path -- could slip through too. The exemption must validate a
// placeholder-substituted skeleton, not skip parsing entirely.
func TestValidateMCP_RejectsMalformedLiteralPortionEvenWithPlaceholder(t *testing.T) {
	m := &MCPDependency{Name: "x", Registry: false, Transport: "http", URL: "https://example.com/%zz/${TOKEN}"}
	if err := ValidateMCP(m); err == nil {
		t.Fatal("expected ValidateMCP to reject a malformed literal portion even alongside a legitimate placeholder")
	}
}

func TestValidateMCP_SelfDefinedAccept(t *testing.T) {
	tests := []struct {
		name string
		mcp  MCPDependency
	}{
		{
			name: "stdio with command",
			mcp:  MCPDependency{Registry: false, Transport: "stdio", Command: "my-server"},
		},
		{
			name: "stdio command with spaces and explicit args",
			mcp:  MCPDependency{Registry: false, Transport: "stdio", Command: "npx -y @some/server", Args: &[]string{}},
		},
		{
			name: "http with url",
			mcp:  MCPDependency{Registry: false, Transport: "http", URL: "https://example.com/mcp"},
		},
		{
			name: "sse with url",
			mcp:  MCPDependency{Registry: false, Transport: "sse", URL: "https://example.com/sse"},
		},
		{
			name: "streamable-http with url",
			mcp:  MCPDependency{Registry: false, Transport: "streamable-http", URL: "https://example.com/api"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateMCP(&tt.mcp); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateMCP_RegistrySkipsValidation(t *testing.T) {
	m := &MCPDependency{Registry: nil}
	if err := ValidateMCP(m); err != nil {
		t.Errorf("registry=nil should skip validation: %v", err)
	}

	m2 := &MCPDependency{Registry: "https://registry.example.com"}
	if err := ValidateMCP(m2); err != nil {
		t.Errorf("registry=URL should skip validation: %v", err)
	}
}

func TestParseMCPEntry_FullObject(t *testing.T) {
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	addScalar := func(k, v string) {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v},
		)
	}
	addScalar("name", "my-server")
	addScalar("transport", "http")
	addScalar("url", "https://example.com/mcp")

	// Add env mapping
	envKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "env"}
	envVal := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	envVal.Content = append(envVal.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "TOKEN"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "${env:MY_TOKEN}"},
	)
	root.Content = append(root.Content, envKey, envVal)

	// Add headers mapping
	hdrKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "headers"}
	hdrVal := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	hdrVal.Content = append(hdrVal.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "Authorization"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "Bearer ${TOKEN}"},
	)
	root.Content = append(root.Content, hdrKey, hdrVal)

	m, err := ParseMCPEntry(root)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "my-server" {
		t.Errorf("Name = %q", m.Name)
	}
	if m.Transport != "http" {
		t.Errorf("Transport = %q", m.Transport)
	}
	if m.Env["TOKEN"] != "${env:MY_TOKEN}" {
		t.Errorf("Env[TOKEN] = %q", m.Env["TOKEN"])
	}
	if m.Headers["Authorization"] != "Bearer ${TOKEN}" {
		t.Errorf("Headers[Authorization] = %q", m.Headers["Authorization"])
	}
}

func TestParseMCPEntry_RegistryURL(t *testing.T) {
	entry := buildMappingNode(map[string]string{
		"name":     "my-server",
		"registry": "https://registry.example.com",
	})
	m, err := ParseMCPEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if m.Registry != "https://registry.example.com" {
		t.Errorf("Registry = %v", m.Registry)
	}
}

func TestParseMCPEntry_Version(t *testing.T) {
	entry := buildMappingNode(map[string]string{
		"name":    "my-server",
		"version": "1.2.3",
	})
	m, err := ParseMCPEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.2.3" {
		t.Errorf("Version = %q, want %q", m.Version, "1.2.3")
	}
}

func TestParseMCPEntry_String(t *testing.T) {
	entry := &yaml.Node{Kind: yaml.ScalarNode, Value: "io.github.github/github-mcp-server"}
	m, err := ParseMCPEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "io.github.github/github-mcp-server" {
		t.Errorf("Name = %q", m.Name)
	}
}

func TestParseMCPEntry_SelfDefined(t *testing.T) {
	entry := buildMappingNode(map[string]string{
		"registry":  "false",
		"transport": "stdio",
		"command":   "my-mcp-server",
	})
	// Add args: [] explicitly
	argsKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "args"}
	argsVal := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	entry.Content = append(entry.Content, argsKey, argsVal)

	m, err := ParseMCPEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	if m.Registry != false {
		t.Errorf("Registry should be false")
	}
	if m.Transport != "stdio" {
		t.Errorf("Transport = %q", m.Transport)
	}
	if m.Args == nil {
		t.Error("Args should not be nil")
	}
	if err := ValidateMCP(m); err != nil {
		t.Errorf("valid self-defined MCP should pass: %v", err)
	}
}

// ── MCP retention on Manifest (AC1) ──

func TestParseManifest_RetainsMCPServersProdAndDev(t *testing.T) {
	data := []byte(`
name: my-project
version: 1.0.0
dependencies:
  mcp:
    - name: prod-server
      registry: false
      transport: stdio
      command: my-mcp-server
devDependencies:
  mcp:
    - name: dev-server
      registry: false
      transport: http
      url: https://example.com/mcp
`)
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := ParseManifest(node)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(m.MCPServers) != 1 || m.MCPServers[0].Name != "prod-server" {
		t.Errorf("MCPServers = %+v, want 1 entry named prod-server", m.MCPServers)
	}
	if len(m.MCPDevServers) != 1 || m.MCPDevServers[0].Name != "dev-server" {
		t.Errorf("MCPDevServers = %+v, want 1 entry named dev-server", m.MCPDevServers)
	}
}

func TestParseManifest_NoMCPBlockLeavesNilServers(t *testing.T) {
	data := []byte("name: my-project\nversion: 1.0.0\n")
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := ParseManifest(node)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m.MCPServers) != 0 {
		t.Errorf("MCPServers = %+v, want empty", m.MCPServers)
	}
	if len(m.MCPDevServers) != 0 {
		t.Errorf("MCPDevServers = %+v, want empty", m.MCPDevServers)
	}
}

// ── Placeholder recognition tests (mf-013) ──

func TestRecognizePlaceholders(t *testing.T) {
	tests := []struct {
		input   string
		wantEnv int
		wantIn  int
		wantAct int
	}{
		{"${TOKEN}", 1, 0, 0},
		{"${env:TOKEN}", 1, 0, 0},
		{"${input:api-key}", 0, 1, 0},
		{"${{ secrets.TOKEN }}", 0, 0, 1},
		{"Bearer ${env:API_KEY}", 1, 0, 0},
		{"no placeholders here", 0, 0, 0},
		{"${A} and ${input:b} and ${{ c }}", 1, 1, 1},
		{"${{ contains('}}', '${env:A}') }}-${env:A}", 1, 0, 1},
		{"${{ format(\n'${input:b}') }}", 0, 0, 1},
		{"${{ 'x''}} ${A}' }} ${{ y }}", 0, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			ps := RecognizePlaceholders(tt.input)
			var envC, inC, actC int
			for _, p := range ps {
				switch p.Type {
				case PlaceholderEnv:
					envC++
				case PlaceholderInput:
					inC++
				case PlaceholderActions:
					actC++
				}
			}
			if envC != tt.wantEnv {
				t.Errorf("env placeholders = %d, want %d", envC, tt.wantEnv)
			}
			if inC != tt.wantIn {
				t.Errorf("input placeholders = %d, want %d", inC, tt.wantIn)
			}
			if actC != tt.wantAct {
				t.Errorf("actions placeholders = %d, want %d", actC, tt.wantAct)
			}
		})
	}
}

// ── Marketplace source validation tests (mf-017) ──

func TestValidateMarketplaceSource(t *testing.T) {
	tests := []struct {
		source  string
		wantErr string
	}{
		// valid
		{"./packages/foo", ""},
		{"https://example.com/owner/repo", ""},
		{"https://example.com/owner/repo.git", ""},
		// v0.28.0 (PR #2439): the https form allows nested repository
		// paths (e.g. GitLab subgroups); the shorthands below do not.
		{"https://gitlab.com/group/subgroup/repo", ""},
		{"https://gitlab.com/group/subgroup/repo.git", ""},
		{"owner/repo", ""},
		{"github.com/owner/repo", ""},
		// BLOCKING 1 (external audit round 5, 2026-07-30): mirroring
		// upstream's SOURCE_RE/_SEGMENT_PAT exactly means a segment
		// merely STARTING with "." (as opposed to being exactly "." or
		// "..") is an ordinary owner/repo character, not a traversal
		// marker -- so this is a genuine "owner/repo" shorthand (owner
		// ".packages", repo "foo"), not a local path (it does not start
		// with "./"). This used to be rejected by apm-go's own
		// hand-written "anything starting with '.' must be './'" rule,
		// which upstream's grammar has no equivalent of; moved here from
		// the invalid table to match upstream's actual accept/reject
		// boundary (yml_schema.py's SOURCE_RE + path_security.py's
		// validate_path_segments, which only rejects an EXACT "." or ".."
		// segment, never a segment that just starts with one).
		{".packages/foo", ""},

		// invalid
		{"", "empty"},
		{"../escape", ".."},
		{"./packages/../../../etc/passwd", ".."},
		// v0.28.0's nesting is https-only: the host-prefixed and bare
		// shorthands stay exactly host/owner/repo and owner/repo
		// (upstream's _HOST_PREFIXED_SOURCE_RE / _OWNER_REPO_PAT are
		// unchanged by PR #2439).
		{"gitlab.com/group/subgroup/repo", "must be one of"},
		{"group/subgroup/repo", "must be one of"},
		// The '..'-segment guard applies inside a nested https path too.
		{"https://gitlab.com/group/../repo", ".."},
		// BLOCKING 1 (external audit round 3, 2026-07-30): a "\\"-style
		// traversal segment must be rejected too, not just "/"-style --
		// the original check only ever split on "/", so this slipped
		// through and later got resolved to a real, escaping path by
		// authoring's resolveCloneURL (refcheck.go).
		{`./..\..\outside`, ".."},
		{`./sub\..\..\outside`, ".."},
		// A bare ".." segment on a non-local (remote shorthand) source was
		// always rejected (the ".." check ran unconditionally before this
		// round's rewrite too) -- kept as explicit coverage now that the
		// check is reached via the grammar-match-then-segment-check path.
		{"owner/..", ".."},
		// BLOCKING 1 (external audit round 5, 2026-07-30): mirroring
		// upstream's validate_path_segments(allow_current_dir=is_local) --
		// a bare "." segment is rejected for a NON-local source (it is
		// only meaningful, and only allowed, on a "./..."-prefixed local
		// path). marketplaceSegmentPattern's character class would
		// otherwise accept "." as an ordinary segment character, so this
		// is a real behavior this round adds, not just re-tested.
		{"example.com/./repo", `contains "." path segment`},
		// BLOCKING 1 (external audit round 4, 2026-07-30): an absolute or UNC
		// filesystem path has no "." prefix and no "://", so it used to fall
		// straight through to the "shorthand form -- accepted" branch
		// unrejected -- reproduced live against authoring.resolveCloneURL,
		// which then returned it unchanged with no boundary check at all
		// (filepath.IsAbs short-circuits before that function's own
		// pathWithinRoot guard ever runs), a path-traversal bypass needing no
		// ".." segment whatsoever. Round 5 replaced the hand-written
		// "isAbsoluteOrUNCSource" prefix check with the grammar match below:
		// none of these shapes contains a "/" at all (Windows paths use "\"),
		// so none can match marketplaceOwnerRepoPattern's mandatory "/"
		// separator, and they are rejected by the same generic "must be one
		// of" message every other grammar mismatch produces.
		{`D:\outside\repo`, "must be one of"},
		{`C:\Windows\Temp\evil`, "must be one of"},
		{`\\server\share\repo`, "must be one of"},
		{"/etc/passwd", "must be one of"},
		{"//server/share/repo", "must be one of"},
		// BLOCKING 1 (external audit round 5, 2026-07-30): a Windows
		// drive-relative path with NO separator after the colon --
		// isAbsoluteOrUNCSource's own doc comment used to explicitly leave
		// this shape unrejected ("not a filesystem path shape ... left to
		// the existing shorthand/URL branches"), which was itself the bug:
		// it silently fell through to the old fail-open "shorthand form --
		// accepted" default. The ":" character is not a
		// marketplaceSegmentPattern character, so this is now rejected
		// structurally like every other non-conforming shape.
		{"C:foo", "must be one of"},
		{"c:foo", "must be one of"},
		{"C:", "must be one of"},
		// MAJOR 1 (external audit, 2026-07-30): a percent-encoded ".."
		// segment must be rejected the same as a literal one -- the segment
		// check above used to compare the raw, un-decoded segment string
		// against "..", so "%2e%2e" (a single percent-decode round) slipped
		// through untouched.
		{"./%2e%2e/%2e%2e/outside", "percent-encoded"},
		// Double percent-encoding needs two decode rounds to reach ".."
		// ("%252e%252e" -> "%2e%2e" -> ".."); a fix that only decodes once
		// would miss this.
		{"./%252e%252e/outside", "percent-encoded"},
		// Upper-case hex digits in the escape (net/url.PathUnescape handles
		// hex case-insensitively) must be rejected too, not just lower-case.
		{"./%2E%2E/outside", "percent-encoded"},
		// "%" is not a marketplaceSegmentPattern character at all, so a
		// percent-encoded segment on a non-local (remote shorthand) source
		// never reaches the percent-decode check below -- it is rejected
		// earlier, by the same grammar mismatch as any other disallowed
		// character. The percent-decode check above is therefore only
		// reachable through the "\./.*" (local source) branch, which is
		// exactly what the "./%2e%2e/..." cases above exercise.
		{"owner/%2e%2e", "must be one of"},
		// A literal "%" that is not part of a traversal escape must NOT be
		// rejected: "50%25off" percent-decodes to "50%off" in one round
		// (only "%25" is a valid escape), and "%of" is not a valid hex
		// escape so a second round leaves it unchanged -- the segment never
		// equals "." or ".." at any point, so this must stay valid.
		{"./pkgs/50%25off", ""},
		// BLOCKING 1 (external audit round 5, 2026-07-30): an SCP-style SSH
		// remote ("git@host:path") never contains "://", so the old
		// https-only URL-parse branch never saw it and it fell through to
		// the fail-open shorthand default too. "@" and ":" are not
		// marketplaceSegmentPattern/marketplaceHostPattern characters, so
		// this now fails the grammar match structurally.
		{"git@github.com:owner/repo.git", "must be one of"},
		{"git@evil.example.com:x/y", "must be one of"},
		// An arbitrary "scheme://" other than "https://" (including another
		// SSH form) was already rejected pre-round-5 (the https-only
		// URL-parse branch caught anything containing "://"); still
		// rejected post-round-5, now via the same grammar-mismatch path
		// instead of a scheme-specific message.
		{"ssh://git@evil/x", "must be one of"},
		{"http://example.com/repo", "must be one of"},
		{"ftp://example.com/repo", "must be one of"},
		// Userinfo/port/query embedded in an https:// URL are now rejected
		// by the SAME grammar mismatch as everything else above: "@", ":",
		// and "?" are not valid marketplaceHostPattern/
		// marketplaceSegmentPattern characters, so these can never match any
		// of the four accepted shapes in the first place (no separate
		// url.Parse-based check is needed anymore).
		{"https://user@example.com/repo", "must be one of"},
		{"https://example.com:8080/repo", "must be one of"},
		{"https://example.com/repo?q=1", "must be one of"},
		// A "."-prefixed source that is not "./..." and does not otherwise
		// match the owner/repo shape (single segment, no "/") is rejected
		// generically -- there is no more "must start with './'"-specific
		// message; see the ".packages/foo" case above (moved to valid) for
		// why a "." prefix alone is not what disqualifies a source.
		{".hidden", "must be one of"},
	}
	for _, tt := range tests {
		t.Run(tt.source, func(t *testing.T) {
			err := ValidateMarketplaceSource(tt.source)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			} else {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error %q should contain %q", err.Error(), tt.wantErr)
				}
			}
		})
	}
}
