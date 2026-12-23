package ux

import (
	"fmt"
	"io"
	"os"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Status styles for the message severities. Each uses the shared narrow ASCII
// symbol set from colors.go.
var (
	successStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(ColorSuccess))
	infoStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color(ColorBrand))
	warnStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color(ColorWarning))
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color(ColorError))
)

// Success prints a centered width-3 success record to w.
func Success(w io.Writer, format string, a ...any) {
	printLine(OutputSuccess, w, successStyle, SymbolSuccess, format, a...)
}

// Progress prints a centered width-3 progress record to w.
func Progress(w io.Writer, format string, a ...any) {
	printLine(OutputProgress, w, infoStyle, SymbolProgress, format, a...)
}

// Hint prints a centered width-3 informational record to w.
func Hint(w io.Writer, format string, a ...any) {
	printLine(OutputInfo, w, infoStyle, SymbolInfo, format, a...)
}

// Sparkle prints a success record. It remains a semantic alias for callers
// whose source operation is a completion event.
func Sparkle(w io.Writer, format string, a ...any) {
	printLine(OutputSuccess, w, successStyle, SymbolSuccess, format, a...)
}

// Check prints a success record for a completed check.
func Check(w io.Writer, format string, a ...any) {
	printLine(OutputSuccess, w, successStyle, SymbolSuccess, format, a...)
}

// Info prints a centered width-3 informational record to w.
func Info(w io.Writer, format string, a ...any) {
	printLine(OutputInfo, w, infoStyle, SymbolInfo, format, a...)
}

// Running prints a centered width-3 progress record to w.
func Running(w io.Writer, format string, a ...any) {
	printLine(OutputProgress, w, infoStyle, SymbolProgress, format, a...)
}

// Warn prints a centered width-3 warning record to w.
func Warn(w io.Writer, format string, a ...any) {
	printLine(OutputWarn, w, warnStyle, SymbolWarn, format, a...)
}

// Error prints a centered width-3 error record to w.
func Error(w io.Writer, format string, a ...any) {
	printLine(OutputError, w, errorStyle, SymbolError, format, a...)
}

// errWriter is the single point where apm-go's error/warning channel is
// decided (ticket 10, decision (A)). Ordinary status records written to the
// process stderr stream are redirected to stdout; a non-process writer, such
// as a test buffer or command-owned output, passes through unchanged.
func errWriter(w io.Writer) io.Writer {
	if w == io.Writer(os.Stderr) && !consoleStderr {
		return os.Stdout
	}
	return w
}

var consoleStderr bool

func SetConsoleStderr(on bool) { consoleStderr = on }

// Plain prints a line with no severity symbol, for callers whose content is
// already a complete table or message row. Routed through lipgloss.Fprintln
// like every other printer so the per-writer colour/TTY policy still applies.
func Plain(w io.Writer, format string, a ...any) {
	emit(OutputPlain, w, clean(fmt.Sprintf(format, a...)))
}

// printLine renders "<symbol><message>" with the symbol centered in a
// fixed-width-3 column (R8: all message symbols share one visual width, so
// multi-line output stays aligned; the centered padding already supplies the
// gap before msg -- no separate " " is added), then writes it via
// lipgloss.Fprintln after applying the channel policy. The writer-specific
// color profile strips colors for pipes and buffers.
func printLine(kind OutputKind, w io.Writer, style lipgloss.Style, symbol, format string, a ...any) {
	emit(kind, errWriter(w), symbolLine(style, symbol, format, a...))
}

// symbolLine is printLine's rendering step: "<symbol><message>" with the
// symbol styled and centered in a width-3 column.
//
// Both halves carry the severity color (2026-08-11 user ruling): a warning
// whose symbol is amber but whose text is default-white reads as an ordinary
// line with a decoration, and severity is the thing worth seeing at a glance.
// Only the symbol is bold, so it still stands out within its own color. Exposed through
// ProgressText/HintText for callers that embed a status record in another
// surface (the clack transcript) instead of printing it to a stream --
// rendering to a string keeps the styling, which a non-TTY buffer written
// through lipgloss.Fprintln would strip.
func symbolLine(style lipgloss.Style, symbol, format string, a ...any) string {
	msg := clean(fmt.Sprintf(format, a...))
	symStyle := style.Bold(true).AlignHorizontal(lipgloss.Center).Width(3)
	return symStyle.Render(symbol) + style.Render(msg)
}

// ProgressText returns Progress's line as a styled string.
func ProgressText(format string, a ...any) string {
	return symbolLine(infoStyle, SymbolProgress, format, a...)
}

// HintText returns Hint's line as a styled string.
func HintText(format string, a ...any) string {
	return symbolLine(infoStyle, SymbolInfo, format, a...)
}

// SuccessAt prints a success record after prefix, for a status row that sits
// inside another block: an indented package header of the install summary
// ("  "), or a row of the MCP server frame ("|  ").
func SuccessAt(w io.Writer, prefix, format string, a ...any) {
	emit(OutputSuccess, errWriter(w), prefix+symbolLine(successStyle, SymbolSuccess, format, a...))
}

// ProgressAt is SuccessAt for a progress record.
func ProgressAt(w io.Writer, prefix, format string, a ...any) {
	emit(OutputProgress, errWriter(w), prefix+symbolLine(infoStyle, SymbolProgress, format, a...))
}

// InfoAt is SuccessAt for an informational record.
func InfoAt(w io.Writer, prefix, format string, a ...any) {
	emit(OutputInfo, errWriter(w), prefix+symbolLine(infoStyle, SymbolInfo, format, a...))
}

// WarnAt is SuccessAt for a warning record.
func WarnAt(w io.Writer, prefix, format string, a ...any) {
	emit(OutputWarn, errWriter(w), prefix+symbolLine(warnStyle, SymbolWarn, format, a...))
}

// ErrorAt is SuccessAt for an error record.
func ErrorAt(w io.Writer, prefix, format string, a ...any) {
	emit(OutputError, errWriter(w), prefix+symbolLine(errorStyle, SymbolError, format, a...))
}

type OutputKind string

const (
	OutputSuccess    OutputKind = "success"
	OutputInfo       OutputKind = "info"
	OutputProgress   OutputKind = "progress"
	OutputWarn       OutputKind = "warn"
	OutputError      OutputKind = "error"
	OutputPlain      OutputKind = "plain"
	OutputTable      OutputKind = "table"
	OutputBulletList OutputKind = "bullet-list"
	OutputList       OutputKind = "list"
	OutputTree       OutputKind = "tree"
	OutputSection    OutputKind = "section"
	OutputBox        OutputKind = "box"
	OutputDiff       OutputKind = "diff"
	OutputPanel      OutputKind = "panel"
	OutputRichTable  OutputKind = "rich-table"
	OutputRichTree   OutputKind = "rich-tree"
)

var outputRecorder func(OutputEvent)

var textFilter func(string) string

func SetTextFilter(filter func(string) string) (restore func()) {
	prev := textFilter
	textFilter = filter
	return func() { textFilter = prev }
}

func clean(text string) string {
	if textFilter == nil {
		return text
	}
	return textFilter(text)
}

func cleanAll(texts []string) []string {
	out := make([]string, len(texts))
	for i, text := range texts {
		out[i] = clean(text)
	}
	return out
}

func cleanRows(rows [][]string) [][]string {
	out := make([][]string, len(rows))
	for i, row := range rows {
		out[i] = cleanAll(row)
	}
	return out
}

func emit(kind OutputKind, w io.Writer, text string) {
	lipgloss.Fprintln(w, text)
	if outputRecorder != nil {
		outputRecorder(OutputEvent{Kind: kind, Stream: streamOf(w), Text: ansi.Strip(text)})
	}
}

func streamOf(w io.Writer) string {
	switch w {
	case io.Writer(os.Stdout):
		return "stdout"
	case io.Writer(os.Stderr):
		return "stderr"
	}
	return "other"
}
