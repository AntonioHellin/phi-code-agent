# Step 29: Dynamic MCP Server Management (`/mcp add`)

## 1. Architectural Overview

In Step 21, the harness gained the ability to read `mcp.json` at boot and register external MCP tools via `internal/mcp`. However, users still had to hand-author `mcp.json` in an editor and restart the harness whenever adding or removing an MCP server.

In this step, we introduce a **`/mcp` slash command suite** (`/mcp add`, `/mcp list`, `/mcp remove`) that automatically generates/updates `mcp.json` and hot-connects new servers into the running session:

```mermaid
flowchart TD
    Cmd["/mcp add <name> [-e K=V] <command> [args...]"] --> Parse["Parse command flags, args & env"]
    Parse --> Load["LoadConfig('mcp.json') (or empty Config)"]
    Load --> Save["SaveConfig('mcp.json') (indented JSON)"]
    Save --> Connect["mcpManager.ConnectTransport(...) -> DefaultRegistry"]
    Connect --> Ready["New mcp__<name>__* tools available immediately in /tools"]
```

## 2. Key Design Principles

- **Safe Config Generation & Upsert (`SaveConfig`)**: If `mcp.json` does not exist yet, `/mcp add` creates it cleanly with formatted `json.MarshalIndent` output; if it exists, `SaveConfig` merges the new server entry without clobbering existing servers.
- **Hot Registration Without Restart**: Rather than forcing the user to quit and relaunch `go run .`, `/mcp add` connects the newly configured `CommandTransport` through the active `mcp.Manager`, immediately exposing `mcp__<server>__<tool>` definitions to `Agent.Run()` and `/tools`.
- **Clean Server Replacement & Removal**: Re-adding an existing server name (or running `/mcp remove <name>`) closes the prior `*sdkmcp.ClientSession` cleanly, unregisters stale tools for that server prefix, and persists the updated `mcp.json`.
- **Secret Hygiene**: `mcp.json` remains gitignored (`.gitignore`); optional `-e KEY=VAL` flags support explicit overrides while omitting `-e` preserves parent process environment inheritance (such as `GITHUB_PERSONAL_ACCESS_TOKEN`).

## 3. Implementation Requirements

1. Add `SaveConfig(configPath string, cfg Config) error` in `internal/mcp/config.go` (formatting deterministic indented JSON and handling parent directories safely).
2. Support per-server session tracking + `DisconnectServer(serverName string)` cleanup inside `internal/mcp/manager.go` and tool unregistration (`RemoveByPrefix` / `Unregister`) in `internal/tool/tool.go` if hot removal/replacement is enabled.
3. Wire an active `mcpManager *mcp.Manager` global reference in `main.go` and register `/mcp` in `commands.go`:
   - `/mcp` or `/mcp list` — show configured servers from `mcp.json` and their active status.
   - `/mcp add <name> [-e KEY=VAL ...] <command> [args...]` — upsert server into `mcp.json` and connect immediately.
   - `/mcp remove <name>` — close session, unregister tools, and update `mcp.json`.
4. Add unit tests (`config_test.go`, `commands_test.go`) covering round-trip `SaveConfig`, flag/arg parsing, invalid syntax errors, and nil-manager safety.

## 4. Verification & Exercises

### Test 1: Automated Config Serialization & Command Tests
Run `go test -v ./internal/mcp` and `go test -v -run TestCmdMCP .` to verify:
- Creating a brand-new `mcp.json` when none existed on disk.
- Preserving existing servers when adding a second server entry.
- Parsing `-e KEY=VAL` overrides, arguments, and rejecting malformed `/mcp add` usage cleanly.

### Test 2: Generating `mcp.json` Live Inside the TUI
Launch `go run .` in a directory without `mcp.json` and execute:
```text
> /mcp add github github-mcp-server stdio
```
**Expected Output:**
- `mcp.json` is automatically created/updated with the `"github"` entry.
- Running `/tools` immediately lists `mcp__github__*` tools without restarting the harness.
