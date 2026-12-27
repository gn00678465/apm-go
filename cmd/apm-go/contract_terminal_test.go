package main

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	termCols    = 120
	termRows    = 60
	termTimeout = 5 * time.Minute
)

type termStep struct {
	wait string
	send string
}

type termCommand struct {
	exe, dir  string
	args, env []string
	script    []termStep
}

const (
	keyEnter = "\r"
	keyDown  = "\x1b[B"
	keySpace = " "
	keyCtrlC = "\x03"
	makeFile = "make the file "
)

type termOutput struct {
	mu   sync.Mutex
	raw  []byte
	last time.Time
	sent int
	keys []string
}

func (o *termOutput) noExit(start time.Time) error {
	screen := renderPlain(o.bytes())
	o.mu.Lock()
	defer o.mu.Unlock()
	return fmt.Errorf("no exit after %s; keys sent: %q; last of %d bytes of output after %s; the screen:\n%s", termTimeout, o.keys, len(o.raw), o.last.Sub(start), screen)
}

func (o *termOutput) add(p []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.raw = append(o.raw, p...)
	o.last = time.Now()
}

func (o *termOutput) bytes() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]byte(nil), o.raw...)
}

func (o *termOutput) settled(text string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.raw) == o.sent || time.Since(o.last) < 150*time.Millisecond {
		return false
	}
	return strings.Contains(renderPlain(o.raw), text)
}

func (o *termOutput) drive(start time.Time, script []termStep, done <-chan struct{}, send func(string)) {
	for _, step := range script {
		for !o.settled(step.wait) {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
		o.mu.Lock()
		o.sent = len(o.raw)
		o.keys = append(o.keys, fmt.Sprintf("%q after %s", step.send, time.Since(start)))
		o.mu.Unlock()
		if path, ok := strings.CutPrefix(step.send, makeFile); ok {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				panic(err)
			}
			continue
		}
		send(step.send)
	}
}

type termCell struct {
	text  string
	style string
}

type termScreen struct {
	cols, rows int
	cells      [][]termCell
	above      [][]termCell
	row, col   int
	style      string
	wrap       bool
}

func newTermScreen(cols, rows int) *termScreen {
	s := &termScreen{cols: cols, rows: rows}
	for range rows {
		s.cells = append(s.cells, s.blank())
	}
	return s
}

func (s *termScreen) blank() []termCell {
	line := make([]termCell, s.cols)
	for i := range line {
		line[i].text = " "
	}
	return line
}

func (s *termScreen) scroll() {
	s.above = append(s.above, s.cells[0])
	s.cells = append(s.cells[1:], s.blank())
}

func (s *termScreen) lineFeed() {
	s.wrap = false
	if s.row == s.rows-1 {
		s.scroll()
		return
	}
	s.row++
}

func (s *termScreen) put(text string, width int) {
	if s.wrap || s.col+width > s.cols {
		s.col = 0
		s.lineFeed()
	}
	s.cells[s.row][s.col] = termCell{text, s.style}
	for i := 1; i < width; i++ {
		s.cells[s.row][s.col+i] = termCell{"", s.style}
	}
	s.col += width
	if s.col >= s.cols {
		s.col = s.cols - 1
		s.wrap = true
	}
}

func (s *termScreen) erase(row, from, to int) {
	for i := max(from, 0); i < min(to, s.cols); i++ {
		s.cells[row][i] = termCell{text: " "}
	}
}

var csi = regexp.MustCompile(`^\x1b\[([?<>=]?)([0-9;:]*)([ -/]*)([@-~])$`)

func (s *termScreen) control(seq string) {
	switch seq {
	case "\r":
		s.col, s.wrap = 0, false
	case "\n":
		s.lineFeed()
	case "\b":
		s.col, s.wrap = max(s.col-1, 0), false
	case "\t":
		s.col = min((s.col/8+1)*8, s.cols-1)
	}
	m := csi.FindStringSubmatch(seq)
	if m == nil || m[1] != "" || m[3] != "" {
		return
	}
	arg := func(i, def int) int {
		parts := strings.Split(m[2], ";")
		if i < len(parts) {
			if n, err := strconv.Atoi(parts[i]); err == nil && n > 0 {
				return n
			}
		}
		return def
	}
	if m[4] == "m" {
		s.sgr(m[2])
		return
	}
	s.wrap = false
	switch m[4] {
	case "H", "f":
		s.row, s.col = min(arg(0, 1), s.rows)-1, min(arg(1, 1), s.cols)-1
	case "A":
		s.row = max(s.row-arg(0, 1), 0)
	case "B":
		s.row = min(s.row+arg(0, 1), s.rows-1)
	case "C":
		s.col = min(s.col+arg(0, 1), s.cols-1)
	case "D":
		s.col = max(s.col-arg(0, 1), 0)
	case "G":
		s.col = min(arg(0, 1), s.cols) - 1
	case "d":
		s.row = min(arg(0, 1), s.rows) - 1
	case "X":
		s.erase(s.row, s.col, s.col+arg(0, 1))
	case "K":
		switch arg(0, 0) {
		case 0:
			s.erase(s.row, s.col, s.cols)
		case 1:
			s.erase(s.row, 0, s.col+1)
		default:
			s.erase(s.row, 0, s.cols)
		}
	case "J":
		switch arg(0, 0) {
		case 0:
			s.erase(s.row, s.col, s.cols)
			for r := s.row + 1; r < s.rows; r++ {
				s.erase(r, 0, s.cols)
			}
		case 2, 3:
			for r := range s.rows {
				s.erase(r, 0, s.cols)
			}
		}
	}
}

func (s *termScreen) sgr(params string) {
	parts := strings.Split(params, ";")
	fg, bold := "", false
	for name := range strings.SplitSeq(s.style, " ") {
		switch {
		case name == "bold":
			bold = true
		case name != "":
			fg = name
		}
	}
	for i := 0; i < len(parts); i++ {
		switch p := parts[i]; {
		case p == "" || p == "0":
			fg, bold = "", false
		case p == "1":
			bold = true
		case p == "22":
			bold = false
		case p == "39":
			fg = ""
		case p == "38" && i+4 < len(parts) && parts[i+1] == "2":
			fg = "#" + hexByte(parts[i+2]) + hexByte(parts[i+3]) + hexByte(parts[i+4])
			i += 4
		case p == "38" && i+2 < len(parts):
			fg = "color" + parts[i+2]
			i += 2
		case len(p) == 2 && (p[0] == '3' || p[0] == '9'):
			fg = "ansi" + p
		}
	}
	s.style = strings.TrimSpace(fg + map[bool]string{true: " bold"}[bold])
}

func hexByte(dec string) string {
	n, err := strconv.Atoi(dec)
	if err != nil {
		return "??"
	}
	return string("0123456789abcdef"[n>>4&15]) + string("0123456789abcdef"[n&15])
}

func (s *termScreen) feed(raw []byte) {
	var state byte
	for data := string(raw); data != ""; {
		seq, width, n, next := ansi.DecodeSequence(data, state, nil)
		state = next
		data = data[n:]
		if width > 0 {
			s.put(seq, width)
		} else {
			s.control(seq)
		}
	}
}

func (s *termScreen) lines(render func([]termCell) string) string {
	var out []string
	for _, row := range append(append([][]termCell(nil), s.above...), s.cells...) {
		out = append(out, render(row))
	}
	return strings.Trim(strings.Join(out, "\n"), "\n") + "\n"
}

func plainRow(row []termCell) string {
	var b strings.Builder
	for _, c := range row {
		b.WriteString(c.text)
	}
	return strings.TrimRight(b.String(), " ")
}

func styledRow(row []termCell) string {
	var b strings.Builder
	style, gap := "", 0
	for _, c := range row {
		if c.text == " " {
			gap++
			continue
		}
		if c.style != style && style != "" {
			b.WriteString("[/]")
		}
		b.WriteString(strings.Repeat(" ", gap))
		if c.style != style && c.style != "" {
			b.WriteString("[" + c.style + "]")
		}
		style, gap = c.style, 0
		b.WriteString(c.text)
	}
	if style != "" {
		b.WriteString("[/]")
	}
	return b.String()
}

func renderTerminal(raw []byte, cols, rows int) string {
	s := newTermScreen(cols, rows)
	s.feed(raw)
	return s.lines(styledRow)
}

func renderPlain(raw []byte) string {
	s := newTermScreen(termCols, termRows)
	s.feed(raw)
	return s.lines(plainRow)
}

func TestRenderTerminal(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"text and line feeds", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"a carriage return overwrites", "abc\rX\r\n", "Xbc\n"},
		{"erase the line", "\r\x1b[Kold\r\x1b[Knew\r\n", "new\n"},
		{"move up and rewrite", "a\r\nb\r\n\x1b[2Ac\r\n", "c\nb\n"},
		{"erase below", "a\r\nb\r\nc\x1b[2;1H\x1b[J", "a\n"},
		{"wrap at the last column", "0123456789ab", "0123456789\nab\n"},
		{"scroll keeps what left the screen", "1\r\n2\r\n3\r\n4\r\n5", "1\n2\n3\n4\n5\n"},
		{"colour and bold", "\x1b[1;38;2;63;185;80m+\x1b[m \x1b[38;2;63;185;80mok\x1b[0m", "[#3fb950 bold]+[/] [#3fb950]ok[/]\n"},
		{"a mode change is not text", "\x1b[?25lx\x1b[?25h", "x\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := renderTerminal([]byte(tc.raw), 10, 3); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
