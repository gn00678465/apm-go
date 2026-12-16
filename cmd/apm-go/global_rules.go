package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const phase2Hint = "global installs take skills only in this release; agents, rules, prompts, hooks and MCP servers are planned for a later phase"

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

func checkBridgeFlags(cmd *cobra.Command, allowed []string) error {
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
			err = withUsageError(errors.New("--dry-run cannot be used with --global; to check for updates without installing them, run 'apm-go global upgrade --check'"))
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

func checkInstallBridgeArgs(args []string) error {
	if len(args) != 1 {
		return withUsageError(fmt.Errorf("install --global takes exactly one package, got %d", len(args)))
	}
	return nil
}
