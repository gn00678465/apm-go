package build

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func randomClaudeDocument(rng *rand.Rand) ClaudeDocument {
	pick := func(values ...string) string { return values[rng.IntN(len(values))] }
	doc := ClaudeDocument{Name: "demo", Description: pick("", "a <b> & c", "說明"), Owner: ClaudeOwner{Name: "me", URL: pick("", "https://example.com?a=1&b=2")}}
	if rng.IntN(2) == 0 {
		doc.Metadata = map[string]any{"pluginRoot": "./plugins", "zeta": 1.5, "alpha": []any{"x", true}}
	}
	doc.Plugins = []ClaudePlugin{}
	for i := range 5 {
		if rng.IntN(2) == 0 {
			continue
		}
		p := ClaudePlugin{Name: fmt.Sprintf("p%d", i), Version: pick("", "1.0.0"), Homepage: pick("", "https://example.com/h"), License: pick("", "MIT")}
		if rng.IntN(2) == 0 {
			p.Author, p.Tags = map[string]string{"name": "n", "email": "e"}, []string{"t"}
		}
		if p.Source = any("./" + p.Name); rng.IntN(2) == 0 {
			p.Source = &RemoteSource{Source: pick("github", "url"), Repo: pick("", "o/r"), URL: pick("", "https://h/o/r"), SHA: pick("", "abc"), TagPattern: pick("", "v{version}")}
		}
		doc.Plugins = append(doc.Plugins, p)
	}
	return doc
}

func randomCodexDocument(rng *rand.Rand) CodexDocument {
	doc := CodexDocument{Name: "demo", Interface: CodexInterface{DisplayName: "Demo"}, Plugins: []CodexPlugin{}}
	for i := range 5 {
		if rng.IntN(2) == 0 {
			continue
		}
		p := CodexPlugin{Name: fmt.Sprintf("p%d", i), Policy: CodexPolicy{Installation: "AVAILABLE", Authentication: "ON_INSTALL"}, Category: "c"}
		if p.Source = any(&CodexLocalSource{Source: "local", Path: "./x"}); rng.IntN(2) == 0 {
			p.Source = &RemoteSource{Source: "git-subdir", URL: "o/r", Path: "sub", Ref: "main"}
		}
		doc.Plugins = append(doc.Plugins, p)
	}
	return doc
}

func pluginNames(t *testing.T, raw []byte) []string {
	t.Helper()
	var doc struct{ Plugins []struct{ Name string } }
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range doc.Plugins {
		names = append(names, p.Name)
	}
	return names
}

func TestExistingOutputOfPackIsReplacedAndUserKeysAreKeptProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(101, 26))
	for i := range 2000 {
		var before, after any = randomClaudeDocument(rng), randomClaudeDocument(rng)
		if i%2 == 1 {
			before, after = randomCodexDocument(rng), randomCodexDocument(rng)
		}
		raw, err := marshalOutput(before)
		if err != nil {
			t.Fatal(err)
		}
		next, err := marshalOutput(after)
		if err != nil {
			t.Fatal(err)
		}
		var gone []string
		kept := pluginNames(t, next)
		for _, name := range pluginNames(t, raw) {
			if !slices.Contains(kept, name) {
				gone = append(gone, name)
			}
		}
		got := judgeExisting(raw, after)
		if got.Reason != "" || !slices.Equal(got.Removed, gone) {
			t.Fatalf("case %d: judged %+v, want pack's own file replaced and %v removed\n%s", i, got, gone, raw)
		}

		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		objects := []map[string]any{doc}
		if owner, ok := doc["owner"].(map[string]any); ok {
			objects = append(objects, owner)
		}
		for _, p := range doc["plugins"].([]any) {
			if plugin := p.(map[string]any); slices.Contains(kept, plugin["name"].(string)) {
				objects = append(objects, plugin)
				if source, ok := plugin["source"].(map[string]any); ok {
					objects = append(objects, source)
				}
			}
		}
		objects[rng.IntN(len(objects))]["x-mine"] = "mine"
		edited, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		got = judgeExisting(edited, after)
		if got.Reason == "" || !slices.ContainsFunc(got.Lost, func(s string) bool { return s == "x-mine" || len(s) > 7 && s[len(s)-7:] == ".x-mine" }) {
			t.Fatalf("case %d: judged %+v, want a stop that names x-mine\n%s", i, got, edited)
		}
	}
}
