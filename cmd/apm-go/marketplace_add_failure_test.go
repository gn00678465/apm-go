package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/marketplace"
)

const addAgain = ". Check the source, then run 'apm-go marketplace add' again."

func gitThatFails(t *testing.T, stderr string) {
	t.Helper()
	dir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	program := `package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	dir := os.Args[len(os.Args)-1]
	fmt.Fprint(os.Stderr, strings.ReplaceAll(os.Getenv("FAKE_GIT_STDERR"), "{dir}", dir))
	os.Exit(128)
}
`
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, name), src).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GIT_STDERR", stderr)
}

func assertAddFails(t *testing.T, want string, args ...string) {
	t.Helper()
	out, err := runMarketplaceCmd(t, append([]string{"add"}, args...)...)
	if err == nil || exitCodeOf(err) != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if err.Error() != want {
		t.Errorf("error\n got %s\nwant %s", err, want)
	}
	if strings.Contains(out+err.Error(), "apm-marketplace-git-") || strings.Contains(err.Error(), "\n") {
		t.Errorf("the failure shows the temporary directory or more than one line:\n%s%s", out, err)
	}
	if registered, loadErr := marketplace.LoadRegistry(); loadErr != nil || len(registered) != 0 {
		t.Errorf("registry = %v, %v; want nothing registered", registered, loadErr)
	}
}

func TestMarketplaceAdd_GitFailureIsOneLine(t *testing.T) {
	const remote = "https://example.invalid/team/mk.git"
	tests := []struct {
		name, source, stderr, want string
	}{
		{"unknown host", remote,
			"Cloning into '{dir}'...\nfatal: unable to access '" + remote + "/': Could not resolve host: example.invalid\n",
			"cannot reach " + remote + ": unable to access '" + remote + "/': Could not resolve host: example.invalid"},
		{"credentials git prints", remote,
			"Cloning into '{dir}'...\nfatal: unable to access 'https://bob:s3cret@example.invalid/team/mk.git/': Could not resolve host: example.invalid\n",
			"cannot reach " + remote + ": unable to access '" + remote + "/': Could not resolve host: example.invalid"},
		{"a query in the source", remote + "?token=s3cret",
			"Cloning into '{dir}'...\nfatal: unable to access '" + remote + "?token=s3cret/': Could not resolve host: example.invalid\n",
			"cannot reach " + remote + ": unable to access '" + remote + "/': Could not resolve host: example.invalid"},
		{"a ref the remote does not have", remote + "#nope",
			"Cloning into '{dir}'...\nwarning: Could not find remote branch nope to clone.\nfatal: Remote branch nope not found in upstream origin\n",
			"cannot reach " + remote + ": Remote branch nope not found in upstream origin"},
		{"the ssh transport's own line", "git@example.invalid:team/mk.git",
			"Cloning into '{dir}'...\nssh: Could not resolve hostname example.invalid: Name or service not known\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.\n",
			"cannot reach git@example.invalid:team/mk.git: ssh: Could not resolve hostname example.invalid: Name or service not known"},
		{"the temporary directory in git's reason", remote,
			"fatal: could not create work tree dir '{dir}': No space left on device\n",
			"cannot reach " + remote + ": could not create work tree dir 'a temporary directory': No space left on device"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolatedMarketplaceRegistry(t)
			gitThatFails(t, tt.stderr)

			assertAddFails(t, "Failed to register marketplace 'zz': "+tt.want+addAgain, tt.source, "--name", "zz")
		})
	}
}

func TestMarketplaceAdd_LocalDirectoryWithoutManifest(t *testing.T) {
	isolatedMarketplaceRegistry(t)
	dir := t.TempDir()

	assertAddFails(t, "Failed to register marketplace 'zz': no marketplace.json found in '"+dir+
		"' (checked marketplace.json, .github/plugin/marketplace.json, .claude-plugin/marketplace.json)"+addAgain,
		dir, "--name", "zz")
}

func TestMarketplaceAdd_HTTPFailure(t *testing.T) {
	isolatedMarketplaceRegistry(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	t.Cleanup(server.Close)
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = server.Client().Transport
	source := server.URL + "/shop/marketplace.json"

	assertAddFails(t, "Failed to register marketplace 'zz': cannot reach "+source+": marketplace manifest URL returned HTTP 502"+addAgain,
		source+"?token=s3cret", "--name", "zz")

	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("s3cret refused") })
	for source, reach := range map[string]string{
		"https://example.invalid/shop/marketplace.json?token=s3cret": "https://example.invalid/shop/marketplace.json",
		"o/r":                    "https://github.com/o/r",
		"https://gitlab.com/o/r": "https://gitlab.com/o/r",
	} {
		assertAddFails(t, "Failed to register marketplace 'zz': cannot reach "+reach+": network error"+addAgain, source, "--name", "zz")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMarketplaceAdd_RewriteCheckFailure(t *testing.T) {
	isolatedMarketplaceRegistry(t)
	record := recordGit(t)
	t.Cleanup(gitops.SetConfigProbeForTest(gitops.FailingGitConfigProbe))

	assertAddFails(t, "Failed to register marketplace 'zz': "+rewriteProbeFailure+
		". Correct the matching Git configuration, then run 'apm-go marketplace add' again.",
		"https://git.example.com/team/plugins.git", "--name", "zz")
	assertGitNotRun(t, record)
}
