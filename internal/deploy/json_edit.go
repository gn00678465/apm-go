package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

type jsonNode struct {
	kind       byte
	start, end int
	parts      []jsonPart
}

type jsonPart struct {
	name  string
	start int
	value *jsonNode
}

type jsonEdit struct {
	data []byte
	root *jsonNode
}

var utf8BOM = []byte("\xef\xbb\xbf")

func newJSONEdit(data []byte) (*jsonEdit, error) {
	e := &jsonEdit{data: data}
	return e, e.parse()
}

func (e *jsonEdit) parse() error {
	skip := 0
	if bytes.HasPrefix(e.data, utf8BOM) {
		skip = len(utf8BOM)
	}
	var any json.RawMessage
	if err := json.Unmarshal(e.data[skip:], &any); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			line, col := lineAndColumn(e.data[skip:], int(syntax.Offset))
			return fmt.Errorf("not valid JSON (line %d column %d: %w)", line, col, err)
		}
		return fmt.Errorf("not valid JSON (%w)", err)
	}
	if !utf8.Valid(e.data) {
		return errors.New("not valid UTF-8")
	}
	s := jsonScanner{data: e.data, at: skip}
	e.root = s.value()
	if s.twice != nil {
		line, _ := lineAndColumn(e.data[skip:], s.twice.start-skip+1)
		return fmt.Errorf("ambiguous: one object in it has the key %q twice (line %d)", s.twice.name, line)
	}
	return nil
}

func lineAndColumn(data []byte, offset int) (line, col int) {
	before := data[:max(0, min(offset, len(data))-1)]
	if offset > len(data) || len(data) == 0 {
		before = data
	}
	start := bytes.LastIndexByte(before, '\n') + 1
	return bytes.Count(before, []byte("\n")) + 1, utf8.RuneCount(before[start:]) + 1
}

type jsonScanner struct {
	data  []byte
	at    int
	twice *jsonPart
}

func (s *jsonScanner) space() {
	for s.at < len(s.data) && strings.IndexByte(" \t\r\n", s.data[s.at]) >= 0 {
		s.at++
	}
}

func (s *jsonScanner) str() string {
	start := s.at
	for s.at++; s.data[s.at] != '"'; s.at++ {
		if s.data[s.at] == '\\' {
			s.at++
		}
	}
	s.at++
	var out string
	_ = json.Unmarshal(s.data[start:s.at], &out)
	return out
}

func (s *jsonScanner) value() *jsonNode {
	s.space()
	n := &jsonNode{start: s.at}
	names := map[string]bool{}
	switch c := s.data[s.at]; c {
	case '{', '[':
		n.kind = c
		s.at++
		for {
			s.space()
			if s.data[s.at] == ',' {
				s.at++
				s.space()
			}
			if s.data[s.at] == '}' || s.data[s.at] == ']' {
				s.at++
				break
			}
			p := jsonPart{start: s.at}
			if c == '{' {
				p.name = s.str()
				if names[p.name] && s.twice == nil {
					s.twice = &jsonPart{name: p.name, start: p.start}
				}
				names[p.name] = true
				s.space()
				s.at++
			}
			p.value = s.value()
			n.parts = append(n.parts, p)
		}
	case '"':
		n.kind = '"'
		s.str()
	default:
		for s.at < len(s.data) && strings.IndexByte(" \t\r\n,]}", s.data[s.at]) < 0 {
			s.at++
		}
	}
	n.end = s.at
	return n
}

func (n *jsonNode) member(name string) (int, *jsonNode) {
	for i := len(n.parts) - 1; i >= 0; i-- {
		if n.parts[i].name == name {
			return i, n.parts[i].value
		}
	}
	return -1, nil
}

func (e *jsonEdit) find(path ...string) *jsonNode {
	n := e.root
	for _, name := range path {
		if n == nil || n.kind != '{' {
			return nil
		}
		_, n = n.member(name)
	}
	return n
}

func (e *jsonEdit) decode(n *jsonNode) (any, error) {
	return decodeOrderedJSON(e.data[n.start:n.end])
}

func (e *jsonEdit) indentBefore(at int) (string, bool) {
	start := bytes.LastIndexByte(e.data[:at], '\n') + 1
	lead := string(e.data[start:at])
	return lead, start > 0 && strings.Trim(lead, " \t") == ""
}

func (e *jsonEdit) lineIndent(at int) string {
	line := e.data[bytes.LastIndexByte(e.data[:at], '\n')+1 : at]
	line = bytes.TrimPrefix(line, utf8BOM)
	return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
}

func (e *jsonEdit) newline() string {
	if i := bytes.IndexByte(e.data, '\n'); i > 0 && e.data[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func (e *jsonEdit) unit() string {
	if len(e.root.parts) == 0 {
		return "  "
	}
	lead, own := e.indentBefore(e.root.parts[0].start)
	if !own {
		return ""
	}
	if unit := strings.TrimPrefix(lead, e.lineIndent(e.root.start)); unit != "" {
		return unit
	}
	return "  "
}

func (e *jsonEdit) insert(container *jsonNode, name *string, val any) error {
	unit, nl := e.unit(), e.newline()
	base := e.lineIndent(container.start)
	indent, own := base+unit, unit != ""
	last := len(container.parts) - 1
	if last >= 0 {
		var lead string
		if lead, own = e.indentBefore(container.parts[last].start); own {
			indent = lead
		}
	}
	text, err := renderJSON(val, indent, unit, nl)
	if err != nil {
		return err
	}
	if name != nil {
		key, err := renderJSON(*name, "", "", "")
		if err != nil {
			return err
		}
		text = key + ": " + text
	}
	at := container.start + 1
	switch {
	case last >= 0 && own:
		at, text = container.parts[last].value.end, ","+nl+indent+text
	case last >= 0:
		at, text = container.parts[last].value.end, ", "+text
	case own:
		text = nl + indent + text + nl + base
	}
	return e.replace(at, at, text)
}

func (e *jsonEdit) remove(container *jsonNode, i int) error {
	parts := container.parts
	start, end := parts[i].start, parts[i].value.end
	switch {
	case i > 0:
		start = parts[i-1].value.end
	case len(parts) > 1:
		end = parts[1].start
	default:
		if start = container.start + 1; e.unit() != "" {
			close := e.newline() + e.lineIndent(container.start)
			if bytes.HasPrefix(e.data[end:], []byte(close)) {
				end += len(close)
			}
		}
	}
	return e.replace(start, end, "")
}

func (e *jsonEdit) replace(start, end int, text string) error {
	e.data = bytes.Join([][]byte{e.data[:start], []byte(text), e.data[end:]}, nil)
	return e.parse()
}

func renderJSON(val any, indent, unit, nl string) (string, error) {
	data, err := encodeOrderedJSON(val)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(asciiJSON(data)), "\n")
	var out strings.Builder
	for i, line := range lines {
		text := strings.TrimLeft(line, " ")
		if i > 0 {
			switch {
			case unit != "":
				out.WriteString(nl + indent + strings.Repeat(unit, (len(line)-len(text))/2))
			case strings.HasSuffix(lines[i-1], ","):
				out.WriteByte(' ')
			}
		}
		out.WriteString(text)
	}
	return out.String(), nil
}

func canonicalJSON(val any) string {
	switch v := val.(type) {
	case *orderedObject:
		plain := make(map[string]json.RawMessage, len(v.keys))
		for k, item := range v.vals {
			plain[k] = json.RawMessage(canonicalJSON(item))
		}
		return compactJSON(plain)
	case []any:
		plain := make([]json.RawMessage, len(v))
		for i, item := range v {
			plain[i] = json.RawMessage(canonicalJSON(item))
		}
		return compactJSON(plain)
	}
	return compactJSON(val)
}

func compactJSON(val any) string {
	data, err := json.Marshal(val)
	if err != nil {
		return "null"
	}
	return string(data)
}
