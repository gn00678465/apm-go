package main

import (
	"os"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
)

const (
	genericInstallHint   = "apm-go global install <pkg>"
	genericUpgradeHint   = "apm-go global upgrade <skill...>"
	genericUninstallHint = "apm-go global uninstall <skill>"
	genericGroupHint     = "apm-go global install <pkg> --group <g>"

	genericSkillInstallHint = "apm-go global install <source> --skill <name>"
)

func warnGlobalDeprecated(hint string) {
	if gitops.Stopped() != nil {
		return
	}
	ux.Warn(os.Stderr, "--global/-g is deprecated; use '%s' instead. It will be removed in a future release.", hint)
}

func globalCommand(verb string, operands []string, flags ...string) string {
	args := []string{"global", verb}
	if ops := afterDash(operands); len(ops) > len(operands) {
		return pasteable(slices.Concat(args, flags, ops))
	}
	return pasteable(slices.Concat(args, operands, flags))
}

func afterDash(operands []string) []string {
	if slices.ContainsFunc(operands, func(s string) bool { return strings.HasPrefix(s, "-") }) {
		return slices.Concat([]string{"--"}, operands)
	}
	return operands
}

func orGeneric(cmd, generic string) string {
	if cmd == "" {
		return generic
	}
	return cmd
}

func installHint(pkg string) string {
	return orGeneric(globalCommand("install", []string{pkg}), genericInstallHint)
}

func upgradeHint(ids []globalskill.SkillID) string {
	if len(ids) == 0 {
		return genericUpgradeHint
	}
	return orGeneric(globalCommand("upgrade", skillStrings(ids)), genericUpgradeHint)
}

func uninstallHint(ids []globalskill.SkillID) string {
	if len(ids) != 1 {
		return genericUninstallHint
	}
	return orGeneric(globalCommand("uninstall", skillStrings(ids)), genericUninstallHint)
}

func groupHint(args []string, group string) string {
	if len(args) != 1 {
		return genericGroupHint
	}
	return orGeneric(globalCommand("install", args, "--group", group), genericGroupHint)
}

func skillStrings(ids []globalskill.SkillID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}

func runInstallGlobalBridge(d globalDeps, args []string, targetFlag string, force bool) error {
	if _, err := parseGlobalTargets(targetFlag); err != nil {
		return err
	}
	if _, err := parseGlobalSource(args[0], "", globalSourceFlags{}); exitCodeOf(err) == 2 {
		return err
	}
	warnGlobalDeprecated(installHint(args[0]))
	again := []string{"install", "-g", args[0]}
	if targetFlag != "" {
		again = append(again, "--target", targetFlag)
	}
	in := globalInstallInput{source: args[0], targets: targetFlag, force: force}
	if !strings.HasPrefix(args[0], "-") {
		in.again = pasteable(append(again, "--force"))
	}
	return runGlobalInstall(d, in)
}

func runUpdateGlobalBridge(d globalDeps, args []string) error {
	if len(args) == 0 {
		warnGlobalDeprecated("apm-go global upgrade --all")
		return runGlobalUpgrade(d, globalskill.UpgradeRequest{All: true})
	}
	ids, err := resolveBridgeSkills(d, args)
	if err != nil {
		warnGlobalDeprecated(genericUpgradeHint)
		return err
	}
	warnGlobalDeprecated(upgradeHint(ids))
	return runGlobalUpgrade(d, globalskill.UpgradeRequest{Skills: ids})
}

func runUninstallGlobalBridge(d globalDeps, args []string) error {
	ids, err := resolveBridgeUninstall(d, args)
	if err != nil {
		warnGlobalDeprecated(genericUninstallHint)
		return err
	}
	warnGlobalDeprecated(uninstallHint(ids))
	return runGlobalUninstall(d, ids, false)
}

func resolveBridgeUninstall(d globalDeps, args []string) ([]globalskill.SkillID, error) {
	ids, err := resolveBridgeSkills(d, args)
	if err == nil {
		return ids, nil
	}
	home, herr := d.homeDir()
	if herr != nil {
		return nil, herr
	}
	svc, serr := d.newService(home)
	if serr != nil {
		return nil, serr
	}
	left, lerr := svc.UnfinishedUninstalls(args...)
	if lerr != nil {
		return nil, lerr
	}
	ids = nil
	for _, arg := range args {
		id, merr := matchGlobalSkill(globalskill.Config{Skills: left}, home, arg)
		if merr != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func resolveBridgeSkills(d globalDeps, args []string) ([]globalskill.SkillID, error) {
	home, err := d.homeDir()
	if err != nil {
		return nil, err
	}
	svc, err := d.newService(home)
	if err != nil {
		return nil, err
	}
	return resolveGlobalSkillArgs(svc, home, args)
}
