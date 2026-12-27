package main

import (
	"fmt"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/resolver"
)

func mergeMarketplaceProvenance(dst map[string]*marketplace.Provenance, src map[string]*resolver.MarketplaceProvenance) {
	for key, p := range src {
		if dst[key] != nil {
			continue
		}
		dst[key] = &marketplace.Provenance{
			DiscoveredVia:         p.DiscoveredVia,
			MarketplacePluginName: p.MarketplacePluginName,
			SourceURL:             p.SourceURL,
			SourceDigest:          p.SourceDigest,
		}
	}
}

// validatePersistableRef guards install.go's apm.yml persist path (mkt-030):
// a dependency about to be turned into apm.yml-persisted content (either the
// raw CLI string, for an ordinary package, or its resolved canonical, for a
// marketplace one) must not still be an unresolved marketplace reference.
// resolvePositionalPackage can never itself produce such a ref today --
// ParseRef's hit path always routes through marketplace.ResolvePlugin before
// returning (mkt-029) -- so in practice this can only ever fire if that
// invariant is broken by a future change; the point is that such a break
// fails loud with a clear "cannot persist" error instead of silently writing
// broken/incomplete content, mirroring the Python original's
// to_apm_yml_entry() raise ValueError guard. Extracted as its own function
// purely so the guard itself is unit-testable in isolation.
func validatePersistableRef(pkg string, ref *manifest.DependencyReference) error {
	if err := ref.ValidateResolved(); err != nil {
		return fmt.Errorf("cannot persist package %q to apm.yml: %w", pkg, err)
	}
	return nil
}
