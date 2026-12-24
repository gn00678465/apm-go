package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/apm-go/apm/internal/ux"
)

type exitCodeError struct {
	code   int
	err    error
	silent bool
	usage  bool
	stderr bool
	cmd    *cobra.Command
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }

func withExitCode(code int, err error) error {
	if err == nil {
		return nil
	}
	return &exitCodeError{code: code, err: err}
}

func withSilentExitCode(code int, err error) error {
	if err == nil {
		return nil
	}
	return &exitCodeError{code: code, err: err, silent: true}
}

func isSilentExit(err error) bool {
	var ec *exitCodeError
	return errors.As(err, &ec) && ec.silent
}

func withUsageError(err error) error {
	return withUsageErrorOf(nil, err)
}

func withUsageErrorOf(cmd *cobra.Command, err error) error {
	if err == nil || isUsageError(err) {
		return err
	}
	return &exitCodeError{code: 2, err: err, usage: true, cmd: cmd}
}

func usageErrorf(format string, args ...any) error {
	return withUsageError(fmt.Errorf(format, args...))
}

func frozenConflict(fromFlag bool, err error) error {
	if fromFlag {
		return withUsageError(err)
	}
	return err
}

func withStderrError(err error) error {
	if err == nil {
		return nil
	}
	return &exitCodeError{code: 1, err: err, stderr: true}
}

func isStderrError(err error) bool {
	var ec *exitCodeError
	return errors.As(err, &ec) && ec.stderr
}

func isUsageError(err error) bool {
	var ec *exitCodeError
	return errors.As(err, &ec) && ec.usage
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ec *exitCodeError
	if errors.As(err, &ec) {
		return ec.code
	}
	return 1
}

const groupAnnotation = "apm-go/group"

func applyUsageRules(root *cobra.Command) {
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	root.SilenceUsage = true
	root.SetUsageTemplate(strings.Replace(root.UsageTemplate(), "{{if .Runnable}}",
		`{{if and .Runnable (not (index .Annotations "`+groupAnnotation+`"))}}`, 1))
	for _, c := range root.Commands() {
		applyUsageRule(c)
		if c.Name() == "help" {
			c.Run, c.RunE = nil, runHelp
			c.Args = cobra.ArbitraryArgs
		}
	}
	setGroup(root)
	usageFlagErrors(root)
}

func applyUsageRule(c *cobra.Command) {
	for _, sub := range c.Commands() {
		applyUsageRule(sub)
	}
	usageFlagErrors(c)
	if c.HasSubCommands() && !c.Runnable() {
		setGroup(c)
		return
	}
	check := c.Args
	switch {
	case check == nil && c.HasSubCommands():
		check = cobra.ArbitraryArgs
	case check == nil:
		check = cobra.NoArgs
	}
	c.Args = func(c *cobra.Command, args []string) error {
		if err := check(c, args); err != nil {
			return withUsageError(err)
		}
		return withUsageError(c.ValidateFlagGroups())
	}
	if run := c.RunE; run != nil && c.Flags().Lookup("json") != nil {
		c.RunE = func(c *cobra.Command, args []string) error {
			if jsonRequested(c) {
				ux.SetConsoleStderr(true)
				defer ux.SetConsoleStderr(false)
			}
			return run(c, args)
		}
	}
}

func usageFlagErrors(c *cobra.Command) {
	flagError := c.FlagErrorFunc()
	c.SetFlagErrorFunc(func(c *cobra.Command, err error) error { return withUsageError(flagError(c, err)) })
}

func setGroup(c *cobra.Command) {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[groupAnnotation] = "true"
	c.Args = cobra.ArbitraryArgs
	c.RunE = runGroup
}

func runGroup(c *cobra.Command, args []string) error {
	switch {
	case len(args) > 0:
		return withUsageError(unknownCommand(c, args[0]))
	case !c.HasParent():
		return c.Help()
	}
	fmt.Fprint(os.Stderr, c.UsageString())
	return withSilentExitCode(2, errors.New("missing command"))
}

func runHelp(c *cobra.Command, args []string) error {
	topic, rest, err := c.Root().Find(args)
	if err != nil {
		return withUsageError(err)
	}
	if len(rest) > 0 {
		return withUsageErrorOf(topic, unknownCommand(topic, rest[0]))
	}
	topic.InitDefaultHelpFlag()
	topic.InitDefaultVersionFlag()
	return topic.Help()
}

func unknownCommand(c *cobra.Command, name string) error {
	hint := ""
	if c.SuggestionsMinimumDistance <= 0 {
		c.SuggestionsMinimumDistance = 2
	}
	if near := c.SuggestionsFor(name); len(near) > 0 {
		hint = fmt.Sprintf("; did you mean %s?", quoteJoin(near))
	}
	return fmt.Errorf("unknown command %q for %q%s", name, c.CommandPath(), hint)
}

func jsonRequested(c *cobra.Command) bool {
	f := c.Flags().Lookup("json")
	return f != nil && f.Value.String() == "true"
}
