package main

import (
	"fmt"
	"github.com/apm-go/apm/internal/deploy"
	"io"
	"os"
	"sort"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

// auditCmd implements `apm audit` (req-sc-001): re-verify every deployed file's
// recorded SHA-256 against disk and report content-integrity violations. It
// operates from the lockfile + disk alone — apm.yml is NOT required.
//
// P0 #3 (register §3.1/§5): apm-go audit (bare) and Python's `apm audit`
// (bare) share a name but check different things.
// 差異見下方 Long 說明。
//
// Phase 7 (07-12-p0-parity-quickwins design.md "audit 掃描接線"): --content
// adds the other half of that contrast -- Python's hidden-Unicode scan
// pillar -- as an opt-in flag, without touching the bare SHA-256 path.
func auditCmd() *cobra.Command {
	var content bool
	var verbose bool

	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Re-verify deployed-file integrity against apm.lock.yaml",
		Long: `Re-verify deployed-file integrity against apm.lock.yaml.

apm-go audit (bare) recomputes every deployed file's SHA-256 hash and
compares it against apm.lock.yaml. This differs from Python's 'apm
audit' (bare), which instead runs a hidden-Unicode scan and never
touches SHA-256 -- the two commands share a name but check different
things. Python's equivalent SHA-256 re-verification is buried behind
'apm audit --ci' as its content-integrity check.

--content runs apm-go's shared hidden-Unicode scanner (the same
internal/security scanner 'pack' already runs warn-only over bundle
sources) across every deployed file recorded in apm.lock.yaml --
both dependency deployed_files and the project's own
local_deployed_files. This closes the content-scan gap with Python's
bare audit, but it does NOT reproduce Python's default install-replay
drift detection (which re-materializes the lockfile in a scratch dir
and diffs it against the project to catch orphaned/unintegrated/
modified files), nor any of Python's --ci, --policy, --external,
--format, -o, or --strip flags -- those remain separate,
unimplemented subsystems.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile("apm.lock.yaml")
			if err := gitops.Stopped(); err != nil {
				return err
			}
			if err != nil {
				if os.IsNotExist(err) {
					if content {
						// --content is apm-go-only; it keeps its own
						// missing-lockfile line.
						ux.Info(cmd.OutOrStdout(), "No apm.lock.yaml found -- nothing to scan. Use --file to scan a specific file.")
						return nil
					}
					// Oracle v0.33.0 commands/audit.py:948-988: a missing
					// lockfile is not a special case, it is a scan that
					// found nothing.
					ux.Running(cmd.OutOrStdout(), "Scanning installed packages and deployed files...")
					ux.Info(cmd.OutOrStdout(), auditNothingToScan)
					return nil
				}
				return fmt.Errorf("read apm.lock.yaml: %w", err)
			}
			node, err := yamlcore.SafeLoad(data)
			if err != nil {
				return fmt.Errorf("parse apm.lock.yaml: %w", err)
			}
			lock, err := lockfile.ParseLockfile(node)
			if err != nil {
				return fmt.Errorf("validate apm.lock.yaml: %w", err)
			}

			if content {
				return runAuditContentScan(cmd.OutOrStdout(), cmd.ErrOrStderr(), lock)
			}

			// Oracle commands/audit.py:923 emits the default scan record with
			// symbol="success" (the running glyph is [>]) before checking the
			// deployed-file set.
			ux.Running(cmd.OutOrStdout(), "Scanning installed packages and deployed files...")
			viol := lockfile.VerifyDeployedState(lock, ".")
			hooks := deploy.CheckHooks(".", lock.HookConfigs)
			if err := gitops.Stopped(); err != nil {
				return err
			}
			for _, v := range hooks {
				ux.Error(cmd.ErrOrStderr(), "hook violation: %s; %s", v, v.Repair)
			}
			if len(viol) > 0 {
				conflicts := lockfile.ConflictingDeployedHashes(lock)
				noted := map[string]bool{}
				for _, v := range viol {
					observed := v.Observed
					if observed == "" {
						observed = "<missing>"
					}
					hint := ""
					key := normalizeDeployPath(v.Path)
					if !noted[key] && conflicts[key] {
						if _, shared := deploy.HookConfigTarget(key); shared {
							hint = oldSharedHookConflictNote()
							noted[key] = true
						}
					}
					ux.Error(cmd.ErrOrStderr(), "content-integrity violation: %s expected %s, observed %s%s",
						v.Path, v.Expected, observed, hint)
				}
				return fmt.Errorf("audit failed: %d content-integrity violation(s) (first: %s)", len(viol), viol[0].Path)
			}

			if len(hooks) > 0 {
				return fmt.Errorf("audit failed: %d hook violation(s) (first: %s)", len(hooks), hooks[0].Config)
			}

			count := len(sharedHookConfigs(lock))
			for i := range lock.Dependencies {
				count += len(lock.Dependencies[i].DeployedHashes)
			}
			count += len(lock.LocalDeployedHashes)
			if count == 0 {
				// Oracle v0.33.0 commands/audit.py:980-988 uses a
				// progress/info record for the empty case and exits 0.
				ux.Info(cmd.OutOrStdout(), auditNothingToScan)
				return nil
			}
			ux.Success(cmd.OutOrStdout(), "audit: %d deployed files verified", count)
			// R12c (prd.md/design.md §3): the verified-file paths are
			// already sitting in lock's DeployedHashes/LocalDeployedHashes
			// maps (that's what count above was tallying) -- --verbose just
			// prints them too, without changing the default "audit: %d
			// deployed files verified" line above at all.
			if verbose {
				printAuditVerifiedFiles(cmd.OutOrStdout(), lock)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&content, "content", false,
		"Scan every deployed file for hidden Unicode characters "+
			"(does not run SHA re-verification, drift replay, or --ci/--policy/--external/--format/-o/--strip)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false,
		"list every deployed file path verified by a successful bare audit (has no effect with --content)")

	return cmd
}

// printAuditVerifiedFiles lists every deployed file path a successful bare
// audit just re-verified, grouped by owning dependency (plus the project's
// own local deployment) -- R12c: --verbose-only detail behind the unchanged
// default "audit: %d deployed files verified" summary line.
func printAuditVerifiedFiles(w io.Writer, lock *lockfile.Lockfile) {
	var items []ux.Item
	for i := range lock.Dependencies {
		dep := &lock.Dependencies[i]
		if len(dep.DeployedHashes) == 0 {
			continue
		}
		items = append(items, ux.Item{Text: dep.Label()})
		paths := make([]string, 0, len(dep.DeployedHashes))
		for p := range dep.DeployedHashes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			items = append(items, ux.Item{Level: 1, Text: p})
		}
	}
	if len(lock.LocalDeployedHashes) > 0 {
		items = append(items, ux.Item{Text: "(project)"})
		paths := make([]string, 0, len(lock.LocalDeployedHashes))
		for p := range lock.LocalDeployedHashes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			items = append(items, ux.Item{Level: 1, Text: p})
		}
	}
	if configs := sharedHookConfigs(lock); len(configs) > 0 {
		items = append(items, ux.Item{Text: "(hooks)"})
		for _, config := range configs {
			items = append(items, ux.Item{Level: 1, Text: config})
		}
	}
	if len(items) == 0 {
		return
	}
	ux.List(w, items)
}

// auditNothingToScan is the Oracle's record for an audit that found no
// deployed file (v0.33.0 commands/audit.py:986).
const auditNothingToScan = "No recognized deployed primitives found -- nothing to scan"
