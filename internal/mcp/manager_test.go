package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"phi-agent-code/internal/tool"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMain intercepts GO_WANT_MCP_HELPER=1 so TestManager_SubprocessIntegration can spawn
// the compiled test binary itself as a real stdio MCP server across Windows and POSIX.
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_MCP_HELPER") == "1" {
		runHelperMCPServer()
		return
	}
	os.Exit(m.Run())
}

// runHelperMCPServer runs a minimal real MCP stdio server exposing one env-aware tool.
func runHelperMCPServer() {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "helper-stdio", Version: "1.0.0"}, nil)

	type echoArgs struct {
		Message string `json:"message" jsonschema:"Message to echo with env tag"`
	}
	type echoResult struct {
		Echoed string `json:"echoed"`
	}

	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "echo_env",
		Description: "Echoes message along with MCP_TEST_TAG environment variable.",
	}, func(_ context.Context, _ *sdkmcp.CallToolRequest, input echoArgs) (*sdkmcp.CallToolResult, echoResult, error) {
		tag := os.Getenv("MCP_TEST_TAG")
		replyText := fmt.Sprintf("%s|%s", tag, input.Message)
		return &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: replyText}},
		}, echoResult{Echoed: replyText}, nil
	})

	if err := server.Run(context.Background(), &sdkmcp.StdioTransport{}); err != nil {
		fmt.Fprintf(os.Stderr, "helper mcp server failed: %v\n", err)
		os.Exit(1)
	}
}

// startInMemoryServer spins up a real SDK server wired over NewInMemoryTransports and returns
// the matching client transport and cleanup hook.
func startInMemoryServer(t *testing.T, configure func(server *sdkmcp.Server)) *sdkmcp.InMemoryTransport {
	t.Helper()
	clientTransport, serverTransport := sdkmcp.NewInMemoryTransports()

	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	configure(server)

	ctx := context.Background()
	serverSession, connectErr := server.Connect(ctx, serverTransport, nil)
	if connectErr != nil {
		t.Fatalf("failed starting in-memory MCP server: %v", connectErr)
	}
	t.Cleanup(func() {
		_ = serverSession.Close()
	})
	return clientTransport
}

// TestManager_InMemoryEndToEnd tests real MCP handshake, paginated/typed tool discovery,
// registry integration, successful tool calls, empty/null inputs, and remote tool errors.
func TestManager_InMemoryEndToEnd(t *testing.T) {
	type addInput struct {
		Left  int `json:"left" jsonschema:"Left operand"`
		Right int `json:"right" jsonschema:"Right operand"`
	}
	type addOutput struct {
		Sum int `json:"sum"`
	}

	clientTransport := startInMemoryServer(t, func(server *sdkmcp.Server) {
		sdkmcp.AddTool(server, &sdkmcp.Tool{
			Name:        "add",
			Description: "Adds two integers.",
		}, func(_ context.Context, _ *sdkmcp.CallToolRequest, input addInput) (*sdkmcp.CallToolResult, addOutput, error) {
			sumText := fmt.Sprintf("%d", input.Left+input.Right)
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: sumText}},
			}, addOutput{Sum: input.Left + input.Right}, nil
		})

		sdkmcp.AddTool(server, &sdkmcp.Tool{
			Name:        "fail_always",
			Description: "Always fails as a remote tool error.",
		}, func(_ context.Context, _ *sdkmcp.CallToolRequest, _ map[string]any) (*sdkmcp.CallToolResult, any, error) {
			return nil, nil, errors.New("upstream database offline")
		})

		server.AddTool(&sdkmcp.Tool{
			Name:        "ping",
			Description: "Takes zero arguments.",
			InputSchema: map[string]any{"type": "object"},
		}, func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "pong"}},
			}, nil
		})
	})

	manager := NewManager()
	registry := tool.NewToolRegistry()

	registeredCount, connectErr := manager.ConnectTransport(context.Background(), "math", clientTransport, registry)
	if connectErr != nil {
		t.Fatalf("ConnectTransport failed: %v", connectErr)
	}
	if registeredCount != 3 {
		t.Fatalf("expected 3 registered tools, got %d", registeredCount)
	}

	// Verify deterministic sorted definitions include all namespaced MCP tools.
	defs := registry.Definitions()
	var registeredNames []string
	for _, def := range defs {
		registeredNames = append(registeredNames, def.Name)
	}
	expectedNames := []string{"mcp__math__add", "mcp__math__fail_always", "mcp__math__ping"}
	if !slices.Equal(registeredNames, expectedNames) {
		t.Fatalf("expected sorted registered tools %v, got %v", expectedNames, registeredNames)
	}

	// 1. Successful typed CallTool execution.
	addTool, exists := registry.Get("mcp__math__add")
	if !exists {
		t.Fatalf("expected mcp__math__add to be registered")
	}
	if !slices.Equal(addTool.Definition().Required, []string{"left", "right"}) {
		t.Errorf("expected Required=['left','right'], got %#v", addTool.Definition().Required)
	}
	sumOutput, sumIsErr := addTool.Execute(context.Background(), `{"left":14,"right":28}`)
	if sumIsErr || sumOutput != "42" {
		t.Errorf("expected ('42', false), got (%q, %v)", sumOutput, sumIsErr)
	}

	// 2. Schema-invalid arguments must return (errorMsg, true) instead of panicking or aborting.
	badOutput, badIsErr := addTool.Execute(context.Background(), `{}`)
	if !badIsErr || badOutput == "" {
		t.Errorf("expected schema validation error for missing required fields, got (%q, %v)", badOutput, badIsErr)
	}

	// 3. Remote handler error travels back as IsError=true so LLM can self-correct.
	failTool, _ := registry.Get("mcp__math__fail_always")
	failOut, failIsErr := failTool.Execute(context.Background(), `{}`)
	if !failIsErr || !strings.Contains(failOut, "upstream database offline") {
		t.Errorf("expected upstream error with isError=true, got (%q, %v)", failOut, failIsErr)
	}

	// 4. Empty or "null" rawInput normalizes to {} for zero-argument tools.
	pingTool, _ := registry.Get("mcp__math__ping")
	for _, emptyPayload := range []string{"", "   ", "null"} {
		pingOut, pingIsErr := pingTool.Execute(context.Background(), emptyPayload)
		if pingIsErr || pingOut != "pong" {
			t.Errorf("payload %q: expected ('pong', false), got (%q, %v)", emptyPayload, pingOut, pingIsErr)
		}
	}

	// Closing shuts down tracked sessions and calling Close repeatedly is safe.
	if closeErr := manager.Close(); closeErr != nil {
		t.Errorf("unexpected Close error: %v", closeErr)
	}
	if secondCloseErr := manager.Close(); secondCloseErr != nil {
		t.Errorf("expected idempotent Close on empty sessions, got %v", secondCloseErr)
	}

	// Connecting with an already-canceled context fails cleanly without appending a broken session.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledTransport := startInMemoryServer(t, func(_ *sdkmcp.Server) {})
	if _, canceledErr := manager.ConnectTransport(canceledCtx, "canceled", canceledTransport, registry); canceledErr == nil {
		t.Errorf("expected ConnectTransport error on canceled context")
	}
	if len(manager.sessions) != 0 {
		t.Errorf("expected no tracked sessions after failed connect, got %d", len(manager.sessions))
	}
}

// TestManager_EdgeCases verifies nil/invalid guards, non-fatal partial errors in ConnectConfig,
// and deterministic env slice generation.
func TestManager_EdgeCases(t *testing.T) {
	var nilManager *Manager
	if _, err := nilManager.ConnectTransport(context.Background(), "s", nil, tool.NewToolRegistry()); err == nil {
		t.Errorf("expected error calling ConnectTransport on nil Manager")
	}
	if errs := nilManager.ConnectConfig(context.Background(), Config{}, tool.NewToolRegistry()); len(errs) == 0 {
		t.Errorf("expected error calling ConnectConfig on nil Manager")
	}
	if err := nilManager.Close(); err != nil {
		t.Errorf("expected nil error calling Close on nil Manager, got %v", err)
	}

	manager := NewManager()
	if _, err := manager.ConnectTransport(context.Background(), "s", nil, tool.NewToolRegistry()); err == nil {
		t.Errorf("expected error for nil transport")
	}
	clientTransport := startInMemoryServer(t, func(_ *sdkmcp.Server) {})
	if _, err := manager.ConnectTransport(context.Background(), "s", clientTransport, nil); err == nil {
		t.Errorf("expected error for nil registry")
	}

	// ConnectConfig collects per-server failures without stopping subsequent entries.
	cfg := Config{
		MCPServers: map[string]ServerConfig{
			"blank_cmd":   {Command: "   "},
			"missing_bin": {Command: "non-existent-mcp-binary-xyz-999"},
		},
	}
	errs := manager.ConnectConfig(context.Background(), cfg, tool.NewToolRegistry())
	if len(errs) != 2 {
		t.Fatalf("expected 2 non-fatal server errors, got %d: %v", len(errs), errs)
	}

	// Verify buildServerEnv preserves host PATH/env while appending sorted overrides.
	envSlice := buildServerEnv(map[string]string{
		"Z_KEY": "last",
		"A_KEY": "first",
	})
	tail := envSlice[len(envSlice)-2:]
	if !slices.Equal(tail, []string{"A_KEY=first", "Z_KEY=last"}) {
		t.Errorf("expected sorted override env tail [A_KEY=first Z_KEY=last], got %v", tail)
	}
}

// TestManager_SubprocessIntegration exercises ConnectConfig over a real CommandTransport
// subprocess with custom Env variables and clean process teardown via Close().
func TestManager_SubprocessIntegration(t *testing.T) {
	testBinary, execErr := os.Executable()
	if execErr != nil {
		t.Fatalf("failed resolving current test binary: %v", execErr)
	}

	cfg := Config{
		MCPServers: map[string]ServerConfig{
			"broken": {Command: "non-existent-mcp-binary-xyz-999"},
			"helper": {
				Command: testBinary,
				Env: map[string]string{
					"GO_WANT_MCP_HELPER": "1",
					"MCP_TEST_TAG":       "step21-env",
				},
			},
		},
	}

	manager := NewManager()
	t.Cleanup(func() {
		_ = manager.Close()
	})
	registry := tool.NewToolRegistry()

	// Even if one server entry fails ("broken"), healthy entries ("helper") must still connect and register tools.
	errs := manager.ConnectConfig(context.Background(), cfg, registry)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "broken") {
		t.Fatalf("expected 1 non-fatal error for 'broken', got %v", errs)
	}

	echoTool, exists := registry.Get("mcp__helper__echo_env")
	if !exists {
		t.Fatalf("expected mcp__helper__echo_env to be registered from stdio subprocess")
	}

	output, isErr := echoTool.Execute(context.Background(), `{"message":"hello-mcp"}`)
	if isErr || output != "step21-env|hello-mcp" {
		t.Fatalf("expected ('step21-env|hello-mcp', false), got (%q, %v)", output, isErr)
	}

	if closeErr := manager.Close(); closeErr != nil {
		t.Fatalf("unexpected error closing stdio subprocess session: %v", closeErr)
	}
}
