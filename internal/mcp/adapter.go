package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"phi-agent-code/internal/api"
	"phi-agent-code/internal/tool"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// RemoteTool adapts a remote MCP server tool into the harness's local tool.Tool contract.
// It bridges our vendor-agnostic api.ToolDef metadata with a live *sdkmcp.ClientSession.
type RemoteTool struct {
	remoteName string                // Original unprefixed tool name expected by the MCP server in tools/call
	definition api.ToolDef           // Precomputed domain schema with namespaced name for stable LLM prompts
	session    *sdkmcp.ClientSession // Active MCP client session owning the server subprocess transport
}

// NewRemoteTool wraps an MCP server tool definition and its active session inside a RemoteTool adapter.
func NewRemoteTool(serverName string, remoteTool *sdkmcp.Tool, session *sdkmcp.ClientSession) *RemoteTool {
	if remoteTool == nil {
		return &RemoteTool{session: session}
	}
	return &RemoteTool{
		remoteName: remoteTool.Name,
		definition: toDomainToolDef(serverName, remoteTool),
		session:    session,
	}
}

// Definition returns the precomputed domain ToolDef schema exposed to LLM providers.
func (t *RemoteTool) Definition() api.ToolDef {
	if t == nil {
		return api.ToolDef{}
	}
	return t.definition
}

// Execute satisfies tool.Tool by forwarding JSON arguments to the remote MCP server via tools/call.
// Protocol, JSON, and remote tool errors travel back as (errorMessage, true) so the LLM can self-correct.
func (t *RemoteTool) Execute(ctx context.Context, rawInput string) (string, bool) {
	if t == nil || t.session == nil || strings.TrimSpace(t.remoteName) == "" {
		return "mcp tool is not initialized", true
	}

	// Normalize empty or null tool inputs to an empty JSON object ({}) for strict MCP schema validators.
	arguments := map[string]any{}
	trimmedInput := strings.TrimSpace(rawInput)
	if trimmedInput != "" && trimmedInput != "null" {
		if unmarshalErr := json.Unmarshal([]byte(trimmedInput), &arguments); unmarshalErr != nil {
			return unmarshalErr.Error(), true
		}
		if arguments == nil {
			arguments = map[string]any{}
		}
	}

	callResult, callErr := t.session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      t.remoteName,
		Arguments: arguments,
	})
	if callErr != nil {
		return callErr.Error(), true
	}
	if callResult == nil {
		return "mcp server returned nil tool result", true
	}

	outputText := formatCallToolResult(callResult)
	if callResult.IsError && outputText == "" {
		outputText = "mcp tool returned an error"
	}
	return outputText, callResult.IsError
}

// formatCallToolResult extracts readable text from MCP content blocks, falling back to JSON
// for non-text blocks or StructuredContent when unstructured text is absent.
func formatCallToolResult(callResult *sdkmcp.CallToolResult) string {
	var textParts []string
	for _, contentBlock := range callResult.Content {
		switch typedBlock := contentBlock.(type) {
		case *sdkmcp.TextContent:
			if typedBlock != nil && typedBlock.Text != "" {
				textParts = append(textParts, typedBlock.Text)
			}
		default:
			if contentBlock == nil {
				continue
			}
			encodedBlock, marshalErr := json.Marshal(contentBlock)
			if marshalErr == nil && string(encodedBlock) != "null" {
				textParts = append(textParts, string(encodedBlock))
			}
		}
	}

	if len(textParts) == 0 && callResult.StructuredContent != nil {
		encodedStructured, marshalErr := json.Marshal(callResult.StructuredContent)
		if marshalErr == nil {
			textParts = append(textParts, string(encodedStructured))
		}
	}

	return strings.Join(textParts, "\n")
}

// toDomainToolDef translates an MCP tool declaration into our internal api.ToolDef format.
func toDomainToolDef(serverName string, remoteTool *sdkmcp.Tool) api.ToolDef {
	// Namespace tools as mcp__<server>__<tool> so identically named tools across servers never collide.
	namespacedName := remoteTool.Name
	trimmedServer := strings.TrimSpace(serverName)
	if trimmedServer != "" {
		namespacedName = fmt.Sprintf("mcp__%s__%s", trimmedServer, remoteTool.Name)
	}

	description := strings.TrimSpace(remoteTool.Description)
	if description == "" {
		description = strings.TrimSpace(remoteTool.Title)
	}

	// MCP exposes InputSchema as a full JSON Schema root object ({"type":"object","properties":...,"required":...}),
	// whereas our domain ToolDef expects InputSchema to hold ONLY the "properties" map and Required separately.
	properties := map[string]any{}
	var required []string

	if schemaMap, isMap := remoteTool.InputSchema.(map[string]any); isMap {
		if rawProperties, hasProperties := schemaMap["properties"]; hasProperties {
			if typedProperties, ok := rawProperties.(map[string]any); ok {
				properties = typedProperties
			}
		}
		required = extractRequiredFields(schemaMap["required"])
	}

	return api.ToolDef{
		Name:        namespacedName,
		Description: description,
		InputSchema: properties,
		Required:    required,
	}
}

// extractRequiredFields normalizes JSON-decoded []any or in-memory []string required lists.
func extractRequiredFields(rawRequired any) []string {
	switch values := rawRequired.(type) {
	case []string:
		if len(values) == 0 {
			return nil
		}
		return append([]string(nil), values...)
	case []any:
		required := make([]string, 0, len(values))
		for _, entry := range values {
			if fieldName, isString := entry.(string); isString && fieldName != "" {
				required = append(required, fieldName)
			}
		}
		if len(required) == 0 {
			return nil
		}
		return required
	default:
		return nil
	}
}

// Compile-time assertion ensuring RemoteTool satisfies the local tool.Tool contract.
var _ tool.Tool = (*RemoteTool)(nil)
