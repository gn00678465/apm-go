package main

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

// resolveRefusedError is a resolve that refused a package directory below
// apm_modules/ that leads out of it. The Oracle refuses it before it prints
// the package's Resolving line and reports it as a failed install
// (install/phases/resolve.py:455-464, commands/install.py:1948-1957).
type resolveRefusedError struct {
	err     error
	reason  *archive.ContainmentError
	verbose bool
	started time.Time
}

func (e *resolveRefusedError) Error() string { return e.err.Error() }

func (e *resolveRefusedError) Unwrap() error { return e.err }

func (e *resolveRefusedError) print() {
	ux.Error(os.Stdout, "Failed to install APM dependencies: %v", e.reason)
	if !e.verbose {
		ux.Info(os.Stdout, "Run with --verbose for detailed diagnostics")
	}
	ux.Error(os.Stdout, "Install failed after %.1fs.", time.Since(e.started).Seconds())
}

// summaryKinds is the order of the per-kind lines: the Oracle's dispatch
// table (integration/dispatch.py:52-84), then apm-go's own "files"
// (antigravity's plugin.json, which the Oracle does not deploy). Skills come
// last, from their own integrator (install/services.py:597-660).
var summaryKinds = []string{"prompts", "agents", "commands", "instructions", "hooks", "files"}

func summaryKindOf(f string) string {
	switch deployedFileKind(f) {
	case "prompt":
		return "prompts"
	case "agent":
		return "agents"
	case "command":
		return "commands"
	case "instruction":
		return "instructions"
	case "skill":
		return "skills"
	}
	if _, ok := deploy.HookConfigTarget(f); ok || path.Base(f) == "hooks.json" || path.Dir(f) == ".github/hooks" {
		return "hooks"
	}
	if strings.Contains(f, "/hooks/") {
		return "hook scripts"
	}
	return "files"
}

// summaryTargetOf names the target that wrote a deployed path. Sorted, the
// names are the order the Oracle walks its targets in
// (core/target_detection.py:1101-1130).
func summaryTargetOf(f string) string {
	switch strings.SplitN(f, "/", 2)[0] {
	case ".claude":
		return "claude"
	case ".codex":
		return "codex"
	case ".github", ".copilot":
		return "copilot"
	case ".opencode", ".config":
		return "opencode"
	}
	return "antigravity"
}

// summaryDir is the directory a per-kind line names for a target: the
// Oracle's "<root>/<subdir>/", or a hook's config file
// (install/services.py:105-120,527-541).
func summaryDir(f, kind string) string {
	switch kind {
	case "hooks":
		if _, ok := deploy.HookConfigTarget(f); ok || path.Base(f) == "hooks.json" {
			return f
		}
		return path.Dir(f) + "/"
	case "files":
		return path.Dir(f) + "/"
	}
	return deployedFileRoot(f, deployedFileKind(f))
}

// collapseTargets is the Oracle's format_target_collapse
// (install/deployed_paths.py:13-24): one or two directories by name, more
// as a count, and with verbose each one on a line of its own.
func collapseTargets(paths []string, verbose bool) (string, []string) {
	var deduped []string
	for _, p := range paths {
		if !slices.Contains(deduped, p) {
			deduped = append(deduped, p)
		}
	}
	switch {
	case verbose && len(deduped) >= 2:
		var lines []string
		for _, p := range deduped {
			lines = append(lines, "  |     -> "+p)
		}
		return "", lines
	case len(deduped) == 0:
		return "", nil
	case len(deduped) <= 2:
		return strings.Join(deduped, ", "), nil
	}
	return fmt.Sprintf("%d targets", len(deduped)), nil
}

func printSummaryLine(phrase string, paths []string, verbose bool) {
	suffix, expansion := collapseTargets(paths, verbose)
	if expansion != nil {
		ux.Plain(os.Stdout, "  |-- %s:", phrase)
		for _, line := range expansion {
			ux.Plain(os.Stdout, "%s", line)
		}
		return
	}
	ux.Plain(os.Stdout, "  |-- %s -> %s", phrase, suffix)
}

// blockFiles is what one package of the install summary deployed: files
// with their hashes now and whether the deploy found each adopted
// (deploy.DeployResult.Adopted), and the paths of its shadowed primitives
// that count as adopted or integrated, a skill's by its name.
type blockFiles struct {
	files               []string
	hashes              map[string]string
	found               map[string]bool
	adopted             []string
	integrated          []string
	skills              map[string][]string
	rootSkill           *deploy.RootSkill
	hooks, changedHooks []deploy.HookEntry
	// unmanaged are the paths the deploy left to the user.
	unmanaged []string
}

// printSummaryLines prints the lines of one package of the install summary
// as the Oracle aggregates them (install/services.py:440-689): one line per
// kind in dispatch order, the files of every target added together, a file
// the deploy found adopted, the directories in target order, and the label
// of instructions the last target's. A command is integrated on every run, and so is each skill
// below .apm/skills/; a package whose root is a skill prints its skill
// alone, integrated only when its directory was new. It returns the number
// of integrated files.
func printSummaryLines(b blockFiles, before map[string]string, verbose bool) int {
	type perTarget struct {
		integrated, adopted int
		dir                 string
	}
	byKind := map[string]map[string]*perTarget{}
	note := func(f string, adopted bool) {
		kind := summaryKindOf(f)
		target := summaryTargetOf(f)
		if byKind[kind] == nil {
			byKind[kind] = map[string]*perTarget{}
		}
		t := byKind[kind][target]
		if t == nil {
			t = &perTarget{dir: summaryDir(f, kind)}
			byKind[kind][target] = t
		}
		if adopted {
			t.adopted++
		} else {
			t.integrated++
		}
	}
	hookFiles := map[string]bool{}
	for _, h := range b.hooks {
		if _, shared := deploy.HookConfigTarget(h.Config); shared && !hookFiles[h.Config+"\x00"+h.File] {
			hookFiles[h.Config+"\x00"+h.File] = true
			note(h.Config, false)
		}
	}
	skillNames := map[string]bool{}
	skillRoots := map[string]bool{}
	for _, f := range b.files {
		if summaryKindOf(f) == "skills" {
			root := deployedFileRoot(f, "skill")
			skillNames[deployedPrimitiveName(f, root)] = true
			skillRoots[strings.SplitN(f, "/", 2)[0]+"/skills/"] = true
			continue
		}
		adopted, checked := b.found[f]
		if !checked && summaryKindOf(f) == "files" {
			// antigravity's plugin.json, which the Oracle does not deploy:
			// adopted when the deploy did not change it. A command, a codex
			// agent and a hook are integrated on every run, as the Oracle
			// converts or merges them (integration/agent_integrator.py:
			// 259-283, install/services.py:534-537).
			h, recorded := before[f]
			adopted = recorded && h == b.hashes[f]
		}
		note(f, adopted)
	}
	for _, f := range b.adopted {
		note(f, true)
	}
	for _, f := range b.integrated {
		note(f, false)
	}
	for name, dirs := range b.skills {
		skillNames[name] = true
		for _, d := range dirs {
			skillRoots[path.Dir(d)+"/"] = true
		}
	}
	if primary := primarySkillRoot(b); primary != "" {
		// The Oracle counts the skills of .apm/skills/ in its first skill
		// directory alone (integration/skill_integrator.py:952-987), so a
		// skill whose directory there was left to the user is not counted.
		skillNames = map[string]bool{}
		for _, f := range b.files {
			if strings.HasPrefix(f, primary) {
				skillNames[deployedPrimitiveName(f, primary)] = true
			}
		}
		for name, dirs := range b.skills {
			if slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(d, primary) }) {
				skillNames[name] = true
			}
		}
	}

	total := 0
	for _, kind := range summaryKinds {
		targets := byKind[kind]
		if len(targets) == 0 {
			continue
		}
		names := make([]string, 0, len(targets))
		for t := range targets {
			names = append(names, t)
		}
		sort.Strings(names)
		var integrated, adopted int
		var dirs []string
		for _, name := range names {
			t := targets[name]
			integrated += t.integrated
			adopted += t.adopted
			dirs = append(dirs, t.dir)
		}
		label := map[string]string{"prompts": "prompts", "agents": "agents", "commands": "commands",
			"instructions": "instruction(s)", "hooks": "hook(s)", "files": "file(s)"}[kind]
		// The Oracle names the kind after the last target with work, a rule
		// format being rule(s) (install/services.py:105-110).
		if last := names[len(names)-1]; kind == "instructions" && (last == "claude" || last == "antigravity") {
			label = "rule(s)"
		}
		phrase := fmt.Sprintf("%d %s adopted", adopted, label)
		if integrated > 0 {
			phrase = fmt.Sprintf("%d %s integrated", integrated, label)
			if adopted > 0 {
				phrase += fmt.Sprintf(" (%d adopted)", adopted)
			}
		}
		total += integrated
		printSummaryLine(phrase, dirs, verbose)
		if kind == "hooks" {
			for _, action := range hookActions(b.changedHooks) {
				ux.Plain(os.Stdout, "  |   %s", action)
			}
		}
	}

	roots := make([]string, 0, len(skillRoots))
	for r := range skillRoots {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	if b.rootSkill != nil {
		// The Oracle counts a package's sub-skills only below
		// .github/skills/, where no target writes them
		// (integration/skill_integrator.py:1241-1245).
		skillNames = nil
		if b.rootSkill.Created {
			total++
			printSummaryLine("Skill integrated", roots, verbose)
		}
	}
	if n := len(skillNames); n > 0 {
		total += n
		printSummaryLine(fmt.Sprintf("%d skill(s) integrated", n), roots, verbose)
	}
	if total == 0 {
		ux.Plain(os.Stdout, "  |-- (files unchanged)")
	}
	return total
}

// primarySkillRoot is the Oracle's first skill directory of a package that
// had a skill directory of .claude/skills/ or .agents/skills/ left to the
// user: .claude/skills/ when claude deploys its skills, else
// .agents/skills/. It is "" when none was left to the user, which keeps the
// count of every other install as it was.
func primarySkillRoot(b blockFiles) string {
	left := false
	for _, p := range b.unmanaged {
		dir := path.Dir(p) + "/"
		left = left || dir == ".claude/skills/" || dir == ".agents/skills/"
	}
	if !left {
		return ""
	}
	for _, f := range append(slices.Clone(b.unmanaged), b.files...) {
		if strings.HasPrefix(f, ".claude/skills/") {
			return ".claude/skills/"
		}
	}
	return ".agents/skills/"
}

// blockHeader is the Oracle's download_complete line of a package
// (core/command_logger.py:405-438): a local package's declared path, else
// its repository path, or for a virtual package str(dep_ref)
// (install/sources.py:370), then the reference and short commit the run
// resolved, or for a package it did not fetch the ones the lock recorded
// (install/sources.py:370-395,726-731), and "(cached)" for that one.
func (r *installRun) blockHeader(dep resolver.ResolvedDep, newLock, oldLock *lockfile.Lockfile) string {
	if declared, ok := r.localDeclared[dep.Key]; ok {
		return declared + " (local)"
	}
	fetched := r.fetched[dep.Key]
	name := dep.RepoURL
	if dep.VirtualPath != "" {
		host := cmp.Or(dep.Host, "github.com")
		if dep.Port != 0 {
			host = fmt.Sprintf("%s:%d", host, dep.Port)
		}
		if dep.ArtifactoryPrefix != "" {
			host += "/" + dep.ArtifactoryPrefix
		}
		name = host + "/" + dep.RepoURL + "/" + dep.VirtualPath
		declared := dep.Constraint
		if fetched && dep.ResolvedTag != "" {
			declared = dep.ResolvedTag
		}
		if declared != "" && dep.Kind != resolver.KindRegistry {
			name += "#" + declared
		}
		if dep.Alias != "" {
			name += "@" + dep.Alias
		}
	}
	var now, old *lockfile.LockedDep
	if newLock != nil {
		now = newLock.FindByKey(dep.Key)
	}
	if oldLock != nil {
		old = oldLock.FindByKey(dep.Key)
	}
	var ref, sha string
	switch {
	case dep.Kind == resolver.KindRegistry:
		ref = dep.Constraint
		if now != nil && now.Version != "" {
			ref = now.Version
		}
	case fetched:
		switch {
		case dep.ResolvedTag != "":
			ref = dep.ResolvedTag
		case dep.ResolvedRef != "":
			ref = dep.ResolvedRef
		case isSubdirectoryPackage(dep.VirtualPath):
			// The Oracle's subdirectory download names no branch
			// (deps/github_downloader.py:1746-1747).
			ref = "default"
		case dep.VirtualPath != "" && r.virtualBranch != nil:
			ref = r.virtualBranch(dep.ModuleDir())
		default:
			ref = gitops.CheckedOutBranch(filepath.Join("apm_modules", filepath.FromSlash(dep.ModuleDir())))
		}
		if now != nil {
			sha = now.ResolvedCommit
		}
	default:
		// apm-go's lock records a semver pin as resolved_tag alone, where
		// the Oracle's records it as resolved_ref too.
		switch {
		case old != nil && old.ResolvedRef != "":
			ref = old.ResolvedRef
		case old != nil && old.ResolvedTag != "":
			ref = old.ResolvedTag
		default:
			ref = dep.Constraint
		}
		switch {
		case now != nil && now.ResolvedCommit != "":
			sha = now.ResolvedCommit
		case old != nil:
			sha = old.ResolvedCommit
		}
	}
	if len(sha) > shortCommitLen {
		sha = sha[:shortCommitLen]
	}
	switch {
	case ref != "" && sha != "":
		name += " #" + ref + " @" + sha
	case ref != "":
		name += " #" + ref
	case sha != "":
		name += " @" + sha
	}
	if !fetched {
		name += " (cached)"
	}
	return name
}

// listedDeps is the set of packages the summary lists: every resolved one,
// or for `install <pkg>` the named ones and what they bring, as the Oracle
// integrates only those (install/phases/integrate.py:614-674).
func listedDeps(result *resolver.ResolutionResult, requestedKeys map[string]bool, scoped bool) map[string]bool {
	listed := map[string]bool{"": true}
	parent := map[string]string{}
	for _, dep := range result.Deps {
		parent[dep.Key] = dep.ResolvedBy
	}
	for _, dep := range result.Deps {
		if !scoped {
			listed[dep.Key] = true
			continue
		}
		seen := map[string]bool{}
		for key := dep.Key; key != "" && !seen[key]; key = parent[key] {
			seen[key] = true
			if requestedKeys[key] {
				listed[dep.Key] = true
				break
			}
		}
	}
	return listed
}

// shadowOutcome is what the Oracle reports for a primitive that another
// dependency's primitive of the same name kept off a path.
type shadowOutcome int

const (
	shadowNone shadowOutcome = iota
	shadowAdopted
	shadowIntegrated
	shadowCollision
)

// managedPaths is the Oracle's managed set (install/pipeline.py:723-728):
// every path the lock before the run records, for a dependency and for the
// project's own content, which the Oracle reads as a dependency of its own
// (deps/lockfile.py:951-963).
func managedPaths(oldLock *lockfile.Lockfile) map[string]bool {
	managed := map[string]bool{}
	if oldLock == nil {
		return managed
	}
	for i := range oldLock.Dependencies {
		for _, f := range oldLock.Dependencies[i].DeployedFiles {
			managed[normalizeDeployPath(f)] = true
		}
	}
	for _, f := range oldLock.LocalDeployedFiles {
		managed[normalizeDeployPath(f)] = true
	}
	return managed
}

func lockManaged(oldLock *lockfile.Lockfile, root string) *deploy.Managed {
	managed := &deploy.Managed{Paths: managedPaths(oldLock), Root: root, Bundle: map[string]bool{}, MCP: recordedMCP(oldLock), MCPFields: recordedMCPFields(oldLock)}
	if oldLock != nil {
		for f := range oldLock.LocalBundleFiles {
			managed.Bundle[normalizeDeployPath(f)] = true
		}
	}
	return managed
}

func shadowedOutcome(s deploy.Shadowed, managed map[string]bool, force bool) shadowOutcome {
	switch {
	case s.Same && s.Type == deploy.TypeSkills:
		return shadowIntegrated
	case s.Same && !(force && s.Rule):
		return shadowAdopted
	case force || anyManaged(s.ManagedAs, managed):
		if s.Deployed {
			return shadowIntegrated
		}
		return shadowNone
	}
	if s.Rule {
		return shadowNone
	}
	return shadowCollision
}

// anyManaged tells whether a path, or for a skill's directory a path below
// it, is managed.
func anyManaged(paths []string, managed map[string]bool) bool {
	for _, p := range paths {
		p = normalizeDeployPath(p)
		if managed[p] {
			return true
		}
		for m := range managed {
			if strings.HasPrefix(m, p+"/") {
				return true
			}
		}
	}
	return false
}

// collisionCount is the Oracle's count of files it skipped because a file
// it does not manage was there (install/pipeline.py:723-728), over the
// listed packages: each path the deploy left to the user (unmanaged), a
// skill directory once, and each shadowed primitive that met such a file, a
// skill once whatever its directories.
func collisionCount(shadowed []deploy.Shadowed, unmanaged map[string][]string, listed map[string]bool, managed map[string]bool, force bool) int {
	seen := map[string]bool{}
	count := 0
	for key, paths := range unmanaged {
		if listed[key] {
			count += len(paths)
		}
	}
	for _, s := range shadowed {
		if !listed[s.DepKey] || shadowedOutcome(s, managed, force) != shadowCollision {
			continue
		}
		for _, p := range s.Paths {
			key := s.DepKey + "\x00" + p
			if s.Type == deploy.TypeSkills {
				key = s.DepKey + "\x00skill\x00" + s.Name
			}
			if !seen[key] {
				seen[key] = true
				count++
			}
		}
	}
	return count
}

// unpinnedLine is the Oracle's warning about git packages with no
// reference (install/phases/finalize.py:226-261): the count of such listed
// packages and up to five of their repository paths. Deliberate deviation
// by owner ruling (issue #122 comment 6232421913): the Oracle also names
// each local package, by its _local/<name>, which has no version to pin;
// apm-go names git packages alone, as it counts them.
func (r *installRun) unpinnedLine(result *resolver.ResolutionResult, listed map[string]bool) string {
	count := 0
	var names []string
	for _, dep := range result.Deps {
		if !listed[dep.Key] || dep.Kind == resolver.KindRegistry || dep.Constraint != "" {
			continue
		}
		if _, local := r.localDeclared[dep.Key]; local {
			continue
		}
		count++
		if !slices.Contains(names, dep.RepoURL) {
			names = append(names, dep.RepoURL)
		}
	}
	if count == 0 {
		return ""
	}
	shown := strings.Join(names[:min(5, len(names))], ", ")
	if extra := len(names) - 5; extra > 0 {
		shown += fmt.Sprintf(", and %d more", extra)
	}
	return fmt.Sprintf("%d %s unpinned: %s -- add #tag or #sha to prevent drift",
		count, pluralWord(count, "dependency", "dependencies"), shown)
}
