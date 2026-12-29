package bundle

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
	"go.yaml.in/yaml/v4"
)

func TestEnrichLockfileForPack_Property_NoPlantedSecretSurvivesAndSafeStructureStays(t *testing.T) {
	rng := rand.New(rand.NewPCG(158, 20261229))
	sensitiveKeys := []string{
		"env", "ENV", "environment", "headers", "HEADERS",
		"authorization", "Authorization", "token", "api_key",
		"API_KEY", "secret", "password", "credential", "accessKey",
	}
	secretFlags := []string{"--token", "--apikey", "--api-key", "--password", "--secret", "--key"}

	for iter := 0; iter < 120; iter++ {
		srvCount := 1 + rng.IntN(3)
		lf := &lockfile.Lockfile{
			Version:    "1",
			MCPConfigs: make(map[string]*yaml.Node, srvCount),
		}
		var plantedSecrets []string
		var expectedServers []string
		var expectedSafeMarkers []string

		for s := 0; s < srvCount; s++ {
			name := fmt.Sprintf("srv-%d-%d", iter, s)
			if s == 0 && iter%3 == 0 {
				name = fmt.Sprintf("my-keychain-%d", iter)
			}
			expectedServers = append(expectedServers, name)
			safeMarker := fmt.Sprintf("safe-note-%d-%d", iter, s)
			expectedSafeMarkers = append(expectedSafeMarkers, safeMarker)

			cfg := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			addYAMLStr(cfg, "name", name)
			addYAMLStr(cfg, "transport", "stdio")
			addYAMLStr(cfg, "note", safeMarker)

			sk := sensitiveKeys[rng.IntN(len(sensitiveKeys))]
			secVal := fmt.Sprintf("PLANTED_MAP_SECRET_%d_%d", iter, s)
			plantedSecrets = append(plantedSecrets, secVal)
			nested := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			addYAMLStr(nested, "ITEM", secVal)
			cfg.Content = append(cfg.Content, yamlStrNode(sk), nested)

			if rng.IntN(2) == 0 {
				deepKey := sensitiveKeys[rng.IntN(len(sensitiveKeys))]
				deepVal := fmt.Sprintf("PLANTED_DEEP_SECRET_%d_%d", iter, s)
				plantedSecrets = append(plantedSecrets, deepVal)
				deepMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				addYAMLStr(deepMap, deepKey, deepVal)
				addYAMLStr(deepMap, "ok", safeMarker)
				cfg.Content = append(cfg.Content, yamlStrNode("config"), deepMap)
			}

			args := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			flag := secretFlags[rng.IntN(len(secretFlags))]
			switch rng.IntN(4) {
			case 0:
				val := fmt.Sprintf("PLANTED_SPLIT_%d_%d", iter, s)
				plantedSecrets = append(plantedSecrets, val)
				args.Content = append(args.Content, yamlStrNode(flag), yamlStrNode(val))
			case 1:
				val := fmt.Sprintf("PLANTED_INLINE_%d_%d", iter, s)
				plantedSecrets = append(plantedSecrets, val)
				args.Content = append(args.Content, yamlStrNode(flag+"="+val))
			case 2:
				val := fmt.Sprintf("PLANTED_URL_%d_%d", iter, s)
				plantedSecrets = append(plantedSecrets, val)
				addYAMLStr(cfg, "url", "https://user:"+val+"@example.com/mcp")
			case 3:
				val := fmt.Sprintf("PLANTED_BEARER_%d_%d", iter, s)
				plantedSecrets = append(plantedSecrets, val)
				addYAMLStr(cfg, "command", "Bearer "+val)
			}
			cfg.Content = append(cfg.Content, yamlStrNode("args"), args)
			lf.MCPConfigs[name] = cfg
		}

		out, err := EnrichLockfileForPack(lf, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "2026-12-29T00:00:00Z"}, nil)
		if err != nil {
			t.Fatalf("iter %d: EnrichLockfileForPack: %v", iter, err)
		}
		text := string(out)
		for _, sec := range plantedSecrets {
			if strings.Contains(text, sec) {
				t.Fatalf("iter %d: leaked secret %q:\n%s", iter, sec, text)
			}
		}
		doc, err := yamlcore.SafeLoad(out)
		if err != nil {
			t.Fatalf("iter %d: output invalid safe YAML: %v\n%s", iter, err, text)
		}
		parsed, err := lockfile.ParseLockfile(doc)
		if err != nil {
			t.Fatalf("iter %d: ParseLockfile failed: %v\n%s", iter, err, text)
		}
		for _, srv := range expectedServers {
			if _, ok := parsed.MCPConfigs[srv]; !ok {
				t.Fatalf("iter %d: missing server %q:\n%s", iter, srv, text)
			}
		}
		for _, marker := range expectedSafeMarkers {
			if !strings.Contains(text, marker) {
				t.Fatalf("iter %d: lost safe value %q:\n%s", iter, marker, text)
			}
		}
	}
}
