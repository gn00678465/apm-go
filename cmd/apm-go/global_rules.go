package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type globalSourceFlags struct {
	link       bool
	registry   bool
	version    string
	versionSet bool
}

func checkGlobalSourceFlags(f globalSourceFlags) error {
	switch {
	case f.versionSet && !f.registry:
		return withUsageError(errors.New("--version needs --registry"))
	case f.versionSet && strings.TrimSpace(f.version) == "":
		return withUsageError(errors.New("--version cannot be empty"))
	case f.link && f.registry:
		return withUsageError(errors.New("--link and --registry cannot be used together"))
	}
	return nil
}

func installBridgeFlags() []string { return []string{"global", "target", "force"} }

func updateBridgeFlags() []string { return []string{"global"} }

func uninstallBridgeFlags() []string { return []string{"global"} }

type flagValues map[string][]string

func (v flagValues) has(name string) bool {
	_, ok := v[name]
	return ok
}

func (v flagValues) last(name string) string {
	if vals := v[name]; len(vals) > 0 {
		return vals[len(vals)-1]
	}
	return ""
}

func checkBridgeFlags(cmd *cobra.Command, allowed, args []string) error {
	var refused []string
	seen := flagValues{}
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if many, ok := f.Value.(pflag.SliceValue); ok {
			seen[f.Name] = many.GetSlice()
		} else {
			seen[f.Name] = []string{f.Value.String()}
		}
		if !slices.Contains(allowed, f.Name) {
			refused = append(refused, "--"+f.Name)
		}
	})
	if err := bridgeFlagRefusal(cmd.Name(), seen, args); err != nil {
		return err
	}
	if len(refused) > 0 {
		return withUsageError(fmt.Errorf("%s cannot be used with --global", strings.Join(refused, ", ")))
	}
	return nil
}

func bridgeFlagRefusal(cmdName string, seen flagValues, args []string) error {
	switch {
	case cmdName == "install" && seen.has("mcp"):
		return withUsageError(fmt.Errorf("--mcp cannot be used with --global: %s; nothing was changed", globalskill.Phase2Hint))
	case cmdName == "install" && seen.has("skill"):
		return withUsageError(fmt.Errorf("--skill cannot be used with --global; --global/-g is deprecated, run '%s' instead", skillInstallHint(args, seen)))
	case cmdName == "update" && seen.has("dry-run"):
		return withUsageError(fmt.Errorf("--dry-run cannot be used with --global; to check for updates without installing them, run '%s'", upgradeCheckHint(args)))
	}
	return nil
}

func skillInstallHint(args []string, seen flagValues) string {
	if len(args) != 1 {
		return genericSkillInstallHint
	}
	var flags []string
	for _, s := range seen["skill"] {
		flags = append(flags, "--skill", s)
	}
	if seen.has("target") {
		flags = append(flags, "--target", seen.last("target"))
	}
	if force, _ := strconv.ParseBool(seen.last("force")); force {
		flags = append(flags, "--force")
	}
	return orGeneric(globalCommand("install", args, flags...), genericSkillInstallHint)
}

func upgradeCheckHint(args []string) string {
	switch {
	case len(args) == 0:
		return "apm-go global upgrade --check --all"
	case len(args) == 1:
		if id, err := globalskill.ParseSkillID(args[0]); err == nil {
			return orGeneric(pasteable(slices.Concat([]string{"global", "upgrade", "--check"}, afterDash([]string{string(id)}))), genericUpgradeCheckHint)
		}
	}
	return genericUpgradeCheckHint
}

const genericUpgradeCheckHint = "apm-go global upgrade --check <id>' with an id 'apm-go global list' prints, or 'apm-go global upgrade --check --all"

func bridgeRequested(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup("global")
	return f != nil && f.Changed && f.Value.String() == "true"
}

func bridgeUsageError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	cmd.SilenceUsage = true
	return withUsageError(err)
}

func bridgeArgs(allowed []string, count func([]string) error, project cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if !bridgeRequested(cmd) {
			if project == nil {
				return nil
			}
			return project(cmd, args)
		}
		if err := checkBridgeFlags(cmd, allowed, args); err != nil {
			return bridgeUsageError(cmd, err)
		}
		return bridgeUsageError(cmd, count(args))
	}
}

type rawArgsKey struct{}

func executeRoot(root *cobra.Command, args []string) (*cobra.Command, error) {
	root.SetArgs(args)
	return root.ExecuteContextC(context.WithValue(context.Background(), rawArgsKey{}, args))
}

type rawFlagScan struct {
	global   bool
	seen     flagValues
	args     []string
	group    string
	groupSet bool
}

func scanRawFlags(fs *pflag.FlagSet, raw []string, groupValue bool) rawFlagScan {
	r := rawFlagScan{seen: flagValues{}}
	take := func(f *pflag.Flag, value string) {
		r.seen[f.Name] = append(r.seen[f.Name], value)
		if f.Name == "global" {
			r.global, _ = strconv.ParseBool(value)
		}
	}
	for i := 0; i < len(raw); i++ {
		a := raw[i]
		switch {
		case a == "--":
			r.args = append(r.args, raw[i+1:]...)
			return r
		case strings.HasPrefix(a, "--"):
			name, value, hasValue := strings.Cut(a[2:], "=")
			f := fs.Lookup(name)
			if f == nil && name == "group" && groupValue {
				r.groupSet = true
				if !hasValue && i+1 < len(raw) && !strings.HasPrefix(raw[i+1], "-") {
					i++
					value = raw[i]
				}
				r.group = value
			}
			if f == nil {
				continue
			}
			if !hasValue {
				if f.NoOptDefVal != "" {
					value = f.NoOptDefVal
				} else if i+1 < len(raw) {
					i++
					value = raw[i]
				}
			}
			take(f, value)
		case len(a) > 1 && a[0] == '-':
			for s := a[1:]; s != ""; {
				f := fs.ShorthandLookup(s[:1])
				if f == nil {
					break
				}
				var value string
				switch rest := s[1:]; {
				case strings.HasPrefix(rest, "="):
					value, s = rest[1:], ""
				case f.NoOptDefVal != "":
					value, s = f.NoOptDefVal, rest
				case rest != "":
					value, s = rest, ""
				default:
					s = ""
					if i+1 < len(raw) {
						i++
						value = raw[i]
					}
				}
				take(f, value)
			}
		default:
			r.args = append(r.args, a)
		}
	}
	return r
}

func bridgeFlagErrors(cmd *cobra.Command) {
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		raw, _ := c.Context().Value(rawArgsKey{}).([]string)
		r := scanRawFlags(c.Flags(), raw, c.Name() == "install")
		if !r.global {
			return err
		}
		depth := len(strings.Fields(c.CommandPath())) - 1
		args := r.args[min(depth, len(r.args)):]
		if refusal := bridgeFlagRefusal(c.Name(), r.seen, args); refusal != nil {
			return bridgeUsageError(c, refusal)
		}
		if c.Name() == "install" && r.groupSet {
			return bridgeUsageError(c, fmt.Errorf("--group cannot be used with --global; use '%s' instead", groupHint(args, r.group)))
		}
		return bridgeUsageError(c, err)
	})
}

func installBridgeArgs(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("install --global takes exactly one package, got %d", len(args))
	}
	return nil
}

func updateBridgeArgs(args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("update --global takes at most one skill or source, got %d", len(args))
	}
	return nil
}

func uninstallBridgeArgs(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("uninstall --global takes exactly one skill or source, got %d", len(args))
	}
	return nil
}
