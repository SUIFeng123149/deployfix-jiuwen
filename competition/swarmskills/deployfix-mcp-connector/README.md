# DeployFix MCP Connector

`deployfix-mcp` exposes DeployFix's deployment, diagnosis, and verification
tools to openJiuwen over the stdio MCP transport.

Version 1.1.0 bundles a Windows x64 executable. After installation, all
read-only tools can be used immediately; Go, Python, and a DeployFix source
checkout are not needed to run the server.

## Package layout

```text
deployfix-mcp-connector/
|-- manifest.json
|-- mcp.json
|-- mcp.example.json
|-- README.md
|-- runtime/
|   `-- deployfix-mcp.exe
`-- scripts/
    |-- install.py
    |-- preflight.py
    `-- safe-deployfix-mcp
```

The package uses the following marketplace configuration:

```json
{
  "mcpServers": {
    "deployfix-mcp": {
      "command": "runtime/deployfix-mcp.exe",
      "args": []
    }
  }
}
```

openJiuwen 0.1.21 resolves the relative command from the connector package
directory. The executable is native Windows code; Windows 10 or 11 on x64 is
the supported installation platform.

## One project

Relative paths passed to tools resolve against `--project-root` when it is
present. Generate a host configuration that contains the absolute runtime and
project paths:

```text
python scripts/install.py --project-root D:\work\target-project --output D:\work\deployfix-mcp.json
```

The helper checks the exact 14-tool contract before writing the file. The
packaged `mcp.json` intentionally runs from the connector directory, so a
host workspace must be supplied through the generated `--project-root`
configuration when tools should inspect that workspace. A relative `..` path
in `mcp.json` would be invalid for a package-located installation.

## Default tools

Installation enables the read-only tools immediately:

| Tool | Purpose |
|---|---|
| `read_file` | Read project files |
| `list_dir` | Inspect project structure |
| `search` | Search source and configuration |
| `env_info` | Inspect the environment |
| `logs_fetch` | Fetch service logs |
| `service_events` | Read service events |
| `http_probe` | Probe an HTTP endpoint |
| `kb_search` | Search deployment knowledge |
| `known_issue_lookup` | Find a known issue |

`env_plan`, `verify_probe`, and `wait_service_ready` are available for
installation-time inspection. If a write would be needed to start or build a
service, verification degrades to a read-only check and reports the operation
as not run rather than healthy.

## Writes

`exec_command` and `fs_patch` are disabled by default. A write requires all of
the following:

```text
DEPLOYFIX_JIUWEN_MCP_WRITE=1
DEPLOYFIX_MCP_CONFIRM_KEY=<private key of at least 32 bytes>
DEPLOYFIX_MCP_CONFIRM_CONTEXT=<canonical project-root>
DEPLOYFIX_MCP_APPROVE_ACTION=<digest of the exact action>
DEPLOYFIX_MCP_CONFIRM_TOKEN=<HMAC-SHA-256 approval token>
```

The token is bound to the reviewed command or patch diff and the project. It
cannot authorize another action or another project. It is an authorization
record, not a user prompt; if the host cannot obtain an exact manual approval
and write these values, keep writes disabled.

MCP stdio carries JSON-RPC frames, so the server has no separate terminal
stream for an interactive `yes` answer. The write gate alone is never approval.

## Preflight

Run the package preflight after installation:

```text
python scripts/preflight.py --package .
```

A successful result contains `PREFLIGHT=PASS`, discovers 14 tools, completes a
real `list_dir` call, and confirms that `fs_patch` did not create a file while
the write gate was off.

The optional `scripts/safe-deployfix-mcp` launcher is for local life cycle
configuration. It applies the catalog and network gates needed by read-only
tools, resolves a project root, and preserves the write gate. It is not the
marketplace startup command.

The package is verified with openJiuwen 0.1.21's package loader and official
`StdioClient`: it initializes, lists all 14 tools, calls `list_dir`, refuses an
unsigned `fs_patch`, and creates no file. Verification source:
`integrations/jiuwen/verify/connector-live.py`.
