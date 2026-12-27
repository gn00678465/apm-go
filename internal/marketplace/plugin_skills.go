package marketplace

import (
	"encoding/json"
	"fmt"
	"strings"
)

func pluginSkills(plugin *MarketplacePlugin) ([]string, error) {
	var paths []string
	if len(plugin.Skills) == 0 || string(plugin.Skills) == "null" {
		return nil, nil
	}
	var one string
	if json.Unmarshal(plugin.Skills, &one) == nil {
		paths = []string{one}
	} else if err := json.Unmarshal(plugin.Skills, &paths); err != nil {
		return nil, fmt.Errorf("plugin %q: 'skills' has to be a path or a list of paths, got %s; ask the marketplace maintainer to correct it", plugin.Name, plugin.Skills)
	}
	var skills []string
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return nil, fmt.Errorf("plugin %q: 'skills' has to be a path or a list of paths, got an empty path; ask the marketplace maintainer to correct it", plugin.Name)
		}
		rel, err := relativePluginPath(path, "")
		if err != nil {
			return nil, fmt.Errorf("plugin %q: 'skills': %w", plugin.Name, err)
		}
		skills = append(skills, "./"+rel)
	}
	return skills, nil
}
