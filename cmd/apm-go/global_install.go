package main

import (
	"os"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type globalInstallInput struct {
	source  string
	targets string
	name    string
	tags    string
	force   bool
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
subpath of one.`,
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			in.source = args[0]
			in.flags.versionSet = cmd.Flags().Changed("version")
			return runGlobalInstall(d, in)
		},
	}
	cmd.Flags().StringVarP(&in.targets, "target", "t", "", "targets to project the skill into, comma-separated (claude, codex, antigravity); default: the targets enabled in config.yaml or found in the home directory")
	cmd.Flags().StringVar(&in.name, "name", "", "skill id and directory name; default: the last part of the source")
	cmd.Flags().BoolVar(&in.flags.link, "link", false, "link a local directory (local-link) instead of copying it into the store (local-copy)")
	cmd.Flags().BoolVar(&in.flags.registry, "registry", false, "the source is a registry package: https://<registry>[/<prefix>]/<owner>/<repo>")
	cmd.Flags().StringVar(&in.flags.version, "version", "", "with --registry, the version or semver range to install; default: the highest version")
	cmd.Flags().StringVar(&in.tags, "tag", "", "tags to record for the skill, comma-separated")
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
	ux.Success(os.Stdout, "Installed %s (%s) for %s", res.ID, rev, targetNames(res.Targets))
	if failed := printReconcile(res.Reconcile); failed > 0 {
		return targetsNotUpdated(failed)
	}
	return nil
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
