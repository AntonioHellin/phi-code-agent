package mcp

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestLoadConfig_EdgeCases verifies optional missing/empty configs, deterministic server ordering,
// malformed JSON rejection, and non-ErrNotExist filesystem read errors.
func TestLoadConfig_EdgeCases(t *testing.T) {
	t.Run("missing config file returns empty config without error", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "does-not-exist.json")

		loadedCfg, loadErr := LoadConfig(missingPath)
		if loadErr != nil {
			t.Fatalf("expected nil error for missing mcp.json, got: %v", loadErr)
		}
		if len(loadedCfg.MCPServers) != 0 {
			t.Errorf("expected empty MCPServers map, got %+v", loadedCfg.MCPServers)
		}
	})

	t.Run("whitespace-only config returns empty config without error", func(t *testing.T) {
		blankPath := filepath.Join(t.TempDir(), "mcp.json")
		if writeErr := os.WriteFile(blankPath, []byte("   \r\n\t "), 0644); writeErr != nil {
			t.Fatalf("failed writing blank config: %v", writeErr)
		}

		loadedCfg, loadErr := LoadConfig(blankPath)
		if loadErr != nil {
			t.Fatalf("expected nil error for whitespace config, got: %v", loadErr)
		}
		if len(loadedCfg.MCPServers) != 0 {
			t.Errorf("expected zero servers, got %+v", loadedCfg.MCPServers)
		}
	})

	t.Run("valid config parses command, args, env, and sorts server names deterministically", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "mcp.json")
		rawJSON := `{
			"mcpServers": {
				"zeta": { "command": "node", "args": ["zeta.js"] },
				"alpha": { "command": "npx", "args": ["-y", "@mcp/fs", "."], "env": {"API_TOKEN": "secret"} },
				"mid": { "command": "python", "args": ["-m", "srv"] }
			}
		}`
		if writeErr := os.WriteFile(configPath, []byte(rawJSON), 0644); writeErr != nil {
			t.Fatalf("failed writing config: %v", writeErr)
		}

		loadedCfg, loadErr := LoadConfig(configPath)
		if loadErr != nil {
			t.Fatalf("unexpected LoadConfig error: %v", loadErr)
		}
		if len(loadedCfg.MCPServers) != 3 {
			t.Fatalf("expected 3 servers, got %d", len(loadedCfg.MCPServers))
		}

		alphaCfg := loadedCfg.MCPServers["alpha"]
		if alphaCfg.Command != "npx" || !slices.Equal(alphaCfg.Args, []string{"-y", "@mcp/fs", "."}) || alphaCfg.Env["API_TOKEN"] != "secret" {
			t.Errorf("unexpected parsed alpha server config: %+v", alphaCfg)
		}

		expectedOrder := []string{"alpha", "mid", "zeta"}
		for attempt := 0; attempt < 10; attempt++ {
			sortedNames := loadedCfg.SortedServerNames()
			if !slices.Equal(sortedNames, expectedOrder) {
				t.Fatalf("attempt %d: expected sorted names %v, got %v", attempt, expectedOrder, sortedNames)
			}
		}
	})

	t.Run("malformed JSON and unreadable directory path return errors", func(t *testing.T) {
		badJSONPath := filepath.Join(t.TempDir(), "bad.json")
		if writeErr := os.WriteFile(badJSONPath, []byte(`{"mcpServers": {`), 0644); writeErr != nil {
			t.Fatalf("failed writing malformed JSON: %v", writeErr)
		}
		if _, parseErr := LoadConfig(badJSONPath); parseErr == nil {
			t.Errorf("expected error for malformed JSON")
		}

		dirPath := t.TempDir()
		if _, dirErr := LoadConfig(dirPath); dirErr == nil {
			t.Errorf("expected read error when config path points to a directory")
		}
	})

	t.Run("zero-value Config SortedServerNames returns empty slice safely and repo mcp.example.json parses cleanly", func(t *testing.T) {
		var emptyConfig Config
		if names := emptyConfig.SortedServerNames(); len(names) != 0 {
			t.Errorf("expected zero sorted server names on empty Config, got %#v", names)
		}

		examplePath := filepath.Join("..", "..", "mcp.example.json")
		exampleCfg, loadErr := LoadConfig(examplePath)
		if loadErr != nil {
			t.Fatalf("expected repo mcp.example.json to parse cleanly, got: %v", loadErr)
		}
		if len(exampleCfg.MCPServers) == 0 {
			t.Errorf("expected mcp.example.json to define at least one example server")
		}
	})
}
