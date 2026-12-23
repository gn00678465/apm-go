package compile

import (
	"os"
	"path/filepath"
	"regexp"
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
	MissingImport bool
}

func WriteClaudeMD(projectDir string) (ClaudeMD, error) {
	agents, err := os.Stat(filepath.Join(projectDir, agentsMDName))
	if err != nil || !agents.Mode().IsRegular() {
		return ClaudeMD{}, nil
	}
	path := filepath.Join(projectDir, claudeMDName)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		if err := atomicWrite(path, claudeMDContent); err != nil {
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
	return ClaudeMD{MissingImport: !importsAgentsMD(string(data))}, nil
}

var (
	codeSpan       = regexp.MustCompile("`[^`]*`")
	agentsMDImport = regexp.MustCompile(`@(?:\./)?AGENTS\.md`)
)

func importsAgentsMD(text string) bool {
	fenced := false
	for line := range strings.Lines(text) {
		if start := strings.TrimLeftFunc(line, unicode.IsSpace); strings.HasPrefix(start, "```") || strings.HasPrefix(start, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		line = codeSpan.ReplaceAllString(line, "")
		for _, at := range agentsMDImport.FindAllStringIndex(line, -1) {
			before, _ := utf8.DecodeLastRuneInString(line[:at[0]])
			after, size := utf8.DecodeRuneInString(line[at[1]:])
			next, _ := utf8.DecodeRuneInString(line[at[1]+size:])
			if !isWordRune(before) && !strings.ContainsRune("`@/.-", before) &&
				!isWordRune(after) && after != '-' && !(after == '.' && isWordRune(next)) {
				return true
			}
		}
	}
	return false
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}
