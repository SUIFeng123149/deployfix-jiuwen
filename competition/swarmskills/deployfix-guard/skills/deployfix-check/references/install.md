# Installation and MCP connection

## Prerequisites

- Python 3.11 through 3.13 for an openJiuwen Agent runtime.
- Go 1.22 or later when the DeployFix MCP server must be built from source.
- Runtime tools required by the target project, such as Docker Compose, Java,
  Node, or Python.

The Skill package does not install host-wide runtimes without permission. The
MCP server is a separate runtime dependency.

## Obtain the MCP source

The public repository is:

```text
https://github.com/SUIFeng123149/deployfix-jiuwen
```

Pin a reviewed commit. From the repository root:

```text
cd integrations/jiuwen
go build -o bin/deployfix-mcp ./cmd/deployfix-mcp
```

The packaged launcher accepts an existing binary through
`DEPLOYFIX_MCP_BINARY`, `--binary`, or the adjacent `deployfix-mcp` package. It
can build from a sibling source checkout only when `--bootstrap` is explicit
and Go is available. Failure is reported as `DEPLOYFIX_MCP_UNAVAILABLE` or
`DEPLOYFIX_MCP_BUILD_FAILED`; it never reports a successful tool call.

## Connect an Agent

Use the absolute path to the launcher:

```json
{
  "command": "python",
  "args": [
    "D:\\path\\to\\safe-deployfix-mcp",
    "--binary",
    "D:\\path\\to\\deployfix-mcp.exe",
    "--project-root",
    "D:\\path\\to\\target-project"
  ]
}
```

Keep `DEPLOYFIX_JIUWEN_MCP_WRITE` unset for inspection. Enabling it only permits
an attempted mutation. The server then requires the literal operator answer
`yes` on interactive stdin. A non-interactive host must remain read-only.

## Environment

| Variable | Purpose | Default |
|---|---|---|
| `DEPLOYFIX_MCP_BINARY` | Existing MCP executable | Auto-resolve |
| `DEPLOYFIX_JIUWEN_MCP_WRITE` | Permit write tools; approval still required | Off |
| `DEPLOYFIX_JIUWEN_SANDBOX` | Enable the AIO sandbox path | Off |
| `DEPLOYFIX_JIUWEN_MEMORY` | Enable optional long-term memory | Off |

Never place model credentials, API keys, or private keys in this package.
