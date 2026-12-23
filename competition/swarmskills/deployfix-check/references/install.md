# Installation and MCP connection

## Prerequisites

- Windows 10/11 x64 for the bundled DeployFix MCP runtime.
- Python 3.11 through 3.13 when running the connector setup helper or the
  openJiuwen desktop client.
- Runtime tools required by the target project, such as Docker Compose, Java,
  Node, or Python.

The standalone Skill provides the workflow and safety instructions. To use the
14 live deployment tools, install the `deployfix-mcp-connector` package from
the same marketplace. The connector includes the Windows MCP executable; Go and
a source checkout are not required.

## Install the connector

Install `deployfix-mcp-connector` 1.1.0 or later. Its packaged `mcp.json`
uses:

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

openJiuwen resolves a relative stdio command from the connector package
directory. Read-only tools then work without another runtime installation.

To bind all relative file operations to one project, generate a host-specific
configuration on the installed Windows package:

```text
python scripts/install.py --project-root D:\work\target-project --output D:\work\deployfix-mcp.json
```

The helper validates the bundled 14-tool runtime and emits an MCP configuration
with absolute runtime and project paths. Use that generated configuration to
bind tools to the target workspace; the installation default runs from the
connector directory.

Run the connector package preflight after installation:

```text
python scripts/preflight.py --package .
```

It must report `PREFLIGHT=PASS`, 14 tools, a successful read-only call, and
default refusal of file mutation.

## Write mode

The installed connector is read-only by default. Enabling
`DEPLOYFIX_JIUWEN_MCP_WRITE=1` permits an attempted write, but every exact
action still needs a signed, project-scoped approval. openJiuwen stdio MCP has
no separate interactive stdin channel. If the host cannot issue that approval,
remain read-only and report `project_verdict=not_run(approval_unavailable)`.

Never place model credentials, API keys, or private keys in this package.
