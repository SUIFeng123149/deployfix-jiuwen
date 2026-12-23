# DeployFix MCP Connector

`deployfix-mcp` exposes DeployFix's deployment, diagnostics, and verification
tools to an openJiuwen Agent over stdio MCP. It is published as an `mcp`
connector.

> Version 1.0.0 contains connector metadata and a safe launcher. It does not
> bundle the DeployFix executable. Until a native runtime is installed, the
> connector can be listed and reviewed but tool calls cannot run.

## Package layout

```text
deployfix-mcp-connector/
├── manifest.json
├── mcp.json
├── mcp.example.json
├── README.md
└── scripts/
    ├── install.py
    ├── safe-deployfix-mcp
    └── preflight.py
```

The package does not embed the operating-system-specific `deployfix-mcp`
executable. The launcher resolves a current DeployFix binary and defaults MCP
tools to a read-only surface.

This means a clean marketplace installation is not immediately executable.
Installing the executable is a required runtime step.

## Runtime

Use one of these runtime sources:

1. Set `DEPLOYFIX_MCP_BINARY` to a built `deployfix-mcp.exe` on Windows or
   `deployfix-mcp` on Linux and macOS.
2. Put the executable in an adjacent `deployfix-mcp/` directory.
3. On a developer checkout, place `integrations/jiuwen/` next to the unpacked
   connector and keep Go 1.22 or later available for explicit bootstrapping.

The package-root `mcp.json` uses the standard `python` command. It contains no
target project root and no absolute paths. After extraction, replace its empty
`args` list with the absolute packaged launcher and runtime paths:

```json
{
  "mcpServers": {
    "deployfix-mcp": {
      "command": "python",
      "args": [
        "<connector-root>/scripts/safe-deployfix-mcp",
        "--binary",
        "<connector-root>/deployfix-mcp/deployfix-mcp.exe",
        "--project-root",
        "<target-project>"
      ]
    }
  }
}
```

Alternatively, install the launcher onto `PATH`:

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
      "command": "python",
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
