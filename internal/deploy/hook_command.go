package deploy

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type shellDialect int

const (
	posixShell shellDialect = iota
	powershell
	noShell
)

type shellWord struct {
	text        string
	from, to    []int
	quote       []byte
	start, stop int
	broken      bool
	first       bool
	called      bool
}

type commandEdit struct {
	start, end int
	text       string
	script     hookScript
}

var errScriptPath = errors.New("the path of a script holds a shell expansion character")

var (
	pluginRootRe    = regexp.MustCompile(`\$\{(?:CLAUDE_PLUGIN_ROOT|CURSOR_PLUGIN_ROOT|KIRO_PLUGIN_ROOT|PLUGIN_ROOT)\}`)
	shellProgramRe  = regexp.MustCompile(`(?i)(?:^|[\\/])(?:(sh|bash|dash|zsh|ksh)|powershell|pwsh)(?:\.exe)?$`)
	shellScriptRe   = regexp.MustCompile(`^-[A-Za-z]*c$`)
	powershellOptRe = regexp.MustCompile(`(?i)^-(?:c|command)$`)
)

func splitWords(command string, dialect shellDialect) []shellWord {
	if dialect == noShell {
		w := shellWord{stop: len(command), text: command, first: true}
		for i := range len(command) {
			w.from, w.to, w.quote = append(w.from, i), append(w.to, i+1), append(w.quote, 0)
		}
		return []shellWord{w}
	}
	breaks, escape := " \t\r\n;&|<>()`", byte('\\')
	if dialect == powershell {
		breaks, escape = " \t\r\n;&|(){},", '`'
	}
	var words []shellWord
	var w *shellWord
	first, called := true, false
	flush := func(i int) {
		if w == nil {
			return
		}
		w.stop = i
		words = append(words, *w)
		first, called = w.text == "=" || dialect == posixShell && w.text == "{", dialect == powershell && w.text == "."
		w = nil
	}
	open := func(i int) {
		if w == nil {
			w = &shellWord{start: i, first: first, called: called}
		}
	}
	put := func(i, n int, c string, quote byte) {
		for k := range len(c) {
			w.from, w.to, w.quote = append(w.from, i), append(w.to, i+n), append(w.quote, quote)
			if len(c) == n {
				w.from[len(w.from)-1], w.to[len(w.to)-1] = i+k, i+k+1
			}
		}
		w.text += c
	}
	for i := 0; i < len(command); {
		c := command[i]
		switch {
		case strings.HasPrefix(command[i:], "${") && strings.IndexByte(command[i:], '}') > 0:
			open(i)
			n := strings.IndexByte(command[i:], '}') + 1
			put(i, n, command[i:i+n], 0)
			i += n
		case strings.IndexByte(breaks, c) >= 0:
			flush(i)
			if strings.IndexByte(" \t\r", c) < 0 {
				first, called = c != '<' && c != '>' && c != ',' && c != ')' && c != '}', dialect == powershell && c == '&'
			}
			i++
		case c == escape && i+1 < len(command) && (dialect == powershell || strings.IndexByte(breaks+`"'$\*?[]#~!{}`, command[i+1]) >= 0):
			open(i)
			put(i, 2, command[i+1:i+2], 0)
			i += 2
		case c == '\'' || c == '"':
			open(i)
			w.broken = w.broken || c == '\'' && dialect == posixShell && i > w.start && command[i-1] == '$'
			for i++; i < len(command) && command[i] != c; {
				if c == '"' && command[i] == escape && i+1 < len(command) && (dialect == powershell || strings.IndexByte("$`\"\\\n", command[i+1]) >= 0) {
					put(i, 2, command[i+1:i+2], c)
					i += 2
					continue
				}
				put(i, 1, command[i:i+1], c)
				i++
			}
			if i >= len(command) {
				w.broken = true
				flush(i)
				return words
			}
			i++
			if dialect == powershell && i < len(command) && command[i] == c {
				put(i-1, 2, string(c), c)
				w.broken = true
			}
		default:
			open(i)
			put(i, 1, command[i:i+1], 0)
			i++
		}
	}
	flush(len(command))
	return words
}

func (r *hookRewriter) rewrite(command string, dialect shellDialect) string {
	var out strings.Builder
	last := 0
	for _, e := range r.edits(command, dialect) {
		if !slices.Contains(r.scripts, e.script) {
			r.scripts = append(r.scripts, e.script)
		}
		out.WriteString(command[last:e.start])
		out.WriteString(e.text)
		last = e.end
	}
	out.WriteString(command[last:])
	return out.String()
}

func (r *hookRewriter) edits(command string, dialect shellDialect) []commandEdit {
	var out []commandEdit
	inner, script := noShell, false
	for _, w := range splitWords(command, dialect) {
		if w.first {
			inner, script = noShell, false
		}
		if script && !w.broken {
			out = append(out, r.nested(w, dialect, inner)...)
			script = false
			continue
		}
		inner, script = nestedShell(w.text, inner)
		if edit, ok := r.word(w, dialect); ok {
			out = append(out, edit)
		}
	}
	return out
}

func nestedShell(word string, inner shellDialect) (shellDialect, bool) {
	if m := shellProgramRe.FindStringSubmatch(word); m != nil {
		if m[1] != "" {
			return posixShell, false
		}
		return powershell, false
	}
	return inner, inner == posixShell && shellScriptRe.MatchString(word) || inner == powershell && powershellOptRe.MatchString(word)
}

func (r *hookRewriter) arguments(words []string) []string {
	out := slices.Clone(words)
	inner, script := noShell, false
	for i, word := range words {
		dialect := noShell
		if script {
			dialect, script = inner, false
		} else {
			inner, script = nestedShell(word, inner)
		}
		out[i] = r.rewrite(word, dialect)
	}
	return out
}

func (r *hookRewriter) nested(w shellWord, outer, inner shellDialect) []commandEdit {
	var out []commandEdit
	for _, e := range r.edits(w.text, inner) {
		quote := w.quote[e.start]
		whole := !slices.ContainsFunc(w.quote[e.start:e.end], func(q byte) bool { return q != quote })
		text, ok := escapeFor(outer, quote, e.text)
		if !whole || !ok {
			r.unsafe(w.text[e.start:e.end])
			continue
		}
		out = append(out, commandEdit{start: w.from[e.start], end: w.to[e.end-1], text: text, script: e.script})
	}
	return out
}

func escapeFor(outer shellDialect, quote byte, text string) (string, bool) {
	switch {
	case outer == powershell:
		return text, isPlainPath(text)
	case isPlainPath(text):
		return text, true
	case quote == '"':
		return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(text), true
	case quote == '\'':
		return strings.ReplaceAll(text, `'`, `'\''`), true
	}
	return "'" + strings.ReplaceAll(text, `'`, `'\''`) + "'", true
}

func (r *hookRewriter) unsafe(ref string) {
	r.note("Hook script path not rewritten: %s stands inside a longer quoted text, where apm-go cannot change it safely. Write the path as an argument of its own.", ref)
}

func (r *hookRewriter) word(w shellWord, dialect shellDialect) (commandEdit, bool) {
	at, rel, dirs, root := 0, "", r.dirs, false
	if m := pluginRootRe.FindStringIndex(w.text); m != nil {
		at, rel, dirs, root = m[0], w.text[m[1]:], []string{"."}, true
		ref := w.text[at:]
		switch {
		case w.broken:
			r.note("Unresolved plugin-root reference in a hook: %s. Ensure the quote marks match and wrap the complete reference and path in balanced double quotes.", ref)
			return commandEdit{}, false
		case rel == "" || rel[0] != '/' && rel[0] != '\\':
			r.note("A plugin-root reference in a hook has no path: %s. Add a package-relative path after the token, or remove the token if no package file is needed.", ref)
			return commandEdit{}, false
		}
	} else if at = relativeAt(w.text); at >= 0 {
		rel = w.text[at+2:]
	} else {
		return commandEdit{}, false
	}
	ref := w.text[at:]
	alone := at == 0 || strings.IndexByte("=:,@", w.text[at-1]) >= 0
	if script, _, ok := r.lookup(rel, dirs); ok && alone && !w.broken {
		edit := w.edit(at, r.reference(script.dest, w.quote[at], dialect, w.first && !w.called && at == 0))
		edit.script = script
		return edit, true
	}
	head := rel
	if i := strings.IndexAny(rel, " \t\n\"';&|<>()`"); i >= 0 {
		head = rel[:i]
	}
	if _, _, ok := r.lookup(head, dirs); ok {
		r.unsafe(ref[:len(ref)-len(rel)+len(head)])
	} else if alone || root {
		if _, missing, _ := r.lookup(rel, dirs); missing == "" {
			r.note("Hook path escapes the package: %s. Keep the path inside the package.", ref)
		} else {
			r.note("Hook script not found in the package: %s", missing)
		}
	}
	return commandEdit{}, false
}

func (w shellWord) edit(at int, text string) commandEdit {
	start, quote := w.from[at], w.quote[at]
	if quote != 0 {
		if start > w.start && (at == 0 || w.to[at-1] < start) {
			start--
		} else {
			text = string(quote) + text
		}
	}
	return commandEdit{start: start, end: w.stop, text: text}
}

func relativeAt(text string) int {
	for i := 0; i+2 < len(text); i++ {
		if text[i] != '.' || text[i+1] != '/' && text[i+1] != '\\' {
			continue
		}
		if i == 0 || !strings.ContainsRune("._-~/\\}", rune(text[i-1])) && !isWordByte(text[i-1]) {
			return i
		}
	}
	return -1
}

func isWordByte(c byte) bool {
	return c >= 0x80 || unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c))
}

func isPlainPath(text string) bool {
	return !strings.ContainsFunc(text, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("_./@%+=:-", c)
	})
}

func (r *hookRewriter) reference(dest string, quote byte, dialect shellDialect, isCommand bool) string {
	text := dest
	switch r.target {
	case "antigravity":
		text = "./" + strings.TrimPrefix(dest, r.runsIn)
	case "claude":
		text = "${CLAUDE_PROJECT_DIR}/" + dest
		if dialect == powershell {
			text = "$env:CLAUDE_PROJECT_DIR/" + dest
		}
	}
	mark := `"`
	switch {
	case dialect == noShell:
		return text
	case strings.ContainsFunc(dest, func(c rune) bool { return unicode.IsControl(c) || strings.ContainsRune("$`\"\\", c) }):
		if r.target == "claude" || strings.ContainsFunc(dest, func(c rune) bool { return unicode.IsControl(c) || c == '\'' }) {
			r.err = errScriptPath
			return dest
		}
		mark = `'`
	case r.target != "claude" && isPlainPath(dest):
		if quote == 0 {
			return text
		}
		mark = string(quote)
	case dialect == powershell && quote == 0 && !isCommand && isPlainPath(dest):
		return text
	}
	text = mark + text + mark
	if dialect == powershell && quote == 0 && isCommand {
		text = "& " + text
	}
	return text
}
