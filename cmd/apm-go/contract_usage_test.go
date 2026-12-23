package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

type usageCase struct {
	argv  []string
	path  string
	line  string
	names string
	help  string
}

func usageCases() map[string]usageCase {
	root := buildUsageRoot()
	out := map[string]usageCase{
		"help/unknown-topic": {argv: args("help", "nope"), path: root.CommandPath(), line: root.UseLine(), names: "nope"},
	}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		c.InitDefaultHelpFlag()
		c.InitDefaultVersionFlag()
		words := strings.Fields(c.CommandPath())[1:]
		name := strings.Join(append(args("apm-go"), words...), "-")
		add := func(kind, names, help string, extra ...string) {
			out[name+"/"+kind] = usageCase{
				argv: append(slices.Clone(words), extra...), path: c.CommandPath(), line: c.UseLine(), names: names, help: help,
			}
		}
		add("unknown-flag", "--bogus", "", "--bogus")
		subs := slices.DeleteFunc(slices.Clone(c.Commands()), func(s *cobra.Command) bool { return s.Name() == "help" })
		switch {
		case len(subs) > 0:
			add("unknown-subcommand", "nope", "", "nope")
			if c.HasParent() {
				add("no-subcommand", "", c.UsageString())
			}
		case c.Name() != "help":
			if n := maxArgs(c); n >= 0 {
				extra := make([]string, n+1)
				for i := range extra {
					extra[i] = "x" + strconv.Itoa(i)
				}
				add("extra-argument", "", "", extra...)
			}
		}
		for _, s := range subs {
			walk(s)
		}
	}
	walk(root)
	return out
}

func maxArgs(c *cobra.Command) int {
	if strings.Contains(c.Use, "...") {
		return -1
	}
	n := len(strings.Fields(c.Use)) - 1
	if strings.Contains(c.Use, "|") {
		n = 1
	}
	return n
}

func (u usageCase) matches(r contractResult) error {
	if r.exit != 2 {
		return fmt.Errorf("結束碼 %d，用法錯誤應該是 2", r.exit)
	}
	if r.stdout != "" {
		return fmt.Errorf("stdout 應該沒有內容：%q", r.stdout)
	}
	if u.help != "" {
		if r.stderr != u.help {
			return errors.New("群組指令沒帶子指令時，stderr 應該是它的 help\n" + diffLines(u.help, r.stderr))
		}
		return nil
	}
	head := fmt.Sprintf("Usage: %s\nTry '%s --help' for help.\n\nError: ", u.line, u.path)
	message, ok := strings.CutPrefix(r.stderr, head)
	if !ok || strings.Count(message, "\n") != 1 || !strings.HasSuffix(message, "\n") || message == "\n" {
		return fmt.Errorf("stderr 應該是 %q 加一行訊息，這次是 %q", head, r.stderr)
	}
	if !strings.Contains(message, u.names) {
		return fmt.Errorf("錯誤行沒有指出 %q：%q", u.names, message)
	}
	return nil
}

func (r contractResult) got(help string) string {
	short := func(s string) string { return strings.ReplaceAll(s, help, "{help}") }
	return fmt.Sprintf("%d\t%q\t%q", r.exit, short(r.stdout), short(r.stderr))
}

func readKnownUsage(t *testing.T) map[string][2]string {
	t.Helper()
	f, err := os.Open(filepath.Join(contractDir, "usage-known.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string][2]string{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		name, rest, _ := strings.Cut(sc.Text(), "\t")
		id, got, ok := strings.Cut(rest, "\t")
		if !ok {
			t.Fatalf("usage-known.tsv: %q", sc.Text())
		}
		out[name] = [2]string{id, got}
	}
	return out
}

func (u usageCase) verdict(r contractResult, known [2]string, isKnown bool, got string) error {
	err := u.matches(r)
	switch {
	case !isKnown:
		return err
	case err == nil:
		return fmt.Errorf("%s 看來已修好，請從 usage-known.tsv 移除這一行", known[0])
	case got != known[1]:
		return fmt.Errorf("%s 的輸出既不是記下的 got 也不符合規則，行為又變了\n- %s\n+ %s\n%w", known[0], known[1], got, err)
	}
	return nil
}

func TestContractUsageErrors(t *testing.T) {
	cases := usageCases()
	known := readKnownUsage(t)
	for name := range known {
		if _, ok := cases[name]; !ok {
			t.Errorf("usage-known.tsv lists %s, which the command tree does not give", name)
		}
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, err := buildUsageRoot().Find(strings.Fields(u.path)[1:])
			if err != nil {
				t.Fatal(err)
			}
			c.InitDefaultHelpFlag()
			c.InitDefaultVersionFlag()
			b := newContractBox(t)
			before := b.tree()
			r := b.pipe(contractRun{argv: u.argv})
			got := r.got(c.UsageString())
			if dir := os.Getenv("APM_CONTRACT_DUMP"); dir != "" && u.matches(r) != nil {
				if err := os.WriteFile(filepath.Join(dir, "usage-"+strings.ReplaceAll(name, "/", "+")+".tsv"), []byte(name+"\t"+got+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			k, isKnown := known[name]
			if err := u.verdict(r, k, isKnown, got); err != nil {
				t.Error(err)
			}
			if after := b.tree(); after != before {
				t.Errorf("a usage error changed files\n%s", diffLines(before, after))
			}
		})
	}
}

func buildUsageRoot() *cobra.Command {
	root := buildRootCmd()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	return root
}
