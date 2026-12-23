package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/compile"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

// compileCmd implements apm-go's minimal agents-family subset of the Python
// oracle's `apm compile`: it compiles local + dependency *.instructions.md
// primitives into a single project-root AGENTS.md for antigravity/codex/
// opencode.
//
// Deviation from the Oracle (issue #50 ruling R11): apm-go writes the root
// AGENTS.md only. The Oracle's default mode places an instruction that has
// an applyTo pattern in the AGENTS.md of the directory holding the matching
// files (src/AGENTS.md); apm-go keeps such an instruction in the root file,
// under the section heading and body format the Oracle gives it there. The
// root file otherwise has the Oracle's default-mode form.
//
// v1 僅提供 -t/--target；以下旗標不在此版本範圍內：
// --dry-run/--watch/--validate/--root/--clean/--single-agents/--no-links/--no-constitution。
func compileCmd() *cobra.Command {
	var targetFlag string
	cmd := &cobra.Command{
		Use:          "compile",
		Short:        "Compile installed instructions into a project AGENTS.md",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCompile(targetFlag, ".")
		},
	}
	cmd.Flags().StringVarP(&targetFlag, "target", "t", "",
		"explicit agents-family target(s) to compile for, comma-separated (antigravity, codex, opencode)")
	return cmd
}

func runCompile(targetFlag, projectDir string) error {
	m, diags, err := loadCompileManifest(projectDir)
	if err != nil {
		return err
	}

	// The returned error is the one report of each failure below:
	// renderRootError prints it (issue #50 ruling R15).
	if !compile.HasCompilableContent(projectDir) {
		manifest.PrintWarnings(diags)
		return withExitCode(1, errors.New("No instruction files found in .apm/ directory"))
	}

	resolved, _ := deploy.ResolveTargets(targetFlag, m.Target, projectDir)
	agentsTargets := compile.FilterAgentsFamily(resolved)
	if len(agentsTargets) == 0 {
		_, unknown := deploy.SplitTargetFlag(targetFlag)
		label := "none"
		if len(resolved) > 0 {
			label = strings.Join(resolved, ",")
		}
		failure := fmt.Errorf("compile for target(s) %s not implemented in apm-go yet", label)
		if unknown != nil {
			return withUsageError(failure)
		}
		manifest.PrintWarnings(diags)
		return withExitCode(2, failure)
	}

	manifest.PrintWarnings(diags)
	result, err := compile.Run(projectDir, m)
	if err != nil {
		return fmt.Errorf("compile: %w", err)
	}
	for _, s := range result.Skipped {
		ux.Warn(os.Stdout, "Skipping %s: %v", s.RelPath, s.Err)
	}
	if result.Wrote {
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
	} else {
		ux.Info(os.Stdout, "No changes detected; preserving existing AGENTS.md for idempotency")
	}
	return nil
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
	return m, diags, nil
}
