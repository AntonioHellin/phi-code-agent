package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"phi-agent-code/internal/tool"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Manager owns the MCP SDK client and tracks active server sessions so they can be
// shut down cleanly when the harness exits.
type Manager struct {
	client   *sdkmcp.Client
	sessions []*sdkmcp.ClientSession
}

// NewManager initializes an MCP Client ready to connect to configured servers.
func NewManager() *Manager {
	return &Manager{
		client: sdkmcp.NewClient(&sdkmcp.Implementation{
			Name:    "phi-agent-code",
			Version: "1.0.0",
		}, nil),
	}
}

// ConnectTransport performs the MCP handshake over the given transport, discovers all
// paginated tools, wraps each one in RemoteTool, and registers them into registry.
func (m *Manager) ConnectTransport(ctx context.Context, serverName string, transport sdkmcp.Transport, registry *tool.Registry) (int, error) {
	if m == nil || m.client == nil {
		return 0, errors.New("mcp manager is not initialized")
	}
	if transport == nil {
		return 0, fmt.Errorf("mcp server %q: transport is nil", serverName)
	}
	if registry == nil {
		return 0, fmt.Errorf("mcp server %q: tool registry is nil", serverName)
	}

	session, connectErr := m.client.Connect(ctx, transport, nil)
	if connectErr != nil {
		return 0, fmt.Errorf("connect mcp server %q: %w", serverName, connectErr)
	}

	registeredCount := 0
	for remoteTool, iterErr := range session.Tools(ctx, nil) {
		if iterErr != nil {
			_ = session.Close()
			return 0, fmt.Errorf("list tools for mcp server %q: %w", serverName, iterErr)
		}
		if remoteTool == nil || strings.TrimSpace(remoteTool.Name) == "" {
			continue
		}
		registry.Register(NewRemoteTool(serverName, remoteTool, session))
		registeredCount++
	}

	m.sessions = append(m.sessions, session)
	return registeredCount, nil
}

// ConnectConfig spawns each server declared in Config in deterministic name order and registers
// its tools. Non-fatal per-server errors are collected so a single broken server never blocks others.
func (m *Manager) ConnectConfig(ctx context.Context, cfg Config, registry *tool.Registry) []error {
	if m == nil {
		return []error{errors.New("mcp manager is nil")}
	}

	var serverErrors []error
	for _, serverName := range cfg.SortedServerNames() {
		serverCfg := cfg.MCPServers[serverName]
		trimmedCommand := strings.TrimSpace(serverCfg.Command)
		if trimmedCommand == "" {
			serverErrors = append(serverErrors, fmt.Errorf("mcp server %q: missing command", serverName))
			continue
		}

		// Use exec.Command instead of exec.CommandContext with a startup timeout: canceling a startup
		// context would kill the long-lived MCP subprocess immediately after initialization finishes.
		cmd := exec.Command(trimmedCommand, serverCfg.Args...)
		if len(serverCfg.Env) > 0 {
			cmd.Env = buildServerEnv(serverCfg.Env)
		}

		transport := &sdkmcp.CommandTransport{Command: cmd}
		if _, connectErr := m.ConnectTransport(ctx, serverName, transport, registry); connectErr != nil {
			serverErrors = append(serverErrors, connectErr)
		}
	}
	return serverErrors
}

// Close terminates all active MCP client sessions cleanly, returning any aggregated close errors.
func (m *Manager) Close() error {
	if m == nil || len(m.sessions) == 0 {
		return nil
	}

	var closeErrors []error
	for _, session := range m.sessions {
		if session == nil {
			continue
		}
		if closeErr := session.Close(); closeErr != nil {
			closeErrors = append(closeErrors, closeErr)
		}
	}
	m.sessions = nil
	return errors.Join(closeErrors...)
}

// buildServerEnv inherits the host environment and appends deterministic key=value overrides.
func buildServerEnv(envOverrides map[string]string) []string {
	envSlice := os.Environ()
	overrideKeys := make([]string, 0, len(envOverrides))
	for envKey := range envOverrides {
		overrideKeys = append(overrideKeys, envKey)
	}
	slices.Sort(overrideKeys)
	for _, envKey := range overrideKeys {
		envSlice = append(envSlice, fmt.Sprintf("%s=%s", envKey, envOverrides[envKey]))
	}
	return envSlice
}
