package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// ServerConfig defines how to spawn a single local stdio MCP server subprocess.
type ServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Config mirrors the standard mcp.json schema mapping server names to launch specs.
type Config struct {
	MCPServers map[string]ServerConfig `json:"mcpServers"`
}

// LoadConfig reads mcp.json from disk. A missing file returns an empty Config with nil error
// so harnesses without external MCP servers boot normally.
func LoadConfig(configPath string) (Config, error) {
	rawBytes, readErr := os.ReadFile(configPath)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read mcp config %q: %w", configPath, readErr)
	}

	if strings.TrimSpace(string(rawBytes)) == "" {
		return Config{}, nil
	}

	var parsedConfig Config
	if unmarshalErr := json.Unmarshal(rawBytes, &parsedConfig); unmarshalErr != nil {
		return Config{}, fmt.Errorf("parse mcp config %q: %w", configPath, unmarshalErr)
	}
	return parsedConfig, nil
}

// SortedServerNames returns configured server keys sorted deterministically.
func (cfg Config) SortedServerNames() []string {
	serverNames := make([]string, 0, len(cfg.MCPServers))
	for serverName := range cfg.MCPServers {
		serverNames = append(serverNames, serverName)
	}
	slices.Sort(serverNames)
	return serverNames
}
