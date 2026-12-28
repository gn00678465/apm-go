package deploy

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"go.yaml.in/yaml/v4"
)

type mcpCheck func(*yaml.Node) (problem string)

const maxSafeInteger = 1<<53 - 1

var (
	aString       = kindOf("a string")
	aBoolean      = kindOf("a boolean")
	codexApproval = oneOf("auto", "prompt", "writes", "approve")
)

func kindOf(want string) mcpCheck {
	return func(n *yaml.Node) string {
		if got := manifest.NodeKind(n); got != want {
			return want + ", not " + got
		}
		return ""
	}
}

func orNull(check mcpCheck) mcpCheck {
	return func(n *yaml.Node) string {
		if manifest.NodeKind(n) == "null" {
			return ""
		}
		return check(n)
	}
}

func stringThat(want string, ok func(string) bool) mcpCheck {
	return func(n *yaml.Node) string {
		if problem := aString(n); problem != "" {
			return problem
		}
		if !ok(n.Value) {
			return want
		}
		return ""
	}
}

func notEmpty(s string) bool { return s != "" }

func notBlank(s string) bool { return strings.TrimSpace(s) != "" }

func isHTTPSURL(s string) bool {
	rest, https := strings.CutPrefix(strings.TrimSpace(s), "https://")
	host := strings.TrimLeft(rest, "/")
	if end := strings.IndexAny(host, "/?#"); end >= 0 {
		host = host[:end]
	}
	port, err := strconv.Atoi(host[strings.LastIndex(host, ":")+1:])
	return https && host != "" && !strings.ContainsAny(host, " \t") && !(strings.Contains(host, ":") && err == nil && port > math.MaxUint16)
}

func oneOf(values ...string) mcpCheck {
	return stringThat(strings.Join(values, " or "), func(s string) bool { return slices.Contains(values, s) })
}

func wholeNumber(low int64, high uint64, decimalPoint bool) mcpCheck {
	number := kindOf("a number")
	lowest, highest := big.NewInt(low), new(big.Int).SetUint64(high)
	want := fmt.Sprintf("a whole number from %d to %d", low, high)
	if !decimalPoint {
		want += " with no decimal point"
	}
	return func(n *yaml.Node) string {
		if problem := number(n); problem != "" {
			return problem
		}
		value, ok := new(big.Int).SetString(n.Value, 10)
		if n.ShortTag() == "!!float" {
			f := manifest.PyYAMLFloat(n.Value)
			if ok = decimalPoint && f == math.Trunc(f) && !math.IsInf(f, 0); ok {
				value, _ = big.NewFloat(f).Int(nil)
			}
		}
		if !ok || value.Cmp(lowest) < 0 || value.Cmp(highest) > 0 {
			return want
		}
		return ""
	}
}

func codexSeconds(n *yaml.Node) string {
	if problem := kindOf("a number")(n); problem != "" {
		return problem
	}
	if f := manifest.PyYAMLFloat(n.Value); !(f >= 0 && f < 1<<64) {
		return "a number of seconds from 0 to 18446744073709549568"
	}
	return ""
}

func listOf(item mcpCheck) mcpCheck {
	return func(n *yaml.Node) string {
		if problem := kindOf("a list")(n); problem != "" {
			return problem
		}
		for i, c := range n.Content {
			if problem := item(c); problem != "" {
				return fmt.Sprintf("item %d: %s", i+1, problem)
			}
		}
		return ""
	}
}

func members(known map[string]mcpCheck) mcpCheck {
	return eachMember(func(name string) mcpCheck { return known[name] })
}

func mappingOf(member mcpCheck) mcpCheck {
	return eachMember(func(string) mcpCheck { return member })
}

func eachMember(checkOf func(name string) mcpCheck) mcpCheck {
	return func(n *yaml.Node) string {
		if problem := kindOf("a mapping")(n); problem != "" {
			return problem
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			name := jsonKey(n.Content[i])
			if check := checkOf(name); check != nil {
				if problem := check(n.Content[i+1]); problem != "" {
					return name + ": " + problem
				}
			}
		}
		return ""
	}
}

func member(n *yaml.Node, name string) *yaml.Node {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if jsonKey(n.Content[i]) == name {
			return n.Content[i+1]
		}
	}
	return nil
}

func codexEnvVar(n *yaml.Node) string {
	if aString(n) == "" {
		return ""
	}
	known := map[string]mcpCheck{"name": aString, "source": oneOf("local", "remote")}
	other := eachMember(func(name string) mcpCheck {
		if check, ok := known[name]; ok {
			return check
		}
		return func(*yaml.Node) string { return "not a member codex knows" }
	})
	if n.Kind != yaml.MappingNode {
		return "a string or a mapping, not " + manifest.NodeKind(n)
	}
	if problem := other(n); problem != "" {
		return problem
	}
	if member(n, "name") == nil {
		return "a mapping with a name"
	}
	return ""
}

func codexOAuth(n *yaml.Node) string {
	problem := members(map[string]mcpCheck{
		"client_id": aString, "client_secret": stringThat("a string that is not empty", notEmpty),
		"callback_url": aString, "callback_port": wholeNumber(0, math.MaxUint16, false),
	})(n)
	if problem == "" && member(n, "client_secret") != nil && member(n, "client_id") == nil {
		return "client_secret: needs a client_id"
	}
	return problem
}

func opencodeOAuth(n *yaml.Node) string {
	if manifest.NodeKind(n) == "a boolean" && n.Value == "false" {
		return ""
	}
	return members(map[string]mcpCheck{
		"clientId": aString, "clientSecret": aString, "scope": aString, "redirectUri": aString,
		"callbackPort": wholeNumber(1, math.MaxUint16, true),
	})(n)
}

func notTOML(n *yaml.Node) string {
	switch n.ShortTag() {
	case "!!null":
		return "TOML has no null"
	case "!!int":
		if _, err := strconv.ParseInt(n.Value, 10, 64); err != nil {
			return "TOML has no whole number of this size"
		}
	}
	for _, c := range n.Content {
		if problem := notTOML(c); problem != "" {
			return problem
		}
	}
	return ""
}
