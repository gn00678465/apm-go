package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const phase2Hint = "global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2"

type globalSourceFlags struct {
	link       bool
	registry   bool
	version    string
	versionSet bool
}

func checkGlobalSourceFlags(f globalSourceFlags) error {
	switch {
	case f.versionSet && !f.registry:
		return withUsageError(errors.New("--version needs --registry"))
	case f.versionSet && strings.TrimSpace(f.version) == "":
		return withUsageError(errors.New("--version cannot be empty"))
	case f.link && f.registry:
		return withUsageError(errors.New("--link and --registry cannot be used together"))
	}
	return nil
}

func installBridgeFlags() []string { return []string{"global", "target", "force"} }

func updateBridgeFlags() []string { return []string{"global"} }

func uninstallBridgeFlags() []string { return []string{"global"} }

func checkBridgeFlags(cmd *cobra.Command, allowed, args []string) error {
	var refused []string
	var err error
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if err != nil || slices.Contains(allowed, f.Name) {
			return
		}
		switch {
		case cmd.Name() == "install" && f.Name == "mcp":
			err = withUsageError(fmt.Errorf("--mcp cannot be used with --global: %s; nothing was changed", phase2Hint))
		case cmd.Name() == "update" && f.Name == "dry-run":
			err = withUsageError(fmt.Errorf("--dry-run cannot be used with --global; to check for updates without installing them, run '%s'", upgradeCheckHint(args)))
		default:
			refused = append(refused, "--"+f.Name)
		}
	})
	if err != nil {
		return err
	}
	if len(refused) > 0 {
		return withUsageError(fmt.Errorf("%s cannot be used with --global", strings.Join(refused, ", ")))
	}
	return nil
}

func upgradeCheckHint(args []string) string {
	switch {
	case len(args) == 0:
		return "apm-go global upgrade --check --all"
	case len(args) == 1:
		if id, err := globalskill.ParseSkillID(args[0]); err == nil {
			return "apm-go global upgrade --check " + string(id)
		}
	}
	return "apm-go global upgrade --check <id>' with an id 'apm-go global list' prints, or 'apm-go global upgrade --check --all"
}

func bridgeRequested(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup("global")
	return f != nil && f.Changed && f.Value.String() == "true"
}

func bridgeUsageError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	cmd.SilenceUsage = true
	return withUsageError(err)
}

func bridgeArgs(allowed []string, count func([]string) error, project cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if !bridgeRequested(cmd) {
			if project == nil {
				return nil
			}
			return project(cmd, args)
		}
		if err := checkBridgeFlags(cmd, allowed, args); err != nil {
			return bridgeUsageError(cmd, err)
		}
		return bridgeUsageError(cmd, count(args))
	}
}

func bridgeFlagErrors(cmd *cobra.Command) {
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		if bridgeRequested(c) {
			return bridgeUsageError(c, err)
		}
		return err
	})
}

func installBridgeArgs(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("install --global takes exactly one package, got %d", len(args))
	}
	return nil
}

func updateBridgeArgs(args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("update --global takes at most one skill or source, got %d", len(args))
	}
	return nil
}

func uninstallBridgeArgs(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("uninstall --global takes exactly one skill or source, got %d", len(args))
	}
	return nil
}
