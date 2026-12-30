package main

import (
	"fmt"
	"os"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func warnGC(rep globalskill.GCReport) {
	verb := "Removed"
	if rep.DryRun {
		verb = "Would remove"
	}
	for _, o := range rep.Deleted {
		if o.Fault == globalskill.ObjectModified || o.Fault == globalskill.ObjectUnreadable {
			ux.Warn(os.Stdout, "%s %s revision %s with %s content at %s", verb, o.Skill, o.Rev, o.Fault, o.Path)
		}
	}
}

func globalGCCmd(d globalDeps) *cobra.Command {
	var keep int
	var dryRun bool
	cmd := &cobra.Command{
		Use:          "gc",
		Short:        "Delete revisions from the store that nothing uses",
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if keep < 0 {
				return withUsageError(fmt.Errorf("--keep must not be negative, got %d", keep))
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			rep, err := svc.GC(keep, dryRun)
			warnGC(rep)
			if err != nil {
				return err
			}
			verb := "Removed"
			if dryRun {
				verb = "Would remove"
			}
			for _, o := range rep.Deleted {
				ux.Success(os.Stdout, "%s %s revision %s", verb, o.Skill, shortRev(o.Rev))
			}
			for _, l := range rep.Leftover {
				ux.Warn(os.Stdout, "left %s behind; apm-go global doctor --fix removes it", l)
			}
			for _, f := range rep.Failed {
				ux.Error(os.Stdout, "%s revision %s: %v", f.Object.Skill, shortRev(f.Object.Rev), f.Err)
			}
			if len(rep.Deleted) == 0 && len(rep.Failed) == 0 {
				ux.Info(os.Stdout, "Nothing to remove")
			}
			if len(rep.Failed) > 0 {
				return withSilentExitCode(1, fmt.Errorf("%d revision(s) could not be removed", len(rep.Failed)))
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&keep, "keep", globalskill.DefaultKeep, "revisions to keep for each skill besides the active one")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be removed without removing it")
	return cmd
}
