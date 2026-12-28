package deploy

import (
	"fmt"
	"maps"
	"slices"

	"github.com/apm-go/apm/internal/lockfile"
)

type HookViolation struct {
	Config  string
	Source  string
	Missing bool
	Reason  string
	Repair  string
}

func (v HookViolation) Error() string {
	return fmt.Sprintf("%s: %s", v.Config, v.Reason)
}

const repairAdds = "an ordinary 'apm-go install' adds the package's own hooks again and keeps a changed one as yours"

func CheckHooks(root string, recorded map[string]map[string]string) []HookViolation {
	return checkHooks(diskHooks{root, root}, recorded)
}

func checkHooks(store hookStore, recorded map[string]map[string]string) []HookViolation {
	var out []HookViolation
	adds := lockfile.EndWithInstallInCINote(repairAdds, "apm-go install")
	for _, config := range slices.Sorted(maps.Keys(recorded)) {
		target, ok := HookConfigTarget(config)
		if !ok {
			continue
		}
		c, _ := hookConfigOf(target)
		sources := slices.Sorted(maps.Keys(recorded[config]))
		original, edit, sidecar, err := c.load(store)
		lost := map[string]bool{}
		hashes := map[string]string{}
		if err == nil {
			hashes = sidecar.hashes()
			for _, event := range sidecar.order {
				list := edit.find(c.container, event)
				if list != nil && list.kind != '[' {
					list = nil
				}
				_, missing := claimHooks(canonicalItems(edit, list), sidecar.events[event])
				for _, h := range missing {
					lost[h.source] = true
				}
			}
		}
		for _, source := range sources {
			v := HookViolation{Config: config, Source: source}
			switch {
			case err != nil:
				v.Reason, v.Repair = err.Error(), "fix the file first; an ordinary 'apm-go install' leaves it unchanged until then"
			case original == nil:
				v.Missing, v.Reason, v.Repair = true, fmt.Sprintf("the file is missing, and with it the hooks of %s", source), adds
			case !sidecar.present:
				v.Missing, v.Reason, v.Repair = true, c.sidecar()+" is missing", adds
			case hashes[source] == "":
				v.Missing, v.Reason, v.Repair = true, fmt.Sprintf("%s no longer lists the hooks of %s", c.sidecar(), source), adds
			case hashes[source] != recorded[config][source]:
				v.Reason = fmt.Sprintf("the hooks of %s in %s are not those apm.lock.yaml records", source, c.sidecar())
				v.Repair = adds
			case lost[source]:
				v.Reason = fmt.Sprintf("a hook of %s was changed or removed", source)
				v.Repair = adds
			default:
				continue
			}
			out = append(out, v)
		}
	}
	return out
}
