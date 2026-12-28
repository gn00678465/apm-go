package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

type writeFailures struct {
	files []*deploy.WriteError
	after string
}

func (e *writeFailures) Error() string {
	n := len(e.files)
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s could not be written:", n, pluralWord(n, "file", "files"))
	for _, f := range e.files {
		fmt.Fprintf(&b, "\n  - %s: %s", f.Path, withoutPeriod(errors.New(f.Reason())))
	}
	b.WriteString("\n" + e.after)
	return b.String()
}

const (
	othersInstalled      = "The other files are installed. Fix the cause, then run the same command again."
	othersInstalledOther = "The other files are installed. Fix the cause, then run '%s'."
	nothingWritten       = "'apm-go update' would install the other files and end with this error."
)

func othersInstalledBy(targetFlag string) string {
	command := "apm-go install"
	if targets, err := deploy.SplitTargetFlag(targetFlag); err == nil && len(targets) > 0 {
		command += " --target " + strings.Join(targets, ",")
	}
	return fmt.Sprintf(othersInstalledOther, command) + lockfile.InstallInCINote(command)
}

func writeFailuresError(files []*deploy.WriteError, after string) error {
	if len(files) == 0 {
		return nil
	}
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b *deploy.WriteError) int { return strings.Compare(a.Path, b.Path) })
	files = slices.CompactFunc(files, func(a, b *deploy.WriteError) bool { return a.Path == b.Path })
	return &writeFailures{files: files, after: after}
}

func keptPaths(deployed *deploy.DeployResult) map[string]bool {
	kept := rejectedSet(deployed.RejectedPaths)
	for _, w := range deployed.WriteErrors {
		kept[normalizeDeployPath(w.Path)] = true
	}
	for config := range deployed.BlockedHooks {
		kept[config] = true
	}
	return kept
}
