package manifest

import (
	"fmt"
	"strings"
)

type MarketplacesError struct{ Text string }

func (e *MarketplacesError) Error() string { return e.Text }

func (m *Manifest) RefuseDependencyMarketplaces() error {
	if m == nil || m.Marketplaces == nil {
		return nil
	}
	return &MarketplacesError{fmt.Sprintf("Dependency '%s' declares 'marketplaces', which only the root project's apm.yml may declare: a package cannot add marketplaces. Declare the marketplace in your project's apm.yml under 'marketplaces:', or ask the package author to remove it.", ASCIIText(m.Name))}
}

func ASCIIText(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case r < 0x80:
			out.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	return out.String()
}
