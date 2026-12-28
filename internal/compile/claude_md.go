package compile

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	agentsMDName    = "AGENTS.md"
	claudeMDName    = "CLAUDE.md"
	claudeMDContent = "@AGENTS.md\n"
)

type ClaudeMD struct {
	Wrote         bool
	Kept          *KeptFile
	Private       *PrivateFile
	MissingImport bool
}

func WriteClaudeMD(projectDir string, begin func() error) (ClaudeMD, error) {
	agents, err := os.Stat(filepath.Join(projectDir, agentsMDName))
	if err != nil || !agents.Mode().IsRegular() {
		return ClaudeMD{}, nil
	}
	path := filepath.Join(projectDir, claudeMDName)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		if _, err := atomicWrite(path, claudeMDContent, nil, begin); err != nil {
			return ClaudeMD{}, err
		}
		return ClaudeMD{Wrote: true}, nil
	}
	own, err := os.Stat(path)
	if err == nil && os.SameFile(own, agents) {
		return ClaudeMD{}, nil
	}
	if err == nil && !own.Mode().IsRegular() {
		err = errNotRegular
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return ClaudeMD{Kept: &KeptFile{claudeMDName, KeptUnreadable, err}}, nil
	}
	if string(data) == claudeMDContent {
		private, err := openToOthers(path, begin)
		return ClaudeMD{Private: private}, err
	}
	return ClaudeMD{MissingImport: !importsAgentsMD(string(data))}, nil
}

var (
	agentsMDImport = regexp.MustCompile(`@(?:\./)?AGENTS\.md`)
	backticks      = regexp.MustCompile("`+")
	fenceRe        = regexp.MustCompile("^(`{3,}|~{3,})(.*)$")
	listItemRe     = regexp.MustCompile(`^(?:[-*+]|[0-9]{1,9}[.)])[ \t]+`)
)

func importsAgentsMD(text string) bool {
	return slices.ContainsFunc(markdownProse(text), func(prose string) bool { return proseImportsAgentsMD(withoutCodeSpans(prose)) })
}

func markdownProse(text string) []string {
	var blocks []string
	var paragraph strings.Builder
	flush := func() {
		blocks = append(blocks, paragraph.String())
		paragraph.Reset()
	}
	fence, base, afterBlank := "", 0, true
	for line := range strings.Lines(strings.TrimPrefix(text, "\uFEFF")) {
		line = strings.TrimRight(line, "\r\n")
		body := strings.TrimLeft(line, " \t")
		indent := columns(line[:len(line)-len(body)])
		if strings.TrimSpace(body) == "" {
			flush()
			afterBlank = true
			continue
		}
		if fence == "" && afterBlank && indent < base {
			base = 0
		}
		if item := listItemRe.FindString(body); item != "" && fence == "" && (indent < base+4 || !afterBlank) {
			flush()
			base = indent + columns(item)
			indent, body = base, body[len(item):]
		}
		mark := fenceRe.FindStringSubmatch(body)
		if indent >= base+4 {
			mark = nil
		}
		switch {
		case fence != "":
			if mark != nil && mark[1][0] == fence[0] && len(mark[1]) >= len(fence) && strings.TrimSpace(mark[2]) == "" {
				fence = ""
			}
			continue
		case mark != nil && !(mark[1][0] == '`' && strings.Contains(mark[2], "`")):
			fence = mark[1]
			flush()
			afterBlank = true
			continue
		case indent >= base+4 && afterBlank:
			continue
		}
		paragraph.WriteString(body + "\n")
		afterBlank = false
	}
	flush()
	return blocks
}

func columns(s string) int {
	n := 0
	for _, r := range s {
		if r == '\t' {
			n += 4 - n%4
		} else {
			n++
		}
	}
	return n
}

func withoutCodeSpans(text string) string {
	var out strings.Builder
	for {
		open := backticks.FindStringIndex(text)
		if open == nil {
			return out.String() + text
		}
		out.WriteString(text[:open[0]])
		run := text[open[0]:open[1]]
		text = text[open[1]:]
		runs := backticks.FindAllStringIndex(text, -1)
		closing := slices.IndexFunc(runs, func(at []int) bool { return at[1]-at[0] == len(run) })
		if closing < 0 {
			out.WriteString(run)
			continue
		}
		text = text[runs[closing][1]:]
	}
}

func proseImportsAgentsMD(text string) bool {
	for _, at := range agentsMDImport.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		after, size := utf8.DecodeRuneInString(text[at[1]:])
		next, _ := utf8.DecodeRuneInString(text[at[1]+size:])
		if !isWordRune(before) && !strings.ContainsRune("`@/.-", before) &&
			!isWordRune(after) && !strings.ContainsRune(`-/\`, after) && !(after == '.' && isWordRune(next)) {
			return true
		}
	}
	return false
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}
