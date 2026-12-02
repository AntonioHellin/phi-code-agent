# Step 21: Model Context Protocol (MCP)

## 1. Architectural Overview

Instead of writing every tool locally in Go, Anthropic's **Model Context Protocol (MCP)** provides an open standard for connecting AI agents to external tool servers (databases, GitHub, Slack, local file servers, browser automation) over stdio or SSE.

In this step, we add an **MCP Client Manager** that connects to external MCP servers defined in an `mcp.json` configuration file, dynamically loading their tools into our harness registry:

```mermaid
flowchart LR
    Config["mcp.json"] --> Loader["MCP Client Manager"]
    Loader -->|Spawn Subprocess stdio| Server1["PostgreSQL MCP Server"]
    Loader -->|Spawn Subprocess stdio| Server2["GitHub MCP Server"]
    Server1 --> Tools1["tools/list -> sql_query"]
    Server2 --> Tools2["tools/list -> create_issue"]
    Tools1 --> Registry["Tool Registry"]
    Tools2 --> Registry
    Registry --> Agent["Agent Loop"]
```

## 2. Key Design Principles

- **Dynamic Adapter (`tool.Tool`)**: Each remote MCP tool is wrapped inside our local `tool.Tool` interface (`RemoteTool` in `internal/mcp/adapter.go`). Because every LLM backend (`AnthropicProvider`, `GeminiProvider`, `OllamaProvider`, `MockProvider`) consumes `[]api.ToolDef` uniformly, MCP integration is **100% provider-independent**—any tool-capable model works identically with remote MCP tools.
- **Schema Normalization & Namespacing**: MCP returns `InputSchema` as a root JSON Schema object (`{"type":"object","properties":...,"required":...}`), whereas `api.ToolDef` expects `InputSchema` to store only `properties` alongside `Required`. `toDomainToolDef` unwraps both fields cleanly and namespaces tools as `mcp__<server>__<tool>` (preserving `remoteName` for `CallTool`) to avoid collisions across servers.
- **Process Management**: The harness manages the lifecycle (spawning, transport initialization, `tools/list`, `tools/call`, and graceful shutdown via `Close()`) of external server processes.
- **Prompt Caching Synergy (Step 19)**: Each discovered tool definition adds input tokens to LLM requests; because `Registry.Definitions()` sorts tools deterministically, stable MCP tool catalogs remain cacheable alongside native tools.

---

## 3. Architectural Decision: Custom Stdlib JSON-RPC vs. Official MCP Go SDK

Both implementation strategies produce the exact same external behavior behind `internal/mcp` and `tool.Tool`, and **both are equally valid** depending on your goals:

| Strategy | When to Use It | Tradeoffs |
|---|---|---|
| **Approach A: Pure Stdlib JSON-RPC 2.0** (`os/exec`, `bufio`, `encoding/json`) | Learning/teaching workshops wanting full wire visibility (`initialize`, `notifications/initialized`, NDJSON framing), strict zero-dependency binaries, or local-only `stdio` tools. | Zero external packages and trivial `io.Pipe()` testing, at the cost of manually maintaining protocol versions, pagination, concurrency correlation, and any future HTTP/SSE + OAuth transport. |
| **Approach B: Official MCP Go SDK** (`github.com/modelcontextprotocol/go-sdk/mcp`) *(Selected)* | Production harnesses prioritizing maintainability, industry-standard APIs, pagination/cancellation handling, and future readiness for remote Streamable HTTP/SSE servers and extra MCP primitives (`Resources`, `Prompts`, `Sampling`). | Adds an external Go module dependency and abstracts away the low-level JSON-RPC framing behind `mcp.NewClient`, `CommandTransport`, and `ClientSession`. |

**Choice for this repository:** For **simplicity, industry alignment, and long-term scalability**, this implementation adopts **Approach B (`github.com/modelcontextprotocol/go-sdk/mcp`)** encapsulated inside `internal/mcp/`. If desired later or in another context, swapping only the internal session client to Approach A requires zero changes to `internal/agent`, `internal/provider`, or `internal/tool`.

---

## 4. Implementation Requirements

1. Add `github.com/modelcontextprotocol/go-sdk/mcp` and parse `mcp.json` (`internal/mcp/config.go`: `LoadConfig`, `SortedServerNames`). Provide `mcp.example.json` at the repo root and ignore local `mcp.json` in `.gitignore` so personal tokens/paths stay uncommitted.
2. Implement the `RemoteTool` adapter (`internal/mcp/adapter.go`) translating `api.ToolDef` (`mcp__<server>__<tool>`, unwrapped `properties` + `required`) and routing `Execute` calls to `session.CallTool` (`(errorMessage, true)` on errors).
3. Manage MCP client sessions (`internal/mcp/manager.go`: `NewManager`, `ConnectTransport`, `ConnectConfig`, `Close`) using `exec.Command` (never `exec.CommandContext` tied to startup timeout) with `os.Environ()` inheritance, and wire `initMCPServers("mcp.json", tool.DefaultRegistry)` + `defer mcpManager.Close()` in `main.go`.
4. Add unit and integration tests (`config_test.go`, `adapter_test.go`, `manager_test.go`, `commands_test.go`) covering missing/malformed configs, `mcp.example.json` validation, schema/error edge cases, nil/closed-session safety, canceled context handling, partial server failures, in-memory `NewInMemoryTransports()`, real `CommandTransport` subprocess execution, and `initMCPServers`.

## 5. Verification & Exercises

### Automated Unit & Subprocess Tests
Run `go test -v ./internal/mcp` and `go test -v -run TestInitMCPServers .` to verify:
- `config_test.go`: `TestLoadConfig_EdgeCases` validates missing/blank `mcp.json` no-ops, sorted server names, malformed JSON errors, directory read errors, zero-value safety, and `mcp.example.json` parsing.
- `adapter_test.go`: `TestRemoteTool_SchemaAndSafety` and `TestFormatCallToolResult` validate `mcp__<server>__<tool>` namespacing, `properties`/`required` extraction, `Title` vs `Description` priority, empty `IsError` fallback, closed-session error handling, malformed JSON `rawInput`, non-text/structured content, and nil safety.
- `manager_test.go`: `TestManager_InMemoryEndToEnd`, `TestManager_EdgeCases`, and `TestManager_SubprocessIntegration` validate live MCP handshakes, tool calls, schema-error propagation, canceled-context safety, partial `ConnectConfig` resilience (broken + healthy servers), and real `stdio` `CommandTransport` subprocess execution + teardown.
- `commands_test.go`: `TestInitMCPServers` validates optional `mcp.json` boot behavior cleanly without aborting startup.

### Practical Setup: Testing Against a Real MCP Server

`mcp.json` is intentionally optional and gitignored. Copy [mcp.example.json](../../mcp.example.json) to `mcp.json` and choose either:

1. **Ecosystem MCP Server (Node/Python, no manual install needed):**
   Keep only the `"filesystem"` entry using `npx -y @modelcontextprotocol/server-filesystem .` (requires Node.js).
2. **Custom Minimal Go MCP Server (Zero Third-Party Runtimes):**
   Create a tiny Go program anywhere outside the repo using `github.com/modelcontextprotocol/go-sdk/mcp` (`mcp.NewServer` + `mcp.AddTool` + `&mcp.StdioTransport{}`), build it (`go build -o my-mcp-server.exe`), and point `mcp.json` at `"./my-mcp-server.exe"`.

Then run:
```bash
go run .
```
1. Execute `/tools` to verify registered `mcp__<server>__<tool>` entries alongside native tools (`bash`, `read_file`, `write_file`, `delegate`).
2. Ask the model to invoke one of your MCP tools. Because `ReadOnlyPolicy` only auto-allows `read_file`, the harness safely prompts `[y/N]` in the TUI approval box before executing remote MCP tools!

