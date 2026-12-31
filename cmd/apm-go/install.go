package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	yamllib "go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/experimental"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/localbundle"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/version"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

type installDeps struct {
	tags   resolver.TagLister
	loader resolver.PackageLoader
	// Archive extraction caps (req-sc-004). Zero values normalize to the spec
	// defaults (100 MB / 10,000) inside internal/archive.
	maxEntries      int
	maxArchiveBytes int64
	// allowInsecure is --allow-insecure, and allowInsecureHosts the
	// normalized --allow-insecure-host values (install_insecure.go). The
	// zero values let no http:// dependency through.
	allowInsecure      bool
	allowInsecureHosts []string
	// verbose enables --verbose-only detail in low-priority presentation
	// paths (R12d, prd.md/design.md §3) -- currently only the frozen-install
	// success summary. The zero value (false) keeps every default output
	// byte-identical to before this field existed.
	verbose bool
	// dev routes positional packages into devDependencies.apm instead of
	// dependencies.apm (--dev, R9/AC42-45, design.md §11). The zero value
	// (false) keeps every call without --dev byte-identical to before this
	// field existed (AC44's regression gate).
	dev   bool
	force bool
}

func installCmd() *cobra.Command {
	return newInstallCmd(defaultGlobalDeps())
}

func newInstallCmd(gd globalDeps) *cobra.Command {
	var frozen bool
	var noProvenance bool
	var targetFlag string
	var skillFlags []string
	var maxEntries int
	var maxArchiveBytes int64
	var verbose bool
	var mcpName string
	var mcpTransport string
	var mcpURL string
	var mcpEnvPairs []string
	var mcpHeaderPairs []string
	var mcpVersion string
	var mcpRegistry string
	var force bool
	var allowInsecure bool
	var allowInsecureHosts []string
	var dev bool
	var globalFlag bool

	cmd := &cobra.Command{
		Use:   "install [packages...]",
		Short: "Install dependencies from apm.yml or by URL/shorthand",
		Args:  bridgeArgs(installBridgeFlags(), installBridgeArgs, nil),
		RunE: func(cmd *cobra.Command, args []string) error {
			if globalFlag {
				return runInstallGlobalBridge(gd, args, targetFlag, force)
			}
			insecureHosts, err := normalizeInsecureHosts(allowInsecureHosts)
			if err != nil {
				return withUsageError(err)
			}

			if targetFlag != "" {
				if _, err := deploy.SplitTargetFlag(targetFlag); err != nil {
					return withUsageError(err)
				}
			}

			dashAt := cmd.ArgsLenAtDash()
			var prePackages, stdioCommand []string
			if dashAt >= 0 {
				prePackages = args[:dashAt]
				stdioCommand = args[dashAt:]
			} else {
				prePackages = args
			}

			mcpGiven := cmd.Flags().Changed("mcp")
			mcpFlagsGiven := cmd.Flags().Changed("transport") || cmd.Flags().Changed("url") ||
				cmd.Flags().Changed("env") || cmd.Flags().Changed("header") ||
				cmd.Flags().Changed("mcp-version") || cmd.Flags().Changed("registry") || dashAt >= 0
			if !mcpGiven && mcpFlagsGiven {
				return usageErrorf("--transport, --url, --env, --header, --mcp-version, --registry, and a stdio '--' command all require --mcp")
			}

			if cmd.Flags().Changed("url") && mcpURL == "" {
				return usageErrorf("--url cannot be empty")
			}
			if cmd.Flags().Changed("transport") && mcpTransport == "" {
				return usageErrorf("--transport cannot be empty")
			}
			if cmd.Flags().Changed("registry") && mcpRegistry == "" {
				return usageErrorf("--registry cannot be empty")
			}
			if cmd.Flags().Changed("mcp-version") && mcpVersion == "" {
				return usageErrorf("--mcp-version cannot be empty")
			}
			if dashAt >= 0 && len(stdioCommand) == 0 {
				return usageErrorf("'--' must be followed by a stdio command")
			}

			for _, name := range skillFlags {
				if strings.TrimSpace(name) == "" {
					return usageErrorf("--skill: skill name must be a non-empty string")
				}
			}

			if mcpGiven {
				return runMCPInstall(mcpInstallOpts{
					Name: mcpName, Transport: mcpTransport, URL: mcpURL,
					EnvPairs: mcpEnvPairs, HeaderPairs: mcpHeaderPairs,
					Version: mcpVersion, Registry: mcpRegistry, Force: force,
					Command: stdioCommand, PrePackages: prePackages,
					SkillSubset: skillFlags, TargetFlag: targetFlag,
					NoProvenance: noProvenance, Dev: dev,
				})
			}

			deps := &installDeps{
				tags:               newTagLister(),
				loader:             newGitPackageLoader("apm_modules"),
				maxEntries:         maxEntries,
				maxArchiveBytes:    maxArchiveBytes,
				allowInsecure:      allowInsecure,
				allowInsecureHosts: insecureHosts,
				verbose:            verbose,
				dev:                dev,
				force:              force,
			}
			return runInstall(deps, frozen, noProvenance, targetFlag, skillFlags, args)
		},
	}

	cmd.Flags().BoolVar(&frozen, "frozen", false, "frozen install mode: lockfile must exist and cover all deps")
	cmd.Flags().BoolVar(&noProvenance, "no-provenance", false, "omit apm_version from lockfile")
	cmd.Flags().StringVarP(&targetFlag, "target", "t", "", "explicit target(s) for deployment; use commas for multiple targets; repeating the flag keeps only the last value (use commas instead); overrides auto-detection")
	cmd.Flags().StringArrayVar(&skillFlags, "skill", nil, "install only named skills from the package (repeatable)")
	cmd.Flags().IntVar(&maxEntries, "max-entries", archive.DefaultMaxEntries, "max archive entries before fail-closed (req-sc-004)")
	cmd.Flags().Int64Var(&maxArchiveBytes, "max-archive-bytes", archive.DefaultMaxBytes, "max uncompressed archive bytes before fail-closed (req-sc-004)")
	cmd.Flags().StringVar(&mcpName, "mcp", "", "add an MCP server entry to apm.yml and deploy it (mutually exclusive with positional packages and --skill)")
	cmd.Flags().StringVar(&mcpTransport, "transport", "", "MCP transport: stdio, http, sse, streamable-http (requires --mcp)")
	cmd.Flags().StringVar(&mcpURL, "url", "", "MCP server URL for http/sse/streamable-http transports (requires --mcp)")
	cmd.Flags().StringArrayVar(&mcpEnvPairs, "env", nil, "environment variable KEY=VALUE for a stdio MCP server, repeatable (requires --mcp)")
	cmd.Flags().StringArrayVar(&mcpHeaderPairs, "header", nil, "HTTP header KEY=VALUE for a remote MCP server, repeatable (requires --mcp and --url)")
	cmd.Flags().StringVar(&mcpVersion, "mcp-version", "", "pin the MCP registry entry to a specific version (requires --mcp)")
	cmd.Flags().StringVar(&mcpRegistry, "registry", "", "MCP registry URL for resolving --mcp NAME (default: $MCP_REGISTRY_URL, then https://api.mcp.github.com; requires --mcp; not valid with --url or a stdio command)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite files apm.lock.yaml does not record where a primitive deploys; with --mcp, replace a conflicting entry non-interactively")
	cmd.Flags().BoolVar(&allowInsecure, "allow-insecure", false, "Allow HTTP (insecure) dependencies. Required when dependencies use http:// URLs.")
	cmd.Flags().StringArrayVar(&allowInsecureHosts, "allow-insecure-host", nil, "Allow transitive HTTP (insecure) dependencies from this hostname. Repeat for multiple hosts.")
	cmd.Flags().BoolVar(&dev, "dev", false, "install positional packages into devDependencies.apm instead of dependencies.apm")
	cmd.Flags().BoolVarP(&globalFlag, "global", "g", false, "install one skill for every project, as apm-go global install does (takes only --target and --force) (deprecated: use 'apm-go global ...')")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false,
		"print extra diagnostics (currently: list every pinned dependency after a successful --frozen install)")
	bridgeFlagErrors(cmd)

	return cmd
}

func runInstall(deps *installDeps, frozen, noProvenance bool, targetFlag string, skillSubset []string, packages []string) (runErr error) {
	if len(packages) == 1 {
		if handled, err := tryLocalBundleInstall(packages[0], targetFlag, skillSubset, deps.allowInsecure, deps.force); handled {
			return err
		}
	}
	started := time.Now()
	// newModuleDirs are the apm_modules directories of the packages this run
	// fetched; an install the deploy refuses removes them.
	var newModuleDirs []string
	// manifestBefore is apm.yml as it was before the run, when it existed.
	var manifestBefore []byte
	defer func() {
		if runErr != nil && gitops.Interrupted() != nil && !gitops.Writing() {
			removeStoppedModuleDirs(newModuleDirs)
			restoreManifest(manifestBefore)
			return
		}
		var refused *installRefusedError
		if errors.As(runErr, &refused) {
			removeNewLocalCopies(newModuleDirs)
			refused.printEnd()
			runErr = withSilentExitCode(1, runErr)
		}
		var skillList *skillListError
		if errors.As(runErr, &skillList) {
			removeNewLocalCopies(newModuleDirs)
		}
		var mcpFailed *mcpFailedError
		if errors.As(runErr, &mcpFailed) {
			removeNewLocalCopies(newModuleDirs)
			restoreManifest(manifestBefore)
			mcpFailed.printEnd()
			runErr = withSilentExitCode(1, runErr)
		}
		var outside *resolveRefusedError
		if errors.As(runErr, &outside) {
			outside.print()
			runErr = withSilentExitCode(1, runErr)
		}
	}()

	// Determine frozen mode up front (explicit flag or CI default) so apm.yml can
	// be optional in frozen verify-only mode (integrity is checked from lockfile+disk).
	frozenFlag := frozen
	if !frozen && lockfile.IsCIEnvironment() {
		frozen = true
		ux.Info(os.Stderr, "CI environment detected, defaulting to frozen install")
	}

	if len(skillSubset) > 0 {
		if frozen {
			return frozenConflict(frozenFlag, errors.New("--skill is not supported with a frozen install (frozen installs pin exactly what's locked, with no per-package skill selection)"))
		}
		if len(packages) == 0 {
			return usageErrorf("--skill requires at least one positional package to install")
		}
	}
	if deps.dev {
		if frozen {
			return frozenConflict(frozenFlag, errors.New("--dev is not supported with a frozen install (frozen installs pin exactly what's locked, with no section changes)"))
		}
		if len(packages) == 0 {
			return usageErrorf("--dev requires at least one positional package to install")
		}
	}

	// 1. Parse apm.yml — optional in frozen mode.
	var m *manifest.Manifest
	var node *yamllib.Node
	var manifestSource []byte
	data, err := yamlcore.ReadFile("apm.yml", !frozen && len(packages) > 0)
	if err == nil {
		manifestBefore = data
		manifestSource = data
	}
	if !frozen && len(packages) > 0 && os.IsNotExist(err) {
		if data, err = createInstallManifest(targetFlag); err != nil {
			return err
		}
		defer func() {
			if runErr != nil {
				removeCreatedManifest()
			}
		}()
	}
	if err != nil {
		switch {
		case frozen && os.IsNotExist(err):
			m = &manifest.Manifest{} // frozen verifies from lockfile + disk alone
		case os.IsNotExist(err):
			return errNoManifest()
		default:
			return fmt.Errorf("read apm.yml: %w", err)
		}
	} else {
		node, err = yamlcore.SafeLoad(data)
		if err != nil {
			return fmt.Errorf("parse apm.yml: %w", err)
		}
		m, _, err = manifest.ParseManifest(node)
		if err != nil {
			return fmt.Errorf("validate apm.yml: %w", err)
		}
	}

	if err := m.RefuseRootParent(); err != nil {
		return err
	}

	marketplaces, err := newMarketplaceResolver(m)
	if err != nil {
		return err
	}
	marketplaces.frozen = frozen
	lock, _, lockRead := readUninstallLockfile()
	if lockRead == nil && len(packages) > 0 {
		marketplaces.lock = lock
	}

	// 1b. Add positional packages to deps (skip if already in manifest).
	// requestedKeys tracks every positional package's dep key for THIS call
	// (whether newly added or already declared), so --skill can later be
	// scoped to only these dependencies instead of the whole resolved graph.
	requestedKeys := make(map[string]bool)
	marketplaceProvenance := make(map[string]*marketplace.Provenance)
	// existing tracks every dep key ALREADY declared in apm.yml before this
	// call's positional packages are merged in below (deploy.DepRefKey,
	// matching requestedKeys's identity). The install summary (in
	// deployAndFinalize) uses requestedKeys+existing together to tell a
	// genuinely new addition from a dep the user re-requested that was
	// already declared, so it can mute the latter (R9/R10c) instead of
	// presenting it as a fresh install.
	//
	// A pre-existing local/absolute-path dep MUST be normalized (into its
	// copy-materialized apm_modules/_local/<name> key, step 1b-2's job)
	// BEFORE it's used to key this map: a still-IsLocal ref has no
	// deploy.DepRefKey at all ("" -- skipped by the guard below), while the
	// SAME dependency re-requested positionally this call gets normalized
	// (and keyed) immediately in the loop right below. Without normalizing
	// here first, that key-space mismatch made `existing` silently miss an
	// already-declared local-path dependency on every subsequent positional
	// re-install of it, duplicating its apm.yml/lockfile entry instead of
	// recognizing it as already declared. m.ParsedDevDeps is normalized here
	// too (external Tier-2 audit finding, scenario A/B below) so its keys
	// are computed the same way BEFORE existing/existingIsDev is indexed.
	// Decided before anything is written: apm.yml, apm_modules and the lock
	// are untouched when two local packages collide.
	locals := marketplaces.locals
	for _, d := range m.ParsedDeps {
		normalizeLocalDep(d)
		if err := locals.add(d); err != nil {
			return err
		}
	}
	for _, d := range m.ParsedDevDeps {
		normalizeLocalDep(d)
		if err := locals.add(d); err != nil {
			return err
		}
	}
	if err := marketplaces.claims.roots(m); err != nil {
		return err
	}
	existing := make(map[string]bool)
	// existingIsDev tracks, for every key in `existing`, which section it is
	// CURRENTLY declared in (true = devDependencies.apm, false =
	// dependencies.apm). Used below to detect a positional re-install whose
	// --dev flag (or lack thereof) targets the OTHER section than where the
	// dependency is presently declared -- external Tier-2 audit finding: the
	// dedup below previously only ever indexed m.ParsedDeps, so re-installing
	// an already-declared devDependencies.apm entry silently appended a
	// SECOND, duplicate entry into dependencies.apm (and vice versa) instead
	// of relocating it. Per the 2026-07-30 decision (npm `npm i [-D] X`
	// parity), the fix is to MOVE the dependency to the section this call's
	// flag names (moveDependencyBetweenSections below), not to leave it
	// alone or duplicate it.
	existingIsDev := make(map[string]bool)
	// existingByIdentity indexes m.ParsedDeps/m.ParsedDevDeps by canonical
	// repo identity (BUG-1, design.md §2/H2/H7): a positional package
	// sharing GitHub repository identity with an already-declared
	// dependency -- even spelled with different case ("Owner/Repo" vs
	// "owner/repo") -- must resolve to that SAME first-declared dep key
	// below, never appended as a second entry the resolver/deploy would then
	// process as if it were a genuinely different repository (the root
	// cause of "Resolved 2" for one physical repo, shadowed-primitive
	// noise, and a "deployed 0 files" ghost). Local/parent refs have no
	// stable identity (deploy.CanonicalDepKey returns "") and are
	// intentionally excluded -- they keep relying on the exact-string
	// `existing` map above/below.
	existingByIdentity := make(map[string]string)
	// foldedRefByKey remembers which literal ref currently "owns" each
	// first-declared dep key, purely so a same-identity fold below (either
	// against a pre-existing apm.yml entry or an earlier positional package
	// THIS call already processed) can compare selectors (design.md §0/§2:
	// same identity, different ref/selector must never be silently merged
	// without at least a warning -- a fold onto a different Reference is
	// the first-declared ref winning, but the caller is told about it).
	foldedRefByKey := make(map[string]*manifest.DependencyReference)
	indexDeclaredSection := func(refs []*manifest.DependencyReference, isDev bool) {
		for _, d := range refs {
			if k := deploy.DepRefKey(d); k != "" {
				existing[k] = true
				existingIsDev[k] = isDev
				foldedRefByKey[k] = d
				if id := deploy.CanonicalDepKey(d); id != "" {
					if _, ok := existingByIdentity[id]; !ok {
						existingByIdentity[id] = k
					}
				}
			}
		}
	}
	indexDeclaredSection(m.ParsedDeps, false)
	indexDeclaredSection(m.ParsedDevDeps, true)
	persistPackages := make([]newPackage, 0, len(packages))
	plugins := requestedPlugins{}
	// appendedThisCall tracks a dep key ALREADY appended to m.ParsedDeps
	// during THIS loop -- kept separate from `existing` (which must keep
	// meaning "declared before this call" for the R9/R10c "already in
	// apm.yml" label below) so a THIRD or later positional package folding
	// onto the SAME canonical identity as an earlier positional package in
	// this same call (BUG-1) is still recognized as a duplicate and skipped,
	// without marking the first, genuinely-new occurrence as pre-existing.
	appendedThisCall := make(map[string]bool)
	// The lines the Oracle prints while it validates positional packages
	// (core/command_logger.py:276-295, install/manifest_helpers.py:40). A
	// frozen install keeps its own output.
	announce := !frozen && len(packages) > 0
	newPackages := 0
	updatedEntries := 0
	var heldLines []func()
	invalid := 0
	if err := gitops.Stopped(); err != nil {
		return err
	}
	if announce {
		ux.Success(os.Stdout, "Validating %d %s...", len(packages), pluralWord(len(packages), "package", "packages"))
	}
	if !frozen && lockRead == nil && slices.ContainsFunc(packages, readsFiles) {
		if err := recoverDecided(m, marketplaces.lock); err != nil {
			return err
		}
	}
	if len(packages) > 0 {
		// mi-fix (MI2): key by deploy.DepRefKey (RepoURL, or
		// RepoURL/VirtualPath) instead of bare RepoURL, matching the identity
		// used everywhere else below (requestedKeys, marketplaceProvenance).
		// A bare-RepoURL key wrongly matched a second virtual-path package
		// from the same monorepo against an already-declared dep sharing
		// only the RepoURL, silently dropping it. Local/parent refs have no
		// dep key ("") and are skipped so they don't pollute the map.
		for _, pkg := range packages {
			ref, provenance, err := resolvePositionalPackage(pkg, marketplaces)
			if err != nil {
				return withoutPrefixOfMarketplaces(fmt.Sprintf("parse package %q", pkg), err)
			}
			if err := validatePersistableRef(pkg, ref); err != nil {
				return err
			}
			// install/validation.py:155-164.
			if announce && isMissingLocalPath(ref) {
				ux.Error(os.Stdout, "%s -- path does not exist", pkg)
				invalid++
				continue
			}
			// install/validation.py:166-168,241-263: a directory that is no
			// package.
			if dir, ok := localDirWithoutMarkers(ref); announce && ok {
				printNoMarkersHint(dir, deps.verbose)
				// A marketplace plugin is named by its source directory, as
				// Oracle 0.33.0 names it (measured, 128-2/mkt-r1).
				name := pkg
				if provenance != nil {
					name = dir
				}
				ux.Error(os.Stdout, "%s -- no apm.yml, SKILL.md, or plugin.json found", name)
				invalid++
				continue
			}
			// commands/install.py:418-430: an http:// package is valid only
			// with --allow-insecure, and is then declared with
			// allow_insecure: true.
			if ref.IsInsecure() {
				if !deps.allowInsecure {
					printInsecureRefusal(manifest.InsecureDependencyRequirements(manifest.InsecureDependencyURL(ref, m.DefaultHost), true, true))
					invalid++
					continue
				}
				ref.AllowInsecure = true
			}
			// Compute the apm.yml-persisted form from the ORIGINAL ref, BEFORE
			// normalizeLocalDep rewrites RepoURL into the "_local/<name>" key
			// (ToCanonical would otherwise return that key, not the real local
			// path, and apm.yml would round-trip into a bogus github shorthand).
			persistPkg := pkg
			if provenance != nil {
				canonical := ref.ToCanonical(m.DefaultHost)
				if filepath.IsAbs(canonical) {
					// mkt-025's local-marketplace fast path resolves to an
					// absolute filesystem path. Persist it in the most
					// PORTABLE form apm.yml can round-trip: a project-root-
					// relative "./..." path when the resolved plugin lives
					// inside this project tree (committable, works on any
					// machine); otherwise the absolute path unchanged
					// (machine-specific, but still a valid dependency string
					// -- manifest.ParseDepString accepts an absolute local
					// path -- so the very next `apm install` still parses it
					// back).
					canonical = localPathForManifest(canonical)
				}
				persistPkg = canonical
			}
			persistPackages = append(persistPackages, newPackageFor(persistPkg, ref, provenance != nil))

			// Normalize a local/absolute-path dependency into its
			// copy-materialized apm_modules form. Done AFTER persistPkg so the
			// dep key (requestedKeys/marketplaceProvenance/existing) and the
			// resolver/deploy/lockfile all agree on the final "_local/<name>"
			// key (F1: an absolute RepoURL was previously joined onto
			// apm_modules verbatim, producing an invalid clone destination).
			normalizeLocalDep(ref)
			if provenance != nil && ref.LocalSourcePath != "" {
				ref.LocalDeclaredPath = persistPkg
			}
			if err := locals.add(ref); err != nil {
				return err
			}
			key := deploy.DepRefKey(ref)
			plugin := ""
			if provenance != nil {
				plugin = pkg
			}
			if err := marketplaces.claims.add(ref, "", plugin); err != nil {
				return err
			}
			// BUG-1: fold this pkg onto the first-declared dep key sharing
			// its canonical repo identity -- whether that first declaration
			// came from apm.yml (existingByIdentity was seeded above) or an
			// EARLIER positional package this same call already processed
			// (the else-branch below records it as soon as it's seen, so a
			// third/fourth same-repo case variant in one call folds onto the
			// first one too, not just a 1:1 pair).
			if identity := deploy.CanonicalDepKey(ref); identity != "" {
				if firstKey, ok := existingByIdentity[identity]; ok {
					// A frozen install writes no apm.yml and keeps the first-declared
					// ref, as before issue #156; the other installs rewrite it below.
					if winner := foldedRefByKey[firstKey]; frozen && winner != nil && winner.Reference != ref.Reference {
						ux.Warn(os.Stderr, "%s: ref %q conflicts with already-declared %q (%s#%s) -- keeping the first-declared ref",
							pkg, ref.Reference, firstKey, firstKey, winner.Reference)
					}
					key = firstKey
				} else {
					existingByIdentity[identity] = key
					foldedRefByKey[key] = ref
				}
			}
			requestedKeys[key] = true
			if provenance != nil {
				marketplaceProvenance[key] = provenance
				plugins.add(key, foldedRefByKey[key], ref)
			}
			// mi-fix (MI2): compare against the same key computed above
			// (deploy.DepRefKey), not the bare ref.RepoURL. existing itself is
			// intentionally left untouched here -- it distinguishes "declared
			// BEFORE this call" (R9/R10c's "already in apm.yml" label) from a
			// genuinely new addition. appendedThisCall additionally catches a
			// third/later positional package folding onto an identity a
			// PRECEDING positional package (not apm.yml) already added this
			// same call (BUG-1).
			if existing[key] && !appendedThisCall[key] {
				// External Tier-2 audit finding (scenario A/B): a package
				// already declared, but in the OTHER section than this
				// call's --dev flag names, must be MOVED there -- never left
				// alone (which would leave devDependencies.apm/package_type
				// stale, scenario B) and never duplicated into both sections
				// (scenario A).
				if existingIsDev[key] != deps.dev {
					moveDependencyBetweenSections(m, key, deps.dev)
					existingIsDev[key] = deps.dev
				}
				appendedThisCall[key] = true
				// Oracle 0.33.0 rewrites the declared entry to the ref this call
				// names and says so, whether or not the ref changed
				// (install/package_resolution.py:345-378,
				// core/command_logger.py:289-291). apm-go changes the ref alone
				// (issue #156 comment 6290306546, item 1).
				winner := foldedRefByKey[key]
				if frozen {
					continue
				}
				if !declaredEntryUpdated(winner) {
					if announce {
						ux.Success(os.Stdout, "%s (already in apm.yml)", persistPkg)
					}
					continue
				}
				if declaredRefRewritable(winner) && winner.Reference != ref.Reference {
					winner.Reference = ref.Reference
				}
				updatedEntries++
				if announce {
					ux.Success(os.Stdout, "%s (updated ref in apm.yml)", persistPkg)
				}
				continue
			}
			// A second package of this call with the same identity: the first one
			// decided the ref (Oracle 0.33.0, install/package_resolution.py).
			if appendedThisCall[key] {
				if announce {
					ux.Success(os.Stdout, "%s (already in apm.yml)", persistPkg)
				}
				continue
			}
			appendedThisCall[key] = true
			newPackages++
			if announce {
				ux.Success(os.Stdout, "%s", persistPkg)
			}
			// R9/AC42: --dev routes this call's positional packages into
			// devDependencies.apm instead of dependencies.apm. allDirectDeps
			// (resolver root seeding, allDirectDeps-based scans) already
			// treats m.ParsedDevDeps uniformly with m.ParsedDeps, so no other
			// change is needed for resolution/deploy to pick this up.
			if deps.dev {
				m.ParsedDevDeps = append(m.ParsedDevDeps, ref)
			} else {
				m.ParsedDeps = append(m.ParsedDeps, ref)
			}
		}
	}
	if err := gitops.Interrupted(); err != nil {
		return err
	}
	if announce {
		// core/command_logger.py:302-315.
		if invalid == len(packages) {
			ux.Plain(os.Stdout, "All packages failed validation. Nothing to install.")
			return withSilentExitCode(1, errors.New("all packages failed validation"))
		}
		if invalid > 0 {
			ux.Warn(os.Stdout, "%d %s failed validation and will be skipped.", invalid, pluralWord(invalid, "package", "packages"))
		}
		if newPackages+updatedEntries == 0 {
			ux.Progress(os.Stdout, "No new packages to add")
		}
	}

	// 1b-2. Normalize every direct dependency's local/absolute-path form into
	// its copy-materialized apm_modules key (idempotent -- already-normalized
	// positional refs are skipped). Covers apm.yml-declared local deps too, so
	// a bare `apm install` that re-reads a persisted local path (the round-trip
	// after a marketplace-local install) materializes and deploys it the same
	// way the original CLI install did, instead of resolving it in place and
	// silently deploying nothing.
	for _, dep := range m.ParsedDeps {
		normalizeLocalDep(dep)
	}
	for _, dep := range m.ParsedDevDeps {
		normalizeLocalDep(dep)
	}

	// 1c. HTTP dependency policy of the direct dependencies, regular and
	// dev, before anything is fetched (commands/install.py:1819); a frozen
	// install checks its lock first (:1762) and this after.
	if !frozen {
		if err := checkInsecureDirect(allDirectDeps(m), deps.allowInsecure, m.DefaultHost); err != nil {
			return err
		}
	}

	// hasAnyDeps mirrors Python's has_any_apm_deps = bool(apm_deps) or
	// bool(dev_apm_deps): a manifest declaring ONLY devDependencies.apm
	// (zero dependencies.apm entries) still has dependencies to install --
	// every len(m.ParsedDeps) gate below that decides "is there anything to
	// resolve/materialize" must consider dev deps too (F3), or a dev-only
	// project silently resolves/deploys/verifies nothing.
	hasAnyDeps := len(m.ParsedDeps) > 0 || len(m.ParsedDevDeps) > 0

	// A project that detects several harnesses and names no target stops
	// before anything is fetched or written, a frozen install too
	// (core/target_detection.py:1137-1146).
	if t := resolveInstallTargets(targetFlag, m.Target); len(t.ambiguous) > 0 && hasContentToIntegrate(m) {
		return errMultipleHarnesses(t.ambiguous, true)
	}

	// 2. Load existing lockfile
	var existingLock *lockfile.Lockfile
	var existingNode *yamllib.Node
	lockData, lockErr := os.ReadFile("apm.lock.yaml")
	if lockErr == nil {
		lockNode, err := yamlcore.SafeLoad(lockData)
		if err != nil {
			return fmt.Errorf("parse apm.lock.yaml: %w", err)
		}
		existingNode = lockNode
		existingLock, err = lockfile.ParseLockfile(lockNode)
		if err != nil {
			return fmt.Errorf("validate apm.lock.yaml: %w", err)
		}
	} else if !os.IsNotExist(lockErr) {
		return fmt.Errorf("read apm.lock.yaml: %w", lockErr)
	}
	defer func() { runErr = withoutLockedCredentials(runErr, existingLock) }()
	if !frozen && !hasAnyDeps {
		if err := recoverStopped(m, existingLock); err != nil {
			return err
		}
	}

	// 3. Frozen install (frozen mode was resolved up front, incl. CI default).
	if frozen {
		if existingLock == nil {
			return fmt.Errorf("frozen install requires a lockfile but none was found")
		}
		marketplaces.lock = existingLock
		if err := marketplaces.resolveRoots(m, marketplaceProvenance); err != nil {
			return err
		}
		if err := marketplaces.claims.locked(existingLock); err != nil {
			return err
		}
		for _, dep := range allDirectDeps(m) {
			if dep.LocalSourcePath != "" {
				if err := marketplaces.claims.add(dep, "", ""); err != nil {
					return err
				}
			}
		}
		if err := checkFrozenManifestSync(allDirectDeps(m), existingLock); err != nil {
			return err
		}
		if err := checkInsecureDirect(allDirectDeps(m), deps.allowInsecure, m.DefaultHost); err != nil {
			return err
		}
		useLegacyLocalKeys(m, existingLock)
		useLocalKeysForGitPaths(allDirectDeps(m), existingLock)
		useLockedAliases(allDirectDeps(m), existingLock)
		if err := checkFrozenCommitPins(m.Name, existingLock); err != nil {
			return err
		}

		// (A) Disk-only integrity — verified from lockfile + disk, before any
		// network fetch or source materialization, without requiring apm.yml.

		// (A1) Re-verify deployed-file hashes (req-lk-017 / req-sc-001). MUST run
		// before any git download so a tampered deployed file is reported by path.
		// Locked files that are not on disk at all are deployed after (B).
		deployPlan, err := planFrozenDeploy(existingLock, m, node != nil, targetFlag)
		if err != nil {
			return err
		}

		newModuleDirs = absentLockedDirs(existingLock, m)

		// (A2) Registry archives: verify bytes' SHA-256 before extraction
		// (req-lk-013), then safe-extract enforcing path/link/size/entry guards
		// (req-sc-002/004). Offline archive located in CWD by repo basename.
		for i := range existingLock.Dependencies {
			dep := &existingLock.Dependencies[i]
			if dep.Source != "registry" {
				continue
			}
			// A registry lock entry MUST carry a resolved_hash; a missing one is a
			// malformed or tampered lockfile — fail closed rather than skip the
			// integrity gate (req-lk-013).
			if dep.ResolvedHash == "" {
				return fmt.Errorf("frozen install: registry dependency %q has no resolved_hash", dep.UniqueKey())
			}
			// Defense in depth: the extraction root is derived from lockfile
			// repo_url (validated at parse time). Refuse to extract outside
			// apm_modules even if that validation is ever bypassed (req-sc-002).
			destDir := filepath.Join("apm_modules", filepath.FromSlash(dep.ModuleDir()))
			if !archive.Contained("apm_modules", destDir) {
				return fmt.Errorf("frozen install: refusing to extract %q outside apm_modules", dep.RepoURL)
			}
			if err := archive.CheckWithin("apm_modules", destDir); err != nil {
				return fmt.Errorf("frozen install: refusing to extract %q: %w", dep.RepoURL, err)
			}

			archivePath := path.Base(dep.RepoURL) + ".tar.gz"
			_, localErr := os.Stat(archivePath)
			hasLocal := localErr == nil
			info, destErr := os.Stat(destDir)
			materialized := destErr == nil && info.IsDir()

			// Without a trust anchor (local archive or resolved_url) the archive
			// cannot be re-verified. If already materialized, (A1) already verified
			// the deployed files and apm_modules is a rebuilt cache (not deployed in
			// frozen mode) — consistent with the git frozen path's skip-if-present.
			// Otherwise the lockfile is malformed — fail closed.
			if !hasLocal && dep.ResolvedURL == "" {
				if materialized {
					continue
				}
				return fmt.Errorf("frozen install: cannot materialize registry dependency %q (no local archive and no resolved_url)", dep.UniqueKey())
			}

			if hasLocal {
				// Read once, then verify and extract the SAME in-memory bytes so a
				// concurrent swap of the on-disk archive between hash and extract
				// cannot slip unverified bytes through (no reopen -> no TOCTOU).
				data, rErr := os.ReadFile(archivePath)
				if rErr != nil {
					return fmt.Errorf("frozen install: read archive %s: %w", archivePath, rErr)
				}
				if err := lockfile.VerifyArchiveBytes(data, dep.ResolvedHash); err != nil {
					return fmt.Errorf("frozen install: %s: %w", dep.UniqueKey(), err) // entry/expected/actual; no extraction
				}
				if _, exErr := archive.SafeExtractDir(bytes.NewReader(data), destDir, dep.VirtualPath, archive.Limits{
					MaxBytes:   deps.maxArchiveBytes,
					MaxEntries: deps.maxEntries,
					KeepModes:  true,
				}); exErr != nil {
					return fmt.Errorf("frozen install: %s: %w", dep.UniqueKey(), exErr)
				}
				continue
			}

			// Network replay from resolved_url (trust anchor). resolved_url is the
			// trust anchor; re-verify bytes against the lockfile hash before extract.
			// Live registry access is experimental (offline-archive extraction above
			// is not gated — it needs no network).
			if err := experimental.RequireEnabled("registries"); err != nil {
				return fmt.Errorf("frozen install: %w", err)
			}
			client, cErr := registry.ClientForURL(dep.ResolvedURL, m.Registries)
			if cErr != nil {
				return fmt.Errorf("frozen install: %w", cErr)
			}
			body, _, dErr := client.FetchURL(dep.ResolvedURL)
			if dErr != nil {
				return fmt.Errorf("frozen install: fetch %s: %w", dep.UniqueKey(),
					registry.RemediateFetchAuth(dErr, dep.ResolvedURL, m.Registries))
			}
			if err := lockfile.VerifyArchiveBytes(body, dep.ResolvedHash); err != nil {
				return fmt.Errorf("frozen install: %s: %w", dep.UniqueKey(), err)
			}
			if _, exErr := archive.SafeExtractDir(bytes.NewReader(body), destDir, dep.VirtualPath, archive.Limits{
				MaxBytes:   deps.maxArchiveBytes,
				MaxEntries: deps.maxEntries,
				KeepModes:  true,
			}); exErr != nil {
				return fmt.Errorf("frozen install: %s: %w", dep.UniqueKey(), exErr)
			}
		}

		// (B) Source materialization (git download + tree_sha256, req-lk-015) — only
		// when the manifest declares deps (regular or dev). In verify-only mode
		// (no apm.yml) there is nothing to materialize; (A) is the operative
		// integrity gate.
		if hasAnyDeps {
			approvedHTTP, err := checkFrozenInsecure(existingLock, newInsecurePolicy(allDirectDeps(m), deps.allowInsecure, deps.allowInsecureHosts, m.DefaultHost))
			if err != nil {
				return err
			}
			for _, dep := range existingLock.Dependencies {
				if dep.Source == "registry" || dep.Source == "local" {
					continue
				}
				// The lock does not record a local-path dependency's source
				// path, so the loader would take it for a git dependency.
				if strings.HasPrefix(dep.RepoURL, localModulesKeyPrefix) {
					continue
				}
				// req-lk-007: always call LoadPackage rather than short-
				// circuiting on directory existence here -- LoadPackage
				// itself verifies an existing checkout's HEAD against the
				// locked ref before deciding whether to skip re-cloning, so
				// a stale/tampered checkout is replaced rather than
				// silently trusted.
				ref := lockedGitRef(&dep)
				if dep.IsInsecure {
					ref.HTTPApproved = approvedHTTP[dep.UniqueKey()]
				} else {
					useDeclaredScheme(ref, &dep, m, existingLock)
				}
				// Frozen mode already has the authoritative locked commit;
				// prefer it over resolved_ref (which may name a mutable
				// branch, e.g. "main") so the req-lk-007 skip check verifies
				// against the actual pin rather than a ref that could point
				// somewhere else than what was locked.
				resolvedRef := dep.ResolvedCommit
				if resolvedRef == "" {
					resolvedRef = dep.ResolvedRef
				}
				if _, loadErr := deps.loader.LoadPackage(ref, resolvedRef); loadErr != nil {
					return fmt.Errorf("frozen install: download %s: %w", dep.UniqueKey(), loadErr)
				}
			}
			for _, dep := range existingLock.Dependencies {
				// An entry with no tree_sha256, a subdirectory package's
				// (buildLockfile) or any of a lock the Oracle wrote, is
				// pinned by resolved_commit and deployed_file_hashes alone.
				if dep.ResolvedCommit != "" && dep.Source != "registry" && dep.TreeSHA256 != "" && dep.VirtualPath == "" {
					installDir := filepath.Join("apm_modules", filepath.FromSlash(dep.ModuleDir()))
					if err := lockfile.VerifyTreeSHA256(dep.TreeSHA256, installDir, dep.ResolvedCommit); err != nil {
						return fmt.Errorf("frozen install: entry %s: %w", dep.UniqueKey(), err)
					}
				}
			}
		}

		if err := copyMissingLocal(deps.loader, marketplaces, allDirectDeps(m)); err != nil {
			return marketplaces.removeCopies(err)
		}
		if err := marketplaces.checkLockedDependencies(deps.loader); err != nil {
			return marketplaces.removeCopies(err)
		}
		if deployPlan != nil {
			if err := deployPlan.run(deps, m, existingLock, targetFlag); err != nil {
				return err
			}
		}

		if err := gitops.Stopped(); err != nil {
			return err
		}
		ux.Success(os.Stdout, "Frozen install: all dependencies pinned and verified")
		// R12d (prd.md/design.md §3): existingLock.Dependencies is already
		// the exact set (A)/(B) above just re-verified -- --verbose just
		// lists it too, without changing the default success line above.
		if deps.verbose {
			printFrozenVerifiedDeps(os.Stdout, existingLock)
		}
		return nil
	}

	// 4. Resolve dependency graph, unless this is a local-only deploy.
	chosen := resolveInstallTargets(targetFlag, m.Target)
	targets, targetDiags := chosen.targets, chosen.diags
	if !hasAnyDeps {
		if len(targets) == 0 {
			// R16 (prd.md/design.md §3): this message is only printed when
			// nothing else is about to happen either -- either genuinely
			// nothing (an empty project) or local .apm/ primitives that
			// CAN'T be deployed (no target), both cases where "No
			// dependencies to install" is the complete, accurate story.
			// When a target DOES resolve below, printing it here would be
			// immediately contradicted by a deployed-files tree and a
			// mismatched "Installed 0 dependencies" summary -- deferred
			// entirely to deployAndFinalize's post-deploy summary instead
			// (codex M2: decided from the ACTUAL deploy result, not a
			// second up-front scan).
			ux.Info(os.Stdout, "No dependencies to install")
			for _, d := range targetDiags {
				ux.Error(os.Stderr, "%s", d)
			}
			// Local .apm/ primitives with no target to deploy them to is the
			// same failure as the deps-present zero-target gate below: exit 2
			// with the teaching message instead of silently exiting 0 with the
			// primitives ignored (Python parity: "No harness detected" fires
			// whenever there is ANYTHING to integrate -- deps or local
			// primitives; task 07-11-instructions-applyto-parity req #2). An
			// EMPTY project (no deps, no local primitives) keeps exiting 0.
			// Declared MCP servers count too in a project (issue #123 item
			// c57-3), as they do for the Oracle's harness check.
			if len(deploy.CollectLocalPrimitives(".")) > 0 || len(m.MCPServers)+len(m.MCPDevServers) > 0 {
				return errNoDeployTarget(true)
			}
			return nil
		}
	}

	var result *resolver.ResolutionResult
	var regLoader *registry.Loader
	var fetched *fetchedDirsLoader
	// core/command_logger.py:319-347.
	heldLines = append(heldLines, func() {
		if len(packages) > 0 {
			ux.Progress(os.Stdout, "Installing %d new %s...", len(packages), pluralWord(len(packages), "package", "packages"))
		} else {
			ux.Progress(os.Stdout, "Installing dependencies from apm.yml...")
		}
	})
	if !hasAnyDeps {
		printHeldLines(heldLines)
		result = &resolver.ResolutionResult{}
	} else {
		if len(targets) == 0 {
			printHeldLines(heldLines)
			for _, d := range targetDiags {
				ux.Error(os.Stderr, "%s", d)
			}
			return errNoDeployTarget(true)
		}
		marketplaces.lock = existingLock
		marketplaces.say = func(line func()) { heldLines = append(heldLines, line) }
		if err := recoverDecided(m, existingLock); err != nil {
			return err
		}
		if err := marketplaces.resolveRoots(m, marketplaceProvenance); err != nil {
			printHeldLines(heldLines)
			return withoutPrefixOfMarketplaces("resolve", err)
		}
		if err := recoverStopped(m, existingLock); err != nil {
			return err
		}
		err := checkInsecureDirect(allDirectDeps(m), deps.allowInsecure, m.DefaultHost)
		for _, dep := range allDirectDeps(m) {
			if err == nil {
				err = marketplaces.admitLocal(dep)
			}
		}
		if err != nil {
			printHeldLines(heldLines)
			return err
		}
		// Registry access is experimental (API may change); require the opt-in flag
		// before any live registry resolution. Gates network use only — apm.yml
		// registries parsing and lockfile schema stay unconditional.
		for _, d := range allDirectDeps(m) {
			if d.Source == "registry" {
				if err := experimental.RequireEnabled("registries"); err != nil {
					printHeldLines(heldLines)
					return err
				}
				break
			}
		}

		// Composite loader: registry-sourced deps go through the HTTP consumer
		// (wiring credsec sc-003/005/007/008 + lk-013), everything else via git.
		modules := &replacedModules{prefix: installBackupPrefix}
		if placer, ok := deps.loader.(interface {
			PlaceWith(func(string, func(string) error) error)
		}); ok {
			placer.PlaceWith(modules.place)
			defer placer.PlaceWith(nil)
		}
		regLoader = &registry.Loader{
			Place:           modules.place,
			Registries:      m.Registries,
			DefaultRegistry: m.DefaultRegistry,
			ModulesDir:      "apm_modules",
			Next:            deps.loader,
			MaxBytes:        deps.maxArchiveBytes,
			MaxEntries:      deps.maxEntries,
			Cached:          lockedRegistryResolution(existingLock, "apm_modules"),
			LockedHash:      lockedArchiveHash(existingLock),
		}

		newLocalCopies := absentCopies(allDirectDeps(m)...)
		insecure := &insecureLoader{next: regLoader, refs: map[string]*manifest.DependencyReference{},
			policy: newInsecurePolicy(allDirectDeps(m), deps.allowInsecure, deps.allowInsecureHosts, m.DefaultHost)}
		fetched = &fetchedDirsLoader{next: insecure, lock: existingLock, fetched: map[string]bool{}, proxy: newProxyTracker(),
			announce: func(name string) {
				heldLines = append(heldLines, func() { ux.Progress(os.Stdout, "Resolving %s...", name) })
			}}
		if pinner, ok := regLoader.Next.(interface{ PinCheckout(string, gitops.Pin) }); ok {
			fetched.pin = pinner.PinCheckout
		}
		if source, ok := regLoader.Next.(interface{ SubdirCommit(string) string }); ok {
			fetched.subdirCommit = source.SubdirCommit
		}
		defer func() {
			if newModuleDirs == nil {
				newModuleDirs = fetched.keys
			}
		}()
		resolverCfg := marketplaces.config()
		resolverCfg.LoadedCommit = loadedCommit(regLoader, "apm_modules")
		result, err = resolver.Resolve(m, existingLock, deps.tags, fetched, resolverCfg)
		if err != nil {
			modules.rollback()
		} else {
			modules.dropStore()
		}
		printHeldLines(heldLines)
		if err == nil {
			err = insecure.reportInsecure(result.Deps)
		}
		if err != nil {
			removeNewLocalCopies(append(newLocalCopies, marketplaces.absent...))
			if isSilentExit(err) {
				return err
			}
			var outside *archive.ContainmentError
			if errors.As(err, &outside) {
				return &resolveRefusedError{err: err, reason: outside, verbose: deps.verbose, started: started}
			}
			return withoutPrefixOfMarketplaces("resolve", err)
		}
		newModuleDirs = fetched.keys
		// A registry package downloaded again over its directory, because
		// the cache no longer holds what the lock pins, is fetched, with no
		// Resolving line, as Oracle 0.33.0 prints it (measured, A/p1-before).
		for _, d := range result.Deps {
			if d.Kind == resolver.KindRegistry && regLoader.Downloaded(d.Key) {
				fetched.fetched[d.Key] = true
			}
		}
		marketplaces.addProvenance(marketplaceProvenance, result.MarketplaceProvenance)
	}

	// 5. Build lockfile. effectiveSubsets (design.md §1.2c, codex C2) is
	// computed ONCE here and fed to both buildLockfile and deployAndFinalize
	// below, so apm.yml, apm.lock.yaml, and the actual deploy filter can
	// never disagree about which skills a dependency gets (BUG-2).
	effectiveSubsets := effectiveSkillSubsets(m, requestedKeys, skillSubset)
	offered, err := skillsOffered(result.Deps, marketplaceProvenance, "apm_modules")
	if err != nil {
		return err
	}
	applyOfferedSkills(effectiveSubsets, offered, m, result.Deps, skillRequest{requestedKeys, existing, skillSubset, existingLock, marketplaceProvenance})

	// H3 (design.md §1.2f, prd.md B2-6): a brand-new --skill name THIS call
	// introduces must be validated against the requested dependency's actual
	// resolved skills BEFORE any write happens -- apm.lock.yaml, apm.yml, and
	// deploy.Run's target-directory writes all still lie ahead of this point.
	// A typo'd name fails the whole install closed with zero partial state,
	// rather than silently persisting a subset that deploys 0 files.
	if err := validateNewSkillNames(result, requestedKeys, skillSubset, offered); err != nil {
		return err
	}

	newLock, err := buildLockfile(result, existingLock, regLoader, effectiveSubsets, skillSubset, requestedKeys, noProvenance, marketplaceProvenance, marketplaces.localDeps(m), "apm_modules")
	if err != nil {
		return err
	}
	var installProxy *proxyTracker
	if fetched != nil {
		installProxy = fetched.proxy
	}
	installProxy.applyKeptRemotes(newLock)

	// R9.4/AC45: mark every DIRECT devDependencies.apm entry's lockfile
	// record with package_type, mirroring upstream's package_type:
	// marketplace_plugin marker (research/eval-real-run-20260728.md §D5).
	// Keyed off m.ParsedDevDeps -- not deps.dev/this call's --dev flag --
	// so a bare `apm install` that merely re-resolves an already-declared
	// devDependencies.apm entry keeps reporting the same package_type
	// (idempotency: TestRunInstall_DevDependency_SecondBareInstallIsNoOp).
	// Transitive dependencies pulled in BY a dev dependency are NOT marked:
	// devKeys only ever contains direct entries.
	if len(m.ParsedDevDeps) > 0 {
		devKeys := make(map[string]bool, len(m.ParsedDevDeps))
		for _, d := range m.ParsedDevDeps {
			if k := deploy.DepRefKey(d); k != "" {
				devKeys[k] = true
			}
		}
		for i := range newLock.Dependencies {
			if devKeys[newLock.Dependencies[i].UniqueKey()] {
				newLock.Dependencies[i].PackageType = lockfile.PackageTypeMarketplacePlugin
			}
		}
	}

	// 6-9. Deploy primitives, no-op check, write lockfile, persist packages.
	err = deployAndFinalize(m, targetFlag, effectiveSubsets, skillSubset, requestedKeys, existing, persistPackages, deps.dev, len(requestedKeys) > 0, requestedKeys, result, newLock, existingLock, existingNode, node, false, deps.force,
		&installRun{started: started, localDeclared: declaredPaths(marketplaces.localDeps(m)), targetFlag: targetFlag, noProvenance: noProvenance,
			newPackages: newPackages, verbose: deps.verbose, manifestTargets: len(m.Target) > 0,
			fetched: fetchedKeys(fetched), proxy: installProxy, force: deps.force, manifestSource: manifestSource, virtualBranch: virtualBranchOf(regLoader), unpackLocked: unpackLocked(m, deps)}, nil, nil)
	if err == nil {
		err = marketplaces.recordInstalledRefs(newLock)
	}
	return err
}

// printFrozenVerifiedDeps lists every dependency a successful --frozen
// install just pinned+verified -- R12d (prd.md/design.md §3): --verbose-only
// detail behind the unchanged default "Frozen install: all dependencies
// pinned and verified" summary line. lock is existingLock, the same
// dependency set steps (A)/(B) above already walked; nothing new is
// computed here.
func printFrozenVerifiedDeps(w io.Writer, lock *lockfile.Lockfile) {
	if lock == nil || len(lock.Dependencies) == 0 {
		return
	}
	items := make([]ux.Item, len(lock.Dependencies))
	for i := range lock.Dependencies {
		items[i] = ux.Item{Text: lock.Dependencies[i].Label()}
	}
	ux.List(w, items)
}

func withoutLockedCredentials(err error, lock *lockfile.Lockfile) error {
	if lock == nil {
		return err
	}
	for i := range lock.Dependencies {
		err = manifest.WithoutCredentials(err, lock.Dependencies[i].RepoURL)
	}
	return err
}

func tryLocalBundleInstall(bundleArg, targetFlag string, skillSubset []string, allowInsecure, force bool) (handled bool, err error) {
	fi, statErr := os.Stat(bundleArg)
	if statErr != nil {
		return false, nil // not an existing filesystem path -> not a bundle
	}

	info, detectErr := localbundle.DetectLocalBundle(bundleArg)
	if detectErr != nil {
		var lockErr *localbundle.LockfileError
		if errors.As(detectErr, &lockErr) {
			return true, lockErr
		}
		return true, fmt.Errorf("bundle security check failed: %w", detectErr)
	}
	if info == nil {
		// IM7: an archive-shaped path that isn't a recognized bundle gets a
		// targeted usage error (naming the extension) instead of silently
		// falling through to the registry-clone path, which would just fail
		// confusingly later. A bare directory (e.g. a local dependency
		// checkout with no plugin.json) DOES fall through -- `apm-go install
		// ./packages/source-pkg` is a supported local-path dependency
		// install, unrelated to bundle detection.
		lower := strings.ToLower(bundleArg)
		if !fi.IsDir() && (strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")) {
			return true, fmt.Errorf("%q is not a valid APM bundle archive (no plugin.json found at the bundle root). "+
				"Use 'apm-go install org/package' for registry installs, or repack the source with 'apm-go pack'", bundleArg)
		}
		return false, nil
	}
	defer info.Cleanup()

	// Local-bundle install is an imperative deploy: it does not interact
	// with the dependency resolver, MCP, or registry machinery, so flags
	// that only make sense for THAT pipeline are rejected with a single
	// consolidated error (Python: install/local_bundle_handler.py:64-75).
	// --mcp is excluded from this set because runInstall is never reached
	// for an --mcp invocation (installCmd routes it to runMCPInstall
	// first) -- mirroring Python's `not mcp_name` gate one level up.
	var rejected []string
	if len(skillSubset) > 0 {
		rejected = append(rejected, "--skill")
	}
	if allowInsecure {
		rejected = append(rejected, "--allow-insecure")
	}
	if len(rejected) > 0 {
		return true, fmt.Errorf("the following flag(s) are not valid with a local bundle install (%s): %s. "+
			"Local-bundle install is an imperative deploy and does not interact with the dependency "+
			"resolver, MCP, registry, or policy machinery", bundleArg, strings.Join(rejected, ", "))
	}

	return true, runLocalBundleInstall(info, bundleArg, targetFlag, force)
}

func runLocalBundleInstall(info *localbundle.BundleInfo, bundleArg, targetFlag string, force bool) error {
	var errs []string
	if info.HasPackMeta {
		errs = localbundle.VerifyBundleIntegrity(info.SourceDir, info.PackMeta)
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	if !info.HasLockfile {
		ux.Warn(os.Stderr, "Bundle has no apm.lock.yaml -- skipping integrity check. "+
			"This bundle may have been produced by an older or non-apm-go tool.")
	} else if !info.HasPackMeta {
		ux.Warn(os.Stderr, "Bundle has an apm.lock.yaml but no 'pack:' metadata section -- skipping integrity check.")
	} else if len(errs) > 0 {
		ux.Error(os.Stderr, "Bundle integrity check failed:")
		items := make([]ux.Item, len(errs))
		for i, e := range errs {
			items[i] = ux.Item{Text: e}
		}
		ux.List(os.Stderr, items)
		return fmt.Errorf("bundle integrity check failed for %s", bundleArg)
	}

	targets, targetDiags, m, err := resolveBundleTargets(targetFlag)
	if err != nil {
		return err
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	for _, d := range targetDiags {
		ux.Warn(os.Stderr, "%s", d)
	}
	if len(targets) == 0 {
		ux.Warn(os.Stdout, "No active targets resolved -- nothing will be deployed. Pass --target to select one explicitly.")
		return nil
	}

	if warning := localbundle.CheckTargetMismatch(info.PackTargets, targets); warning != "" {
		ux.Warn(os.Stderr, "%s", warning)
	}

	var packMeta *bundle.PackMetadata
	if info.HasPackMeta {
		packMeta = &info.PackMeta
	}
	lock, lockNode, err := readBundleLock()
	if err != nil {
		return err
	}
	earlier := localbundle.EarlierFiles(info.SourceDir, packMeta, targets)
	claimEarlierBundleFiles(lock, earlier)
	opts := bundleOptions(lock, m, force)
	result, err := localbundle.IntegrateLocalBundle(info.SourceDir, packMeta, targets, ".", opts)
	if err == nil {
		err = gitops.Stopped()
	}
	if err != nil {
		return fmt.Errorf("deploy local bundle: %w", err)
	}
	useBundleNames(lock, result)
	for _, d := range result.Diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	for _, n := range result.Notes {
		if n.Info {
			ux.Info(os.Stdout, "%s", commandNoteText(n))
		} else {
			ux.Warn(os.Stderr, "%s", commandNoteText(n))
		}
	}
	written := len(result.Files) + len(result.Staged)
	var unfinished error
	cleaned := false
	hooks := &deploy.HookOutcome{}
	printHooks := func() {
		printChangedHooks(cmp.Or(result.Slug, "the bundle"), slices.Concat(result.ChangedHooks, hooks.Added))
	}
	if result.Unfinished != nil {
		unfinished = fmt.Errorf("deploy local bundle: %w", result.Unfinished)
		if written == 0 {
			return unfinished
		}
	} else {
		cleaned = cleanRetiredFiles(lock, "instruction", retiredInstructionFiles(result, info.SourceDir, packMeta, targets, lock))
		cleaned = cleanRetiredFiles(lock, "hook", retiredHookFiles(result, targets, lock)) || cleaned
		cleaned = cleanRetiredFiles(lock, "agent and command", result.RetiredPrimitiveFiles(earlier, lock.LocalDeployedFiles)) || cleaned
		before := lock
		lock, hooks = installBundleHooks(lock, result, targets)
		if hooks.Err != nil {
			unfinished = fmt.Errorf("deploy local bundle: %w", hooks.Err)
		}
		cleaned = cleaned || len(hooks.Written) > 0 || !lockfile.IsSemanticEqual(before, lock)
		cleaned = dropMissingBundleRecords(lock, localbundle.DeployPaths(info.SourceDir, packMeta, ".", opts)) || cleaned
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	if written == 0 && len(result.Hooks) == 0 && !cleaned {
		ux.Info(os.Stdout, "No files deployed from local bundle%s", skippedSuffix(result.Kept))
		return nil
	}

	if err := persistLocalBundleDeployment(result, lock, lockNode); err != nil {
		printHooks()
		return errors.Join(unfinished, err)
	}
	if unfinished != nil {
		printHooks()
		ux.Warn(os.Stderr, "the bundle is installed in part: %d %s recorded in apm.lock.yaml; fix the error below and run the same command again",
			written, pluralWord(written, "file", "files"))
		return unfinished
	}

	if written == 0 && len(result.Hooks) > 0 {
		ux.Success(os.Stdout, "Installed the hooks of local bundle %s%s", bundleArg, skippedSuffix(result.Kept))
	} else {
		ux.Success(os.Stdout, "Installed %d file(s) from local bundle %s%s", len(result.Files), bundleArg, skippedSuffix(result.Kept))
	}
	if len(result.Files) > 0 {
		ux.Tree(os.Stdout, deployedFilesTree(bundleArg+" (local bundle)", result.Files))
	}
	printHooks()
	printRemovedHooks(hooks, "")
	printStagedHint(result, targets)
	return nil
}

func persistLocalBundleDeployment(result *localbundle.IntegrateResult, lf *lockfile.Lockfile, existingNode *yamllib.Node) error {
	recordBundleFiles(lf, result)
	dropDeployedRecords(lf, result.Staged)
	lf.LocalStagedFiles = mergedPaths(lf.LocalStagedFiles, result.Staged)
	lf.LocalStagedHashes = mergedHashes(lf.LocalStagedHashes, result.StagedHashes)

	if existingNode == nil && len(lf.LocalDeployedFiles)+len(lf.LocalStagedFiles)+len(lf.HookConfigs) == 0 {
		return nil
	}
	outBytes, err := lockfile.WriteLockfile(lf, existingNode)
	if err != nil {
		return fmt.Errorf("serialize lockfile: %w", err)
	}
	return writeLockfileBytes(outBytes)
}

// allDirectDeps returns every direct (root) dependency a manifest declares,
// production and dev alike: m.ParsedDeps followed by m.ParsedDevDeps (F3 —
// devDependencies.apm participates in the same direct-dependency scans as
// dependencies.apm: the insecure-http-scheme policy gate, the "Resolving
// X..." progress log, and the registries-experimental-feature gate; mirrors
// Python's all_apm_deps = apm_deps + dev_apm_deps). The resolver's own root
// queue is seeded separately (resolver.collectResolutionRootDeps), not via
// this helper.
func allDirectDeps(m *manifest.Manifest) []*manifest.DependencyReference {
	if len(m.ParsedDevDeps) == 0 {
		return m.ParsedDeps
	}
	all := make([]*manifest.DependencyReference, 0, len(m.ParsedDeps)+len(m.ParsedDevDeps))
	all = append(all, m.ParsedDeps...)
	all = append(all, m.ParsedDevDeps...)
	return all
}

// containsSkillWildcard reports whether skillSubset contains the '*' RESET
// sentinel (install.md: "--skill '*' resets to install all skills"),
// mirroring Python's install.py (~1387-1393): any occurrence -- even mixed
// with other names, e.g. `--skill review --skill '*'` -- means "install ALL
// skills," the same as never passing --skill at all. Every consumer of
// skillSubset (deploy-time filtering via deploy.SkillFilter, lockfile
// skill_subset persistence in buildLockfile, apm.yml skills: persistence in
// persistPackagesToManifest) checks this instead of treating skillSubset as
// a literal name list, so a package's actual skill named "*" (unlikely but
// not impossible) is never mistaken for the reset.
func containsSkillWildcard(skillSubset []string) bool {
	for _, s := range skillSubset {
		if s == "*" {
			return true
		}
	}
	return false
}

// effectiveSkillSubsets is BUG-2's single per-dependency skill-subset
// computation point (design.md §1.2c, codex C2): every consumer that needs
// to know "which skills does dependency X actually get" -- apm.yml
// persistence (persistPackagesToManifest), apm.lock.yaml's skill_subset
// field (buildLockfile), and deploy.Run's SkillFilter (deployAndFinalize) --
// derives its answer from this SAME map, keyed by deploy.CanonicalDepKey,
// instead of each independently re-deriving "the effective subset" from
// this call's raw CLI flags alone (which only ever describes the packages
// THIS call named, not every other already-declared dependency that may
// carry its own persisted subset from an earlier install).
//
// Rules (mirrors Python issue #1771's normalize_and_merge_skill_subset):
//  1. Every direct dependency (m.ParsedDeps + m.ParsedDevDeps, F3) that
//     already carries a persisted SkillSubset seeds the map with it.
//  2. A dependency requestedKeys marks as targeted by THIS call (keyed the
//     same way requestedKeys itself is built in runInstall, deploy.DepRefKey)
//     has cliSubset UNION'd into whatever it already carries -- narrowing is
//     additive across repeated installs, never destructive.
//  3. The '*' RESET sentinel anywhere in cliSubset (containsSkillWildcard,
//     even mixed with concrete names) DELETES that dependency's entry
//     entirely: "no entry" is the map's only representation of "deploy every
//     skill" (H6 invariant -- a value is never an empty slice).
//  4. DUPLICATE manifest entries sharing one canonical identity (a
//     pre-BUG-1-fix polluted apm.yml, e.g. `Owner/Repo` AND `owner/repo` as
//     two entries): their persisted subsets are UNION'd, and if ANY of the
//     duplicates carries no subset at all ("deploy everything"), the whole
//     identity gets NO filter entry -- the widest reading always wins. A
//     later entry must never silently OVERWRITE an earlier one's subset
//     (re-verification codex gate finding): the resolver folds duplicates
//     onto the first-declared ref, so an overwrite would deploy-filter with
//     entry B's subset against entry A's content -- worst case deploying
//     zero files and letting stale reconciliation delete entry A's
//     still-wanted skills. Widest-wins can never delete anything. A
//     warning is emitted so the user cleans the duplicate up.
func effectiveSkillSubsets(m *manifest.Manifest, requestedKeys map[string]bool, cliSubset []string) map[string][]string {
	result, duplicates := persistedSkillSubsets(m)
	for _, repoURL := range duplicates {
		ux.Warn(os.Stderr, "apm.yml declares %q more than once (case/spelling variants of the same repository) -- consider removing the duplicate entry", repoURL)
	}
	wildcard := containsSkillWildcard(cliSubset)

	// Pass 2 -- this call's CLI narrowing on the requested dependencies.
	// Runs after the duplicate resolution above: an explicit --skill flag
	// NOW expresses fresh user intent and applies even when a stale
	// duplicate had widened the persisted state.
	if len(cliSubset) == 0 {
		return result
	}
	for _, dep := range allDirectDeps(m) {
		identity := deploy.CanonicalDepKey(dep)
		if identity == "" || !requestedKeys[deploy.DepRefKey(dep)] {
			continue
		}
		if wildcard {
			delete(result, identity)
			continue
		}
		// Belt-and-braces for the H6 invariant (no empty slice may enter
		// the filter map): an all-blank cliSubset unions to empty when
		// nothing was persisted. validateNewSkillNames rejects that input
		// before any write, so this branch is unreachable in practice --
		// but this map must uphold the invariant on its own, not by
		// trusting a distant caller.
		if u := unionSortedSkills(result[identity], cliSubset); len(u) > 0 {
			result[identity] = u
		}
	}
	return result
}

// persistedSkillSubsets is pass 1 of effectiveSkillSubsets, which prints
// nothing: the persisted subsets with rule 4's duplicate handling, and the
// RepoURL of each entry that repeats an earlier identity, for the caller to
// warn about. uninstall's trial deploy uses it alone, so the warning install
// already gave is not printed again.
func persistedSkillSubsets(m *manifest.Manifest) (subsets map[string][]string, duplicates []string) {
	result := make(map[string][]string)

	// duplicateBare marks identities declared MORE THAN ONCE where at least
	// one duplicate carries no subset ("deploy everything" outvotes a
	// sibling's narrowing). A single subset-free entry is just the normal
	// "no subset" case and must NOT block the CLI narrowing
	// of effectiveSkillSubsets' pass 2.
	occurrences := make(map[string]int)
	bareSeen := make(map[string]bool)
	for _, dep := range allDirectDeps(m) {
		identity := deploy.CanonicalDepKey(dep)
		if identity == "" {
			continue
		}
		occurrences[identity]++
		if occurrences[identity] > 1 {
			duplicates = append(duplicates, dep.RepoURL)
		}
		if len(dep.SkillSubset) > 0 {
			result[identity] = unionSortedSkills(result[identity], dep.SkillSubset)
		} else {
			bareSeen[identity] = true
		}
	}
	// Widest-wins resolution, deliberately AFTER the whole walk so it is
	// order-independent: a subset-free duplicate outvotes its siblings'
	// narrowing whether it appears before or after them. A SINGLE
	// subset-free entry (occurrences == 1) is just the ordinary "no subset"
	// case -- no map entry exists for it anyway.
	for identity := range bareSeen {
		if occurrences[identity] > 1 {
			delete(result, identity)
		}
	}
	return result, duplicates
}

// validateNewSkillNames enforces H3's atomicity requirement (design.md
// §1.2f, prd.md B2-6): a --skill name THIS call introduces must match at
// least one skill primitive among the dependencies THIS call targeted
// (requestedKeys), or the whole install fails BEFORE any write (this is
// called before buildLockfile/deployAndFinalize -- no apm.lock.yaml,
// apm.yml, or target-directory write has happened yet). "At least one",
// not "every", targeted dependency, deliberately: a single --skill flag
// list applies uniformly across every positional package this call names
// (effectiveSkillSubsets unions the SAME cliSubset into each targeted dep),
// so installing two DIFFERENT repos together with a shared --skill list
// naming one skill from each repo must not be treated as a typo just
// because neither repo happens to have the OTHER repo's skill -- only a
// name absent from ALL targeted repos is a genuine typo. Only checked
// against cliSubset (this call's raw --skill flags, not the union'd
// effective subset) -- an already-persisted name from an earlier install
// that no longer matches is a separate, non-fatal case (deploy.Run's own
// skillSubsetDiags warning, not this function). The '*' RESET sentinel
// never names a real skill, so it's exempt.
//
// Scope of "before any write" (codex gate, recorded by-design): resolution
// has already materialized apm_modules/ by the time this runs -- that's the
// vendor CACHE, not one of the three account states B2-6's atomicity
// protects (apm.yml, apm.lock.yaml, deployed target files), and EVERY
// post-resolution failure path (deploy error, lockfile write error) leaves
// it refreshed the same way. Moving resolution into a temp dir just for
// this check would be a cross-cutting architectural change for no
// account-state benefit.
func validateNewSkillNames(result *resolver.ResolutionResult, requestedKeys map[string]bool, cliSubset []string, offered map[string]offeredSkills) error {
	if len(cliSubset) == 0 || containsSkillWildcard(cliSubset) {
		return nil
	}
	var names []string
	for _, s := range cliSubset {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			// A blank name would vanish in unionSortedSkills' trimming; for
			// a dependency with no persisted subset that union comes out
			// EMPTY, and an empty slice in SkillFilter.Subsets means
			// "deploy zero skills" (H6 forbids exactly that state). Reject
			// loudly instead of silently deploying nothing.
			return fmt.Errorf("--skill: skill name must be a non-empty string")
		}
		names = append(names, trimmed)
	}

	availableAnywhere := make(map[string]bool)
	var offers strings.Builder
	for _, dep := range result.Deps {
		if !requestedKeys[dep.Key] {
			continue
		}
		if plugin, ok := offered[dep.Key]; ok {
			for _, name := range plugin.names {
				availableAnywhere[name] = true
			}
			fmt.Fprintf(&offers, "; %s offers %s", plugin.plugin, strings.Join(plugin.names, ", "))
			continue
		}
		prims, err := deploy.CollectDependencyPrimitives(dep.Key, filepath.Join("apm_modules", filepath.FromSlash(dep.ModuleDir())))
		if err != nil {
			return fmt.Errorf("deploy: %w", err)
		}
		for _, p := range prims {
			if p.Type == deploy.TypeSkills {
				availableAnywhere[p.Name] = true
			}
		}
	}

	var unknown []string
	for _, name := range names {
		if !availableAnywhere[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		err := fmt.Errorf("--skill %s: unknown skill(s) %s%s", strings.Join(cliSubset, ", "), strings.Join(unknown, ", "), &offers)
		if offers.Len() > 0 {
			return &skillListError{err}
		}
		return err
	}
	return nil
}

// normalizeDeployPath canonicalizes a deployed-file path purely for the
// STALE-vs-CLAIMED equality check below -- never used as the key handed to
// RemoveDeployedFiles/DeployedHashes, which must still receive the path
// EXACTLY as recorded in the lockfile (that original string is the hash-map
// key). Guards against the same logical path comparing unequal across two
// lockfile snapshots due to representational drift alone (redundant "./"
// segments, or a backslash-separated path from a hand-edited/legacy
// lockfile) -- codex final-gate finding: without this, a path that is
// genuinely still claimed could be misread as stale by a raw string
// comparison. filepath.ToSlash is NOT used here: on a Unix CI runner it is a
// no-op (backslash is a legal filename byte there, not a separator), so it
// would silently fail to normalize a legacy Windows-authored lockfile path
// read on Linux (a second codex final-gate finding) -- replace explicitly
// instead, unconditionally, regardless of the host OS.
// mergeDeployedFiles combines the existing lockfile's deployed_files with
// this run's deploy output, dropping an old entry only when os.Stat says the
// file does not exist under deployRoot. This handles re-install with a
// different --target (old target's files survive and stay tracked) without
// preserving files that were deliberately removed (e.g. stale-skill
// reconciliation). A path that cannot be read (a permission error) is kept:
// it may still be on disk, and without its record no later run cleans it.
func mergeDeployedFiles(oldFiles []string, oldHashes map[string]string, newFiles []string, newHashes map[string]string, deployRoot string) ([]string, map[string]string) {
	return mergeDeployedFilesIf(oldFiles, oldHashes, newFiles, newHashes, func(f string) bool {
		_, err := os.Stat(filepath.Join(deployRoot, filepath.FromSlash(f)))
		return !errors.Is(err, os.ErrNotExist)
	})
}

// mergeDeployedFilesIf adds to this run's deploy output each old entry that
// the run did not produce and that keep accepts, with its old hash.
func mergeDeployedFilesIf(oldFiles []string, oldHashes map[string]string, newFiles []string, newHashes map[string]string, keep func(file string) bool) ([]string, map[string]string) {
	seen := make(map[string]bool, len(newFiles))
	merged := make(map[string]string, len(oldHashes)+len(newHashes))
	for _, f := range newFiles {
		seen[f] = true
	}
	for k, v := range newHashes {
		merged[k] = v
	}
	for _, f := range oldFiles {
		if seen[f] || !keep(f) {
			continue
		}
		newFiles = append(newFiles, f)
		seen[f] = true
	}
	for k, v := range oldHashes {
		if _, ok := merged[k]; !ok && seen[k] {
			merged[k] = v
		}
	}
	sort.Strings(newFiles)
	return withoutOrphanSkillDirs(newFiles, merged), merged
}

func normalizeDeployPath(p string) string {
	return path.Clean(strings.ReplaceAll(p, "\\", "/"))
}

// skillNameFromDeployPath extracts the skill name from a deploy path shaped
// like ".agents/skills/<name>/...", ".claude/skills/<name>/...", or
// "<bundle>/skills/<name>/..." (every skill deploy root deploy.Run
// produces) -- the segment immediately following a "skills" path segment.
// ok is false for any path with no "skills" segment (or "skills" as the
// final segment, which no real deploy ever produces).
func skillNameFromDeployPath(p string) (name string, ok bool) {
	segs := strings.Split(normalizeDeployPath(p), "/")
	for i, seg := range segs {
		if seg == "skills" && i+1 < len(segs) {
			return segs[i+1], true
		}
	}
	return "", false
}

// reconcileStaleSkillDeployments is the pollution-convergence half of BUG-2
// (design.md §1.2g, codex C1, prd.md B2-3/AC-B2-7): it removes a dependency's
// skill files that a --skill subset narrowing excluded, deliberately narrow
// in ways two rounds of codex final-gate review found an earlier draft was
// not (that draft treated every lockfile-recorded path as fair game for
// deletion on every install, keyed purely by "is this path claimed by MY
// dependency's fresh entry" -- both too broad an ELIGIBILITY test and too
// narrow a CLAIM test):
//
//   - Eligibility is decided PER SKILL NAME, not per dependency or per raw
//     path: a stale path under dependency D is only a deletion CANDIDATE
//     when (a) it's a skill deploy path (skillNameFromDeployPath) and (b)
//     that specific skill name is ABSENT from D's fresh SkillSubset. A
//     dependency with no active subset at all (full install, or a --skill
//     '*' RESET) never has anything considered here. Critically, a skill
//     that IS still in the fresh subset is never a candidate even if this
//     particular path (e.g. one target's copy) momentarily isn't claimed --
//     that disappearance is a --target selection change between calls, not
//     a subset narrowing, and this mechanism must not conflate the two.
//   - The CLAIM check (is this path still wanted by anything) stays GLOBAL
//     across the WHOLE fresh lockfile, not scoped to the same dependency's
//     own fresh entry -- an earlier revision that scoped it per-dependency
//     could delete a path a DIFFERENT dependency has since taken ownership
//     of (same path, matching old hash, but now serving a new owner).
//   - Non-skill paths (instructions/agents/commands/hooks) are never
//     eligible at all -- this mechanism only ever prunes skill deploys.
//
// The local bucket (LocalDeployedFiles) is out of scope entirely: --skill
// only ever applies to a declared git dependency's SkillSubset, never to the
// project's own local .apm/ content, so pruning "stale" local files here
// would be scope creep with no --skill-narrowing justification.
//
// Ownership-aware on top of all of the above: a stale path is only deleted
// when its on-disk content still matches the OLD recorded hash (deploy.
// RemoveDeployedFiles, reused rather than reimplemented) -- a user-modified
// file, a file some OTHER dependency's NEW deployment has since taken over
// (its hash won't match the stale entry's old one), or a file that's already
// gone are all left untouched, reported via the returned diagnostics
// (printed as warnings by the caller) instead of silently vanishing or
// silently staying forever.
func reconcileStaleSkillDeployments(existingLock, newLock *lockfile.Lockfile, projectDir string) []string {
	if existingLock == nil {
		return nil
	}

	// newByKey looks up each dependency's FRESH lock entry by its identity
	// (UniqueKey: RepoURL[/VirtualPath]), to read its fresh SkillSubset.
	newByKey := make(map[string]*lockfile.LockedDep, len(newLock.Dependencies))
	for i := range newLock.Dependencies {
		newByKey[newLock.Dependencies[i].UniqueKey()] = &newLock.Dependencies[i]
	}

	// claimedAnywhere is every path ANY dependency -- OR the local bucket --
	// in the freshly-rebuilt lockfile still deploys this run, normalized --
	// deliberately global (not scoped to the old path's own dependency), so
	// a path some OTHER dependency or the project's own local content has
	// since taken ownership of is never deleted out from under its new
	// owner. The local bucket itself is never a PRUNING candidate (--skill
	// doesn't apply to it), but it must still count as a claim.
	claimedAnywhere := make(map[string]bool)
	for _, d := range newLock.Dependencies {
		for _, f := range d.DeployedFiles {
			claimedAnywhere[normalizeDeployPath(f)] = true
		}
	}
	for _, f := range newLock.LocalDeployedFiles {
		claimedAnywhere[normalizeDeployPath(f)] = true
	}

	var diags []string
	for _, old := range existingLock.Dependencies {
		fresh, ok := newByKey[old.UniqueKey()]
		// A dependency absent from the fresh lock, or present but with no
		// active skill subset (full install / '*' RESET), is never touched
		// by this mechanism -- an actually-removed dependency is
		// uninstall's job, not an automatic side effect of install/update.
		if !ok || len(fresh.SkillSubset) == 0 {
			continue
		}
		freshSubset := make(map[string]bool, len(fresh.SkillSubset))
		for _, s := range fresh.SkillSubset {
			freshSubset[s] = true
		}

		var stale []string
		for _, f := range old.DeployedFiles {
			name, isSkillPath := skillNameFromDeployPath(f)
			if !isSkillPath {
				continue // never prune a non-skill deploy path
			}
			if freshSubset[name] {
				// This skill is STILL selected -- its path merely not being
				// claimed this run reflects a --target change, not a subset
				// narrowing; never a deletion candidate.
				continue
			}
			if claimedAnywhere[normalizeDeployPath(f)] {
				continue // some OTHER dependency has since taken this path over
			}
			stale = append(stale, f)
		}
		if len(stale) == 0 {
			continue
		}
		_, _, keptDiags := deploy.RemoveDeployedFiles(projectDir, stale, old.DeployedHashes)
		diags = append(diags, keptDiags...)
	}

	return diags
}

// unionSortedSkills merges add into existing, trimming, deduplicating, and
// sorting the result (Python parity: normalize_and_merge_skill_subset).
func unionSortedSkills(existing, add []string) []string {
	seen := make(map[string]bool, len(existing)+len(add))
	merged := make([]string, 0, len(existing)+len(add))
	for _, group := range [][]string{existing, add} {
		for _, s := range group {
			s = strings.TrimSpace(s)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			merged = append(merged, s)
		}
	}
	sort.Strings(merged)
	return merged
}

// hasMarketplaceProvenance reports whether any of the four mkt-031
// marketplace provenance fields are populated on a locked dependency, used by
// buildLockfile's mkt-032 carry-forward to decide whether an existing
// lockfile entry has anything worth copying forward.
func hasMarketplaceProvenance(d *lockfile.LockedDep) bool {
	return d.DiscoveredVia != "" || d.MarketplacePluginName != "" || d.SourceURL != "" || d.SourceDigest != ""
}

// buildLockfile converts a resolution result into the lockfile that would be
// written for it, without touching disk (steps 5). Shared by runInstall and
// runUpdate so both build the same lockfile shape from a resolution result.
func buildLockfile(result *resolver.ResolutionResult, existingLock *lockfile.Lockfile, regLoader *registry.Loader, effectiveSubsets map[string][]string, skillSubset []string, requestedKeys map[string]bool, noProvenance bool, marketplaceProvenance map[string]*marketplace.Provenance, localDeps map[string]*manifest.DependencyReference, modulesDir string) (*lockfile.Lockfile, error) {
	existingVersion := ""
	if existingLock != nil {
		existingVersion = existingLock.Version
	}

	newLock := &lockfile.Lockfile{
		Version: lockfile.DetermineVersion(toLockDeps(result.Deps), existingVersion),
	}
	if existingLock != nil {
		newLock.HookConfigs = existingLock.HookConfigs
		newLock.LocalStagedFiles = existingLock.LocalStagedFiles
		newLock.LocalStagedHashes = existingLock.LocalStagedHashes
	}
	if !noProvenance {
		newLock.APMVersion = version.Version
	}

	matchedKeys := make(map[string]bool, len(requestedKeys))
	for _, dep := range result.Deps {
		ld := lockfile.LockedDep{
			RepoURL:        dep.RepoURL,
			Host:           dep.Host,
			Port:           dep.Port,
			RegistryPrefix: dep.ArtifactoryPrefix,
			VirtualPath:    dep.VirtualPath,
			Source:         kindToSource(dep.Kind),
			ResolvedTag:    dep.ResolvedTag,
			ResolvedRef:    dep.ResolvedRef,
			ResolvedCommit: dep.Commit,
			ResolvedBy:     dep.ResolvedBy,
			Depth:          dep.Depth,
			IsInsecure:     dep.Insecure,
			AllowInsecure:  dep.AllowInsecure,
			Alias:          dep.Alias,
		}
		// The Oracle's lock writes no source of a git entry, and a
		// constraint only for a semver range (deps/lockfile.py:351-430,
		// 564-713; measured, ~/.cache/apm-go-oracle-ref/A/124-82/r3).
		if dep.Kind == resolver.KindGitSemver {
			ld.Constraint = dep.Constraint
		}
		if ld.Source == "git" {
			ld.Source = ""
		}
		moduleDir := filepath.Join(modulesDir, filepath.FromSlash(dep.ModuleDir()))

		// req-lk-002/003: registry deps carry resolved_url + resolved_hash +
		// version, collected out-of-band by the registry loader.
		// A local package: the Oracle records where it came from and what
		// its own apm.yml says, and no commit (install/sources.py:246).
		// A `git:` entry's ref is recorded as resolved_ref
		// (deps/lockfile.py:647).
		local, isLocal := localDeps[dep.Key]
		if isLocal {
			ld.Source = "local"
			ld.LocalPath = local.LocalDeclaredPath
			ld.ResolvedRef = local.LocalDeclaredRef
			ld.ResolvedCommit = ""
			ld.Name, ld.Version, ld.PackageType = localPackageIdentity(moduleDir)
		}

		// A registry entry also records the name and package_type of the
		// package, its default host, its version as resolved_ref
		// (registry_entry.py:101, deps/lockfile.py:564-713; measured,
		// ~/.cache/apm-go-oracle-ref/A/124-36/r1).
		if dep.Kind == resolver.KindRegistry {
			if r, ok := regLoader.Resolutions()[dep.Key]; ok {
				ld.ResolvedURL = r.ResolvedURL
				ld.ResolvedHash = r.ResolvedHash
				ld.Version = r.Version
				ld.ResolvedRef = r.Version
			}
			if ld.Host == "" {
				ld.Host = "github.com"
			}
			ld.Name, ld.PackageType = gitPackageIdentity(moduleDir, dep.ModuleDir(), "registry", dep.RepoURL, dep.VirtualPath)
			ld.IsVirtual = dep.VirtualPath != ""
		}

		// mkt-032 (Go variant, see design.md's "mkt-032 修正" section):
		// buildLockfile rebuilds every LockedDep from scratch on EVERY call,
		// including a bare `apm install` that never re-supplies a
		// marketplace CLI ref. Without a fallback, a dependency discovered
		// via `PLUGIN@MARKETPLACE` on a prior call would silently lose its
		// provenance the instant it's rebuilt without that CLI arg present
		// again -- the from-scratch-rebuild-shaped equivalent of the Python
		// original's known data-loss bug. When this call's own resolution
		// carried no fresh provenance for the dep, carry the four fields
		// forward from the existing lockfile entry sharing the same
		// identity (UniqueKey() -- RepoURL/VirtualPath -- NOT
		// marketplaceProvenance's dep.Key, which is call-scoped).
		if p := marketplaceProvenance[dep.Key]; p != nil {
			ld.DiscoveredVia = p.DiscoveredVia
			ld.MarketplacePluginName = p.MarketplacePluginName
			ld.SourceURL = p.SourceURL
			ld.SourceDigest = p.SourceDigest
		} else if existingLock != nil {
			if existing := existingLock.FindByKey(ld.UniqueKey()); existing != nil && hasMarketplaceProvenance(existing) {
				ld.DiscoveredVia = existing.DiscoveredVia
				ld.MarketplacePluginName = existing.MarketplacePluginName
				ld.SourceURL = existing.SourceURL
				ld.SourceDigest = existing.SourceDigest
			}
		}

		// matchedKeys tracks "this requested package DID resolve",
		// independent of whether it ended up with a subset recorded (the '*'
		// RESET sentinel records none), so the "every requested package
		// resolved" validation below isn't spuriously failed.
		if requestedKeys[dep.Key] {
			matchedKeys[dep.Key] = true
		}

		// BUG-2 fix: skill_subset is stamped for EVERY dependency that has
		// an entry in effectiveSubsets (the single per-dep computation
		// point, design.md §1.2c/e) -- not just the dependency THIS call's
		// --skill flag was scoped to. Previously this only ever considered
		// requestedKeys, so a bare `apm install`/`apm update` (empty
		// requestedKeys) silently forgot every already-persisted subset the
		// very next time the lockfile was rebuilt from scratch.
		if identity := dep.Identity(); identity != "" {
			if subset, ok := effectiveSubsets[identity]; ok {
				ld.SkillSubset = subset
			}
		}
		ld.TargetSubset = dep.TargetSubset

		// req-lk-008: record resolved_at for git-semver entries
		if dep.Kind == resolver.KindGitSemver && dep.Constraint != "" {
			ld.ResolvedAt = time.Now().UTC().Format(time.RFC3339)
		}

		if isLocal {
			newLock.Dependencies = append(newLock.Dependencies, ld)
			continue
		}

		isGit := dep.Kind == resolver.KindGitSemver || dep.Kind == resolver.KindGitLiteral
		isVirtual := dep.VirtualPath != ""
		if isGit {
			if isVirtual {
				if commit := clonedSubdirCommit(regLoader, dep.ModuleDir()); commit != "" {
					ld.ResolvedCommit = commit
				}
			} else if commit, err := gitops.ResolveCommit(moduleDir); err == nil {
				ld.ResolvedCommit = commit
			}
		}

		if isGit {
			ld.Version = gitDependencyVersion(dep, moduleDir, ld.ResolvedCommit)
			ld.Name, ld.PackageType = gitPackageIdentity(moduleDir, dep.ModuleDir(), "git", dep.RepoURL, dep.VirtualPath)
			ld.IsVirtual = dep.VirtualPath != ""
		}

		// req-lk-015: compute tree_sha256 for git-sourced deps (required)
		if isGit && !isVirtual {
			commit := ld.ResolvedCommit
			if commit != "" {
				treeHash, hashErr := lockfile.ComputeTreeSHA256(moduleDir, commit)
				if hashErr != nil {
					return nil, fmt.Errorf("tree_sha256 for %s: %w", dep.Key, hashErr)
				}
				ld.TreeSHA256 = treeHash
			}
		}
		hash, err := packageContentHash(moduleDir)
		if err != nil {
			return nil, fmt.Errorf("content_hash for %s: %w", dep.Key, err)
		}
		ld.ContentHash = hash
		if dep.Kind == resolver.KindRegistry && isVirtual {
			ld.DirectoryHash = hash
		}

		newLock.Dependencies = append(newLock.Dependencies, ld)
	}

	// Every requested package must have actually resolved into the graph --
	// fail loud instead of silently doing nothing for it (e.g. it collided
	// with an already-declared dependency during positional-package dedup
	// and was never added to m.ParsedDeps). Checking "at least one matched"
	// is not enough: with multiple positional packages, one valid match
	// would mask another that silently never resolved.
	if len(skillSubset) > 0 {
		if len(requestedKeys) == 0 {
			return nil, fmt.Errorf("--skill %s requires at least one resolved package to scope to", strings.Join(skillSubset, ", "))
		}
		var unmatched []string
		for key := range requestedKeys {
			if !matchedKeys[key] {
				unmatched = append(unmatched, key)
			}
		}
		if len(unmatched) > 0 {
			sort.Strings(unmatched)
			return nil, fmt.Errorf("--skill %s: package(s) %s did not resolve into the dependency graph", strings.Join(skillSubset, ", "), strings.Join(unmatched, ", "))
		}
	}

	return newLock, nil
}

// requestedKeys and existing (both dep keys, deploy.DepRefKey identity) are
// only meaningful for a real `install` call: requestedKeys is nil for
// `update` (which has no per-call "was this positionally requested"
// concept), and the R9/R10c muting below is skipped whenever it is.
// effectiveSubsets is the single per-dependency skill-subset computation
// point (effectiveSkillSubsets, design.md §1.2c) -- the ONLY source
// deploy.Run's SkillFilter is built from, so a bare re-deploy honors every
// already-persisted subset, not just the one this call's --skill flag named.
// dev (R9/AC42) selects which apm.yml section packages is persisted into --
// always false for `update`, which never persists positional packages.
// scoped says the command named packages (`install <pkg>`, `update <pkg>`):
// the files of a package apm.yml no longer declares are then not cleaned and
// its lock entry stays as it was, as the Oracle skips its orphan cleanup when
// it has only_packages (install/phases/cleanup.py:69).
//
// named are the packages the command named; with scoped, only they and the
// packages they bring in are deployed, the project's own content and the MCP
// servers too, and the lock keeps the record of every other package as it
// was (the Oracle's only_packages, install/phases/cleanup.py:69-75).
func deployAndFinalize(m *manifest.Manifest, targetFlag string, effectiveSubsets map[string][]string, skillSubset []string, requestedKeys, existing map[string]bool, packages []newPackage, dev, scoped bool, named map[string]bool, result *resolver.ResolutionResult, newLock, existingLock *lockfile.Lockfile, existingNode, node *yamllib.Node, serviceOnly, force bool, run *installRun, modules *replacedModules, proxy *proxyTracker) error {
	detectRoot := "."
	chosen := resolveInstallTargets(targetFlag, m.Target)
	targets, targetDiags := chosen.targets, chosen.diags
	var only map[string]bool
	if scoped {
		if run != nil {
			run.unpackLocked = nil
		} else {
			modules.unpackLocked = nil
		}
		only = listedDeps(result, named, true)
		delete(only, "")
	}
	// localProjectDeployed is R16's post-deploy decision point (design.md
	// §3, codex M2): whether THIS run's deploy.Run actually deployed at
	// least one file from the project's own .apm/ tree (deployResult.
	// PerDep[""], captured BEFORE the MCP-files merge below folds into the
	// SAME LocalDeployedFiles slice) -- never a second up-front directory
	// scan just to decide what to print.
	var localProjectDeployed bool
	// apmInstalled and mcpConfigured are the counts of the Oracle's summary
	// line: what this run installed or configured.
	var apmInstalled, mcpConfigured int
	// mcpFailure: the MCP registry refused or did not answer, so no MCP
	// config was written and the install ends with exit 1 once the lock is.
	var mcpFailure error
	var mcpWritten map[string]bool
	var unfinished error
	var writeErrors []*deploy.WriteError
	// apmPhase: a dependency or the project's own content was deployed.
	var apmPhase bool
	var failedBuckets, refused map[string]bool
	var skippedDeps []deploy.SkippedDep
	var commandNotes []deploy.CommandNote
	var shadowed []deploy.Shadowed
	var unmanaged map[string][]string
	// orphans are the lock entries step 6b carries over for packages this
	// run no longer resolves: whole when they were not cleaned, else the
	// paths the cleanup could not remove.
	var orphans []lockfile.LockedDep
	var prevLock *lockfile.Lockfile
	if existingLock != nil {
		prevLock = lockUnderCurrentKeys(existingLock, m)
		orphans = orphanDeps(prevLock, newLock)
	}
	oldPrev, oldLock := prevLock, existingLock

	// 6. Deploy primitives to targets
	for _, d := range targetDiags {
		ux.Warn(os.Stderr, "%s", d)
	}
	if len(targets) > 0 {
		targetSource := "auto-detect"
		if run != nil {
			targetSource = "auto-detect from " + strings.Join(manifest.DetectSignals(detectRoot), ", ")
		}
		if targetFlag != "" {
			targetSource = "--target"
			if run != nil {
				// The Oracle's provenance wording (core/target_detection.py:814).
				targetSource = "--target flag"
			}
		} else if len(m.Target) > 0 {
			targetSource = "apm.yml"
		}
		printTargets := func() {
			ux.Info(os.Stdout, "Targets: %s  (source: %s)", sortedTargets(targets), targetSource)
		}
		if run == nil && !serviceOnly {
			printTargets()
		}

		var skillFilter *deploy.SkillFilter
		if len(effectiveSubsets) > 0 {
			skillFilter = &deploy.SkillFilter{Subsets: effectiveSubsets}
		}
		// The "Skill subset:" info line only makes sense when THIS call
		// narrowed something -- an already-persisted subset from an earlier
		// call being silently re-applied isn't news the user asked for now.
		printSkillSubset := func() {
			if len(skillSubset) > 0 && !containsSkillWildcard(skillSubset) {
				ux.Info(os.Stdout, "Skill subset: %s", strings.Join(skillSubset, ", "))
			}
		}
		if run == nil {
			printSkillSubset()
		}

		beforeDeploy := hashesOnDisk(existingLock, detectRoot)
		runOpts := []deploy.RunOption{deploy.WithOnly(only)}
		if force {
			runOpts = append(runOpts, deploy.WithForce())
		}
		deployResult, err := deploy.Run(targets, ".", m, result, skillFilter, "", lockManaged(existingLock, detectRoot), runOpts...)
		if err == nil {
			err = gitops.Stopped()
		}
		var rejected *deploy.RejectedInstructionError
		if run != nil && errors.As(err, &rejected) {
			printTargets()
			return run.rejectedInstall(rejected, result, newLock, existingLock)
		}
		if err != nil {
			return fmt.Errorf("deploy: %w", err)
		}
		if deployResult.Unfinished != nil {
			unfinished = fmt.Errorf("deploy: %w", deployResult.Unfinished)
		}
		hooks := &deploy.HookOutcome{}
		if unfinished == nil {
			hooks = reconcileHooks(m, prevLock, newLock, deployResult, targets, only, ".")
			hookWrites, err := deploy.SplitWriteErrors(hooks.Err)
			deployResult.WriteErrors = append(deployResult.WriteErrors, hookWrites...)
			if err != nil {
				unfinished = fmt.Errorf("deploy: %w", err)
			}
			oldPrev, oldLock = withoutHookFiles(prevLock, hooks.Blocked), withoutHookFiles(existingLock, hooks.Blocked)
			if oldPrev != nil {
				orphans = orphanDeps(oldPrev, newLock)
			}
			if err := gitops.Stopped(); err != nil {
				return err
			}
		}
		apmPhase = len(result.Deps) > 0 || len(deployResult.Hooks) > 0 || len(deployResult.PerDep) > 0 || len(deployResult.Unmanaged) > 0
		if run != nil && apmPhase {
			printTargets()
			printSkillSubset()
		}
		for _, d := range deployResult.Diags {
			// install counts shadowed primitives as the Oracle's skipped
			// files (finish) instead. Of two MCP servers of one name the
			// first declared is configured without a word, also by update
			// (integration/mcp_config_view.py:84-88,131-133).
			if slices.Contains(deployResult.Conflicts, d) && (run != nil || isMCPConflict(d)) {
				continue
			}
			if !slices.Contains(deployResult.MCPDiags, d) {
				run.noteDiagnostic()
			}
			ux.Warn(os.Stderr, "%s", d)
		}
		commandNotes = deployResult.CommandNotes
		if run == nil {
			// update's output is its own (ruling R13): the notes go with the
			// other deploy warnings.
			for _, n := range commandNotes {
				if n.Info {
					ux.Info(os.Stdout, "%s", commandNoteText(n))
				} else {
					ux.Warn(os.Stderr, "%s", commandNoteText(n))
				}
			}
		}
		failedBuckets, refused = deployResult.FailedBuckets, keptPaths(deployResult)
		skippedDeps, shadowed, unmanaged = deployResult.SkippedDeps, deployResult.Shadowed, deployResult.Unmanaged
		skipped := make(map[string]bool, len(skippedDeps))
		for _, sd := range skippedDeps {
			skipped[sd.Key] = true
		}

		// Print deploy summary per dep: dependencies in resolver order
		// (result.Deps; at one depth, the order apm.yml declares them), then
		// local content. deployResult.PerDep is a map, so its own order is
		// not usable (issue #47).
		// Deliberate deviation from the Oracle, by owner ruling: the Oracle
		// also puts local content last (install/phases/integrate.py:716), but
		// it orders the dependencies by (depth, node id)
		// (deps/apm_resolver.py:46). apm-go keeps the resolver order (issue
		// #47, kept by issue #50 ruling R1).
		if run == nil {
			for _, dep := range result.Deps {
				if dr, ok := deployResult.PerDep[dep.Key]; ok {
					ux.Tree(os.Stdout, deployedFilesTree(dep.Key+depVersionLabel(dep), dr.Files))
				}
			}
			if dr, ok := deployResult.PerDep[""]; ok {
				ux.Tree(os.Stdout, deployedFilesTree("<project root> (local)", dr.Files))
			}
			// Warn about resolved dependencies that deployed zero files to
			// any target -- otherwise the summary reads as success even when
			// a dependency's primitives went entirely undiscovered.
			changed := changedHooks(deployResult, hooks)
			for _, key := range slices.Sorted(maps.Keys(changed)) {
				printChangedHooks(hookSourceLabel(cmp.Or(key, deployResult.HookSource), deployResult.HookSource), changed[key])
			}
			for _, dep := range result.Deps {
				if _, ok := deployResult.PerDep[dep.Key]; !ok && !deployResult.HasHooks(dep.Key) && !skipped[dep.Key] && len(deployResult.RejectedPaths[dep.Key]) == 0 && (only == nil || only[dep.Key]) {
					ux.Warn(os.Stderr, "%s deployed 0 files to any target", dep.Key)
				}
			}
		} else if apmPhase {
			apmInstalled = run.printBlocks(result, deployResult, hooks, existingLock, newLock, beforeDeploy, skipped,
				listedDeps(result, requestedKeys, scoped))
			updateGitignoreForApmModules()
		}

		printRemovedHooks(hooks, deployResult.HookSource)
		writeErrors = deployResult.WriteErrors
		mcpWritten = writtenMCP(deployResult)

		recordDeployed(newLock, prevLock, deployResult, only)
		if dr, ok := deployResult.PerDep[""]; ok {
			localProjectDeployed = len(dr.Files) > 0
		}

		// A merged MCP config file (.mcp.json) is shared with the user's own
		// servers, so the lock does not list it as a deployed file; the
		// servers are recorded instead (the Oracle's mcp_servers, mcp_configs
		// and mcp_target_servers).
		if deployResult.MCPFailure != nil {
			mcpFailure = deployResult.MCPFailure
			keepMCPState(newLock, existingLock)
			if run != nil || serviceOnly {
				printTrustedMCP(newLock, deployResult.TrustedMCP)
				printMCPHeader(len(deployResult.DeclaredMCPServers), orderedTargets(mcpTargetSet(targets), targets),
					targetFlag != "", len(m.Target) > 0)
			}
		} else if unfinished != nil {
			recordDeployedMCP(newLock, existingLock, m, deployResult, targets, detectRoot)
			addMCPState(newLock, existingLock, detectRoot)
		} else if targetsByServer := recordDeployedMCP(newLock, existingLock, m, deployResult, targets, detectRoot); len(targetsByServer) > 0 {
			declaredMCP := manifestMCPByName(m)

			if run != nil || serviceOnly {
				mcpTargets := map[string]bool{}
				for _, set := range targetsByServer {
					for t := range set {
						mcpTargets[t] = true
					}
				}
				ensureClaudeDir(detectRoot, mcpTargets)
				if err := gitops.Stopped(); err != nil {
					return err
				}
				printTrustedMCP(newLock, deployResult.TrustedMCP)
				mcpConfigured = printMCPBlock(manifestMCPOrder(m, newLock.MCPServers, targetsByServer), mcpBlockDeclared(declaredMCP, deployResult.DependencyMCP),
					newLock, existingLock, targetsByServer, mcpWritten, slices.ContainsFunc(writeErrors, func(w *deploy.WriteError) bool { return deploy.IsMCPConfigPath(w.Path) }),
					targets, targetFlag != "", len(m.Target) > 0)
			} else {
				mcpItems := make([]ux.Item, 0, len(newLock.MCPServers))
				for _, server := range newLock.MCPServers {
					mcpItems = append(mcpItems, ux.Item{
						Text: fmt.Sprintf("%s -> %s", server, strings.Join(sortedStringSet(targetsByServer[server]), ", ")),
					})
				}
				ux.Info(os.Stdout, "MCP servers configured:")
				ux.List(os.Stdout, mcpItems)
			}
		}

		// Pollution convergence (design.md §1.2g, codex C1, prd.md B2-3/
		// AC-B2-7): a file a PREVIOUS install deployed that this run's
		// rebuilt lockfile no longer claims for ANY dependency (e.g. a
		// --skill subset narrowing what used to be a full install, or a
		// pre-fix BUG-2 leak of another dependency's whole skill set) is
		// removed -- but only when its on-disk content still matches the
		// hash recorded for it. A user-modified file, a file some OTHER
		// dependency has since taken over, or a file that's already gone are
		// all left untouched and reported via a warning instead.
		cleanup := cleanStaleDeployments(m, oldPrev, oldLock, newLock, orphans, deployResult, targets, only, ".")
		if err := gitops.Stopped(); err != nil {
			return err
		}
		for _, d := range cleanup.skillDiags {
			run.noteDiagnostic()
			ux.Warn(os.Stderr, "%s", d)
		}

		if existingLock != nil {
			if !scoped {
				oc := cleanup.orphans
				if n := len(oc.removed); n > 0 {
					// Oracle sentence: core/command_logger.py:563-576. The
					// paths are listed as for a stale file below (issue #30).
					ux.Info(os.Stdout, "Cleaned %d %s from packages no longer in apm.yml", n, pluralWord(n, "file", "files"))
					items := make([]ux.Item, 0, n)
					for _, f := range oc.removed {
						items = append(items, ux.Item{Text: f})
					}
					ux.List(os.Stdout, items)
				}
				for _, d := range oc.diags {
					run.noteDiagnostic()
					ux.Warn(os.Stderr, "%s", d)
				}
				orphans = oc.kept
			}
			for _, c := range cleanup.stale {
				if n := len(c.removed); n > 0 {
					noun := "files"
					if n == 1 {
						noun = "file"
					}
					// Oracle sentence: core/command_logger.py:482-496. The
					// oracle prints the count only; apm-go also lists the
					// paths, because issue #30 asks for them and the deleted
					// files are in the user's workspace.
					label := c.label
					if declared, ok := run.declaredPath(c.label); ok {
						// The Oracle names a local package as apm.yml declares
						// it (core/command_logger.py:482-496).
						label = declared
					}
					ux.Info(os.Stdout, "Cleaned %d stale %s from %s", n, noun, label)
					items := make([]ux.Item, 0, n)
					for _, f := range c.removed {
						items = append(items, ux.Item{Text: f})
					}
					ux.List(os.Stdout, items)
				}
				// The oracle says "Kept user-edited file ..."
				// (command_logger.py:518-529). apm-go prints the diag of
				// deploy.RemoveDeployedFiles, the one delete path install and
				// uninstall share, whose strings are existing output.
				for _, d := range c.diags {
					run.noteDiagnostic()
					ux.Warn(os.Stderr, "%s", d)
				}
			}
		}

		if mcpFailure == nil && unfinished == nil {
			if err := cleanStaleMCPServers(detectRoot, targets, deployResult.DeclaredMCPServers, existingLock); err != nil {
				addMCPState(newLock, existingLock, detectRoot)
				unfinished = err
			}
		}
	}

	if err := gitops.Stopped(); err != nil {
		return err
	}

	// 6b. Merge surviving deployed files from the existing lockfile.
	// A re-install with a different --target (or stale-skill reconciliation
	// that kept a hand-edited file) may leave files on disk that this run's
	// deploy did not produce. mergeDeployedFiles drops the entries whose
	// files are gone, so files reconciliation removed in step 6a stay out. A path below a kept directory still exists
	// but is the user's now, so the old record of it is dropped first.
	// A bucket with a failed deploy was not cleaned in step 6a, so every other
	// old entry of it is kept, also one that os.Stat cannot reach (a path
	// through a dangling skill symlink): the lock is the only record a later
	// run has to clean it.
	mergeOldRecords(newLock, oldPrev, oldLock, orphans, failedBuckets, refused, targets, ".")

	newLock.PathTargets = pathTargets(newLock, existingLock, targets)
	warnMissingBundleFiles(run, newLock)
	if failed := writeFailuresError(writeErrors, othersInstalled); failed != nil && mcpFailure != nil {
		mcpFailure = errors.Join(mcpFailure, failed)
	} else {
		unfinished = errors.Join(unfinished, failed)
	}
	if run != nil {
		return run.finish(installOutcome{
			node: node, packages: packages, effectiveSubsets: effectiveSubsets, dev: dev,
			result: result, targets: targets,
			newLock: newLock, existingLock: existingLock, existingNode: existingNode,
			apmInstalled: apmInstalled, mcpConfigured: mcpConfigured, apmPhase: apmPhase, mcpFailure: mcpFailure, unfinished: unfinished,
			skippedDeps: skippedDeps, commandNotes: commandNotes, shadowed: shadowed, unmanaged: unmanaged,
			listed: listedDeps(result, requestedKeys, scoped),
		})
	}

	failure := cmp.Or(mcpFailure, unfinished)
	unchanged := existingLock != nil && lockfile.IsSemanticEqual(existingLock, newLock)
	if unchanged && len(mcpWritten) == 0 {
		if err := modules.commit(); err != nil {
			return err
		}
		if failure != nil {
			return failure
		}
		warnStaleAgentsMD()
		if err := gitops.Stopped(); err != nil {
			return err
		}
		if serviceOnly {
			ux.Success(os.Stdout, serviceOnlyDone)
		} else if n := proxy.skippedCount(); n > 0 {
			printUpdateProxyWarnings(proxy)
			ux.Info(os.Stdout, "%s", noUpdatesProxySkipped(n))
		} else {
			printUpdateProxyWarnings(proxy)
			ux.Info(os.Stdout, upToDate)
		}
		return nil
	}

	// 8. Write lockfile
	if !unchanged {
		outBytes, err := lockfile.WriteLockfile(newLock, existingNode)
		if err != nil {
			return fmt.Errorf("serialize lockfile: %w", err)
		}

		if err := writeLockfileBytes(outBytes); err != nil {
			return err
		}
	}
	if err := modules.commit(); err != nil {
		return err
	}
	// update rewrites a lock from before issue #50 too; the directories that
	// lock named would otherwise stay with no lock entry to clean them (R16).
	removeLegacyLocalModules(existingLock, newLock)
	removeWholePackages(existingLock, newLock, result, modules.unpackLocked)
	if failure != nil {
		return failure
	}

	if !serviceOnly {
		updateGitignoreForApmModules()
	}
	warnStaleAgentsMD()
	if serviceOnly {
		ux.Success(os.Stdout, serviceOnlyDone)
		return nil
	}
	printUpdateProxyWarnings(proxy)

	fmt.Println()
	// Closing summary. Built as parts joined with " and " so R15's MCP-count
	// clause and R16's local-only wording compose independently instead of
	// each needing their own combinatorial branch:
	//   - R16 (prd.md/design.md §3): a zero-resolved-dependency run that
	//     actually deployed at least one file from the project's own .apm/
	//     tree (localProjectDeployed, decided from the ACTUAL deploy
	//     result, never a second scan) says "local project" instead of the
	//     misleading "0 dependencies" -- without pretending local content
	//     IS a dependency (no lockfile/count semantics change).
	//   - R15: when this run actually configured MCP server(s), name that
	//     count too -- silent when there are none, so a project with
	//     neither MCP nor local-only content keeps today's exact wording.
	//     newLock.MCPServers is populated ONLY a few lines above from
	//     deployResult.MCPProvenance's dedup pass (never carried forward
	//     from existingLock elsewhere in this function), so it already IS
	//     "this run's actual successful server count" (codex M3), not a
	//     stale lockfile total.
	// update <pkg> deployed and records the named packages alone.
	summaryDeps := result.Deps
	if only != nil {
		summaryDeps = slices.DeleteFunc(slices.Clone(result.Deps), func(d resolver.ResolvedDep) bool { return !only[d.Key] })
	}
	var summaryParts []string
	if len(summaryDeps) == 0 && localProjectDeployed {
		summaryParts = append(summaryParts, "local project")
	} else {
		summaryParts = append(summaryParts, fmt.Sprintf("%d %s", len(summaryDeps), pluralWord(len(summaryDeps), "dependency", "dependencies")))
	}
	if n := len(newLock.MCPServers); n > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("%d %s", n, pluralWord(n, "MCP server", "MCP servers")))
	}
	ux.Success(os.Stdout, "Installed %s", strings.Join(summaryParts, " and "))
	items := make([]ux.Item, 0, len(summaryDeps))
	for _, dep := range summaryDeps {
		label := dep.Key + depVersionLabel(dep)
		// R9/R10c: a dep is "new" only if this call's positional args asked
		// for it AND it wasn't already declared in apm.yml before this call.
		// Everything else here -- transitively-resolved deps, deps a bare
		// `install` re-resolved from an already-populated apm.yml, or a
		// re-requested already-declared dep -- is muted rather than
		// presented as a fresh install. requestedKeys is nil for `update`
		// (see deployAndFinalize's doc comment), where every dep counts as
		// "new" to preserve its unchanged summary rendering.
		isNew := requestedKeys == nil || (requestedKeys[dep.Key] && !existing[dep.Key])
		text := fmt.Sprintf("%s (depth %d)", label, dep.Depth)
		if !isNew {
			// P4-10: the distinction must survive ANSI stripping too, so a
			// non-new dep isn't identified by color alone. A transitive dep
			// (depth>0) is muted as well but is NOT necessarily declared in
			// apm.yml, so it gets an accurate "(transitive)" marker instead of
			// the misleading "(already in apm.yml)".
			switch {
			case existing[dep.Key]:
				text += " (already in apm.yml)"
			case dep.Depth > 0:
				text += " (transitive)"
			}
		}
		items = append(items, ux.Item{Text: text, Muted: !isNew})
	}
	if len(items) > 0 {
		ux.List(os.Stdout, items)
	}

	return nil
}

// updateGitignoreForApmModules mirrors the Oracle's project-scope install
// helper (src/apm_cli/commands/_helpers.py:489-527 and
// src/apm_cli/install/pipeline.py:807-813): keep the generated dependency
// cache out of version control, while preserving an existing .gitignore.
// Gitignore maintenance is best-effort in the Oracle, so read/write failures
// are warnings rather than install failures.
// isMCPConflict: d is the conflict diagnostic of an MCP server
// (deploy.resolvePrimitivesBy).
func isMCPConflict(d string) bool {
	return strings.HasPrefix(d, `mcp "`) || strings.HasPrefix(d, `local mcp "`)
}

func updateGitignoreForApmModules() {
	updateGitignoreForApmModulesWithWrite(io.WriteString)
}

func updateGitignoreForApmModulesWithWrite(write func(io.Writer, string) (int, error)) {
	const pattern = "apm_modules/"

	data, err := os.ReadFile(".gitignore")
	if err != nil && !os.IsNotExist(err) {
		ux.Warn(os.Stdout, "Could not read .gitignore: %v", err)
		return
	}
	current := string(data)
	lines := strings.Split(current, "\n")
	if strings.HasSuffix(current, "\n") {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		if strings.TrimSpace(strings.TrimSuffix(line, "\r")) == pattern {
			return
		}
	}

	if gitops.BeginWrite() != nil {
		return
	}
	f, err := os.OpenFile(".gitignore", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		ux.Warn(os.Stdout, "Could not update .gitignore: %v", err)
		return
	}
	defer f.Close()
	appendContent := "\n# APM dependencies\n" + pattern + "\n"
	if len(lines) > 0 && strings.TrimSpace(strings.TrimSuffix(lines[len(lines)-1], "\r")) != "" {
		appendContent = "\n" + appendContent
	}
	if _, err := write(f, appendContent); err != nil {
		ux.Warn(os.Stdout, "Could not update .gitignore: %v", err)
		return
	}
	ux.Info(os.Stdout, "Added %s to .gitignore", pattern)
}

// deployedFilesTree groups a single dependency's deployed files by
// primitive type (skill/agent/instruction/command/prompt/file) into ONE
// aggregated line per kind (R10b), instead of the former one-line-per-exact
// subdirectory layout that produced dozens of lines for a dep with many
// skills. Each line reports the number of distinct primitives of that kind
// (deduplicated across every target root they were mirrored to, e.g. a
// skill deployed to both ".agents/skills/" and ".claude/skills/" counts
// once) and the comma-separated set of target roots they landed in -- e.g.
// "22 skill(s) -> .agents/skills/, .claude/skills/".
func deployedFilesTree(label string, files []string) ux.TreeNode {
	type group struct {
		kind      string
		names     map[string]bool
		roots     map[string]bool
		rootOrder []string
	}
	order := make([]string, 0)
	groups := map[string]*group{}
	for _, f := range files {
		kind := deployedFileKind(f)
		g, ok := groups[kind]
		if !ok {
			g = &group{kind: kind, names: map[string]bool{}, roots: map[string]bool{}}
			groups[kind] = g
			order = append(order, kind)
		}
		root := deployedFileRoot(f, kind)
		if !g.roots[root] {
			g.roots[root] = true
			g.rootOrder = append(g.rootOrder, root)
		}
		// The generic "file" kind has no primitive identity shared across
		// roots (unlike a skill directory mirrored to N roots), so key it by
		// full path -- two different roots' "config.json" stay two files.
		name := f
		if kind != "file" {
			name = deployedPrimitiveName(f, root)
		}
		g.names[name] = true
	}
	children := make([]ux.TreeNode, 0, len(order))
	for _, kind := range order {
		g := groups[kind]
		roots := append([]string(nil), g.rootOrder...)
		sort.Strings(roots)
		count := len(g.names)
		children = append(children, ux.TreeNode{
			Text: fmt.Sprintf("%d %s -> %s", count, pluralWord(count, g.kind, g.kind+"s"), strings.Join(roots, ", ")),
		})
	}
	return ux.TreeNode{Text: label, Children: children}
}

// deployedFileKind classifies a deployed file path into the primitive type
// it belongs to, for deployedFilesTree's grouping.
func deployedFileKind(f string) string {
	switch {
	case strings.Contains(f, "/skills/"):
		return "skill"
	case strings.Contains(f, "/agents/") && !strings.Contains(f, ".agents/"):
		return "agent"
	case strings.Contains(f, "/rules/") || strings.Contains(f, "/instructions/"):
		return "instruction"
	case strings.Contains(f, "/commands/"):
		return "command"
	case strings.Contains(f, "/prompts/"):
		return "prompt"
	default:
		return "file"
	}
}

// deployedKindMarkers maps each deployedFileKind result to the directory
// segment(s) that mark its deploy target root, for deployedFileRoot.
var deployedKindMarkers = map[string][]string{
	"skill":       {"/skills/"},
	"agent":       {"/agents/"},
	"instruction": {"/rules/", "/instructions/"},
	"command":     {"/commands/"},
	"prompt":      {"/prompts/"},
}

// deployedFileRoot returns the target root directory for a deployed file of
// the given kind: the path prefix through (and including) the
// kind-identifying directory segment, e.g. ".claude/skills/foo/SKILL.md" ->
// ".claude/skills/". Falls back to the file's own parent directory for the
// generic "file" kind, which has no fixed marker segment.
func deployedFileRoot(f, kind string) string {
	for _, marker := range deployedKindMarkers[kind] {
		if idx := strings.Index(f, marker); idx >= 0 {
			return f[:idx+len(marker)]
		}
	}
	return f[:strings.LastIndex(f, "/")+1]
}

// deployedPrimitiveName extracts the distinguishing primitive name from a
// deployed file path (relative to its already-computed root), so the same
// primitive mirrored to multiple target roots -- e.g. a skill deployed to
// both ".agents/skills/foo/SKILL.md" and ".claude/skills/foo/SKILL.md", or
// an agent written as "foo.md" by one target and "foo.agent.md" by another
// -- collapses to a single counted entity instead of one per root/target.
func deployedPrimitiveName(f, root string) string {
	rest := f[len(root):]
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		// Directory-based primitive (skills/<name>/..., or an
		// agents/<name>/agent.md style layout): the first path segment
		// after root IS the primitive name, shared by all its files/roots.
		return rest[:idx]
	}
	// Flat-file primitive: strip ONE file extension, then ONE known
	// target-specific type suffix (".agent"/".instructions"/...), so the same
	// primitive written as "foo.agent.md" (one target) and "foo.md" (another)
	// collapses to "foo", while unrelated dotted names ("foo.bar.md" vs
	// "foo.baz.md") stay distinct instead of both being flattened to "foo".
	rest = strings.TrimSuffix(rest, filepath.Ext(rest))
	for _, suf := range []string{".agent", ".instructions", ".instruction", ".prompt", ".command"} {
		if strings.HasSuffix(rest, suf) {
			return strings.TrimSuffix(rest, suf)
		}
	}
	return rest
}

// pluralWord returns singular when n == 1, plural otherwise.
func pluralWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

// shortCommitLen is the number of leading commit-hash characters shown by
// depVersionLabel's unpinned fallback (R10a).
const shortCommitLen = 8

// depVersionLabel returns a "@<version>" suffix for dep, preferring the
// human-readable ResolvedTag, then ResolvedRef; when both are empty (an
// unpinned dependency resolved straight to a commit) it falls back to the
// first 8 characters of the resolved commit SHA so the label is never a
// bare "pkg@" with nothing after it. Returns "" (no suffix at all) when dep
// has neither a tag/ref nor a resolved commit.
func depVersionLabel(dep resolver.ResolvedDep) string {
	switch {
	case dep.ResolvedTag != "":
		return "@" + dep.ResolvedTag
	case dep.ResolvedRef != "":
		return "@" + dep.ResolvedRef
	case dep.Commit != "":
		commit := dep.Commit
		if len(commit) > shortCommitLen {
			commit = commit[:shortCommitLen]
		}
		return "@" + commit
	default:
		return ""
	}
}

func toLockDeps(deps []resolver.ResolvedDep) []lockfile.LockedDep {
	result := make([]lockfile.LockedDep, len(deps))
	for i, d := range deps {
		result[i] = lockfile.LockedDep{
			Host:           d.Host,
			Port:           d.Port,
			RegistryPrefix: d.ArtifactoryPrefix,
			Source:         kindToSource(d.Kind),
		}
	}
	return result
}

// persistPackagesToManifest persists packages into apm.yml's
// dependencies.apm sequence, or -- when dev is true (R9/AC42-43) --
// devDependencies.apm instead. A freshly-created devDependencies key is
// inserted right after includes: (falling back to the end of the document if
// no includes: key exists), matching the R2 semantic key order established
// by 07-29-targets-init-shape's buildManifestNode (design.md §11 "鍵序約束").
// A freshly-created dependencies key keeps its prior append-at-end placement
// unchanged (AC44: the non-dev path must stay byte-identical).
func persistPackagesToManifest(doc *yamllib.Node, packages []newPackage, effectiveSubsets map[string][]string, dev bool) ([]manifestEdit, error) {
	root := doc
	if root.Kind == yamllib.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yamllib.MappingNode {
		return nil, fmt.Errorf("manifest root is not a mapping")
	}

	sectionKey := "dependencies"
	otherSectionKey := "devDependencies"
	if dev {
		sectionKey, otherSectionKey = "devDependencies", "dependencies"
	}

	apmSeq, _ := findOrCreateDepSeq(root, sectionKey, "apm")

	// Index existing entries two ways: by canonical identity (codex
	// C3/H2 -- locates the SAME already-declared dependency even across a
	// pkg string that differs only by case/URL form, so its skills: field
	// gets updated in place instead of silently `continue`-d past) and by
	// exact literal string (the fallback for parent and unparseable forms,
	// which have no identity and so no entry in effectiveSubsets). A local
	// path has an identity (canonicalIdentityForDepString) and carries its
	// skill subset on the path dict form.
	//
	// The two indexes are populated INDEPENDENTLY (2026-07-30 round-4 fix):
	// entryDepString only recognizes a ScalarNode or a MappingNode carrying
	// a "git:" key, so it returns "" for any other dict shape ParseDepDict
	// still accepts -- notably the legacy `{name: owner/repo}` shorthand,
	// whose canonical identity is the SAME git identity as the plain scalar
	// form. An earlier version `continue`-d past the WHOLE entry whenever
	// entryDepString returned "", which skipped entryCanonicalIdentity too
	// and left such an entry out of existingByIdentity entirely -- so
	// re-declaring it (same section, no cross-section move involved)
	// silently appended a second, duplicate entry instead of being
	// recognized as already-present.
	existingByIdentity := make(map[string]int)
	existingPkgs := make(map[string]bool)
	if apmSeq.Kind == yamllib.SequenceNode {
		for i, entry := range apmSeq.Content {
			if raw := entryDepString(entry); raw != "" {
				existingPkgs[raw] = true
			}
			// Identity comes from the FULL entry, not just its git value: a
			// monorepo dict `{git: repo, path: sub}` is a different
			// dependency from bare `repo` (CanonicalDepKey includes the
			// virtual path), and keying it by the git string alone would
			// let a positional base-repo install mis-hit and rewrite the
			// sub-package entry (final codex gate finding).
			if id := entryCanonicalIdentity(entry); id != "" {
				existingByIdentity[id] = i
			}
		}
	}

	// otherApmSeq is the OTHER section's apm sequence (read-only lookup --
	// never created if absent, unlike depsNode/apmSeq above). External
	// Tier-2 audit finding (scenario A/B): a package already declared here
	// must be relocated into the target section below rather than left to
	// accumulate as a duplicate in both (npm `npm i [-D] X` parity -- this
	// call's --dev flag is the final word on section ownership).
	otherApmSeq := findApmSeq(root, otherSectionKey)

	// refSet holds the identities whose entry already has this call's ref.
	refSet := make(map[string]bool)
	appended := false
	var edits []manifestEdit
	takeFromOther := func(pkg, identity string) *yamllib.Node {
		idx := matchingEntry(otherApmSeq, pkg, identity)
		if idx < 0 {
			return nil
		}
		entry := otherApmSeq.Content[idx]
		otherApmSeq.Content = slices.Delete(otherApmSeq.Content, idx, idx+1)
		edits = append(edits, manifestEdit{yamlcore.SeqTake, otherSectionKey, idx, nil})
		return entry
	}
	for _, p := range packages {
		pkg, identity := p.text, p.identity()

		if identity != "" {
			if idx, ok := existingByIdentity[identity]; ok {
				// C3 fix: rewrite the EXISTING entry in place to the
				// effective (union'd or reset) subset, instead of the old
				// `continue` that left a stale apm.yml value behind.
				// Only the first package of a call with this identity sets the
				// ref; later ones fold onto it (issue #156, Oracle 0.33.0
				// install/package_resolution.py).
				before := cloneNode(apmSeq.Content[idx])
				if !refSet[identity] {
					refSet[identity] = true
					if ref, ok := p.reference(); ok {
						setEntryRef(apmSeq, idx, ref)
					}
				}
				setEntrySkillSubset(apmSeq, idx, effectiveSubsets[identity])
				if !lockfile.NodesEqual(before, apmSeq.Content[idx]) {
					edits = append(edits, manifestEdit{yamlcore.SeqSet, sectionKey, idx, cloneNode(apmSeq.Content[idx])})
				}
				// 2026-07-30 round-5 fix: the package can ALSO be declared in
				// the OTHER section (a pre-existing polluted apm.yml, or a
				// prior run that appended before this cleanup existed). The
				// early `continue` below used to skip straight past the
				// cross-section relocation logic further down this loop,
				// leaving the duplicate in the other section forever --
				// re-running install never healed it. Clean it up here too.
				takeFromOther(pkg, identity)
				continue
			}
		} else if existingPkgs[pkg] {
			takeFromOther(pkg, identity)
			continue
		}

		// Not declared in the target section. If it's declared in the OTHER
		// section, relocate it here instead of writing a second, duplicate
		// entry (external Tier-2 audit finding, scenario A/B).
		movedEntry := takeFromOther(pkg, identity)

		subset := effectiveSubsets[identity]
		switch {
		case movedEntry != nil:
			// 2026-07-30 Tier-2 finding: transplant the ORIGINAL entry node
			// removed from the other section instead of rebuilding a fresh
			// {git, skills}/scalar entry from just pkg -- rebuilding here
			// silently dropped every other persisted field (ref:, alias:,
			// path:, ...) a cross-section move carried, e.g. `{git: acme/foo,
			// ref: stable}` became a bare `acme/foo` scalar. Only the
			// skills: field is adjusted, via the SAME setEntrySkillSubset
			// helper the same-section update path above already uses.
			apmSeq.Content = append(apmSeq.Content, movedEntry)
			if ref, ok := p.reference(); ok {
				setEntryRef(apmSeq, len(apmSeq.Content)-1, ref)
			}
			setEntrySkillSubset(apmSeq, len(apmSeq.Content)-1, subset)
		default:
			apmSeq.Content = append(apmSeq.Content, p.entry(subset))
		}
		appended = true
		edits = append(edits, manifestEdit{yamlcore.SeqAdd, sectionKey, len(apmSeq.Content) - 1, cloneNode(apmSeq.Content[len(apmSeq.Content)-1])})

		// BUG-1 (design.md §2): existingByIdentity/existingPkgs are seeded
		// ONCE from apmSeq before this loop -- without registering the entry
		// just appended, a SECOND `packages` argument in this SAME call
		// sharing this pkg's canonical identity (e.g. "Owner/Repo" then
		// "owner/repo" in one `apm-go install` invocation) would fail this
		// loop's own existingByIdentity lookup and append a SECOND,
		// differently-cased apm.yml entry instead of folding onto the one
		// just written.
		if identity != "" {
			existingByIdentity[identity] = len(apmSeq.Content) - 1
			refSet[identity] = true
		} else {
			existingPkgs[pkg] = true
		}
	}

	// mi-fix (#2): a reused pre-existing dependencies.apm sequence node
	// (e.g. a scaffolded `apm: []`) retains its parsed FlowStyle bit, so
	// SafeDump re-renders it flow after appending. Normalize to block
	// (matching dependencies.mcp and the Python original) whenever we
	// actually appended an entry -- leave untouched if nothing changed.
	if appended {
		apmSeq.Style &^= yamllib.FlowStyle
	}
	return edits, nil
}

func findOrCreateDepSeq(root *yamllib.Node, sectionKey, list string) (seq *yamllib.Node, path []string) {
	at := len(root.Content)
	for i := 0; i < len(root.Content)-1; i += 2 {
		if list == "apm" && sectionKey == "devDependencies" && root.Content[i].Value == "includes" {
			at = i + 2
		}
	}
	section, inPlace := childOrNew(root, sectionKey, at, yamllib.MappingNode, "!!map")
	seq, _ = childOrNew(section, list, len(section.Content), yamllib.SequenceNode, "!!seq")
	if inPlace {
		return seq, []string{sectionKey, list}
	}
	return seq, []string{sectionKey}
}

func childOrNew(parent *yamllib.Node, key string, at int, kind yamllib.Kind, tag string) (child *yamllib.Node, found bool) {
	for i := 0; i < len(parent.Content)-1; i += 2 {
		if parent.Content[i].Value != key {
			continue
		}
		if child = parent.Content[i+1]; child.ShortTag() != "!!null" {
			return child, true
		}
		parent.Content[i+1] = &yamllib.Node{Kind: kind, Tag: tag, LineComment: child.LineComment}
		return parent.Content[i+1], false
	}
	child = &yamllib.Node{Kind: kind, Tag: tag}
	parent.Content = insertKeyValueAt(parent.Content, at, &yamllib.Node{Kind: yamllib.ScalarNode, Value: key, Tag: "!!str"}, child)
	return child, false
}

// insertKeyValueAt returns a copy of content (a flat key/value-alternating
// yaml.Node slice) with the key/val pair inserted at position at (an even
// index -- a key position). Used to place a freshly-created devDependencies
// key at a specific key-order position instead of appending at the end.
func insertKeyValueAt(content []*yamllib.Node, at int, key, val *yamllib.Node) []*yamllib.Node {
	out := make([]*yamllib.Node, 0, len(content)+2)
	out = append(out, content[:at]...)
	out = append(out, key, val)
	out = append(out, content[at:]...)
	return out
}

// findApmSeq locates <sectionKey>.apm's sequence node under root, or nil if
// the section, or its apm: key, doesn't exist. Read-only lookup -- unlike
// the target-section find-or-create logic in persistPackagesToManifest,
// this NEVER creates the section: it's used to look for an already-declared
// dependency that a move-between-sections needs to remove FROM, not a
// target to write into.
func findApmSeq(root *yamllib.Node, sectionKey string) *yamllib.Node {
	for i := 0; i < len(root.Content)-1; i += 2 {
		if root.Content[i].Value != sectionKey {
			continue
		}
		section := root.Content[i+1]
		if section.Kind != yamllib.MappingNode {
			return nil
		}
		for j := 0; j < len(section.Content)-1; j += 2 {
			if section.Content[j].Value == "apm" {
				return section.Content[j+1]
			}
		}
		return nil
	}
	return nil
}

func matchingEntry(seq *yamllib.Node, pkg, identity string) int {
	if seq == nil || seq.Kind != yamllib.SequenceNode {
		return -1
	}
	return slices.IndexFunc(seq.Content, func(entry *yamllib.Node) bool {
		if identity != "" {
			return entryCanonicalIdentity(entry) == identity
		}
		return entryDepString(entry) == pkg
	})
}

// entryDepString returns the dependency string a dependencies.apm sequence
// entry carries -- the scalar value itself, or the "git:" key's value for an
// object-form entry -- or "" if neither shape matches.
func entryDepString(entry *yamllib.Node) string {
	if entry.Kind == yamllib.ScalarNode {
		return entry.Value
	}
	if entry.Kind == yamllib.MappingNode {
		for j := 0; j < len(entry.Content)-1; j += 2 {
			if entry.Content[j].Value == "git" {
				return entry.Content[j+1].Value
			}
		}
	}
	return ""
}

// canonicalIdentityForDepString parses an apm.yml-persisted dependency
// string and returns its deploy.CanonicalDepKey, or "" if it doesn't parse
// as a dependency string at all, or parses to a genuinely local/parent
// reference (which has no stable repository identity -- see
// CanonicalRepoIdentity). normalizeLocalDep is applied first so a
// LOCAL-PATH dependency (which ParseDepString alone reports as IsLocal, but
// which runInstall's own step 1b-2 loop always normalizes into a
// Source="git" apm_modules/_local/<name> materialization key before
// effectiveSkillSubsets/deploy.Run ever see it) computes the SAME identity
// here that the rest of the --skill subset pipeline uses -- without this,
// a positional local-path package would parse straight to IsLocal=true and
// silently fall out of identity-based matching entirely (its subset would
// never be found OR written).
func canonicalIdentityForDepString(s string) string {
	ref, err := manifest.ParseDepString(s)
	if err != nil {
		return ""
	}
	normalizeLocalDep(ref)
	return deploy.CanonicalDepKey(ref)
}

// entryCanonicalIdentity computes a dependencies.apm sequence entry's
// canonical identity from the WHOLE entry: a dict entry is parsed with
// ParseDepDict so its path:/type: selectors participate exactly the way
// they do everywhere else in the --skill pipeline (CanonicalDepKey includes
// the virtual path -- `{git: repo, path: sub}` must never share an identity
// with bare `repo`). Falls back to "" for entries that don't parse (never
// matched by identity, only by the raw-string existingPkgs index).
func entryCanonicalIdentity(entry *yamllib.Node) string {
	if entry.Kind == yamllib.ScalarNode {
		return canonicalIdentityForDepString(entry.Value)
	}
	if entry.Kind == yamllib.MappingNode {
		ref, err := manifest.ParseDepDict(entry, 0)
		if err != nil {
			return ""
		}
		normalizeLocalDep(ref)
		return deploy.CanonicalDepKey(ref)
	}
	return ""
}

// setEntrySkillSubset updates ONLY the skills: key of apmSeq.Content[idx],
// leaving every other persisted field (ref:, path:, type:, alias:, ...)
// untouched -- the first draft rebuilt the whole entry as {git, skills} and
// silently dropped a version pin like `ref: stable` (final codex gate
// finding). A scalar entry gaining a subset is upgraded to the object form;
// a mapping whose subset is cleared drops just its skills: pair, and only
// collapses back to the scalar form when git: or path: was the sole
// remaining key (preserving the pre-existing wildcard-RESET round-trip
// shape).
// The entry's ORIGINAL persisted git value is preserved verbatim
// (first-declared spelling wins). A local path is written as the path the
// entry reads as, without the whitespace around it, as the Oracle writes it
// (models/dependency/reference.py:1955-1963), whenever the subset of the
// entry is set or cleared.
//
// Keeping the other fields when a subset is ADDED is a deliberate deviation
// from the Oracle, which rebuilds a local entry from the new reference and
// so drops a hand-written alias: (models/dependency/reference.py:1955-1963).
// Adding a subset must not make a field the user wrote disappear (owner
// ruling 2026-10-13, issue #61).
func setEntrySkillSubset(apmSeq *yamllib.Node, idx int, subset []string) {
	entry := apmSeq.Content[idx]

	if entry.Kind == yamllib.ScalarNode {
		if len(subset) == 0 {
			return // scalar form already means "no subset"
		}
		apmSeq.Content[idx] = scalarWithSubset(entry, subset)
		return
	}
	if entry.Kind != yamllib.MappingNode {
		return
	}
	trimLocalPath := func() {
		ref, err := manifest.ParseDepDict(entry, idx)
		if err != nil || !ref.IsLocal {
			return
		}
		for j := 0; j < len(entry.Content)-1; j += 2 {
			if v := entry.Content[j+1]; entry.Content[j].Value == "path" && v.Value != ref.LocalPath {
				v.Value, v.Style = ref.LocalPath, 0
			}
		}
	}

	for j := 0; j < len(entry.Content)-1; j += 2 {
		if entry.Content[j].Value != "skills" {
			continue
		}
		trimLocalPath()
		if len(subset) == 0 {
			dropField(entry, j)
			// Collapse {git: x} or {path: x} (nothing else left) to the
			// scalar form, matching how a subset-free dependency is
			// persisted in the first place; any other surviving key
			// (ref:, alias:, ...) keeps the mapping. manifest.ParseDepDict
			// reads a path: value as the string form reads the same
			// string, so the value is written back as it is.
			if len(entry.Content) != 2 {
				return
			}
			if key := entry.Content[0].Value; key == "git" || key == "path" {
				value := *entry.Content[1]
				value.HeadComment = entry.HeadComment
				value.FootComment = strings.TrimSpace(entry.Content[0].FootComment + "\n" + value.FootComment)
				apmSeq.Content[idx] = &value
			}
			return
		}
		entry.Content[j+1] = newSkillSeqNode(subset)
		return
	}
	if len(subset) > 0 {
		trimLocalPath()
		entry.Content = append(entry.Content,
			&yamllib.Node{Kind: yamllib.ScalarNode, Value: "skills", Tag: "!!str"},
			newSkillSeqNode(subset),
		)
	}
}

func scalarWithSubset(scalar *yamllib.Node, subset []string) *yamllib.Node {
	entry := newGitSkillEntry(scalar.Value, subset)
	value := *scalar
	if git := entry.Content[1].Value; value.Value != git {
		value.Value, value.Style = git, 0
	}
	value.HeadComment = ""
	entry.HeadComment, entry.Content[1] = scalar.HeadComment, &value
	return entry
}

// newGitSkillEntry builds the object-form dependencies.apm entry
// `{git: gitVal, skills: [subset...]}`. A local path gets the key `path`
// instead and loses the whitespace around it, as the Oracle writes it
// (models/dependency/reference.py:1955-1963, object_fields.py:87-101):
// `git: ./dep` would make the next install clone the path (issue #61).
func newGitSkillEntry(gitVal string, subset []string) *yamllib.Node {
	sourceKey := "git"
	if ref, err := manifest.ParseDepString(gitVal); err == nil && ref.IsLocal {
		sourceKey, gitVal = "path", ref.LocalPath
	}
	entry := &yamllib.Node{Kind: yamllib.MappingNode, Tag: "!!map"}
	if isInsecureDepString(gitVal) {
		entry = insecureGitEntry(gitVal)
	} else {
		entry.Content = append(entry.Content,
			&yamllib.Node{Kind: yamllib.ScalarNode, Value: sourceKey, Tag: "!!str"},
			&yamllib.Node{Kind: yamllib.ScalarNode, Value: gitVal, Tag: "!!str"},
		)
	}
	entry.Content = append(entry.Content,
		&yamllib.Node{Kind: yamllib.ScalarNode, Value: "skills", Tag: "!!str"},
		newSkillSeqNode(subset),
	)
	return entry
}

func isInsecureDepString(pkg string) bool {
	ref, err := manifest.ParseDepString(pkg)
	return err == nil && ref.IsInsecure()
}

// insecureGitEntry is the object entry of an http:// package: its git value
// and allow_insecure: true.
func insecureGitEntry(gitVal string) *yamllib.Node {
	return &yamllib.Node{Kind: yamllib.MappingNode, Tag: "!!map", Content: []*yamllib.Node{
		{Kind: yamllib.ScalarNode, Value: "git", Tag: "!!str"},
		{Kind: yamllib.ScalarNode, Value: gitVal, Tag: "!!str"},
		{Kind: yamllib.ScalarNode, Value: "allow_insecure", Tag: "!!str"},
		{Kind: yamllib.ScalarNode, Value: "true", Tag: "!!bool"},
	}}
}

// newSkillSeqNode builds the skills: sequence node for subset.
func newSkillSeqNode(subset []string) *yamllib.Node {
	skillSeq := &yamllib.Node{Kind: yamllib.SequenceNode, Tag: "!!seq"}
	for _, s := range subset {
		skillSeq.Content = append(skillSeq.Content,
			&yamllib.Node{Kind: yamllib.ScalarNode, Value: s, Tag: "!!str"},
		)
	}
	return skillSeq
}

// resolvePositionalPackage parses a single `apm install` positional package
// argument, recognizing the mkt-020/021 CLI syntax
// "PLUGIN@MARKETPLACE[#REF]" via marketplace.ParseRef before falling back to
// the ordinary dependency-string parser (manifest.ParseDepString) --
// design.md's "interception layer decision": marketplace.ParseRef is the
// ONLY place CLI package-argument parsing may decide something is a
// marketplace reference (mkt-029); this function must never grow its own
// parallel "/" or ":" pre-check.
//
// The returned Provenance is non-nil only when pkg was recognized as a
// marketplace reference; callers attach it to the resulting dependency's
// lockfile entry (mkt-031), keyed the same way as requestedKeys.
func resolvePositionalPackage(pkg string, r *marketplaceResolver) (*manifest.DependencyReference, *marketplace.Provenance, error) {
	plugin, mkt, ref, ok, err := marketplace.ParseRef(pkg)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		d, err := manifest.ParseDepString(pkg)
		return d, nil, err
	}

	return r.lookup(plugin, mkt, ref)
}

func readsFiles(pkg string) bool {
	if _, _, _, ok, err := marketplace.ParseRef(pkg); ok && err == nil {
		return true
	}
	ref, err := manifest.ParseDepString(pkg)
	return err == nil && ref.IsLocal
}

// depRefFromMarketplaceCanonical parses a marketplace.Resolution's Canonical
// string through the SAME pipeline an ordinary positional package argument
// already goes through (manifest.ParseDepString), with one necessary
// extension: mkt-025's local-marketplace fast path produces an ABSOLUTE
// local filesystem path (marketplace `add`'s SOURCE parser always
// canonicalizes via filepath.Abs). Although manifest.ParseDepString now
// itself accepts an absolute path (as an IsLocal=true "local" dependency,
// for apm.yml round-tripping), that is NOT what this call site wants: this
// mirrors the SAME normalization runInstall already applies to an ordinary
// local positional package (resolvePositionalPackage's caller) -- forced
// straight into a "git" source pointing at that path (a real git-clone
// fetch into apm_modules), never ParseDepString's own "local" dependency
// kind (a direct, un-cloned reference with no apm_modules materialization).
func depRefFromMarketplaceCanonical(canonical string) (*manifest.DependencyReference, error) {
	if filepath.IsAbs(canonical) {
		return &manifest.DependencyReference{RepoURL: canonical, Source: "git"}, nil
	}
	d, err := manifest.ParseDepString(canonical)
	if err != nil {
		return nil, fmt.Errorf("marketplace canonical %q: %w", canonical, err)
	}
	return d, nil
}

// localPathForManifest converts an absolute local filesystem path resolved
// by mkt-025's local-marketplace fast path into the form persisted to
// apm.yml, per this task's approved design: a portable "./"-relative path
// when abs lives inside the current project root, or the absolute path
// unchanged when it falls outside the project tree. The project root is the
// process's current directory -- runInstall always reads/writes apm.yml via
// the bare relative path "apm.yml", so cwd IS the project root throughout
// this pipeline. Falls back to returning abs unchanged if cwd or the
// relative-path computation can't be determined (never worse than today's
// prior absolute-path behavior).
func localPathForManifest(abs string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return abs
	}
	rel, err := filepath.Rel(cwd, abs)
	if err != nil {
		return abs
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		// Outside the project tree the absolute path is written, as the
		// design of mkt-025 chose. A "../" path would parse too since issue
		// #64; what the Oracle writes for this case has not been measured.
		return abs
	}
	if !strings.HasPrefix(rel, "./") {
		rel = "./" + rel
	}
	return rel
}

func moveDependencyBetweenSections(m *manifest.Manifest, key string, toDev bool) {
	if toDev {
		ref, rest := extractDepByKey(m.ParsedDeps, key)
		if ref == nil {
			return
		}
		m.ParsedDeps = rest
		m.ParsedDevDeps = append(m.ParsedDevDeps, ref)
		ux.Info(os.Stdout, "%s: moved from dependencies.apm to devDependencies.apm (--dev)", key)
		return
	}
	ref, rest := extractDepByKey(m.ParsedDevDeps, key)
	if ref == nil {
		return
	}
	m.ParsedDevDeps = rest
	m.ParsedDeps = append(m.ParsedDeps, ref)
	ux.Info(os.Stdout, "%s: moved from devDependencies.apm to dependencies.apm", key)
}

// extractDepByKey removes and returns the FIRST dependency reference in refs
// whose deploy.DepRefKey matches key, along with the remaining slice (a new
// backing array, so the original slice/caller's other references aren't
// aliased by the removal). Returns (nil, refs) unchanged if key isn't found.
func extractDepByKey(refs []*manifest.DependencyReference, key string) (*manifest.DependencyReference, []*manifest.DependencyReference) {
	rest := make([]*manifest.DependencyReference, 0, len(refs))
	var found *manifest.DependencyReference
	for _, r := range refs {
		if found == nil && deploy.DepRefKey(r) == key {
			found = r
			continue
		}
		rest = append(rest, r)
	}
	return found, rest
}

// normalizeLocalDep rewrites a local-directory dependency in place into the
// form apm-go materializes by COPYING into apm_modules (Python's local-dep
// model: apm_modules/_local/<name>/), instead of git-cloning it. It targets
// two indistinguishable-downstream shapes:
//
//	(a) a genuine local dep (IsLocal, from a path in apm.yml, under `path:`
//	    or `git:` too, or a CLI positional arg like "./pkg" or "/abs/pkg"); and
//	(b) mkt-025's local-marketplace fast path result (Source=="git" with an
//	    empty Owner/Repo and an ABSOLUTE RepoURL, no git ref).
//
// Both are converted to {Source:"git", RepoURL:"_local/<name>", LocalSourcePath:
// <abs source>, LocalDeclaredPath: <path as written>}. RepoURL becomes the
// contained apm_modules key that the resolver (depKey), deploy (DepRefKey),
// and the lockfile (repo_url) all use, so no filepath.Join(apm_modules, key)
// ever sees an absolute path. The real source path rides on LocalSourcePath
// for the loader's copy step and is never persisted; LocalDeclaredPath is what
// the lock records as local_path, and LocalDeclaredRef the ref a `git:` entry
// declares, which the copy does not use. No-op (returns without change) for
// anything else, and idempotent (an already-"_local/…" ref matches neither
// shape).
func normalizeLocalDep(ref *manifest.DependencyReference) {
	var src string
	switch {
	case ref.IsLocal && ref.LocalPath != "":
		src = ref.LocalPath
	case !ref.IsLocal && ref.Source == "git" && ref.Owner == "" && ref.Repo == "" &&
		ref.Reference == "" && ref.RepoURL != "" && manifest.IsAbsoluteLocalPath(ref.RepoURL):
		src = ref.RepoURL
	default:
		return
	}

	abs := resolveLocalSourceAbs(src)
	ref.IsLocal = false
	ref.LocalPath = ""
	ref.Owner = ""
	ref.Repo = ""
	ref.VirtualPath = ""
	ref.VirtualType = ""
	ref.LocalDeclaredRef = ref.Reference
	ref.Reference = ""
	ref.Source = "git"
	ref.RepoURL = localModulesKey(abs)
	ref.LocalSourcePath = abs
	ref.LocalDeclaredPath = src
}

// errLocalNameCollision reports two local packages whose source directories
// have the same name. Both would be copied to apm_modules/_local/<name>.
//
// Deliberate deviation from the Oracle (issue #50, owner ruling R6): it
// copies the second over the first and exits 0, leaving one directory and two
// lock entries with the same repo_url.
func errLocalNameCollision(key, first, second string) error {
	return fmt.Errorf("local packages %s and %s have the same directory name %q; a local package is installed to apm_modules/%s, so the two would overwrite each other -- rename one of the directories",
		first, second, strings.TrimPrefix(key, localModulesKeyPrefix), key)
}

// localSources records the source directory of each local package by its
// apm_modules key and refuses a second directory for the same key, and a
// copy gitops.CheckLocalCopy refuses. Every direct local dependency passes
// here before the first copy, so a refusal leaves earlier copies as they were.
type localSources map[string]string

func (s localSources) add(ref *manifest.DependencyReference) error {
	if ref.LocalSourcePath == "" {
		return nil
	}
	if first, ok := s[ref.RepoURL]; ok && first != ref.LocalSourcePath {
		return errLocalNameCollision(ref.RepoURL, first, ref.LocalSourcePath)
	}
	s[ref.RepoURL] = ref.LocalSourcePath
	return gitops.CheckLocalCopy("apm_modules", ref)
}

// resolveLocalSourceAbs turns a local dependency source (which may be
// absolute, "~"-prefixed, or relative to the project root) into a cleaned
// absolute path. A relative path is anchored at cwd, which IS the project root
// throughout runInstall. Falls back to a cleaned form if the absolute
// conversion fails, so the value is always deterministic for the same input.
func resolveLocalSourceAbs(src string) string {
	s := src
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			s = filepath.Join(home, s[2:])
		}
	}
	if abs, err := filepath.Abs(s); err == nil {
		return abs
	}
	return filepath.Clean(s)
}

// localModulesKey is the apm_modules key and lock repo_url of a
// copy-materialized local dependency: _local/<name of the source directory>,
// the Oracle's layout (install/phases/local_content.py:184). Two sources with
// the same directory name share a key; runInstall refuses that
// (errLocalNameCollision).
func localModulesKey(abs string) string {
	name := filepath.Base(abs)
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`+"\x00") {
		name = sanitizePathSegment(name)
	}
	return localModulesKeyPrefix + name
}

// legacyLocalModulesKey is the key apm-go gave a local dependency before
// issue #50: the directory name plus eight hex characters of the hash of the
// absolute source path. A lock written then still names it, so uninstall and
// the conversion of an old lock have to find it.
func legacyLocalModulesKey(abs string) string {
	base := sanitizePathSegment(filepath.Base(abs))
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return localModulesKeyPrefix + base + "-" + hex.EncodeToString(sum[:])[:8]
}

func printHeldLines(lines []func()) {
	for _, line := range lines {
		line()
	}
}

// isMissingLocalPath reports whether ref names a local directory that is not
// there. It reads the path as normalizeLocalDep does, on a copy.
func isMissingLocalPath(ref *manifest.DependencyReference) bool {
	c := *ref
	normalizeLocalDep(&c)
	if c.LocalSourcePath == "" {
		return false
	}
	_, err := os.Stat(c.LocalSourcePath)
	return os.IsNotExist(err)
}

// useLegacyLocalKeys gives a local dependency the key a lock from before
// issue #50 pins it under, when that lock has no entry under the current key.
// A frozen install changes neither the lock nor apm_modules/, so it has to
// read such a lock as it is (ruling R16); every other install converts it.
func useLegacyLocalKeys(m *manifest.Manifest, lock *lockfile.Lockfile) {
	for _, deps := range [][]*manifest.DependencyReference{m.ParsedDeps, m.ParsedDevDeps} {
		for _, dep := range deps {
			if dep.LocalSourcePath == "" || lock.FindByKey(dep.RepoURL) != nil {
				continue
			}
			if legacy := legacyLocalModulesKey(dep.LocalSourcePath); lock.FindByKey(legacy) != nil {
				dep.RepoURL = legacy
			}
		}
	}
}

// localModulesKeyPrefix marks an apm_modules key and lock repo_url that
// localModulesKey produced.
const localModulesKeyPrefix = "_local/"

// sanitizePathSegment reduces s to a single safe path segment: every character
// outside [A-Za-z0-9._-] becomes '_', and a leading '.'/empty result is
// replaced so the segment is never "", ".", "..", or a hidden dotfile. This
// guarantees the derived apm_modules key carries no path separators or ".."
// that could defeat archive.ContainedKey.
func sanitizePathSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." || strings.HasPrefix(out, ".") {
		out = "pkg" + strings.TrimLeft(out, ".")
	}
	return out
}

func absentCopies(deps ...*manifest.DependencyReference) []string {
	var absent []string
	for _, d := range deps {
		if d.LocalSourcePath == "" {
			continue
		}
		dir := deploy.DepRefDir(d)
		if _, err := os.Lstat(filepath.Join("apm_modules", filepath.FromSlash(dir))); os.IsNotExist(err) {
			absent = append(absent, dir)
		}
	}
	return absent
}

func removeStoppedModuleDirs(dirs []string) {
	for _, dir := range dirs {
		path := filepath.Join("apm_modules", filepath.FromSlash(dir))
		if err := removeNewModuleDir(dir); err != nil {
			ux.Warn(os.Stderr, "could not remove apm_modules/%s: %v", dir, err)
			continue
		}
		for parent := filepath.Dir(path); parent != "." && os.Remove(parent) == nil; {
			parent = filepath.Dir(parent)
		}
	}
}

func removeNewModuleDir(dir string) error {
	if err := deploy.CheckModuleDir(".", dir); err != nil {
		return err
	}
	return gitops.RemoveTemp(filepath.Join("apm_modules", filepath.FromSlash(dir)))
}

func absentLockedDirs(lock *lockfile.Lockfile, m *manifest.Manifest) []string {
	absent := absentCopies(allDirectDeps(m)...)
	for i := range lock.Dependencies {
		dir := lock.Dependencies[i].ModuleDir()
		if _, err := os.Lstat(filepath.Join("apm_modules", filepath.FromSlash(dir))); os.IsNotExist(err) && !slices.Contains(absent, dir) {
			absent = append(absent, dir)
		}
	}
	return absent
}

func removeNewLocalCopies(dirs []string) {
	for _, dir := range dirs {
		if _, err := deploy.SafeRemoveModuleDir(".", dir); err != nil {
			ux.Warn(os.Stderr, "could not remove apm_modules/%s: %v", dir, err)
		}
	}
}

type fetchedDirsLoader struct {
	next         resolver.PackageLoader
	keys         []string
	lock         *lockfile.Lockfile
	fetched      map[string]bool
	proxy        *proxyTracker
	announce     func(name string)
	pin          func(dir string, pin gitops.Pin)
	subdirCommit func(dir string) string
}

func (l *fetchedDirsLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	var (
		key          string
		rel          string
		dir          string
		tentative    bool
		beforeHash   string
		beforeCommit string
	)
	if key = deploy.DepRefKey(ref); key != "" {
		rel = deploy.DepRefDir(ref)
		dir = filepath.Join("apm_modules", filepath.FromSlash(rel))
		_, statErr := os.Lstat(dir)
		absent := os.IsNotExist(statErr)
		if absent {
			l.keys = append(l.keys, rel)
			l.proxy.recordFetched(ref)
		}
		// The Oracle checks the path before it prints the Resolving line
		// (resolve.py:455-464); a local copy has its own check, run before
		// the resolve (gitops.CheckLocalCopy), but for the directory of an
		// alias, which the copy refuses as the Oracle does.
		if ref.LocalSourcePath == "" || ref.Alias != "" {
			if err := archive.CheckPackageDir("apm_modules", dir, ref.Alias); err != nil {
				return nil, err
			}
		}
		fetch := absent
		if pin, ok := lockedPin(ref, resolvedRef, l.lock); ok {
			if l.pin != nil {
				l.pin(rel, pin)
			}
			fetch = absent || !gitops.Reusable(dir, ref, resolvedRef, pin)
		} else if !absent && ref.LocalSourcePath == "" {
			fetch, beforeHash = l.fetchesWithHash(ref, resolvedRef, rel, dir)
			if !fetch && beforeHash != "" {
				tentative = true
				if l.subdirCommit != nil {
					beforeCommit = l.subdirCommit(rel)
				}
			}
		}
		if l.fetched != nil && !l.fetched[key] && fetch {
			l.fetched[key] = true
			if l.announce != nil {
				l.announce(resolvingName(ref))
			}
		}
	}
	m, err := l.next.LoadPackage(ref, resolvedRef)
	if err == nil && tentative && l.didRefetch(rel, dir, beforeHash, beforeCommit) {
		l.proxy.recordFetched(ref)
		if l.fetched != nil && !l.fetched[key] {
			l.fetched[key] = true
			if l.announce != nil {
				l.announce(resolvingName(ref))
			}
		}
	}
	return m, explainMissingCommit(err, ref, l.lock)
}

func (l *fetchedDirsLoader) fetches(ref *manifest.DependencyReference, resolvedRef, rel, dir string) bool {
	fetch, _ := l.fetchesWithHash(ref, resolvedRef, rel, dir)
	return fetch
}

func (l *fetchedDirsLoader) fetchesWithHash(ref *manifest.DependencyReference, resolvedRef, rel, dir string) (bool, string) {
	pin := gitops.Pin{Refetch: true}
	reusable := false
	if !shouldFetch(ref, l.lock) {
		if ref.IsLocal || ref.Source == "registry" {
			return false, ""
		}
		if ref.ArtifactoryPrefix != "" {
			reusable = gitops.Reusable(dir, ref, resolvedRef, gitops.Pin{})
			var locked *lockfile.LockedDep
			if l.lock != nil {
				locked = l.lock.FindByKey(deploy.DepRefKey(ref))
			}
			var originURL string
			var hasOrigin bool
			if reusable && locked == nil {
				originURL, hasOrigin = readCheckoutOrigin(dir)
			}
			action, source := resolveProxyReuse(ref, locked, reusable, originURL, hasOrigin)
			switch action {
			case proxyActionKeepOldRemote:
				l.proxy.recordKeptRemote(ref, source)
				return false, ""
			case proxyActionReuse:
				return false, ""
			default:
				if l.pin == nil && locked != nil && resolver.SameRemote(ref, locked) && !lockedRefChanged(ref, locked) && locked.ResolvedCommit == "" && ref.VirtualPath != "" && locked.ContentHash != "" {
					if hash, err := lockfile.ComputePackageHash(dir); err == nil && hash == locked.ContentHash {
						return false, hash
					}
				}
				l.proxy.recordFetched(ref)
				if l.pin != nil {
					l.pin(rel, pin)
				}
				return true, ""
			}
		}
		locked := l.lock.FindByKey(deploy.DepRefKey(ref))
		pin = gitops.Pin{Commit: locked.ResolvedCommit, ContentHash: locked.ContentHash}
		reusable = gitops.Reusable(dir, ref, resolvedRef, pin)
	}
	if l.pin != nil {
		l.pin(rel, pin)
	}
	return !reusable, ""
}

func (l *fetchedDirsLoader) didRefetch(rel, dir, beforeHash, beforeCommit string) bool {
	if l.subdirCommit != nil && l.subdirCommit(rel) != beforeCommit {
		return true
	}
	afterHash, err := lockfile.ComputePackageHash(dir)
	return err != nil || afterHash != beforeHash
}

func fetchedKeys(l *fetchedDirsLoader) map[string]bool {
	if l == nil {
		return nil
	}
	return l.fetched
}

func shouldFetch(ref *manifest.DependencyReference, lock *lockfile.Lockfile) bool {
	if ref.ArtifactoryPrefix != "" {
		return false
	}
	var locked *lockfile.LockedDep
	if lock != nil {
		locked = lock.FindByKey(deploy.DepRefKey(ref))
	}
	return locked == nil || !resolver.SameRemote(ref, locked) || lockedRefChanged(ref, locked)
}

type remoteChangeLoader struct {
	next        resolver.PackageLoader
	lock        *lockfile.Lockfile
	scope       *updateScope
	tags        *tagCommits
	proxy       *proxyTracker
	checkoutDir func(dir string) string
	pin         func(dir string, pin gitops.Pin)
}

func (l remoteChangeLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	key := deploy.DepRefKey(ref)
	dir := deploy.DepRefDir(ref)
	locked := l.locked(ref)
	if pin, ok := lockedPin(ref, resolvedRef, l.lock); ok && l.pin != nil && !l.scope.has(key, true) {
		l.pin(dir, pin)
	} else if l.pin != nil && !ref.IsLocal && ref.LocalSourcePath == "" && ref.Source != "registry" {
		if ref.ArtifactoryPrefix != "" {
			checkout, reused := l.reusedCheckout(ref, resolvedRef, dir)
			var originURL string
			var hasOrigin bool
			if reused && locked == nil {
				originURL, hasOrigin = readCheckoutOrigin(checkout)
			}
			action, source := resolveProxyReuse(ref, locked, reused, originURL, hasOrigin)
			switch action {
			case proxyActionKeepOldRemote:
				l.proxy.recordKeptRemote(ref, source)
				l.proxy.recordSkipped(ref)
			case proxyActionReuse:
				l.proxy.recordSkipped(ref)
			default:
				l.proxy.recordFetched(ref)
				l.pin(dir, gitops.Pin{Refetch: true})
			}
		} else if l.changed(ref) {
			l.pin(dir, gitops.Pin{Refetch: true})
		} else if ref.VirtualPath == "" {
			l.pin(dir, updatePin(ref, resolvedRef, locked, l.scope, l.tags))
		}
	}
	m, err := l.next.LoadPackage(ref, resolvedRef)
	return m, explainMissingCommit(err, ref, l.lock)
}

func (l remoteChangeLoader) reusedCheckout(ref *manifest.DependencyReference, resolvedRef, dir string) (string, bool) {
	checkout := filepath.Join("apm_modules", filepath.FromSlash(dir))
	if l.checkoutDir != nil {
		checkout = l.checkoutDir(dir)
	}
	if checkout == "" {
		return "", false
	}
	info, err := os.Stat(checkout)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return checkout, gitops.Reusable(checkout, ref, resolvedRef, gitops.Pin{})
}

func (l remoteChangeLoader) locked(ref *manifest.DependencyReference) *lockfile.LockedDep {
	if l.lock == nil {
		return nil
	}
	return l.lock.FindByKey(deploy.DepRefKey(ref))
}

func (l remoteChangeLoader) changed(ref *manifest.DependencyReference) bool {
	locked := l.locked(ref)
	return locked != nil && ref.ArtifactoryPrefix == "" && !resolver.SameRemote(ref, locked)
}

// lockedRegistryResolution gives the registry loader the resolution the lock
// records for a registry package whose reference has not changed and whose
// directory below modulesDir hashes to the lock's content_hash, so a second
// install neither lists its versions nor downloads it again. As Oracle
// 0.33.0's _should_skip_redownload (install/phases/_redownload.py:25-37,
// integrate.py:166-177), a lock entry with no content_hash, or a directory
// that is missing or changed, is downloaded and checked against the digest
// again, so an edited cache is never deployed or recorded.
func lockedRegistryResolution(lock *lockfile.Lockfile, modulesDir string) func(*manifest.DependencyReference, string) (registry.Resolution, bool) {
	return func(ref *manifest.DependencyReference, version string) (registry.Resolution, bool) {
		if lock == nil {
			return registry.Resolution{}, false
		}
		entry := lock.FindByKey(deploy.DepRefKey(ref))
		if entry == nil || entry.Source != "registry" || entry.ResolvedHash == "" || entry.ContentHash == "" ||
			entry.Version != version || lockedRefChanged(ref, entry) || ref.VirtualPath != "" && !entry.HoldsDirectoryAlone() {
			return registry.Resolution{}, false
		}
		dir := filepath.Join(modulesDir, filepath.FromSlash(ref.ModuleDir()))
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return registry.Resolution{}, false
		}
		if hash, err := lockfile.ComputePackageHash(dir); err != nil || hash != entry.ContentHash {
			return registry.Resolution{}, false
		}
		return registry.Resolution{ResolvedURL: entry.ResolvedURL, ResolvedHash: entry.ResolvedHash, Version: entry.Version}, true
	}
}

func lockedArchiveHash(lock *lockfile.Lockfile) func(*manifest.DependencyReference, string) string {
	return func(ref *manifest.DependencyReference, version string) string {
		if lock == nil {
			return ""
		}
		entry := lock.FindByKey(deploy.DepRefKey(ref))
		if entry == nil || entry.Source != "registry" || entry.Version != version {
			return ""
		}
		return entry.ResolvedHash
	}
}

// resolvingName is the Oracle's get_display_name
// (models/dependency/reference.py:2009-2017): a local package's declared
// path, a virtual package's name, else the repository path.
func resolvingName(ref *manifest.DependencyReference) string {
	switch {
	case ref.Alias != "":
		return ref.Alias
	case ref.LocalSourcePath != "":
		return ref.LocalDeclaredPath
	case ref.VirtualPath != "":
		return manifest.VirtualDisplayName(ref.Source, ref.RepoURL, ref.VirtualPath)
	}
	return ref.RepoURL
}

var newTagLister = func() resolver.TagLister { return &gitops.RealTagLister{} }

// newGitPackageLoader is the loader install and update fetch packages into
// modulesDir with. Tests replace it to clone a git dependency from a path
// below the working directory instead of from its host.
var newGitPackageLoader = func(modulesDir string) resolver.PackageLoader {
	return &gitops.RealPackageLoader{ModulesDir: modulesDir}
}

// localDirectDeps maps the apm_modules key of each direct local package to
// its reference, after normalizeLocalDep.
func localDirectDeps(m *manifest.Manifest) map[string]*manifest.DependencyReference {
	local := make(map[string]*manifest.DependencyReference)
	for _, d := range allDirectDeps(m) {
		if d.LocalSourcePath != "" {
			local[deploy.DepRefKey(d)] = d
		}
	}
	return local
}

func declaredPaths(locals map[string]*manifest.DependencyReference) map[string]string {
	declared := make(map[string]string)
	for key, d := range locals {
		declared[key] = d.LocalDeclaredPath
	}
	return declared
}

// localPackageIdentity reads what the lock records about a materialized
// local package, as Oracle 0.33.0 records it (measured,
// ~/.cache/apm-go-oracle-ref/A/75 and c50): the package type of the Oracle's
// cascade (models/format_detection.py:436-491), and the name and version of
// the package the Oracle reads there. An APM package (an apm.yml with .apm/
// or that declares a dependency) and every other package with an apm.yml are
// those of its apm.yml. A Claude plugin is those of the apm.yml the Oracle
// builds from plugin.json (deps/plugin_parser.py:501-505,1369-1373): the
// manifest's name, else the directory's, and its version, else the apm.yml's,
// else 0.0.0. A root SKILL.md alone is the name of its frontmatter and
// "unknown" (models/validation.py:573-581).
func localPackageIdentity(dir string) (name, pkgVersion, packageType string) {
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
		return err == nil
	}
	hasManifest := false
	if data, err := os.ReadFile(filepath.Join(dir, "apm.yml")); err == nil {
		if node, err := yamlcore.SafeLoad(data); err == nil {
			if sub, _, err := manifest.ParseManifest(node); err == nil {
				hasManifest = true
				name, pkgVersion = sub.Name, sub.Version
			}
		}
	}
	rootSkill := exists("SKILL.md")
	nestedSkills, _ := filepath.Glob(filepath.Join(dir, "skills", "*", "SKILL.md"))
	switch {
	case deploy.IsAPMPackage(dir) && rootSkill:
		packageType = "hybrid"
	case deploy.IsAPMPackage(dir) && len(nestedSkills) > 0:
		packageType = "skill_bundle"
	case deploy.IsAPMPackage(dir):
		packageType = lockfile.PackageTypeAPMPackage
	case isClaudePluginDir(dir):
		manifestPath := pluginJSONPath(dir)
		name = pluginField(manifestPath, "name")
		if name == "" {
			name = filepath.Base(dir)
		}
		if v := pluginField(manifestPath, "version"); v != "" {
			pkgVersion = v
		} else if pkgVersion == "" {
			pkgVersion = "0.0.0"
		}
		packageType = lockfile.PackageTypeMarketplacePlugin
	case hasManifest && rootSkill:
		packageType = "hybrid"
	case rootSkill:
		name = deploy.SkillName(filepath.Join(dir, "SKILL.md"), filepath.Base(dir))
		pkgVersion = "unknown"
		packageType = "claude_skill"
	case len(nestedSkills) > 0:
		packageType = "skill_bundle"
	case hasManifest:
		packageType = lockfile.PackageTypeAPMPackage
	case exists("hooks"):
		packageType = "hook_package"
	}
	return name, pkgVersion, packageType
}

// isSubdirectoryPackage reports whether a dependency with this virtual path
// is a directory taken out of a repository, as opposed to a whole repository
// or a single file.
func isSubdirectoryPackage(virtualPath string) bool {
	return manifest.VirtualTypeOf(virtualPath) == "subdirectory"
}

func virtualBranchOf(regLoader *registry.Loader) func(string) string {
	if regLoader != nil {
		if source, ok := regLoader.Next.(interface{ VirtualBranch(string) string }); ok {
			return source.VirtualBranch
		}
	}
	return func(string) string { return "" }
}

// clonedSubdirCommit returns the commit the git loader behind regLoader cloned
// the subdirectory package key from in this run, or "" when it did not clone
// it.
func clonedSubdirCommit(regLoader *registry.Loader, key string) string {
	if regLoader == nil {
		return ""
	}
	if source, ok := regLoader.Next.(interface{ SubdirCommit(string) string }); ok {
		return source.SubdirCommit(key)
	}
	return ""
}

func loadedCommit(regLoader *registry.Loader, modulesDir string) func(*manifest.DependencyReference) string {
	return func(ref *manifest.DependencyReference) string {
		dir := deploy.DepRefDir(ref)
		if ref.VirtualPath != "" {
			return clonedSubdirCommit(regLoader, dir)
		}
		checkout := filepath.Join(modulesDir, filepath.FromSlash(dir))
		if _, err := os.Lstat(filepath.Join(checkout, ".git")); err != nil {
			return ""
		}
		commit, err := gitops.ResolveCommit(checkout)
		if err != nil {
			return ""
		}
		return commit
	}
}

func lockedGitRef(d *lockfile.LockedDep) *manifest.DependencyReference {
	ref := &manifest.DependencyReference{
		RepoURL:           d.RepoURL,
		Host:              d.Host,
		Port:              d.Port,
		ArtifactoryPrefix: d.RegistryPrefix,
		VirtualPath:       d.VirtualPath,
		VirtualType:       manifest.VirtualTypeIn(d.Source, d.VirtualPath),
		Owner:             ownerFromRepoURL(d.RepoURL),
		Repo:              repoFromRepoURL(d.RepoURL),
		Source:            "git",
		Alias:             d.Alias,
	}
	if d.IsInsecure {
		ref.Scheme, ref.AllowInsecure = "http", d.AllowInsecure
	}
	return ref
}

func lockedKind(d *lockfile.LockedDep) resolver.ReferenceKind {
	switch {
	case d.Source == "registry":
		return resolver.KindRegistry
	case d.Source == "local":
		return resolver.KindLocal
	case d.Constraint != "":
		return resolver.KindGitSemver
	default:
		return resolver.KindGitLiteral
	}
}

func kindToSource(k resolver.ReferenceKind) string {
	switch k {
	case resolver.KindRegistry:
		return "registry"
	case resolver.KindLocal:
		return "local"
	case resolver.KindGitSemver, resolver.KindGitLiteral:
		return "git"
	default:
		return ""
	}
}

func ownerFromRepoURL(repoURL string) string {
	parts := strings.Split(repoURL, "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2]
	}
	return repoURL
}

func repoFromRepoURL(repoURL string) string {
	parts := strings.Split(repoURL, "/")
	if len(parts) >= 2 {
		return parts[len(parts)-1]
	}
	return repoURL
}
