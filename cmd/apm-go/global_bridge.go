package main

import (
	"github.com/apm-go/apm/internal/globalskill"
)

func runInstallGlobalBridge(d globalDeps, args []string, targetFlag string, force bool) error {
	return runGlobalInstall(d, globalInstallInput{source: args[0], targets: targetFlag, force: force})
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
