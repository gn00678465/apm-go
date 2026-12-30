package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type globalDeps struct {
	home       func() (string, error)
	newService func(home string) (globalskill.Service, error)
}

func defaultGlobalDeps() globalDeps {
	return globalDeps{home: os.UserHomeDir, newService: globalskill.NewService}
}

func (d globalDeps) homeDir() (string, error) {
	home, err := d.home()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return home, nil
}

func (d globalDeps) service() (globalskill.Service, error) {
	home, err := d.homeDir()
	if err != nil {
		return globalskill.Service{}, err
	}
	svc, err := d.newService(home)
	svc.WarnUnreadable = func(p string) { ux.Warn(os.Stdout, "cannot read %s; --force will remove it", p) }
	return svc, err
}

func globalCmd(d globalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "global",
		Short: "Manage skills installed for every project under ~/.apm/global",
		Long: `Manage skills installed for every project.

A global skill is stored once under ~/.apm/global and projected into the
skills directory of each target: ~/.claude/skills, ~/.codex/skills and
~/.gemini/config/skills. ~/.agents/skills is read, never written.`,
		RunE: runGroup,
	}
	cmd.AddCommand(
		globalInstallCmd(d),
		globalUpgradeCmd(d),
		globalRollbackCmd(d),
		globalEnableCmd(d),
		globalDisableCmd(d),
		globalGroupCmd(d),
		globalUninstallCmd(d),
		globalListCmd(d),
		globalDoctorCmd(d),
		globalGCCmd(d),
	)
	return cmd
}

type oneValue struct {
	p   *string
	set bool
}

func (v *oneValue) String() string { return *v.p }

func (v *oneValue) Type() string { return "string" }

func (v *oneValue) Set(s string) error {
	if v.set {
		return errors.New("given more than once; it takes one value")
	}
	v.set, *v.p = true, s
	return nil
}

func oneStringVar(cmd *cobra.Command, p *string, name, short, usage string) {
	cmd.Flags().VarP(&oneValue{p: p}, name, short, usage)
}

func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		return withUsageError(check(cmd, args))
	}
}

func parseGlobalTargets(csv string) ([]projector.TargetKey, error) {
	var out []projector.TargetKey
	for _, raw := range manifest.SplitList(csv) {
		name := strings.ToLower(raw)
		if name == "" {
			continue
		}
		var t projector.TargetKey
		if err := t.UnmarshalText([]byte(name)); err != nil {
			return nil, withUsageError(fmt.Errorf("--target: %w", err))
		}
		out = append(out, t)
	}
	if len(out) == 0 && strings.TrimSpace(csv) != "" {
		return nil, withUsageError(errors.New("--target: name at least one target"))
	}
	return out, nil
}

func parseGlobalSkillID(s string) (globalskill.SkillID, error) {
	id, err := globalskill.ParseSkillID(s)
	if err != nil {
		return "", withUsageError(err)
	}
	return id, nil
}

func parseGlobalGroupID(s string) (globalskill.GroupID, error) {
	g, err := globalskill.ParseGroupID(s)
	if err != nil {
		return "", withUsageError(err)
	}
	return g, nil
}

func shortRev(d projector.Digest) string {
	s := strings.TrimPrefix(string(d), "sha256-")
	if len(s) > 12 {
		s = s[:12]
	}
	if s == "" {
		return "-"
	}
	return s
}

func targetNames(ts []projector.TargetKey) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}

func printGlobalWarnings(warnings []error) {
	for _, w := range warnings {
		ux.Warn(os.Stdout, "%s", w)
	}
}

func printReconcile(rep globalskill.ReconcileReport) int {
	failed := 0
	for _, r := range rep.Results {
		failed += printResult(r, r.Path, r.Err)
	}
	return failed
}

func printResult(r globalskill.ProjectionResult, place string, reason error) (failed int) {
	where := fmt.Sprintf("%s:%s", r.Key.Target, r.Key.Skill)
	switch r.Outcome {
	case globalskill.OutcomeProjected:
		ux.SuccessAt(os.Stdout, "  ", "%s -> %s (%s)", where, place, r.Mode)
	case globalskill.OutcomeUnchanged:
		ux.InfoAt(os.Stdout, "  ", "%s unchanged (%s)", where, place)
	case globalskill.OutcomeRefreshed:
		ux.SuccessAt(os.Stdout, "  ", "%s refreshed (%s)", where, place)
	case globalskill.OutcomeRemoved:
		ux.SuccessAt(os.Stdout, "  ", "%s removed %s", where, place)
	case globalskill.OutcomeReleased:
		ux.WarnAt(os.Stdout, "  ", "%s left %s to the user: %v", where, place, reason)
	case globalskill.OutcomeConflict:
		failed = 1
		ux.WarnAt(os.Stdout, "  ", "%s conflict at %s: %v", where, place, reason)
	default:
		if reason != nil {
			failed = 1
			ux.ErrorAt(os.Stdout, "  ", "%s failed at %s: %v", where, place, reason)
			printObjectRepair("    ", reason)
		}
	}
	if r.Fallback != nil {
		ux.InfoAt(os.Stdout, "    ", "copy deploy: %v", r.Fallback)
	}
	if r.Leftover != "" {
		ux.WarnAt(os.Stdout, "    ", "left %s behind; apm-go global doctor --fix removes it", r.Leftover)
	}
	return failed
}

func printObjectRepair(indent string, err error) {
	var damaged *globalskill.ObjectError
	if errors.As(err, &damaged) {
		ux.InfoAt(os.Stdout, indent, "%s", objectRepair(damaged.Skill, damaged.Fault))
	}
}

func objectRepair(id globalskill.SkillID, fault globalskill.ObjectFault) string {
	if fault == globalskill.ObjectUnreadable {
		return "close the program that holds it or restore its permissions, then run the command again"
	}
	repair := fmt.Sprintf("run '%s', or install the skill again, to store its source's content", upgradeHint([]globalskill.SkillID{id}))
	if fault == globalskill.ObjectModified {
		repair += "; that deletes every change made inside the stored copy"
	}
	return repair
}

func printReplaced(id globalskill.SkillID, path string) {
	if path != "" {
		ux.Info(os.Stdout, "%s: replaced the changed content of %s; changes made inside it are gone", id, path)
	}
}

func targetsNotUpdated(n int) error {
	ux.Error(os.Stdout, "%d target(s) were not updated; run 'apm-go global doctor' for details, or retry with --force to take over a path that is not apm-go's", n)
	return withSilentExitCode(1, fmt.Errorf("%d target(s) were not updated", n))
}

func printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(os.Stdout, "%s\n", data)
	return err
}

func readGlobalLedger(svc globalskill.Service) (globalskill.Config, globalskill.State, error) {
	if _, err := os.Stat(svc.Paths.Root()); errors.Is(err, os.ErrNotExist) {
		return globalskill.NewConfig(), globalskill.NewState(), nil
	}
	timeout := svc.LockTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	lock, err := globalskill.AcquireLock(svc.Paths.LockFile(), timeout)
	if err != nil {
		return globalskill.Config{}, globalskill.State{}, err
	}
	defer lock.Release()
	cfg, err := globalskill.NewConfigStore(svc.Paths).Load()
	if err != nil {
		return globalskill.Config{}, globalskill.State{}, err
	}
	st, err := globalskill.NewStateStore(svc.Paths).Load()
	return cfg, st, cmp.Or(gitops.Stopped(), err)
}
