package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalUpgradeCmd(d globalDeps) *cobra.Command {
	var all, check bool
	cmd := &cobra.Command{
		Use:   "upgrade [skill...]",
		Short: "Fetch the newest revision of skills and project it",
		Long: `Fetch the newest revision of skills and project it.

An upgrade stores a new revision next to the old ones, which stay for
rollback. When the stored content of the revision it fetches was changed on
disk, it puts the fetched content in its place, which deletes the changes made
there, also those made through a link in a skills directory. With --check it
only asks the source for its newest revision and records it in state.json.`,
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case all && len(args) > 0:
				return withUsageError(errors.New("--all takes no skill names"))
			case !all && len(args) == 0:
				return withUsageError(errors.New("name a skill or use --all"))
			}
			ids := make([]globalskill.SkillID, 0, len(args))
			for _, a := range args {
				id, err := parseGlobalSkillID(a)
				if err != nil {
					return err
				}
				ids = append(ids, id)
			}
			return runGlobalUpgrade(d, globalskill.UpgradeRequest{Skills: ids, All: all, Check: check})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "upgrade every installed skill")
	cmd.Flags().BoolVar(&check, "check", false, "only check the sources for a newer revision; projects nothing")
	return cmd
}

func runGlobalUpgrade(d globalDeps, req globalskill.UpgradeRequest) error {
	svc, err := d.service()
	if err != nil {
		return err
	}
	res, err := svc.Upgrade(req)
	if err := gitops.Stopped(); err != nil {
		return err
	}
	printGlobalWarnings(res.Warnings)
	failed := 0
	for _, u := range res.Skills {
		failed += printSkillUpgrade(u, req.Check)
	}
	if err != nil {
		return err
	}
	if req.All && len(res.Skills) == 0 {
		ux.Info(os.Stdout, "No global skills installed")
	}
	if failed > 0 {
		return withSilentExitCode(1, fmt.Errorf("%d skill(s) were not upgraded", failed))
	}
	return nil
}

func printSkillUpgrade(u globalskill.SkillUpgrade, check bool) int {
	switch {
	case u.Skipped != "":
		ux.Info(os.Stdout, "%s: skipped (%s)", u.ID, u.Skipped)
		return 0
	case u.Err != nil:
		ux.Error(os.Stdout, "%s: %v", u.ID, u.Err)
		return 1
	case check && u.UpdateStatus == globalskill.UpdateAvailable:
		ux.Info(os.Stdout, "%s: update available (%s)", u.ID, u.Remote)
		return 0
	case check:
		ux.Success(os.Stdout, "%s: up to date (%s)", u.ID, u.Remote)
		return 0
	case u.From == u.To && u.Replaced != "":
		ux.Success(os.Stdout, "%s: stored %s again", u.ID, shortRev(u.To))
	case u.From == u.To:
		ux.Success(os.Stdout, "%s: already at %s", u.ID, shortRev(u.To))
	default:
		ux.Success(os.Stdout, "%s: %s -> %s", u.ID, shortRev(u.From), shortRev(u.To))
	}
	printReplaced(u.ID, u.Replaced)
	if n := printReconcile(u.Reconcile); n > 0 {
		ux.Error(os.Stdout, "%s: %d target(s) were not updated; run 'apm-go global doctor'", u.ID, n)
		return 1
	}
	return 0
}
