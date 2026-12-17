package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type globalInstallInput struct {
	source  string
	targets string
	name    string
	tags    string
	byGroup bool
	group   string
	force   bool
	again   string
	flags   globalSourceFlags
}

func globalInstallCmd(d globalDeps) *cobra.Command {
	var in globalInstallInput
	cmd := &cobra.Command{
		Use:   "install <source>",
		Short: "Install a skill from a git repository, a registry or a local directory",
		Long: `Install a skill from a git repository, a registry or a local directory.

<source> is owner/repo, owner/repo/<subpath>#<ref>, a git URL, a local
directory, or with --registry https://<registry>[/<prefix>]/<owner>/<repo>.
When the package root has no SKILL.md, the one skill in .apm/skills/<name>/
or skills/<name>/ is installed; a package with several skills needs the
subpath of one.

With --group the skill joins that group, and goes to the targets that have the
group enabled in place of the default targets.`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			in.source = args[0]
			in.flags.versionSet = cmd.Flags().Changed("version")
			in.byGroup = cmd.Flags().Changed("group")
			if in.byGroup && cmd.Flags().Changed("target") {
				return withUsageError(errors.New("--group and --target cannot be used together; the group's targets get the skill"))
			}
			in.again = againWithForce(cmd, args)
			return runGlobalInstall(d, in)
		},
	}
	cmd.Flags().StringVarP(&in.targets, "target", "t", "", "targets to project the skill into, comma-separated (claude, codex, antigravity); default: the targets enabled in config.yaml or found in the home directory")
	cmd.Flags().StringVar(&in.name, "name", "", "skill id and directory name; default: the last part of the source")
	cmd.Flags().BoolVar(&in.flags.link, "link", false, "link a local directory (local-link) instead of copying it into the store (local-copy)")
	cmd.Flags().BoolVar(&in.flags.registry, "registry", false, "the source is a registry package: https://<registry>[/<prefix>]/<owner>/<repo>")
	cmd.Flags().StringVar(&in.flags.version, "version", "", "with --registry, the version or semver range to install; default: the highest version")
	cmd.Flags().StringVar(&in.tags, "tag", "", "tags to record for the skill, comma-separated")
	cmd.Flags().StringVar(&in.group, "group", "", "add the skill to this group and project it into the group's targets")
	cmd.Flags().BoolVar(&in.force, "force", false, "replace an entry apm-go did not make at the skill's path")
	return cmd
}

func runGlobalInstall(d globalDeps, in globalInstallInput) error {
	if err := checkGlobalSourceFlags(in.flags); err != nil {
		return err
	}
	targets, err := parseGlobalTargets(in.targets)
	if err != nil {
		return err
	}
	var group globalskill.GroupID
	if in.byGroup {
		if group, err = parseGlobalGroupID(in.group); err != nil {
			return err
		}
	}
	if in.name != "" {
		if _, err := parseGlobalSkillID(in.name); err != nil {
			return err
		}
	}
	home, err := d.homeDir()
	if err != nil {
		return err
	}
	svc, err := d.newService(home)
	if err != nil {
		return err
	}
	src, err := parseGlobalSource(in.source, home, in.flags)
	if err != nil {
		return err
	}
	if group != "" {
		cfg, _, err := readGlobalLedger(svc)
		if err != nil {
			return err
		}
		if _, ok := cfg.Groups[group]; !ok {
			return fmt.Errorf("group %s does not exist", group)
		}
	}
	pkg, err := inspectGlobalPackage(svc, src)
	if err != nil {
		return err
	}
	src.Subpath = joinSubpath(src.Subpath, pkg.subpath)
	for _, w := range pkg.warnings {
		ux.Warn(os.Stdout, "%s", w)
	}
	res, err := svc.Install(globalskill.InstallRequest{
		Source:  src,
		Name:    in.name,
		Targets: targets,
		Group:   group,
		Tags:    splitCSV(in.tags),
		Force:   in.force,
	})
	printGlobalWarnings(res.Warnings)
	if err != nil {
		return err
	}
	rev := shortRev(res.Rev)
	if src.Type == globalskill.SourceLocalLink {
		rev = "local-link " + src.Ref
	}
	ux.Success(os.Stdout, "Installed %s (%s) %s", res.ID, rev, installedFor(group, res.Targets))
	printRestored(res.Restored)
	printHandover(group, res.Handover, res.Held)
	return globalRun{svc: svc, deploy: true, force: in.force, again: in.again, rep: res.Reconcile, held: res.Held}.finish()
}

func installedFor(g globalskill.GroupID, targets []projector.TargetKey) string {
	switch {
	case len(targets) > 0 && g == "":
		return "for " + targetNames(targets)
	case len(targets) > 0:
		return fmt.Sprintf("into group %s for %s", g, targetNames(targets))
	case g != "":
		return fmt.Sprintf("into group %s; no target has the group enabled yet", g)
	}
	return "in the store only; it is excluded on every target"
}

func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
