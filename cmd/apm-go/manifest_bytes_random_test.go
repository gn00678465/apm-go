package main

import (
	"fmt"
	"math/rand"
	"regexp"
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
		fmt.Fprintf(&b, "%s:%s%s\n", key, pick("", "", " !!map"), trail())
		in := pick("  ", "    ")
		mcp := func() {
			fmt.Fprintf(&b, "%smcp:%s%s\n%s  - name: srv # keep\n%s    command: \"x\"\n", in, pick("", "", " !!seq"), trail(), in, in)
		}
		first := r.Intn(4) == 0
		if first {
			mcp()
		}
		note(in)
		if r.Intn(5) == 0 {
			fmt.Fprintf(&b, "%sapm: %s[]%s\n", in, pick("", "!!seq "), trail())
		} else if r.Intn(8) == 0 {
			fmt.Fprintf(&b, "%sapm: %s[\n%s  %s,\n%s]%s\n", in, pick("", "!!seq "), in, strings.Join(pkgs, ", "), in, trail())
		} else {
			fmt.Fprintf(&b, "%sapm:%s%s\n", in, pick("", "", " !!seq"), trail())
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
	t.Parallel()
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

func TestManifestToWrite_InBracesOnlyAnEntryWithItsOwnCommentWritesTheWholeFile(t *testing.T) {
	t.Parallel()
	const runs = 6000
	r := rand.New(rand.NewSource(5))
	pick := func(options ...string) string { return options[r.Intn(len(options))] }
	whole := map[string]int{}
	for run := range runs {
		notes := 0
		gap := func() string {
			if r.Intn(4) > 0 {
				return pick("", " ")
			}
			notes++
			return fmt.Sprintf(" # note %d. ]}\n    ", notes)
		}
		list := func(pkgs ...string) string {
			tag := pick("", "", "!!seq ")
			if r.Intn(4) == 0 {
				return tag + "[" + gap() + "]"
			}
			var b strings.Builder
			b.WriteString(tag + "[" + gap())
			for i, p := range pkgs {
				if i > 0 {
					b.WriteString("," + pick(" ", gap()))
				}
				b.WriteString(pick(p, p+"#v1", "{git: "+p+", ref: v1}", "!!map {git: "+p+"}", "{git: "+p+","+gap()+"ref: v1}"))
			}
			return b.String() + gap() + "]"
		}
		section := func(pkgs ...string) string {
			value := pick("~", "null", "!!null ~", list(pkgs...), list(pkgs...), list(pkgs...))
			return pick("", "", "!!map ") + "{" + gap() + pick("", "mcp: [srv],"+pick(" ", gap())) + "apm: " + value + gap() + "}"
		}
		open, end := "name:   p\nversion: '1.0.0'\n", "\n"
		if r.Intn(5) == 0 {
			open, end = "{name:   p, version: '1.0.0',\n", "}\n"
		}
		sep := map[string]string{"\n": "\n", "}\n": ",\n"}[end]
		src := open + "dependencies: " + section("acme/one", "acme/two") + pick("", sep+"devDependencies: "+section("acme/dev"), sep+"devDependencies: "+section("acme/dev")) + end
		c := manifestBytesCase{src: src, dev: r.Intn(3) == 0, subsets: map[string][]string{}}
		pkg := pick("acme/one", "acme/two", "acme/dev", "acme/new")
		if r.Intn(3) == 0 {
			c.subsets[pkg] = []string{"a"}
		}
		c.packages = []string{pkg + pick("", "#v1", "#v2")}
		got := manifestBytesAfter(t, c)
		if _, err := yamlcore.SafeLoad([]byte(got)); err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, got)
		}
		if !strings.Contains(got, "name:   p") {
			section, after, found := strings.Cut(src, pkg)
			moved := found && strings.Contains(section, "devDependencies") != c.dev
			own := regexp.MustCompile(`^(#v1)?(, ?ref: v1)?}? ?,? ?# note`).MatchString(after)
			why := ""
			switch {
			case own && moved:
				why = "moved with its comment"
			case strings.HasPrefix(after, ", # note"):
				why = "changed around the comment inside it"
			}
			whole[why]++
			if why == "" {
				t.Errorf("run %d: %v dev=%v %v\n%s\nis written whole:\n%s", run, c.packages, c.dev, c.subsets, src, got)
			}
			continue
		}
		for i := 1; i <= notes; i++ {
			if text := fmt.Sprintf("# note %d.", i); strings.Contains(src, text) && strings.Count(got, text) != 1 {
				t.Errorf("run %d: %v dev=%v %v\n%s\n%q is there %d times:\n%s", run, c.packages, c.dev, c.subsets, src, text, strings.Count(got, text), got)
			}
		}
		if t.Failed() {
			break
		}
	}
	if len(whole) != 2 {
		t.Errorf("written whole for %v, want both reasons", whole)
	}
	t.Logf("%v of %d files were written whole", whole, runs)
}
