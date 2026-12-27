package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func randomManifest(r *rand.Rand) string {
	var b strings.Builder
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	note := func(indent string) {
		if r.Intn(3) == 0 {
			fmt.Fprintf(&b, "%s# note %d\n", indent, b.Len())
		}
		if r.Intn(5) == 0 {
			b.WriteString("\n")
		}
	}
	trail := func() string { return pick("", "", " # why", "   # why: because", "  ") }
	entry := func(indent, pkg string) {
		note(indent)
		dash := indent + "-" + pick(" ", " ", "   ")
		in := strings.Repeat(" ", len(dash))
		quote := pick("", "", "'", "\"")
		switch r.Intn(5) {
		case 0, 1:
			fmt.Fprintf(&b, "%s%s%s%s%s%s\n", dash, quote, pkg, pick("", "#v1"), quote, trail())
		case 2:
			fmt.Fprintf(&b, "%s{git: %s, ref: v1}%s\n", dash, pkg, trail())
		default:
			fmt.Fprintf(&b, "%sgit: %s%s%s%s\n", dash, quote, pkg, quote, trail())
			if r.Intn(2) == 0 {
				note(in)
				fmt.Fprintf(&b, "%sref: %s%s\n", in, pick("v1", "'v1'"), trail())
			}
			if r.Intn(2) == 0 {
				fmt.Fprintf(&b, "%salias:  x%s\n", in, trail())
			} else if r.Intn(3) == 0 {
				fmt.Fprintf(&b, "%salias: %s%s\n%s  x\n\n", in, pick("|+", ">+", "|-"), trail(), in)
				note(in)
			}
			if r.Intn(2) == 0 {
				fmt.Fprintf(&b, "%sskills:%s\n", in, trail())
				list := in + pick("", "  ")
				for _, s := range []string{"a", "b"} {
					if r.Intn(3) == 0 {
						fmt.Fprintf(&b, "%s# of a skill\n", list)
					}
					fmt.Fprintf(&b, "%s- %s%s\n", list, s, trail())
				}
			}
		}
	}
	section := func(key string, pkgs []string) {
		if r.Intn(6) == 0 {
			return
		}
		note("")
		fmt.Fprintf(&b, "%s:%s\n", key, trail())
		in := pick("  ", "    ")
		mcp := func() {
			fmt.Fprintf(&b, "%smcp:%s\n%s  - name: srv # keep\n%s    command: \"x\"\n", in, trail(), in, in)
		}
		first := r.Intn(4) == 0
		if first {
			mcp()
		}
		note(in)
		if r.Intn(5) == 0 {
			fmt.Fprintf(&b, "%sapm: []%s\n", in, trail())
		} else if r.Intn(8) == 0 {
			fmt.Fprintf(&b, "%sapm: [\n%s  %s,\n%s]%s\n", in, in, strings.Join(pkgs, ", "), in, trail())
		} else {
			fmt.Fprintf(&b, "%sapm:%s\n", in, trail())
			at := in + pick("", "  ")
			for _, p := range pkgs {
				entry(at, p)
			}
			note(at)
		}
		note(in)
		if !first && r.Intn(2) == 0 {
			mcp()
		}
	}
	b.WriteString("name:   p\nversion: '1.0.0'\n")
	section("dependencies", []string{"acme/one", "acme/two", "acme/three"})
	if r.Intn(2) == 0 {
		b.WriteString("includes:  auto # all\n")
	}
	section("devDependencies", []string{"acme/dev", "acme/two"}[:1+r.Intn(2)])
	note("")
	if r.Intn(3) > 0 {
		b.WriteString("scripts:\n     build: \"b\" # odd\n")
		note("")
	}
	return b.String()
}

func TestManifestToWrite_RandomLayoutsKeepEveryOtherLine(t *testing.T) {
	const runs = 4000
	r := rand.New(rand.NewSource(1))
	fields := map[string]bool{"ref": true, "skills": true, "- a": true, "- b": true}
	for run := range runs {
		src := randomManifest(r)
		c := manifestBytesCase{src: src, dev: r.Intn(3) == 0, subsets: map[string][]string{}}
		for range 1 + r.Intn(2) {
			pkg := []string{"acme/one", "acme/two", "acme/three", "acme/dev", "acme/new"}[r.Intn(5)]
			if r.Intn(3) == 0 {
				c.subsets[pkg] = [][]string{{"a"}, {"b", "c"}, {"a", "b"}}[r.Intn(3)]
			}
			c.packages = append(c.packages, pkg+[]string{"", "#v1", "#v2"}[r.Intn(3)])
		}
		got := manifestBytesAfter(t, c)
		if _, err := yamlcore.SafeLoad([]byte(got)); err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, got)
		}
		dropsDuplicate := strings.Count(src, "acme/two") > 1 && strings.Contains(strings.Join(c.packages, " "), "acme/two")
		left := strings.Split(got, "\n")
		for _, line := range strings.Split(src, "\n") {
			text := strings.TrimSpace(line)
			key, _, _ := strings.Cut(text, ":")
			word, _, _ := strings.Cut(text, " #")
			if strings.HasPrefix(text, "# note") {
				if strings.Count(got, text+"\n") > 1 {
					t.Fatalf("run %d: %v dev=%v %v\n%s\ntwice %q:\n%s", run, c.packages, c.dev, c.subsets, src, line, got)
				}
				if !strings.Contains(got, text+"\n") && !dropsDuplicate {
					t.Fatalf("run %d: %v dev=%v %v\n%s\nlost %q:\n%s", run, c.packages, c.dev, c.subsets, src, line, got)
				}
				continue
			}
			if text == "" || text[0] == ']' || text == "# of a skill" || text == "x" || strings.Contains(line, "acme/") || fields[key] || fields[strings.TrimSpace(word)] || key == "apm" || key == "alias" {
				continue
			}
			at := -1
			for i, l := range left {
				if l == line {
					at = i
					break
				}
			}
			if at < 0 {
				t.Fatalf("run %d: %v dev=%v %v\n%s\nlost %q:\n%s", run, c.packages, c.dev, c.subsets, src, line, got)
			}
			left = left[at+1:]
		}
	}
}
