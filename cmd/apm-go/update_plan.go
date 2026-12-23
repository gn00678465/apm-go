package main

import (
	"fmt"
	"os"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

const upToDate = "Already up to date"

type planRow struct{ symbol, text string }

func plannedDeps(newLock *lockfile.Lockfile, result *resolver.ResolutionResult, pkg string) []lockfile.LockedDep {
	if pkg == "" {
		return newLock.Dependencies
	}
	named := listedDeps(result, map[string]bool{pkg: true}, true)
	var deps []lockfile.LockedDep
	for _, dep := range newLock.Dependencies {
		if named[dep.UniqueKey()] {
			deps = append(deps, dep)
		}
	}
	return deps
}

func updatePlan(oldLock *lockfile.Lockfile, deps []lockfile.LockedDep, sameVersion func(old, dep *lockfile.LockedDep) (planRow, bool)) []planRow {
	var rows []planRow
	for i := range deps {
		dep := &deps[i]
		name, version := planName(dep), lockedVersion(dep)
		old := oldLock.FindByKey(dep.UniqueKey())
		switch {
		case old == nil && version == "":
			rows = append(rows, planRow{ux.SymbolSuccess, name + " (new)"})
		case old == nil:
			rows = append(rows, planRow{ux.SymbolSuccess, name + "@" + version + " (new)"})
		case lockedVersion(old) != version:
			rows = append(rows, planRow{ux.SymbolUpdate, fmt.Sprintf("%s: %s -> %s", name, orNoRef(lockedVersion(old)), orNoRef(version))})
		case sameVersion != nil:
			if row, ok := sameVersion(old, dep); ok {
				rows = append(rows, row)
			}
		}
	}
	return rows
}

func planName(dep *lockfile.LockedDep) string {
	if dep.Source == "local" && dep.LocalPath != "" {
		return dep.LocalPath
	}
	return dep.UniqueKey()
}

func lockedVersion(dep *lockfile.LockedDep) string {
	if dep.ResolvedTag != "" {
		return dep.ResolvedTag
	}
	return dep.ResolvedRef
}

func orNoRef(version string) string {
	if version == "" {
		return "no ref"
	}
	return version
}

func printUpdatePlan(rows []planRow) {
	if len(rows) == 0 {
		return
	}
	ux.Section(os.Stdout, "Update plan for apm.yml")
	for _, row := range rows {
		ux.Plain(os.Stdout, "%s", " "+row.symbol+" "+row.text)
	}
}
