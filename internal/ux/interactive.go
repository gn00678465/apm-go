package ux

import (
	"context"
	"os"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// Option is a single choice for MultiSelect. Selected marks the option as
// pre-selected, which also acts as the default returned when prompting
// isn't possible (see MultiSelect).
type Option struct {
	Label    string
	Value    string
	Selected bool
}

// Field describes a single field of an InputForm group.
type Field struct {
	Key      string
	Label    string
	Default  string
	Password bool
	Validate func(string) error
}

var promptContext = context.Background()

func SetPromptContext(ctx context.Context) (restore func()) {
	prev := promptContext
	promptContext = ctx
	return func() { promptContext = prev }
}

func runUntilCancelled(f *huh.Form) error {
	err := f.RunWithContext(promptContext)
	if promptContext.Err() != nil {
		return huh.ErrUserAborted
	}
	return err
}

// runField executes a huh field. It is a swappable seam so tests can
// exercise field construction (Title/Value/Options/theme wiring) without
// needing a real interactive terminal.
//
// It reproduces huh.Run(field)'s single-field wrapping (NewForm(NewGroup(f))
// with help hidden) but binds output to stderr explicitly: without WithOutput,
// huh's accessible mode (triggered by TERM=dumb) defaults prompts to stdout,
// which would contaminate a command's redirected stdout and appear to hang.
var runField = func(f huh.Field) error {
	return runUntilCancelled(huh.NewForm(huh.NewGroup(f)).
		WithShowHelp(false).
		WithOutput(os.Stderr))
}

// runForm executes a huh form. It is a swappable seam so tests can exercise
// form construction without needing a real interactive terminal.
var runForm = func(f *huh.Form) error {
	return runUntilCancelled(f)
}

// runMultiSelectField executes a huh MultiSelect field with its own form
// wrapping, separate from runField's single-field wrapper. It is a swappable
// seam so tests can exercise field construction without needing a real
// interactive terminal.
//
// R19: runField's WithShowHelp(false) (added for the accessible-output fix)
// also silently disabled MultiSelect's toggle/move/confirm keybinding help
// footer -- MultiSelect alone needs it back, so it gets its own wrapper
// instead of changing runField for every field kind.
//
// showHelp is a parameter rather than a constant because Clack renders the
// same field inside a connecting line that huh's footer cannot be made to join
// (see clackTheme's note on Group.Base); it turns the footer off and puts the
// same keybinding hint in the field's description instead.
//
// WithOutput(os.Stderr) is kept for the same reason as runField (see its
// doc comment): huh's accessible mode (TERM=dumb) defaults prompts to
// stdout otherwise.
var runMultiSelectField = func(f huh.Field, showHelp bool) error {
	return runUntilCancelled(huh.NewForm(huh.NewGroup(f)).
		WithShowHelp(showHelp).
		WithOutput(os.Stderr))
}

// Confirm asks a yes/no question with the given default. When prompting
// isn't possible (non-TTY stdin/stderr, or CI -- see CanPrompt) it returns
// def immediately without prompting.
func Confirm(prompt string, def bool) (bool, error) {
	return confirmWith(Theme(), prompt, def)
}

// confirmWith is Confirm with the theme left to the caller, so Clack can put
// the prompt on its connecting line without restyling every other command's
// confirmations. It is a swappable seam (like runField/runForm above, and
// stdinIsTTY/stderrIsTTY in ux.go) so tests in another package (via
// SetPromptSeamsForTest) can observe or stub the exact field/opts a caller
// builds -- e.g. cmd/apm-go's init needs to assert MultiSelect's Selected
// preselection, which only exists in the opts multiSelectWith receives.
var confirmWith = func(theme huh.Theme, prompt string, def bool) (bool, error) {
	if !CanPrompt() {
		return def, nil
	}

	val := def
	field := huh.NewConfirm().
		Title(clean(prompt)).
		Value(&val).
		// huh defaults buttonAlignment to lipgloss.Center and renders the
		// button row in a box as wide as max(titleWidth, buttonsWidth), so any
		// question longer than "Yes  No" pushes the buttons toward the middle,
		// visually detached from the question (issue #14). Left-align them so
		// they start in the question's own column. This must be chained before
		// WithTheme, which returns the Field interface rather than *Confirm.
		WithButtonAlignment(lipgloss.Left).
		WithTheme(theme)
	err := runField(field)
	return val, err
}

// InputText asks for a single line of text, prefilled with def. When
// prompting isn't possible (see CanPrompt) it returns def immediately
// without prompting.
func InputText(label, def string) (string, error) {
	if !CanPrompt() {
		return def, nil
	}

	val := def
	field := huh.NewInput().
		Title(clean(label)).
		Value(&val).
		WithTheme(Theme())
	err := runField(field)
	return val, err
}

// Password asks for a masked secret value. When prompting isn't possible
// (see CanPrompt) it returns an empty string immediately without prompting.
func Password(label string) (string, error) {
	if !CanPrompt() {
		return "", nil
	}

	var val string
	field := huh.NewInput().
		Title(clean(label)).
		EchoMode(huh.EchoModePassword).
		Value(&val).
		WithTheme(Theme())
	err := runField(field)
	return val, err
}

// MultiSelect lets the user toggle any number of opts (space to toggle).
// When prompting isn't possible (see CanPrompt) it returns the values of
// options pre-marked Selected, without prompting.
func MultiSelect(title string, opts []Option) ([]string, error) {
	return multiSelectWith(Theme(), title, "", true, opts)
}

// multiSelectWith is MultiSelect with the theme, an optional description line
// under the title, and whether to show huh's keybinding footer left to the
// caller; see confirmWith and runMultiSelectField. Swappable seam, see
// confirmWith's doc comment.
var multiSelectWith = func(theme huh.Theme, title, description string, showHelp bool, opts []Option) ([]string, error) {
	if !CanPrompt() {
		var defaults []string
		for _, o := range opts {
			if o.Selected {
				defaults = append(defaults, o.Value)
			}
		}
		return defaults, nil
	}

	huhOpts := make([]huh.Option[string], len(opts))
	for i, o := range opts {
		huhOpts[i] = huh.NewOption(clean(o.Label), o.Value).Selected(o.Selected)
	}

	var selected []string
	// Height covers the title line plus every option, and the description line
	// when there is one, so a long option list (e.g. init's >=5 targets) is
	// shown in full rather than left to the terminal's reported window size
	// (R19).
	height := len(opts) + 1
	field := huh.NewMultiSelect[string]().
		Title(clean(title)).
		Options(huhOpts...).
		Value(&selected)
	if description != "" {
		field = field.Description(clean(description))
		height++
	}
	err := runMultiSelectField(field.Height(height).WithTheme(theme), showHelp)
	return selected, err
}

// InputForm renders every field of fields in a single huh Group -- all
// fields are visible at once and the user can move back and forth between
// them with Tab/Shift+Tab before submitting. This replaces calling
// InputText N times (which only shows one field at a time and can't revisit
// an earlier answer). When prompting isn't possible (see CanPrompt) it
// returns each field's Default without prompting.
func InputForm(title string, fields []Field) (map[string]string, error) {
	return inputFormWith(Theme(), title, true, fields)
}

// inputFormWith is InputForm with the theme and huh's keybinding footer left
// to the caller; see confirmWith and runMultiSelectField. Swappable seam,
// see confirmWith's doc comment.
var inputFormWith = func(theme huh.Theme, title string, showHelp bool, fields []Field) (map[string]string, error) {
	values := make(map[string]string, len(fields))

	if !CanPrompt() {
		for _, f := range fields {
			values[f.Key] = f.Default
		}
		return values, nil
	}

	holders := make([]*string, len(fields))
	huhFields := make([]huh.Field, len(fields))
	for i, f := range fields {
		val := f.Default
		holders[i] = &val

		input := huh.NewInput().
			Title(clean(f.Label)).
			EchoMode(echoMode(f.Password)).
			Value(&val)
		if f.Validate != nil {
			input = input.Validate(f.Validate)
		}
		huhFields[i] = input.WithTheme(theme)
	}

	group := huh.NewGroup(huhFields...)
	if title != "" {
		group = group.Title(clean(title))
	}
	form := huh.NewForm(group).WithTheme(theme).WithShowHelp(showHelp).WithOutput(os.Stderr)
	if err := runForm(form); err != nil {
		return nil, err
	}

	for i, f := range fields {
		values[f.Key] = *holders[i]
	}
	return values, nil
}

// echoMode maps the Field.Password flag onto huh's echo mode; Input.Password
// is deprecated in huh v2 in favour of EchoMode.
func echoMode(password bool) huh.EchoMode {
	if password {
		return huh.EchoModePassword
	}
	return huh.EchoModeNormal
}
