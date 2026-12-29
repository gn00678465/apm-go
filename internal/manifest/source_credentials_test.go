package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestSafeSource(t *testing.T) {
	for source, want := range map[string]string{
		"bob:pw@host/a/b":                                           "host/a/b",
		"bob:pw@host:a/b.git":                                       "host:a/b.git",
		"bob:p w@host/a/b":                                          "host/a/b",
		"bob:p'w`\"@x@host/a/b":                                     "host/a/b",
		"bob:p\nw/z@host/a/b#v1":                                    "host/a/b#v1",
		" bob:pw@host/a/b ":                                         " host/a/b ",
		"bob:pw@[::1]/a":                                            "[::1]/a",
		":pw@host/a":                                                "host/a",
		"bob:pw@host":                                               "bob:pw@host",
		"git@host:a/b":                                              "git@host:a/b",
		"owner/repo#main":                                           "owner/repo#main",
		"@scope/pkg":                                                "@scope/pkg",
		"plugin@market":                                             "plugin@market",
		"https://u:pw@host/a":                                       "https://u:pw@host/a",
		"https://host/a/@scope/pkg":                                 "https://host/a/@scope/pkg",
		"See https://h/d. Mail a@b/c":                               "See https://h/d. Mail a@b/c",
		`C:\x\bob:pw@host\a`:                                        `C:\x\bob:pw@host\a`,
		"localhost:5000/@scope/pkg":                                 "localhost:5000/@scope/pkg",
		"LOCALHOST:5000/@scope/pkg":                                 "LOCALHOST:5000/@scope/pkg",
		"localhost:5000/npm/@scope/pkg":                             "localhost:5000/npm/@scope/pkg",
		"127.0.0.1:5000/@scope/pkg":                                 "127.0.0.1:5000/@scope/pkg",
		"registry.example.com:8080/v1.0/@my-scope/my.pkg":           "registry.example.com:8080/v1.0/@my-scope/my.pkg",
		"bob:123//SECRET/@127.0.0.1:foo/bar.git":                    "127.0.0.1:foo/bar.git",
		"bob:123/@127.0.0.1:foo/bar.git":                            "127.0.0.1:foo/bar.git",
		"bob:123//SECRET/@127.0.0.1/foo/bar":                        "127.0.0.1/foo/bar",
		"bob:123/@127.0.0.1/foo/bar":                                "127.0.0.1/foo/bar",
		"bob:123//SECRET/@127.0.0.1/bar":                            "127.0.0.1/bar",
		"bob:123/@127.0.0.1/bar":                                    "127.0.0.1/bar",
		"bob:123/SECRET/@host/bar":                                  "host/bar",
		"bob:123/SECRET/@scope/pkg":                                 "scope/pkg",
		"bob:123/./SECRET/@127.0.0.1:foo/bar.git":                   "127.0.0.1:foo/bar.git",
		"alice.smith:123//SECRET/@127.0.0.1:foo/bar.git":            "127.0.0.1:foo/bar.git",
		"alice.smith:123/./SECRET/@127.0.0.1/bar":                   "127.0.0.1/bar",
		"alice.smith:123/SECRET/@127.0.0.1/bar":                     "127.0.0.1/bar",
		"alice.smith:123/SECRET/@git.example.com/repo":              "git.example.com/repo",
		"alice.smith:123/SECRET/@git/repo.git":                      "git/repo.git",
		"localhost:123/SECRET/@git/repo.git":                        "git/repo.git",
		"localhost:123//SECRET/@host/bar":                           "host/bar",
		"localhost:123/./SECRET/@host/bar":                          "host/bar",
		"localhost:123/../SECRET/@host/bar":                         "host/bar",
		"localhost:123/SECRET/@host:a/b":                            "host:a/b",
		"localhost:123/SECRET/@host/a/b":                            "host/a/b",
		"localhost:123/SECRET/@[::1]/a/b":                           "[::1]/a/b",
		"localhost:123/SECRET/@host/bar#main":                       "host/bar#main",
		"localhost:123/SECRET/@host/bar?x=1":                        "host/bar?x=1",
		"img:v1@sha256:abc123":                                      "img:v1@sha256:abc123",
		"img:v1@SHA256:ABC123":                                      "img:v1@SHA256:ABC123",
		"img:v1@sha256:abcd@sha512:ef01":                            "img:v1@sha256:abcd@sha512:ef01",
		"ghcr.io/org/img:tag@sha256:abcd":                           "ghcr.io/org/img:tag@sha256:abcd",
		"registry.example.com:5000/org/img@sha256:abcd":             "registry.example.com:5000/org/img@sha256:abcd",
		"localhost:5000/@scope/pkg@sha256:abcd":                     "localhost:5000/@scope/pkg@sha256:abcd",
		"localhost:5000/@scope/pkg@sha256:abcd@sha512:ef01":         "localhost:5000/@scope/pkg@sha256:abcd@sha512:ef01",
		"localhost:5000/@scope/pkg.git@sha256:abcd":                 "scope/pkg.git@sha256:abcd",
		"alice.smith:123//SECRET/@git/repo@sha256:abcd":             "git/repo@sha256:abcd",
		"alice.smith:123//SECRET/@git/repo@SHA256:ABCD":             "git/repo@SHA256:ABCD",
		"alice.smith:123//SECRET/@git/repo@sha256:abcd@sha512:ef01": "git/repo@sha256:abcd@sha512:ef01",
		"alice.smith:123/SECRET/@git/repo.git@sha256:abcd":          "git/repo.git@sha256:abcd",
		"bob:pw@host/repo@sha256:abcd":                              "host/repo@sha256:abcd",
		" bob:pw@host/repo@sha256:abcd ":                            " host/repo@sha256:abcd ",
		"bob:123//SECRET/@SHA256:abcd":                              "SHA256:abcd",
		"bob:123//SECRET/@SHA256:abcd@sha512:ef01":                  "SHA256:abcd@sha512:ef01",
		"bob:123//SECRET\\@SHA256:abcd":                             "SHA256:abcd",
		`usr.q9:/\.\SECRET".@@SHA256:abcd@sha512:deadbeef`:          "SHA256:abcd@sha512:deadbeef",
		"": "",
	} {
		if got := SafeSource(source); got != want {
			t.Errorf("SafeSource(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestSafeSourceForHost(t *testing.T) {
	cases := []struct {
		source, host, want string
	}{
		{"alice.smith:123/SECRET/@git/repo.git", "git", "git/repo.git"},
		{"alice.smith:123/SECRET/@git/repo", "git", "git/repo"},
		{"alice.smith:123/SECRET/@git:repo.git", "git", "git:repo.git"},
		{"alice.smith:123/SECRET/@git/repo", "GIT", "git/repo"},
		{"alice.smith:123/SECRET/@git/repo", "git:2222", "git/repo"},
		{"alice.smith:123/SECRET/@git/repo.git", "", "git/repo.git"},
		{"alice.smith:123/SECRET/@git/repo.git", "github.com", "git/repo.git"},
		{"localhost:123/SECRET/@git/repo", "git", "git/repo"},
		{"git:123/SECRET/@git/repo", "git", "git/repo"},
		{"alice.smith:123/SECRET/@[::1]/repo", "[::1]:2222", "[::1]/repo"},
		{"alice.smith:123/SECRET/@myhost/repo", "myhost", "myhost/repo"},
		{"bob:123//SECRET/@127.0.0.1:foo/bar.git", "git", "127.0.0.1:foo/bar.git"},
		{"localhost:5000/@scope/pkg", "localhost", "localhost:5000/@scope/pkg"},
		{"localhost:5000/@scope/pkg", "localhost:5000", "localhost:5000/@scope/pkg"},
		{"127.0.0.1:5000/@scope/pkg", "127.0.0.1", "127.0.0.1:5000/@scope/pkg"},
		{"registry.example.com:8080/v1.0/@my-scope/my.pkg", "registry.example.com", "registry.example.com:8080/v1.0/@my-scope/my.pkg"},
		{"img:v1@sha256:abc123", "sha256", "sha256:abc123"},
		{"img:v1@sha256:abc123", "", "img:v1@sha256:abc123"},
		{"img:v1@sha256:abc123", "ghcr.io", "img:v1@sha256:abc123"},
		{"img:v1@SHA256:ABC123", "", "img:v1@SHA256:ABC123"},
		{"img:v1@SHA256:ABC123", "ghcr.io", "img:v1@SHA256:ABC123"},
		{"ghcr.io/org/img:tag@sha256:abcd", "sha256", "ghcr.io/org/img:tag@sha256:abcd"},
		{"ghcr.io/org/img:tag@sha256:abcd", "", "ghcr.io/org/img:tag@sha256:abcd"},
		{"ghcr.io/org/img:tag@sha256:abcd", "ghcr.io", "ghcr.io/org/img:tag@sha256:abcd"},
		{"bob:123//SECRET/@SHA256:abcd", "sha256", "SHA256:abcd"},
		{"bob:123//SECRET/@SHA256:abcd", "", "SHA256:abcd"},
		{"bob:123//SECRET/@SHA256:abcd@sha512:ef01", "sha256", "SHA256:abcd@sha512:ef01"},
		{"bob:123//SECRET/@SHA256:abcd@sha512:ef01", "", "SHA256:abcd@sha512:ef01"},
		{"bob:123//SECRET\\@SHA256:abcd", "", "SHA256:abcd"},
		{"bob:SECRET@SHA256:abcd", "sha256", "SHA256:abcd"},
		{"bob:123//x@fake/SECRET@SHA256:abcd", "sha256", "SHA256:abcd"},
		{"bob:123//x@fake/SECRET@SHA256:abcd@sha512:ef01", "sha256", "SHA256:abcd@sha512:ef01"},
		{"alice.smith:1552/SECRET/@SHA256/bar@SHA256:ABCD", "sha256", "SHA256/bar@SHA256:ABCD"},
		{"alice.smith:1552/ZQSEC/@SHA256/bar@SHA256:ABCD", "sha256", "SHA256/bar@SHA256:ABCD"},
		{`usr.q9:/\.\SECRET".@@SHA256:abcd@sha512:deadbeef`, "sha256", "SHA256:abcd@sha512:deadbeef"},
		{`usr.q9:/\.\SECRET".@@SHA256:abcd@sha512:deadbeef`, "", "SHA256:abcd@sha512:deadbeef"},
		{"bob:pw@host/repo@sha256:abcd", "sha256", "sha256:abcd"},
		{"bob:pw@host/repo@sha256:abcd", "host", "host/repo@sha256:abcd"},
		{"bob:pw@host/repo@sha256:abcd", "", "host/repo@sha256:abcd"},
		{"registry.example.com:5000/org/img@sha256:abcd", "registry.example.com", "registry.example.com:5000/org/img@sha256:abcd"},
		{"localhost:5000/@scope/pkg@sha256:abcd", "localhost", "localhost:5000/@scope/pkg@sha256:abcd"},
		{"localhost:5000/@scope/pkg@sha256:abcd", "localhost:5000", "localhost:5000/@scope/pkg@sha256:abcd"},
		{"localhost:5000/@scope/pkg.git@sha256:abcd", "", "scope/pkg.git@sha256:abcd"},
		{"alice.smith:123//SECRET/@git/repo@sha256:abcd", "git", "git/repo@sha256:abcd"},
		{"alice.smith:123//SECRET/@git/repo@sha256:abcd", "", "git/repo@sha256:abcd"},
		{"alice.smith:123//SECRET/@git/repo@SHA256:ABCD", "git", "git/repo@SHA256:ABCD"},
		{"alice.smith:123//SECRET/@git/repo@sha256:abcd@sha512:ef01", "git", "git/repo@sha256:abcd@sha512:ef01"},
		{"alice.smith:123/SECRET/@git/repo@sha256:abcd", "git", "git/repo@sha256:abcd"},
		{"alice.smith:123/SECRET/@git/repo.git@sha256:abcd", "git", "git/repo.git@sha256:abcd"},
		{"alice.smith:123/SECRET/@git/repo.git@sha256:abcd", "", "git/repo.git@sha256:abcd"},
		{"https://u:pw@git/repo@sha256:abcd", "git", "https://u:pw@git/repo@sha256:abcd"},
		{`C:\x\alice.smith:123//SECRET/@git\repo@sha256:abcd`, "git", `C:\x\alice.smith:123//SECRET/@git\repo@sha256:abcd`},
		{"https://u:pw@git/repo", "git", "https://u:pw@git/repo"},
		{`C:\x\alice.smith:123/SECRET/@git\repo`, "git", `C:\x\alice.smith:123/SECRET/@git\repo`},
	}
	for _, tc := range cases {
		if got := SafeSourceForHost(tc.source, tc.host); got != tc.want {
			t.Errorf("SafeSourceForHost(%q, %q) = %q, want %q", tc.source, tc.host, got, tc.want)
		}
	}
}

func TestSplitList(t *testing.T) {
	for list, want := range map[string][]string{
		"claude, codex":            {"claude", "codex"},
		"bob:pw@host/a/b":          {"host/a/b"},
		"bob:p,w@host/a/b":         {"[REDACTED]", "[REDACTED]"},
		"bob:pw@host/a,bob:q@h/c":  {"host/a", "h/c"},
		"claude, ,bob:pw@host/a/b": {"claude", "", "host/a/b"},
		"":                         {""},
	} {
		if got := SplitList(list); !slices.Equal(got, want) {
			t.Errorf("SplitList(%q) = %q, want %q", list, got, want)
		}
	}
}

func TestWithoutCredentials(t *testing.T) {
	source := "bob:p'\"\\/\u5bc6 w@host/a/b"
	asJSON, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, written := range []string{source, strconv.Quote(source), strconv.QuoteToASCII(source), string(asJSON), PyRepr(source), filepath.FromSlash(source), "bob:p'\"\\/? w@host/a/b"} {
		got := WithoutCredentials(fmt.Errorf("read %s: %w", written, fs.ErrNotExist), " "+source)
		if !errors.Is(got, fs.ErrNotExist) || strings.Contains(got.Error(), "bob") || strings.Contains(got.Error(), " w@") || !strings.Contains(got.Error(), "host") {
			t.Errorf("%s: %v", written, got)
		}
	}
	plain := errors.New("bob: a/b")
	if got := WithoutCredentials(plain, "owner/repo"); got != plain {
		t.Errorf("got %v", got)
	}
	if got := WithoutCredentials(nil, source); got != nil {
		t.Errorf("got %v for no error", got)
	}
	if got := RemoveCredentials("a b", ""); got != "a b" {
		t.Errorf("got %q", got)
	}
}

func TestRemoveCredentials_PrintableASCII(t *testing.T) {
	if got := RemoveCredentials("a ???? ~!b:?~ @host", " \x7f\u5bc6\n\u5bc6 ~!b:\x1f~ @"); got != "ahost" {
		t.Errorf("got %q", got)
	}
}

func TestParseDepDict_ErrorsHoldNoCredentials(t *testing.T) {
	for _, entry := range []string{
		"git: \"bob:p' w@host/a/b\"",
		"{alias: x, git: \"bob:p' w@host/a/b\"}",
		"{git: o/r, ref: main, alias: \"bob:p' w@host/a/b\"}",
	} {
		doc, err := yamlcore.SafeLoad([]byte(entry))
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParseDepDict(doc.Content[0], 0)
		if err == nil || strings.Contains(err.Error(), "bob") || strings.Contains(err.Error(), "w@") {
			t.Errorf("%s: %v", entry, err)
		}
	}
}
