package main

import (
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
)

func runInstallGlobalBridge(d globalDeps, args []string, targetFlag string, force bool) error {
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
		return runGlobalUpgrade(d, globalskill.UpgradeRequest{All: true})
	}
	ids, err := resolveBridgeSkills(d, args)
	if err != nil {
		return err
	}
	return runGlobalUpgrade(d, globalskill.UpgradeRequest{Skills: ids})
}

func runUninstallGlobalBridge(d globalDeps, args []string) error {
	ids, err := resolveBridgeSkills(d, args)
	if err != nil {
		return err
	}
	return runGlobalUninstall(d, ids, false)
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
