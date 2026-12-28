package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	yamllib "go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/version"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

// buildRootCmd assembles the full apm-go command tree -- extracted from
// main() so a test can build the SAME tree (ticket 13 attempt 2's
// command-level regression test needs a real root.ExecuteC() to reproduce
// cobra's own flag-parse errors, not a re-derivation of them).
func buildRootCmd() *cobra.Command {
	return buildRootCmdWith(defaultGlobalDeps())
}

func buildRootCmdWith(gd globalDeps) *cobra.Command {
	root := &cobra.Command{
		Use:           "apm-go",
		Short:         "Agent Package Manager (Go)",
		Version:       version.Version,
		SilenceErrors: true,
	}

	root.AddCommand(validateCmd())
	root.AddCommand(normalizeCmd())
	root.AddCommand(initCmd())
	root.AddCommand(pluginCmd())
	root.AddCommand(newInstallCmd(gd))
	root.AddCommand(newUpdateCmd(gd))
	root.AddCommand(newUninstallCmd(gd))
	root.AddCommand(globalCmd(gd))
	root.AddCommand(depsCmd())
	root.AddCommand(auditCmd())
	root.AddCommand(experimentalCmd())
	root.AddCommand(marketplaceCmd())
	root.AddCommand(packCmd())
	root.AddCommand(compileCmd())
	root.AddCommand(doctorCmd())
	root.AddCommand(searchCmd())
	root.AddCommand(selfUpdateCmd())
	applyUsageRules(root)
	return root
}

func renderRootError(cmd *cobra.Command, err error) int {
	reason := gitops.SanitizeMessage(err.Error())
	switch {
	case isSilentExit(err):
	case isUsageError(err):
		var ec *exitCodeError
		if errors.As(err, &ec) && ec.cmd != nil {
			cmd = ec.cmd
		}
		cmd.InitDefaultHelpFlag()
		fmt.Fprintf(os.Stderr, "Usage: %s\nTry '%s --help' for help.\n\nError: %s\n", cmd.UseLine(), cmd.CommandPath(), onOneLine(reason))
	case jsonRequested(cmd):
		ux.SetConsoleStderr(true)
		defer ux.SetConsoleStderr(false)
		if werr := emitJSONFailure(os.Stdout, cmd, reason); werr != nil {
			reason += "\n" + werr.Error()
		}
		ux.Error(os.Stderr, "%s", reason)
	case isStderrError(err):
		fmt.Fprintf(os.Stderr, "Error: %s\n", reason)
	case errors.As(err, new(*writeFailures)):
		first, rest, _ := strings.Cut(reason, "\n")
		ux.Error(os.Stderr, "%s", first)
		ux.Plain(os.Stdout, "%s", rest)
	default:
		ux.Error(os.Stderr, "%s", reason)
	}
	return exitCodeOf(err)
}

func onOneLine(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 || unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			quoted := strconv.Quote(s[:n])
			b.WriteString(quoted[1 : len(quoted)-1])
		} else {
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String()
}

func main() {
	ux.Init()
	ux.SetTextFilter(gitops.SanitizeMessage)
	gitops.RememberArguments(append(os.Args[1:], os.Getenv("MCP_REGISTRY_URL"))...)
	root := buildRootCmd()
	os.Exit(runUntilInterrupted(func() (*cobra.Command, error) { return executeRoot(root, os.Args[1:]) }))
}

func validateCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "validate <file>",
		Short:        "Validate a YAML file against the OpenAPM safe subset and manifest schema",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			node, err := yamlcore.SafeLoad(data)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}

			if node.Kind != yamllib.DocumentNode || len(node.Content) == 0 {
				return fmt.Errorf("%s: invalid YAML document", args[0])
			}
			root := node.Content[0]

			if root.Kind != yamllib.MappingNode {
				return fmt.Errorf("%s: top-level must be a YAML mapping", args[0])
			}

			if manifest.NodeHasKey(root, "lockfile_version") {
				return nil
			}

			m, diags, err := manifest.ParseManifest(node)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			if err := checkMarketplaceDeclarations(m); err != nil {
				return err
			}
			if err := gitops.Stopped(); err != nil {
				return err
			}
			if len(diags) > 0 {
				ux.Warn(os.Stderr, "%d diagnostic(s) found in %s", len(diags), args[0])
				items := make([]ux.Item, len(diags))
				for i, d := range diags {
					items[i] = ux.Item{Text: d.Message}
				}
				ux.List(os.Stderr, items)
			}
			return nil
		},
	}
}

func normalizeCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "normalize <file>",
		Short:        "Parse and re-emit a YAML file (round-trip)",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			node, err := yamlcore.SafeLoad(data)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			out, err := yamlcore.SafeDump(node)
			if err != nil {
				return fmt.Errorf("dump: %w", err)
			}
			if err := gitops.Stopped(); err != nil {
				return err
			}
			_, err = os.Stdout.Write(out)
			return err
		},
	}
}

// initCmd is defined in init.go
