package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
)

// bootstrapProjectName is the name of an apm.yml an install creates: the
// directory's name, or my-project when that name is not one a project can
// have (core/project_name.py:3-19).
func bootstrapProjectName(candidate string) string {
	if strings.TrimSpace(candidate) == "" || strings.ContainsAny(candidate, `/\`) || candidate == ".." {
		return "my-project"
	}
	return candidate
}

func newManifestBytes(name string, targets []string) ([]byte, error) {
	node := buildManifestNode(manifestSpec{
		Name:        name,
		Version:     "1.0.0",
		Description: "APM project for " + name,
		Author:      manifest.DetectAuthor(),
		Targets:     targets,
	})
	out, err := yamlcore.SafeDumpManifest(node)
	if err != nil {
		return nil, fmt.Errorf("serialize apm.yml: %w", err)
	}
	reloaded, err := yamlcore.SafeLoad(out)
	if err != nil {
		return nil, fmt.Errorf("generated apm.yml is invalid: %w", err)
	}
	if _, _, err := manifest.ParseManifest(reloaded); err != nil {
		return nil, fmt.Errorf("generated apm.yml fails validation: %w", err)
	}
	return out, nil
}

func manifestOwnerName() string {
	dir, err := os.Getwd()
	if err != nil {
		return bootstrapProjectName("")
	}
	return bootstrapProjectName(filepath.Base(dir))
}

// createInstallManifest writes the apm.yml that `install <pkg>` creates when
// there is none, with the --target value, and prints the Oracle's two lines
// (commands/install.py:1478-1498, install/manifest_helpers.py:79-98).
func createInstallManifest(targetFlag string) ([]byte, error) {
	targets := manifestTargetsFromTargetFlag(targetFlag)
	out, err := newManifestBytes(manifestOwnerName(), targets)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile("apm.yml", out, 0644); err != nil {
		return nil, fmt.Errorf("write apm.yml: %w", err)
	}
	display := "apm.yml"
	ux.Success(os.Stdout, "Created %s", display)
	if len(targets) > 0 {
		ux.Info(os.Stdout, "Targets set: %s (persisted to %s)", strings.Join(targets, ", "), display)
	}
	return out, nil
}

// removeCreatedManifest removes the apm.yml a failed install created, so the
// failure leaves the directory as it was (install/transaction.py:37-72).
func removeCreatedManifest() {
	if err := os.Remove("apm.yml"); err != nil {
		if !os.IsNotExist(err) {
			ux.Warn(os.Stdout, "Failed to remove apm.yml created by this install. Delete apm.yml manually before retrying.")
		}
		return
	}
	if gitops.Interrupted() == nil {
		ux.Info(os.Stdout, "Removed apm.yml created by the failed install.")
	}
}

// restoreManifest writes back the apm.yml a failed install changed, as the
// Oracle's install transaction restores it (install/transaction.py:61-70). An
// apm.yml with the bytes it had, or one there was none of, is left alone.
func restoreManifest(before []byte) {
	if before == nil {
		return
	}
	if now, err := os.ReadFile("apm.yml"); err == nil && bytes.Equal(now, before) {
		return
	}
	if err := writeProjectManifest(before); err != nil {
		ux.Warn(os.Stdout, "Failed to restore apm.yml. Inspect apm.yml before retrying.")
		return
	}
	if gitops.Interrupted() == nil {
		ux.Info(os.Stdout, "apm.yml restored to its previous state.")
	}
}

// errNoManifest is an install with no package and no apm.yml: the Oracle's
// lines (commands/install.py:1500-1507) with apm-go in the hints.
func errNoManifest() error {
	ux.Error(os.Stdout, "No apm.yml found")
	ux.Info(os.Stdout, "Run 'apm-go init' to create one, or:")
	ux.Info(os.Stdout, "  apm-go install <org/repo> to auto-create + install")
	return withSilentExitCode(1, errors.New("no apm.yml found"))
}

// oracleInstallAllTargets is what the Oracle's `--target all` selects for
// install, expand_all("install") (core/target_catalog.py:276-288), before
// manifestTargetsFromTargetFlag maps each name.
var oracleInstallAllTargets = []string{
	"claude", "codex", "cursor", "gemini", "grok-build", "kiro", "opencode", "vscode", "windsurf",
}

// manifestTargetsFromTargetFlag is the targets: list an install that creates
// apm.yml writes for its --target value, the Oracle's
// manifest_targets_from_target_option (core/target_detection.py:481-499).
// It reads the raw tokens, not deploy.SplitTargetFlag's: an alias that is
// not one of copilot's runtimes (agy) is not written, as in the Oracle.
func manifestTargetsFromTargetFlag(flag string) []string {
	var out []string
	add := func(name string) {
		switch name {
		case "vscode", "agents":
			name = "copilot"
		}
		if slices.Contains(oracleManifestTargetNames, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, part := range strings.Split(flag, ",") {
		token := strings.TrimSpace(part)
		if token == "all" {
			for _, name := range oracleInstallAllTargets {
				add(name)
			}
			continue
		}
		add(token)
	}
	slices.Sort(out)
	return out
}
