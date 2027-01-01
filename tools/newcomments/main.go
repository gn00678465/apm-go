package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
)

var directive = regexp.MustCompile(`^//(go:|nolint|lint:|line |export |\s*\+build )`)

type comment struct {
	line int
	text string
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: newcomments BASE")
		os.Exit(2)
	}
	found, err := newComments(".", os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "newcomments:", err)
		os.Exit(2)
	}
	for _, line := range found {
		fmt.Println(line)
	}
	if len(found) > 0 {
		os.Exit(1)
	}
}

func newComments(dir, base string) ([]string, error) {
	out, err := git(dir, "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	start := strings.TrimSpace(string(out))
	changed, err := git(dir, "diff", "--relative", "--no-renames", "--name-only", "-z", start, "--", "*.go")
	if err != nil {
		return nil, err
	}
	untracked, err := git(dir, "ls-files", "--others", "--exclude-standard", "-z", "--", "*.go")
	if err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(string(changed)+string(untracked), func(r rune) bool { return r == 0 })

	known := map[string]int{}
	for _, path := range paths {
		old, err := git(dir, "show", start+":./"+path)
		if err != nil {
			if _, missing := git(dir, "cat-file", "-e", start+":./"+path); missing != nil {
				continue
			}
			return nil, err
		}
		for _, c := range comments(old) {
			known[c.text]++
		}
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var found []string
	for _, path := range paths {
		src, err := root.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, c := range comments(src) {
			if known[c.text] > 0 {
				known[c.text]--
				continue
			}
			found = append(found, fmt.Sprintf("%s:%d: %s", path, c.line, strings.SplitN(c.text, "\n", 2)[0]))
		}
	}
	return found, nil
}

func comments(src []byte) []comment {
	files := token.NewFileSet()
	file := files.AddFile("", files.Base(), len(src))
	var s scanner.Scanner
	s.Init(file, src, func(token.Position, string) {}, scanner.ScanComments)
	var out []comment
	for {
		pos, tok, text := s.Scan()
		if tok == token.EOF {
			return out
		}
		text = strings.TrimSpace(strings.ReplaceAll(text, "\r", ""))
		if tok == token.COMMENT && !directive.MatchString(text) {
			out = append(out, comment{file.Line(pos), text})
		}
	}
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	gitops.ApplySecureGitEnv(cmd)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
