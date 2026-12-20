package manifest

import (
	"fmt"
	"strings"
)

const pyBestWidth = 80

type pyEmitter struct {
	out                   strings.Builder
	column, indent        int
	whitespace, indention bool
}

func PyYAMLSafeDumpStrings(pairs [][2]string) string {
	e := &pyEmitter{whitespace: true, indention: true}
	for _, kv := range pairs {
		e.writeIndent()
		e.writePlain(kv[0], false)
		e.writeIndicator(":", false, false, false)
		e.scalar(kv[1])
	}
	e.writeIndent()
	return e.out.String()
}

func (e *pyEmitter) write(s string) {
	e.out.WriteString(s)
	e.column += len([]rune(s))
}

func (e *pyEmitter) writeIndicator(indicator string, needWhitespace, whitespace, indention bool) {
	if !e.whitespace && needWhitespace {
		indicator = " " + indicator
	}
	e.whitespace = whitespace
	e.indention = e.indention && indention
	e.write(indicator)
}

func (e *pyEmitter) writeIndent() {
	if !e.indention || e.column > e.indent || (e.column == e.indent && !e.whitespace) {
		e.writeLineBreak("\n")
	}
	if e.column < e.indent {
		e.whitespace = true
		e.write(strings.Repeat(" ", e.indent-e.column))
	}
}

func (e *pyEmitter) writeLineBreak(br string) {
	e.whitespace, e.indention = true, true
	e.out.WriteString(br)
	e.column = 0
}

func (e *pyEmitter) scalar(value string) {
	a := pyAnalyzeScalar(value)
	e.indent = 2
	switch {
	case PyYAMLResolve(value) == "!!str" && a.allowBlockPlain:
		e.writePlain(value, true)
	case a.allowSingleQuoted:
		e.writeSingleQuoted(value)
	default:
		e.writeDoubleQuoted(value)
	}
	e.indent = 0
}

type pyScalarAnalysis struct {
	allowBlockPlain, allowSingleQuoted bool
}

func pyIsBreak(r rune) bool {
	return r == '\n' || r == 0x85 || r == 0x2028 || r == 0x2029
}

func pyIsBlankz(r rune) bool {
	return r == 0 || r == ' ' || r == '\t' || r == '\r' || pyIsBreak(r)
}

func pyAnalyzeScalar(value string) pyScalarAnalysis {
	if value == "" {
		return pyScalarAnalysis{allowBlockPlain: true, allowSingleQuoted: true}
	}
	runes := []rune(value)
	blockIndicators := strings.HasPrefix(value, "---") || strings.HasPrefix(value, "...")
	var lineBreaks, special, leadingSpace, leadingBreak, trailingSpace, trailingBreak, breakSpace, spaceBreak, previousSpace, previousBreak bool
	precededByWhitespace := true
	for i, r := range runes {
		followedByWhitespace := i+1 >= len(runes) || pyIsBlankz(runes[i+1])
		if i == 0 {
			if strings.ContainsRune("#,[]{}&*!|>'\"%@`", r) {
				blockIndicators = true
			}
			if (r == '?' || r == ':' || r == '-') && followedByWhitespace {
				blockIndicators = true
			}
		} else {
			if r == ':' && followedByWhitespace {
				blockIndicators = true
			}
			if r == '#' && precededByWhitespace {
				blockIndicators = true
			}
		}
		if pyIsBreak(r) {
			lineBreaks = true
		}
		if !(r == '\n' || (r >= 0x20 && r <= 0x7e)) {
			unicodeChar := (r == 0x85 || (r >= 0xa0 && r <= 0xd7ff) || (r >= 0xe000 && r <= 0xfffd) || (r >= 0x10000 && r < 0x10ffff)) && r != 0xfeff
			if !unicodeChar {
				special = true
			}
		}
		switch {
		case r == ' ':
			leadingSpace = leadingSpace || i == 0
			trailingSpace = trailingSpace || i == len(runes)-1
			breakSpace = breakSpace || previousBreak
			previousSpace, previousBreak = true, false
		case pyIsBreak(r):
			leadingBreak = leadingBreak || i == 0
			trailingBreak = trailingBreak || i == len(runes)-1
			spaceBreak = spaceBreak || previousSpace
			previousSpace, previousBreak = false, true
		default:
			previousSpace, previousBreak = false, false
		}
		precededByWhitespace = pyIsBlankz(r)
	}
	a := pyScalarAnalysis{allowBlockPlain: true, allowSingleQuoted: true}
	if leadingSpace || leadingBreak || trailingSpace || trailingBreak || lineBreaks || blockIndicators {
		a.allowBlockPlain = false
	}
	if breakSpace || spaceBreak || special {
		a.allowBlockPlain, a.allowSingleQuoted = false, false
	}
	return a
}

func (e *pyEmitter) writePlain(text string, split bool) {
	if text == "" {
		return
	}
	if !e.whitespace {
		e.write(" ")
	}
	e.whitespace, e.indention = false, false
	runes := []rune(text)
	spaces := false
	start := 0
	for end := 0; end <= len(runes); end++ {
		var ch rune = -1
		if end < len(runes) {
			ch = runes[end]
		}
		if spaces {
			if ch != ' ' {
				if start+1 == end && e.column > pyBestWidth && split {
					e.writeIndent()
					e.whitespace, e.indention = false, false
				} else {
					e.write(string(runes[start:end]))
				}
				start = end
			}
		} else if ch == -1 || ch == ' ' {
			e.write(string(runes[start:end]))
			start = end
		}
		if ch != -1 {
			spaces = ch == ' '
		}
	}
}

func (e *pyEmitter) writeSingleQuoted(text string) {
	e.writeIndicator("'", true, false, false)
	runes := []rune(text)
	spaces, breaks := false, false
	start := 0
	for end := 0; end <= len(runes); end++ {
		var ch rune = -1
		if end < len(runes) {
			ch = runes[end]
		}
		switch {
		case spaces:
			if ch != ' ' {
				if start+1 == end && e.column > pyBestWidth && start != 0 && end != len(runes) {
					e.writeIndent()
				} else {
					e.write(string(runes[start:end]))
				}
				start = end
			}
		case breaks:
			if ch == -1 || !pyIsBreak(ch) {
				if runes[start] == '\n' {
					e.writeLineBreak("\n")
				}
				for _, br := range runes[start:end] {
					e.writeLineBreak(string(br))
				}
				e.writeIndent()
				start = end
			}
		default:
			if ch == -1 || ch == ' ' || pyIsBreak(ch) || ch == '\'' {
				if start < end {
					e.write(string(runes[start:end]))
					start = end
				}
			}
		}
		if ch == '\'' {
			e.write("''")
			start = end + 1
		}
		if ch != -1 {
			spaces, breaks = ch == ' ', pyIsBreak(ch)
		}
	}
	e.writeIndicator("'", false, false, false)
}

var pyEscapes = map[rune]string{
	0x00: "0", 0x07: "a", 0x08: "b", 0x09: "t", 0x0a: "n", 0x0b: "v", 0x0c: "f", 0x0d: "r",
	0x1b: "e", '"': "\"", '\\': "\\", 0x85: "N", 0xa0: "_", 0x2028: "L", 0x2029: "P",
}

func (e *pyEmitter) writeDoubleQuoted(text string) {
	e.writeIndicator("\"", true, false, false)
	runes := []rune(text)
	start := 0
	for end := 0; end <= len(runes); end++ {
		var ch rune = -1
		if end < len(runes) {
			ch = runes[end]
		}
		if ch == -1 || strings.ContainsRune("\"\\\u0085\u2028\u2029\ufeff", ch) ||
			!((ch >= 0x20 && ch <= 0x7e) || (ch >= 0xa0 && ch <= 0xd7ff) || (ch >= 0xe000 && ch <= 0xfffd)) {
			if start < end {
				e.write(string(runes[start:end]))
				start = end
			}
			if ch != -1 {
				switch esc, ok := pyEscapes[ch]; {
				case ok:
					e.write("\\" + esc)
				case ch <= 0xff:
					e.write(fmt.Sprintf("\\x%02X", ch))
				case ch <= 0xffff:
					e.write(fmt.Sprintf("\\u%04X", ch))
				default:
					e.write(fmt.Sprintf("\\U%08X", ch))
				}
				start = end + 1
			}
		}
		if 0 < end && end < len(runes)-1 && (ch == ' ' || start >= end) && e.column+(end-start) > pyBestWidth {
			data := "\\"
			if start < end {
				data = string(runes[start:end]) + data
				start = end
			}
			e.write(data)
			e.writeIndent()
			e.whitespace, e.indention = false, false
			if runes[start] == ' ' {
				e.write("\\")
			}
		}
	}
	e.writeIndicator("\"", false, false, false)
}
