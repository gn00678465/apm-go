package gitops

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/manifest"
)

func TestSanitizeGitOutput_EveryURL(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"query of a rewritten URL", "fatal: unable to access 'https://127.0.0.1:1/repo.git?token=S/': Failed to connect to 127.0.0.1 port 1 after 2031 ms: Couldn't connect to server",
			"fatal: unable to access 'https://127.0.0.1:1/repo.git': Failed to connect to 127.0.0.1 port 1 after 2031 ms: Couldn't connect to server"},
		{"fragment", "fatal: repository 'https://h/r.git#S/' not found", "fatal: repository 'https://h/r.git' not found"},
		{"query with a space", "fatal: unable to access 'https://h/r.git?token=a b/': URL rejected", "fatal: unable to access 'https://h/r.git': URL rejected"},
		{"query with a quote", "fatal: unable to access 'https://h/r.git?token=a': b/': URL rejected", "fatal: unable to access 'https://h/r.git': URL rejected"},
		{"password with a slash", "fatal: unable to access 'https://u:a/b@h/r.git/': no", "fatal: unable to access 'https://h/r.git/': no"},
		{"numeric password with a slash", "fatal: unable to access 'https://u:12/b@h/r.git/': no", "fatal: unable to access 'https://h/r.git/': no"},
		{"password with a question mark", "fatal: unable to access 'https://u:a?b@h/r.git/': no", "fatal: unable to access 'https://[REDACTED]': no"},
		{"password with an at sign", "fatal: unable to access 'https://u:a@b@h/r.git/': no", "fatal: unable to access 'https://h/r.git/': no"},
		{"password with a space", "fatal: unable to access 'https://u:a b@h/r.git/': no", "fatal: unable to access 'https://h/r.git/': no"},
		{"unquoted", "warning: redirecting to https://u:p@h/r.git/?token=S#f\nnext", "warning: redirecting to https://h/r.git/\nnext"},
		{"unquoted before a colon", "git ls-remote https://h/r.git?token=S: exit status 128", "git ls-remote https://h/r.git: exit status 128"},
		{"ssh", "fatal: 'ssh://u:p@h:22/r.git?x=S' broke", "fatal: 'ssh://h:22/r.git' broke"},
		{"git scheme", "fatal: unable to connect to git://u:p@h/r?S", "fatal: unable to connect to git://h/r"},
		{"file scheme", "fatal: 'file:///d/r.git?token=S' gone", "fatal: 'file:///d/r.git' gone"},
		{"remote helper", "fatal: transport 'x' not allowed for x::https://u:p@h/r?S", "fatal: transport 'x' not allowed for x::https://h/r"},
		{"scp user", "SECRET@host.example: Permission denied (publickey).", "host.example: Permission denied (publickey)."},
		{"scp user and password", "fatal: 'u:p@host:o/r.git' gone", "fatal: 'host:o/r.git' gone"},
		{"scp query", "fatal: 'git@host:o/r.git?token=S' gone", "fatal: 'git@host:o/r.git' gone"},
		{"git over ssh", "git@github.com: Permission denied (publickey).", "git@github.com: Permission denied (publickey)."},
		{"path of an ssh URL", "fatal: '/o/r.git?token=S' does not appear to be a git repository", "fatal: '/o/r.git' does not appear to be a git repository"},
		{"username prompt", "fatal: could not read Password for 'https://u@h': terminal prompts disabled", "fatal: could not read Password for 'https://h': terminal prompts disabled"},
		{"at sign in a password and in a query", "fatal: unable to access 'https://u:a@b/c@h/r?t=x@y/': no", "fatal: unable to access 'https://[REDACTED]': no"},
		{"at sign in a query", "fatal: unable to access 'https://h:8443/r?mail=x@y/': no", "fatal: unable to access 'https://h:8443/r': no"},
		{"no secret", "fatal: repository 'https://h:8443/r.git/' not found? see 'x'", "fatal: repository 'https://h:8443/r.git/' not found? see 'x'"},
		{"at sign in a query after the host", "fatal: unable to access 'https://h:1?S@S': no", "fatal: unable to access 'https://h:1': no"},
		{"password with a slash and an at sign", "fatal: unable to access 'https://S@S/S@h/r.git/': no", "fatal: unable to access 'https://h/r.git/': no"},
		{"file path with an at sign", "fatal: 'file:///d/a@b/r.git' gone", "fatal: 'file:///d/a@b/r.git' gone"},
		{"two paths", "'/a?t=S' and \"/b?t=S\" gone", "'/a' and \"/b\" gone"},
		{"scoped path", "fatal: repository 'https://h/@o/r.git/' not found", "fatal: repository 'https://h/@o/r.git/' not found"},
		{"ipv6", "fatal: unable to access 'https://u:p@[::1]:1/r?S': no", "fatal: unable to access 'https://[::1]:1/r': no"},
		{"two quoted URLs", "'https://h/a?S' 'https://h/b?T' x", "'https://h/a' 'https://h/b' x"},
		{"Windows path", `Cloning into 'C:\Users\u@h\x'...`, `Cloning into 'C:\Users\u@h\x'...`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := SanitizeGitOutput(tt.in); got != tt.want {
				t.Errorf("SanitizeGitOutput(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSafeURL(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"https://u:p@h/o/r.git?token=S#f", "https://h/o/r.git"},
		{"https://h/o/r.git?token=a b", "https://h/o/r.git"},
		{"HTTPS://u@h/o/r", "HTTPS://h/o/r"},
		{"u@h:o/r.git?token=S", "h:o/r.git"},
		{"git@h:o/r.git", "git@h:o/r.git"},
		{"owner/repo", "owner/repo"},
		{"./dir?x=1#y", "./dir?x=1#y"},
		{"/srv/a b/repo.git", "/srv/a b/repo.git"},
		{`C:\repos\a@b`, `C:\repos\a@b`},
		{"C:/repos/a@b", "C:/repos/a@b"},
		{"bob:TEST_SECRET'2@127.0.0.1/foo/bar", "127.0.0.1/foo/bar"},
		{`bob:TEST_SECRET"2@127.0.0.1/foo/bar`, "127.0.0.1/foo/bar"},
		{"bob:TEST SECRET@127.0.0.1:foo/bar", "127.0.0.1:foo/bar"},
		{"h:5000/img@sha256:abc", "h:5000/img@sha256:abc"},
		{"img:1.2@sha256:abc", "img:1.2@sha256:abc"},
		{"bob: S@h/o/r", "h/o/r"},
		{"", ""},
	} {
		if got := SafeURL(tt.in); got != tt.want {
			t.Errorf("SafeURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeMessage(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{`dependency "https://u:p@h/o/r#main": bad`, `dependency "https://h/o/r#main": bad`},
		{`dependency "https://h/o/r#main": bad`, `dependency "https://h/o/r#main": bad`},
		{`dependency "https://h/o/r?token=S#main": bad`, `dependency "https://h/o/r": bad`},
		{`dependency "https://#main": bad`, `dependency "https://#main": bad`},
		{`dependency "https://?S#S": bad`, `dependency "https://": bad`},
		{`dependency "https://h/o/r#main?token=S": bad`, `dependency "https://h/o/r#main?token=S": bad`},
		{`dependency "ssh://git@h/o/r.git#main": bad`, `dependency "ssh://git@h/o/r.git#main": bad`},
		{`dependency "ssh://git@h/o/r.git?S": bad`, `dependency "ssh://h/o/r.git": bad`},
		{`dependency "ssh://git:p@h/o/r.git": bad`, `dependency "ssh://h/o/r.git": bad`},
		{"SCP form requires user@host:path", "SCP form requires user@host:path"},
		{"use https:// or a?b", "use https:// or a?b"},
		{`parse "bob:S@h.example:o/r.git": bad`, `parse "h.example:o/r.git": bad`},
		{`parse "bob:S@h.example/o/r": bad`, `parse "h.example/o/r": bad`},
		{"bob:S/x@y@[::1]:o/r.git -- bad", "[::1]:o/r.git -- bad"},
		{"b:S@h:o/r bad", "h:o/r bad"},
		{"plugin@market: not found", "plugin@market: not found"},
		{"plugin:x@market: not found", "plugin:x@market: not found"},
		{`open C:\p\a@b:c: bad`, `open C:\p\a@b:c: bad`},
		{"open D:/p/a@b/c: bad", "open D:/p/a@b/c: bad"},
		{"args: h:5000/img@sha256:abc", "args: h:5000/img@sha256:abc"},
		{"line one\nhttps://u:p@h/x\nline three", "line one\nhttps://h/x\nline three"},
	} {
		if got := SanitizeMessage(tt.in); got != tt.want {
			t.Errorf("SanitizeMessage(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func rememberOnly(t *testing.T, values ...string) {
	t.Helper()
	argumentCredentials = nil
	t.Cleanup(func() { argumentCredentials = nil })
	RememberArguments(values...)
}

var waysToWrite = map[string]func(string) string{
	"as it is":     func(v string) string { return v },
	"%q":           func(v string) string { return fmt.Sprintf("%q", v) },
	"%+q":          func(v string) string { return fmt.Sprintf("%+q", v) },
	"single quote": func(v string) string { return "'" + v + "'" },
	"repr":         manifest.PyRepr,
	"JSON": func(v string) string {
		data, _ := json.Marshal(v)
		return string(data)
	},
	"printable ASCII": func(v string) string {
		return strings.Map(func(r rune) rune {
			if r < ' ' || r > '~' {
				return '?'
			}
			return r
		}, v)
	},
	"path": filepath.FromSlash,
}

func TestSanitize_NoPasswordOfAKnownValueSurvives(t *testing.T) {
	alphabet := []rune("abXY019'\"`  (@:/%\\#?&=,;.-_~!$*+[]{}|^<>\u5bc6\u78bc\u00e9\u200b\U0001f600")
	for r := rune(' '); r < 0x7f; r++ {
		alphabet = append(alphabet, r)
	}
	seed := rand.Int63()
	r := rand.New(rand.NewSource(seed))
	for range 300 {
		middle := make([]rune, 1+r.Intn(10))
		for i := range middle {
			middle[i] = alphabet[r.Intn(len(alphabet))]
		}
		if strings.Contains(string(middle), "://") {
			continue
		}
		value := "bob:" + []string{"", " ", "12 ", "12/@"}[r.Intn(4)] + "Zqhead" + string(middle) + "tailqZ@h.example" + []string{":o/r.git", "/o/r"}[r.Intn(2)]
		rememberOnly(t, []string{value, "--flag=" + value, "-t" + value}[r.Intn(3)])
		texts := map[string]string{"SafeURL": SafeURL(value)}
		for name, write := range waysToWrite {
			for _, format := range []string{"%s", "open %s: no such file", "unknown flag: --%s", "\x1b[31m%s\x1b[0m"} {
				in := fmt.Sprintf(format, write(value))
				texts["SanitizeMessage of "+name+" "+format] = SanitizeMessage(in)
				texts["SanitizeGitOutput of "+name+" "+format] = SanitizeGitOutput(in)
			}
		}
		for name, got := range texts {
			if strings.Contains(got, "Zqhead") || strings.Contains(got, "tailqZ") {
				t.Fatalf("seed %d: %s keeps the password of %q: %q", seed, name, value, got)
			}
		}
		if got := SafeURL(value); !strings.HasPrefix(got, "h.example") {
			t.Fatalf("seed %d: SafeURL(%q) = %q", seed, value, got)
		}
	}
}

func TestRememberedTextStaysAsItIs(t *testing.T) {
	for _, value := range []string{
		"Ann Lee <ann.lee@mail.example>", "ann.lee@mail.example", "Contact: ann@mail.example", "See https://h/docs. Contact ann@mail.example/x",
		"ask @bob: he knows a/b", "plugin@market", "x@demo", "name@host:o/r.git", "git@host:o/r.git", "owner/repo#main", "acme/tool@v1",
		`C:\Users\a b\p@1.2\x`, "D:/p/a@b/c", "localhost:5000/img@sha256:abc", "img:1.2@sha256:abc", "127.0.0.1:4873/@scope/pkg", "npm:@scope/pkg",
		"--name=x@y", "~1.0.0", "it's a \"note\" at 10:30", "K=v:w", "",
		"runs at http://localhost:3000 and mail ann@mail.example/x", "see https://h/x -- yes, it works",
	} {
		rememberOnly(t, value)
		for name, write := range waysToWrite {
			in := "parse " + write(value) + ": bad"
			if got := SanitizeMessage(in); got != in {
				t.Errorf("%s: SanitizeMessage(%q) = %q", name, in, got)
			}
		}
	}
	rememberOnly(t, "bob:p w@h.example/o/r")
	for _, in := range []string{
		"bob is the author", "h.example/o/r: not found", "use 'p' or p w", `open C:\bob\p: no`, "ann@h.example: denied", "bob@h.example:o/r",
	} {
		if got := SanitizeMessage(in); got != in {
			t.Errorf("SanitizeMessage(%q) = %q", in, got)
		}
	}
}

func TestLongArgumentsTakeLinearTime(t *testing.T) {
	for name, value := range map[string]string{
		"separators":    "x:" + strings.Repeat("a/b ", 250_000) + "@h/x",
		"at signs":      "x:" + strings.Repeat("a@b:", 250_000) + "@h/x",
		"scheme":        "https://x:" + strings.Repeat("a b@", 250_000) + "@h/x",
		"no credential": strings.Repeat("a@b:/ ", 170_000),
	} {
		start := time.Now()
		rememberOnly(t, value, "--flag="+value, "-t"+value)
		got := SanitizeMessage("parse " + strconv.Quote(value) + ": bad")
		if name != "no credential" && len(got) > 100 {
			t.Errorf("%s: %d bytes are left: %.200s", name, len(got), got)
		}
		if took := time.Since(start); took > time.Minute {
			t.Errorf("%s took %s", name, took)
		}
	}
}

func randomSecret(r *rand.Rand, alphabet string) string {
	b := make([]byte, 1+r.Intn(12))
	for i := range b {
		b[i] = alphabet[r.Intn(len(alphabet))]
	}
	return "Zq" + string(b) + "qZ"
}

func TestSanitize_NoPasswordWithoutASchemeSurvives(t *testing.T) {
	seed := rand.Int63()
	r := rand.New(rand.NewSource(seed))
	for range 5000 {
		secret := randomSecret(r, "abcXYZ019-._~!$&()*+,;=:@/?#%[]{}|^<>\\")
		if strings.Contains(secret, "://") {
			continue
		}
		for _, format := range []string{"bob:%s@h.example:o/r.git", `parse "bob:%s@h.example/o/r": bad`, "x 'bob:%s@h.example:o/r' x"} {
			in := fmt.Sprintf(format, secret)
			for name, clean := range map[string]func(string) string{"SanitizeMessage": SanitizeMessage, "SanitizeGitOutput": SanitizeGitOutput} {
				if got := clean(in); strings.Contains(got, secret) || !strings.Contains(got, "h.example") {
					t.Fatalf("seed %d: %s(%q) = %q", seed, name, in, got)
				}
			}
		}
	}
}

func TestSanitizeGitOutput_NoSecretSurvives(t *testing.T) {
	const inQuotes = "abcXYZ019-._~!$&()*+,;=:@/?#%'\"` []{}|^<>\\"
	bare := strings.NewReplacer(" ", "", "'", "", `"`, "", "`", "", "<", "", ">", "").Replace(inQuotes)
	quoted := []string{
		"fatal: unable to access '%s/': Failed to connect to h port 1 after 2031 ms: Couldn't connect to server",
		"fatal: repository '%s/' not found",
		"fatal: Authentication failed for '%s/'",
		"fatal: could not read Username for '%s': terminal prompts disabled",
		"remote: gone\nfatal: '%s' does not appear to be a git repository\nfatal: Could not read from remote repository.",
		"error: RPC failed for \"%s\"; HTTP 500",
	}
	unquoted := []string{
		"warning: redirecting to %s\nfatal: x",
		"fatal: unable to update url base from redirection:\n  asked for: %s\n   redirect: https://h/x",
		"git ls-remote %s : exit status 128",
		"%s",
	}
	schemes := []string{"https", "http", "ssh", "git", "ftp", "git+ssh", "file", "HTTPS", "x-helper"}
	seed := rand.Int63()
	r := rand.New(rand.NewSource(seed))
	for i := range 20000 {
		templates, alphabet := quoted, inQuotes
		if i%2 == 1 {
			templates, alphabet = unquoted, bare
		}
		user := randomSecret(r, strings.NewReplacer("/", "", "?", "", "#", "", `\`, "", ":", "").Replace(alphabet))
		password, query, fragment := randomSecret(r, alphabet), randomSecret(r, alphabet), randomSecret(r, alphabet)
		url := schemes[r.Intn(len(schemes))] + "://"
		var secrets []string
		switch r.Intn(4) {
		case 0:
			url += user + ":" + password + "@"
			secrets = append(secrets, user, password)
		case 1:
			url += "u:" + fmt.Sprint(r.Intn(99999)) + password + "@"
			secrets = append(secrets, password)
		case 2:
			url += user + "@"
			secrets = append(secrets, user)
		}
		url += []string{"h", "h.example:8443", "127.0.0.1:1", "[::1]:22"}[r.Intn(4)] + "/o/r.git"
		if r.Intn(3) > 0 {
			url += "?token=" + query
			secrets = append(secrets, query)
		}
		if r.Intn(3) == 0 {
			url += "#" + fragment
			secrets = append(secrets, fragment)
		}
		in := fmt.Sprintf(templates[r.Intn(len(templates))], url)
		got := SanitizeGitOutput(in)
		translated := TranslateGitStderr(in, 128, "clone", url)
		for what, text := range map[string]string{
			"SanitizeGitOutput": got, "GitFailureReason": GitFailureReason(in), "SafeURL": SafeURL(url),
			"TranslateGitStderr": translated.Summary + translated.Hint + translated.Raw,
		} {
			for _, secret := range secrets {
				if strings.Contains(text, secret) || strings.Contains(text, secret[:3]) && strings.Contains(text, "Zq") {
					t.Fatalf("seed %d: %s keeps %q\n in %q\nout %q", seed, what, secret, in, text)
				}
			}
		}
		if again := SanitizeGitOutput(got); again != got {
			t.Fatalf("seed %d: a second pass changes %q to %q", seed, got, again)
		}
	}
}

func TestSanitizeMessage_PasswordWithAnEqualsSign(t *testing.T) {
	for _, argv := range [][]string{
		{"-tbob:a b=x:c d@h/x"},
		{"-gtbob:a b=x:c d@h/x"},
		{"--target=bob:a b=x:c d@h/x"},
		{"bob:a b=x:c d@h/x"},
		{"x:c d@h/x", "bob:a b=x:c d@h/x"},
	} {
		rememberOnly(t, argv...)
		if got := SanitizeMessage("open 'bob:a b=x:c d@h/x': no"); got != "open 'h/x': no" {
			t.Errorf("%q: %q", argv, got)
		}
	}
}

func TestSanitizeMessage_ArgumentCutAtTheEqualsSignOfAPassword(t *testing.T) {
	for _, tc := range []struct{ arg, text, want string }{
		{"--bob:p'w=x@h/x", "unknown flag: --bob:p'w", "unknown flag: "},
		{"--m=bob:p\"w=x@h/x", `unknown format "bob:p\"w" in --m`, `unknown format "" in --m`},
		{"--m=https://u:pw=x@h/x", `unknown format "https://u:pw" in --m`, `unknown format "https://" in --m`},
		{"--bob:/w=x@h/x", "unknown flag: --bob:/w", "unknown flag: "},
		{"--m=bob:/=x@h/x", `unknown format "bob:/" in --m`, `unknown format "" in --m`},
		{"--m=bob:pw =x@h/x", `unknown format "bob:pw" in --m`, `unknown format "" in --m`},
		{"--https://u=v:pw@h/x", "unknown flag: --https://u", "unknown flag: --https://u"},
		{"--bob:=x@h/x", "unknown flag: --bob:", "unknown flag: --bob:"},
		{"--m=bob:pw@h/x=y", "unknown flag: --m", "unknown flag: --m"},
	} {
		rememberOnly(t, tc.arg)
		if got := SanitizeMessage(tc.text); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.arg, got, tc.want)
		}
	}
}

func TestRememberArguments_WhereTheSourceStarts(t *testing.T) {
	for arg, want := range map[string][]string{
		"bob:p'w@h/x":                {"bob:p'w@"},
		"--target=bob:p'w@h/x":       {"--target=bob:p'w@", "bob:p'w@"},
		"-tbob:p'w@h/x":              {"-tbob:p'w@", "bob:p'w@", "ob:p'w@"},
		"-gtbob:p'w@h/x":             {"-gtbob:p'w@", "tbob:p'w@", "bob:p'w@"},
		"https://u:p'w@h/x":          {"u:p'w@"},
		"https://h/x":                nil,
		"https://u@h/x":              nil,
		"See https://u:p'w@h/x":      nil,
		"-":                          nil,
		"-t":                         nil,
		"-gt":                        nil,
		"--":                         nil,
		"":                           nil,
		"Use: npm i @scope/pkg":      {"Use: npm i @"},
		"See https://h/docs. a@h.io": nil,
	} {
		rememberOnly(t, arg)
		got := slices.Clone(argumentCredentials)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(slices.Compact(got), want) {
			t.Errorf("%q: remembered %q, want %q", arg, got, want)
		}
	}
}
