package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/compile"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

func compileCmd() *cobra.Command {
	var targetFlag string
	cmd := &cobra.Command{
		Use:   "compile",
		Short: "Compile installed instructions into a project AGENTS.md",
		Long: "Compile installed instructions into a project AGENTS.md. For the claude target it also creates a CLAUDE.md that imports AGENTS.md.\n\n" +
			"An AGENTS.md or CLAUDE.md you wrote yourself is kept, with a warning that says what to do.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCompile(targetFlag, ".")
		},
	}
	cmd.Flags().StringVarP(&targetFlag, "target", "t", "",
		"target(s) to compile for, comma-separated ("+strings.Join(compile.TargetNames, ", ")+")")
	return cmd
}

func runCompile(targetFlag, projectDir string) error {
	m, diags, err := loadCompileManifest(projectDir)
	if err != nil {
		return err
	}

	lock, lockErr := compile.ReadLockfile(projectDir)
	if !compile.HasCompilableContent(projectDir, lock) {
		manifest.PrintWarnings(diags)
		warnUnreadableLock(os.Stdout, projectDir, lockErr)
		return withExitCode(1, errors.New("No instruction files found in .apm/ directory"))
	}

	targets, err := compileTargets(targetFlag, m.Target, projectDir)
	if err != nil {
		if !isUsageError(err) {
			manifest.PrintWarnings(diags)
			warnUnreadableLock(os.Stdout, projectDir, lockErr)
		}
		return err
	}

	manifest.PrintWarnings(diags)
	warnUnreadableLock(os.Stdout, projectDir, lockErr)
	result, err := compile.Run(projectDir, m, lock, gitops.BeginWrite)
	if err != nil {
		return fmt.Errorf("compile: %w", err)
	}
	var claude compile.ClaudeMD
	var claudeErr error
	if slices.Contains(targets, "claude") {
		claude, claudeErr = compile.WriteClaudeMD(projectDir, gitops.BeginWrite)
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	for _, s := range result.Skipped {
		ux.Warn(os.Stdout, "Skipping %s: %v", s.RelPath, s.Err)
	}
	switch {
	case result.Kept != nil:
		warnKeptRootFile(result.Kept)
	case result.Wrote:
		// R12e: surface the compiled sources (Result.Sources, read-only
		// data the collect pass already had). Instruction counts are small
		// (single digits typically), so the list prints by default like
		// Python's compile does -- no --verbose gate needed here.
		if len(result.Sources) > 0 {
			items := make([]ux.Item, len(result.Sources))
			for i, src := range result.Sources {
				items[i] = ux.Item{Text: src}
			}
			ux.List(os.Stdout, items)
		}
		// Oracle commands/compile/cli.py:415 and :444 use
		// logger.success(..., symbol="check") for completed writes.
		ux.Check(os.Stdout, "Compiled %d instruction(s) to %s", result.InstructionCount, result.Path)
	case !claude.Wrote && claudeErr == nil:
		ux.Info(os.Stdout, "No changes detected; preserving existing AGENTS.md for idempotency")
	}
	warnPrivateRootFile(result.Private)
	switch {
	case claudeErr != nil:
		return fmt.Errorf("compile: %w", claudeErr)
	case claude.Wrote:
		ux.Check(os.Stdout, "Created CLAUDE.md, which imports AGENTS.md")
	case claude.Kept != nil:
		warnKeptRootFile(claude.Kept)
	case claude.MissingImport:
		ux.Warn(os.Stdout, "CLAUDE.md is your own file and does not import AGENTS.md, so Claude Code does not read AGENTS.md. Add a line '@AGENTS.md' to CLAUDE.md.")
	}
	warnPrivateRootFile(claude.Private)
	return nil
}

func compileTargets(targetFlag string, manifestTargets []string, projectDir string) ([]string, error) {
	available := strings.Join(compile.TargetNames, ", ")
	if _, err := deploy.SplitTargetFlag(targetFlag); err != nil {
		return nil, usageErrorf("%w; compile takes %s", err, available)
	}
	resolved, _ := deploy.ResolveTargets(targetFlag, manifestTargets, projectDir)
	if targets := compile.FilterTargets(resolved); len(targets) > 0 {
		return targets, nil
	}
	named := strings.Join(manifestTargets, ", ")
	if targetFlag != "" {
		named = targetFlag
	}
	if named != "" {
		return nil, withExitCode(2, fmt.Errorf("compile writes nothing for target(s) %s; it compiles for %s", named, available))
	}
	return nil, withExitCode(2, fmt.Errorf("no target to compile for; pass --target <name> or add a targets: field to apm.yml, with one of %s", available))
}

func warnPrivateRootFile(private *compile.PrivateFile) {
	if private != nil {
		ux.Warn(os.Stdout, "%s can be read by its owner alone, and its permissions could not be changed: %v. To let others read it, run 'chmod %o %s'.", private.Name, private.Err, private.Mode, private.Name)
	}
}

func warnKeptRootFile(kept *compile.KeptFile) {
	switch kept.Reason {
	case compile.KeptSymlink:
		ux.Warn(os.Stdout, "%s is a symlink, so it is kept and not overwritten. To have it generated, delete the symlink and run 'apm-go compile' again.", kept.Name)
	case compile.KeptUnreadable:
		ux.Warn(os.Stdout, "%s cannot be read, so it is kept and not overwritten: %v. Make it readable or delete it, then run 'apm-go compile' again.", kept.Name, kept.Err)
	default:
		ux.Warn(os.Stdout, "%s has no 'Generated by APM CLI' line, so it is kept as your own file. To have it generated, move its content to a *.instructions.md file in .apm/instructions/, delete %s and run 'apm-go compile' again.", kept.Name, kept.Name)
	}
}

func loadCompileManifest(projectDir string) (*manifest.Manifest, []manifest.Diagnostic, error) {
	data, err := os.ReadFile(filepath.Join(projectDir, "apm.yml"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, withExitCode(1, errors.New("Not an APM project - no apm.yml found"))
		}
		return nil, nil, fmt.Errorf("read apm.yml: %w", err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse apm.yml: %w", err)
	}
	m, diags, err := manifest.ParseManifestQuietly(node)
	if err != nil {
		return nil, nil, fmt.Errorf("parse apm.yml: %w", err)
	}
	if err := checkMarketplaceDeclarations(m); err != nil {
		return nil, nil, err
	}
	return m, diags, nil
}
