# DeployFix MCP Connector

`deployfix-mcp` exposes DeployFix's deployment, diagnostics, and verification
tools to an openJiuwen Agent over stdio MCP. The connector metadata in this
directory is published as an `mcp` package.

## Package layout

```text
deployfix-mcp-connector/
├── manifest.json
├── mcp.json
├── README.md
└── scripts/
    ├── safe-deployfix-mcp
    └── preflight.py
```

The package does not embed the operating-system-specific `deployfix-mcp`
executable. The launcher resolves a current DeployFix binary and defaults MCP
tools to a read-only surface.

## Runtime

Use one of these runtime sources:

1. Set `DEPLOYFIX_MCP_BINARY` to a built `deployfix-mcp.exe` on Windows or
   `deployfix-mcp` on Linux and macOS.
2. Put the executable in an adjacent `deployfix-mcp/` directory.
3. On a developer checkout, place `integrations/jiuwen/` next to the unpacked
   connector and keep Go 1.22 or later available for explicit bootstrapping.

After unpacking, install the bundled launcher on `PATH`:

```text
python scripts/install.py --scope path
```

On Windows, this writes `safe-deployfix-mcp.cmd` beside the reviewed Python
launcher, so the Agent host must have Python 3.11 or later available. The
installer prints `LAUNCHER_DIR`; add that directory to the MCP host's `PATH`.
`--scope user` is available for an isolated `~/.deployfix/bin` installation.
MCP writes and command execution remain disabled unless the host explicitly
sets `DEPLOYFIX_JIUWEN_MCP_WRITE=1`; enabling that switch still requires
operator approval for each action.

## Connection

`mcp.json` defines the stdio server used by the connector:

```json
{
  "mcpServers": {
    "deployfix-mcp": {
      "command": "safe-deployfix-mcp",
      "args": []
    }
  }
}
```

An installation that also needs to find a DeployFix project source checkout
can use the `--bootstrap` option defined in `mcp.example.json`. The command
itself is not modified by the installer.

## Preflight

Validate the unpacked package and exercise the launcher against the installed
runtime:

```text
python scripts/preflight.py --package . --binary <path-to-deployfix-mcp>
```

A passing result discovers the complete 14-tool surface. The default launcher
mode is read-only; write and execute calls require explicit host enablement and
interactive approval.
