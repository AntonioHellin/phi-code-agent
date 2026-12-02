package mcp

import (
	"context"
	"slices"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestRemoteTool_SchemaAndSafety verifies namespacing, schema property/required unwrapping,
// description fallbacks, and nil-safe guards on RemoteTool.
func TestRemoteTool_SchemaAndSafety(t *testing.T) {
	t.Run("nil receiver and nil sdkmcp.Tool never panic", func(t *testing.T) {
		var nilTool *RemoteTool
		if def := nilTool.Definition(); def.Name != "" || def.Description != "" {
			t.Errorf("expected empty ToolDef on nil RemoteTool, got %+v", def)
		}
		output, isErr := nilTool.Execute(context.Background(), `{}`)
		if !isErr || output == "" {
			t.Errorf("expected error result on nil RemoteTool.Execute, got output=%q isErr=%v", output, isErr)
		}

		fromNilSDK := NewRemoteTool("srv", nil, nil)
		if def := fromNilSDK.Definition(); def.Name != "" {
			t.Errorf("expected empty definition from nil sdkmcp.Tool, got %+v", def)
		}
		uninitOut, uninitErr := fromNilSDK.Execute(context.Background(), `{}`)
		if !uninitErr || !strings.Contains(uninitOut, "not initialized") {
			t.Errorf("expected not-initialized error, got output=%q isErr=%v", uninitOut, uninitErr)
		}
	})

	t.Run("extracts properties, required fields, title fallback, and server namespace", func(t *testing.T) {
		remoteDef := &sdkmcp.Tool{
			Name:  "run_query",
			Title: "Run Read-Only SQL",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"sql": map[string]any{"type": "string", "description": "SELECT statement"},
				},
				"required": []any{"sql", 123, ""},
			},
		}

		adaptedTool := NewRemoteTool("postgres", remoteDef, nil)
		domainDef := adaptedTool.Definition()

		if domainDef.Name != "mcp__postgres__run_query" {
			t.Errorf("expected namespaced tool name 'mcp__postgres__run_query', got %q", domainDef.Name)
		}
		if domainDef.Description != "Run Read-Only SQL" {
			t.Errorf("expected Title fallback description, got %q", domainDef.Description)
		}
		if _, hasSQL := domainDef.InputSchema["sql"]; !hasSQL {
			t.Errorf("expected unwrapped properties map with 'sql', got %+v", domainDef.InputSchema)
		}
		if _, hasTypeRoot := domainDef.InputSchema["type"]; hasTypeRoot {
			t.Errorf("expected root JSON Schema keys stripped from InputSchema properties, got %+v", domainDef.InputSchema)
		}
		if !slices.Equal(domainDef.Required, []string{"sql"}) {
			t.Errorf("expected filtered Required=['sql'], got %#v", domainDef.Required)
		}
	})

	t.Run("handles blank server name, typed []string required, and non-map schemas", func(t *testing.T) {
		remoteWithTypedRequired := &sdkmcp.Tool{
			Name:        "ping",
			Description: "Check health",
			InputSchema: map[string]any{
				"required": []string{"host"},
			},
		}
		adapted := NewRemoteTool("   ", remoteWithTypedRequired, nil)
		def := adapted.Definition()
		if def.Name != "ping" {
			t.Errorf("expected unprefixed name 'ping' when serverName blank, got %q", def.Name)
		}
		if def.InputSchema == nil {
			t.Errorf("expected non-nil empty InputSchema map for providers")
		}
		if !slices.Equal(def.Required, []string{"host"}) {
			t.Errorf("expected Required=['host'], got %#v", def.Required)
		}

		if gotNil := extractRequiredFields([]string{}); gotNil != nil {
			t.Errorf("expected nil for empty required slice, got %#v", gotNil)
		}
		if gotUnsupported := extractRequiredFields("not-a-slice"); gotUnsupported != nil {
			t.Errorf("expected nil for unexpected required type, got %#v", gotUnsupported)
		}
	})

	t.Run("rejects malformed JSON input before invoking session", func(t *testing.T) {
		adapted := NewRemoteTool("calc", &sdkmcp.Tool{Name: "add"}, &sdkmcp.ClientSession{})
		output, isErr := adapted.Execute(context.Background(), `{"a":`)
		if !isErr || output == "" {
			t.Errorf("expected JSON syntax error with isErr=true, got output=%q isErr=%v", output, isErr)
		}
	})

	t.Run("prefers Description over Title and survives non-map properties or empty error result", func(t *testing.T) {
		remoteDef := &sdkmcp.Tool{
			Name:        "status",
			Title:       "Ignored Fallback Title",
			Description: "Primary tool description",
			InputSchema: map[string]any{
				"properties": "not-a-map",
			},
		}
		domainDef := NewRemoteTool("ops", remoteDef, nil).Definition()
		if domainDef.Description != "Primary tool description" {
			t.Errorf("expected explicit Description over Title, got %q", domainDef.Description)
		}
		if domainDef.InputSchema == nil || len(domainDef.InputSchema) != 0 {
			t.Errorf("expected empty initialized InputSchema map on non-map properties, got %+v", domainDef.InputSchema)
		}

		// When an MCP server flags IsError=true with empty Content, format fallback text safely.
		errorClientTransport := startInMemoryServer(t, func(server *sdkmcp.Server) {
			server.AddTool(&sdkmcp.Tool{
				Name:        "empty_err",
				Description: "Returns an error result with no content",
				InputSchema: map[string]any{"type": "object"},
			}, func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
				return &sdkmcp.CallToolResult{IsError: true}, nil
			})
		})

		sdkClient := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
		session, connectErr := sdkClient.Connect(context.Background(), errorClientTransport, nil)
		if connectErr != nil {
			t.Fatalf("failed connecting test session: %v", connectErr)
		}

		remoteEmptyErr := NewRemoteTool("ops", &sdkmcp.Tool{Name: "empty_err"}, session)
		errOutput, isErr := remoteEmptyErr.Execute(context.Background(), `{}`)
		if !isErr || errOutput != "mcp tool returned an error" {
			t.Errorf("expected fallback error text, got (%q, %v)", errOutput, isErr)
		}

		// Calling a tool after closing the session must surface an error result cleanly instead of panicking.
		_ = session.Close()
		closedOutput, closedIsErr := remoteEmptyErr.Execute(context.Background(), `{}`)
		if !closedIsErr || closedOutput == "" {
			t.Errorf("expected transport error after session close, got (%q, %v)", closedOutput, closedIsErr)
		}
	})
}

// TestFormatCallToolResult verifies text extraction, non-text content fallback,
// and StructuredContent serialization.
func TestFormatCallToolResult(t *testing.T) {
	t.Run("joins text blocks and skips nil or empty text entries", func(t *testing.T) {
		callResult := &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{
				nil,
				&sdkmcp.TextContent{Text: "first line"},
				&sdkmcp.TextContent{Text: ""},
				&sdkmcp.TextContent{Text: "second line"},
			},
		}
		actualText := formatCallToolResult(callResult)
		if actualText != "first line\nsecond line" {
			t.Errorf("expected joined lines, got %q", actualText)
		}
	})

	t.Run("serializes non-text content and falls back to StructuredContent", func(t *testing.T) {
		imageResult := &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{
				&sdkmcp.ImageContent{MIMEType: "image/png", Data: []byte("abc")},
			},
		}
		imageOut := formatCallToolResult(imageResult)
		if !strings.Contains(imageOut, "image/png") {
			t.Errorf("expected JSON serialization of non-text content, got %q", imageOut)
		}

		structuredOnly := &sdkmcp.CallToolResult{
			StructuredContent: map[string]any{"status": "ok", "count": 3},
		}
		structuredOut := formatCallToolResult(structuredOnly)
		if !strings.Contains(structuredOut, `"status":"ok"`) || !strings.Contains(structuredOut, `"count":3`) {
			t.Errorf("expected JSON serialization of StructuredContent, got %q", structuredOut)
		}
	})
}
