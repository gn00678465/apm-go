package marketplace

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
)

func gitCatalog(url string) *MarketplaceSource {
	return &MarketplaceSource{Name: "acme", URL: url, Path: "marketplace.json"}
}

func pinsFile(t *testing.T, content string) string {
	t.Helper()
	config := t.TempDir()
	t.Setenv("APM_CONFIG_DIR", config)
	path := filepath.Join(config, "cache", "marketplace", pinsFileName)
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func recordedPins(t *testing.T) map[string]string {
	t.Helper()
	pins, err := loadRefPins()
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestRefPinNamesTheCatalogItsPluginAndTheVersion(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	const query = "https://cdn.example.com:8443/Team/marketplace.json?token=SECRET"
	for _, c := range []struct {
		src     *MarketplaceSource
		version string
		want    string
	}{
		{gitCatalog("https://github.com/Acme/MK"), "", "github.com/acme/mk:marketplace.json#demo"},
		{gitCatalog("https://github.com/acme/mk.git"), "V1.0.0", "github.com/acme/mk:marketplace.json#demo/v1.0.0"},
		{gitCatalog("git@git.example.com:Team/mk.git"), "", "git.example.com/Team/mk:marketplace.json#demo"},
		{gitCatalog("https://git.example.com:443/Team/mk"), "", "git.example.com/Team/mk:marketplace.json#demo"},
		{gitCatalog("https://git.example.com:8443/Team/mk"), "", "git.example.com:8443/Team/mk:marketplace.json#demo"},
		{&MarketplaceSource{URL: "https://git.example.com/Team/mk", Path: "other.json"}, "", "git.example.com/Team/mk:other.json#demo"},
		{gitCatalog(dir), "", "local:" + resolved + ":marketplace.json#demo"},
		{&MarketplaceSource{URL: "https://cdn.example.com/Team/marketplace.json"}, "", "url:cdn.example.com/Team/marketplace.json#demo"},
		{&MarketplaceSource{URL: query}, "", "url:cdn.example.com:8443/Team/marketplace.json?sha256:551def548163fd2d61536b3aec38a4c607905056e1dff57b1dc21b01e72957e9#demo"},
	} {
		if got := newRefPin(c.src, "Demo", c.version, "v1").key; got != c.want {
			t.Errorf("%s = %s, want %s", c.src.URL, got, c.want)
		}
	}
}

func TestPinsFileHoldsNoQueryOfTheCatalogsURL(t *testing.T) {
	const secret = "ZQsecretQZ"
	for kind, url := range map[SourceKind]string{
		KindGitHub: "https://github.com/acme/mk",
		KindGitLab: "https://gitlab.com/acme/mk",
		KindGit:    "https://git.example.com:8443/acme/mk.git",
		KindURL:    "https://cdn.example.com/acme/marketplace.json",
	} {
		t.Run(string(kind), func(t *testing.T) {
			path := pinsFile(t, "")
			var pins []*RefPin
			for _, query := range []string{"", "?token=" + secret, "?token=" + secret + "2", "?token=" + secret + "%zz#x"} {
				src, err := ParseMarketplaceSource(url+query, "")
				if err != nil || src.Kind() != kind {
					t.Fatalf("%s is %v, %v; want a source of kind %s", url+query, src, err, kind)
				}
				pins = append(pins, newRefPin(src, "demo", "", "v"+string(rune('0'+len(pins)))))
			}
			RecordRefPins(pins)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), secret) || strings.Contains(string(data), "token") {
				t.Errorf("the file holds the query:\n%s", data)
			}
			if got := recordedPins(t); len(got) != len(pins) {
				t.Errorf("recorded %v, want one record for each of the %d URLs", got, len(pins))
			}
		})
	}
	remote := gitCatalog("git@git.example.com:acme/mk?token=" + secret)
	if key := newRefPin(remote, "demo", "", "v1").key; strings.Contains(key, secret) || key == newRefPin(gitCatalog(remote.URL+"2"), "demo", "", "v1").key {
		t.Errorf("the key of an SSH remote is %s", key)
	}
}

func TestRefPinWarnsOfAnotherRefForTheSameVersionAlone(t *testing.T) {
	pinsFile(t, "")
	src := gitCatalog("https://github.com/acme/mk")
	recorded := newRefPin(src, "demo", "1.0.0", "v1.0.0")
	if got := recorded.changeWarning("demo", "acme"); got != "" {
		t.Errorf("nothing is recorded, but it warns %q", got)
	}
	RecordRefPins([]*RefPin{recorded})

	want := `Plugin demo@acme ref changed: was "v1.0.0", now "evil". This may indicate a ref swap attack.`
	if got := newRefPin(src, "demo", "1.0.0", "evil").changeWarning("demo", "acme"); got != want {
		t.Errorf("warning %q, want %q", got, want)
	}
	for _, same := range []*RefPin{recorded, newRefPin(src, "demo", "2.0.0", "v2.0.0"), newRefPin(src, "other", "1.0.0", "evil"), newRefPin(gitCatalog("https://github.com/acme/mk2"), "demo", "1.0.0", "evil")} {
		if got := same.changeWarning("demo", "acme"); got != "" {
			t.Errorf("%v warns %q", same, got)
		}
	}
	if got := recordedPins(t); !maps.Equal(got, map[string]string{recorded.key: "v1.0.0"}) {
		t.Errorf("a check changed the record: %v", got)
	}
}

func TestRecordRefPins_InterruptedWhileItEncodes(t *testing.T) {
	const old = `{"k": "v0"}`
	for name, tc := range map[string]struct {
		content string
		writing bool
	}{
		"a record":                       {old, false},
		"no record":                      {"", false},
		"a record of a run that writes":  {old, true},
		"no record of a run that writes": {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			path := pinsFile(t, tc.content)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(gitops.UseContext(ctx))
			if tc.writing {
				if err := gitops.BeginWrite(); err != nil {
					t.Fatal(err)
				}
			}
			encode := encodeRefPins
			t.Cleanup(func() { encodeRefPins = encode })
			encodeRefPins = func(pins map[string]string) ([]byte, error) {
				cancel()
				return encode(pins)
			}
			err := RecordRefPins([]*RefPin{{"k", "v1"}})
			if tc.writing {
				if got := recordedPins(t)["k"]; err != nil || got != "v1" {
					t.Errorf("RecordRefPins = %v and the ref is %q, want nil and v1", err, got)
				}
				return
			}
			if !errors.Is(err, gitops.ErrInterrupted) {
				t.Errorf("RecordRefPins = %v, want ErrInterrupted", err)
			}
			if tc.content == "" {
				if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("an interrupted record made %s (%v)", filepath.Dir(path), err)
				}
				return
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != old {
				t.Errorf("an interrupted record left %q (%v), want %q", data, err, old)
			}
		})
	}
}

func TestLoadRegistry_InterruptedMakesNoFile(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config")
	t.Setenv("APM_CONFIG_DIR", config)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(gitops.UseContext(ctx))
	cancel()
	if _, err := LoadRegistry(); !errors.Is(err, gitops.ErrInterrupted) {
		t.Errorf("LoadRegistry = %v, want ErrInterrupted", err)
	}
	if _, err := os.Stat(config); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an interrupted LoadRegistry made %s (%v)", config, err)
	}
}

func TestRecordRefPinsKeepsTheOtherRecords(t *testing.T) {
	path := pinsFile(t, `{"acme/demo": "old", "github.com/acme/mk:marketplace.json#other": "v3"}`)
	pin := newRefPin(gitCatalog("https://github.com/acme/mk"), "demo", "", "v1")
	RecordRefPins([]*RefPin{pin})
	want := map[string]string{"acme/demo": "old", "github.com/acme/mk:marketplace.json#other": "v3", pin.key: "v1"}
	if got := recordedPins(t); !maps.Equal(got, want) {
		t.Errorf("recorded %v, want %v", got, want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v, %v; want the record alone", entries, err)
	}
}

func TestPinsFileThatIsNoRecordNeitherWarnsNorStopsTheNextOne(t *testing.T) {
	pin := newRefPin(gitCatalog("https://github.com/acme/mk"), "demo", "", "v1")
	for _, content := range []string{"", "{not valid json", `["not", "an", "object"]`, "null"} {
		pinsFile(t, content)
		if got := pin.changeWarning("demo", "acme"); got != "" {
			t.Errorf("%q warns %q", content, got)
		}
		RecordRefPins([]*RefPin{pin})
		if got := recordedPins(t); !maps.Equal(got, map[string]string{pin.key: "v1"}) {
			t.Errorf("%q then holds %v", content, got)
		}
	}
}

func TestPinsFileThatCannotBeReadIsLeftAlone(t *testing.T) {
	path := pinsFile(t, "")
	if err := os.MkdirAll(filepath.Join(path, "kept"), 0o755); err != nil {
		t.Fatal(err)
	}
	pin := newRefPin(gitCatalog("https://github.com/acme/mk"), "demo", "", "v1")
	if got := pin.changeWarning("demo", "acme"); got != "" {
		t.Errorf("warns %q", got)
	}
	RecordRefPins([]*RefPin{pin})
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Errorf("the directory holds %v, %v; want what was there alone", entries, err)
	}
}

func TestRecordingNothingWritesNoFile(t *testing.T) {
	path := pinsFile(t, "")
	RecordRefPins(nil)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("the directory is there: %v", err)
	}
}

func TestCatalogIdentity_FileThatIsPutBackAfterTheSourceWasRead(t *testing.T) {
	catalog := filepath.Join(t.TempDir(), "pkg", "catalog.json")
	parse := func() *MarketplaceSource {
		src, err := ParseMarketplaceSource(catalog, "")
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	early := parse()
	if err := os.Mkdir(filepath.Dir(catalog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog, []byte(`{"name":"mk","plugins":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchLocal(context.Background(), early); err != nil {
		t.Fatal(err)
	}
	if got, want := catalogIdentity(early), catalogIdentity(parse()); got != want {
		t.Errorf("identity %q, want %q", got, want)
	}
}

func TestCatalogIdentity_DirectoryThatIsNotThereBelowALink(t *testing.T) {
	root := t.TempDir()
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
	src := &MarketplaceSource{URL: filepath.Join(link, "pkg", "mk"), Path: defaultManifestPath}
	absent := catalogIdentity(src)
	if err := os.MkdirAll(filepath.Join(real, "pkg", "mk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := catalogIdentity(src); got != absent {
		t.Errorf("identity %q while the directory is not there, want %q", absent, got)
	}
}
