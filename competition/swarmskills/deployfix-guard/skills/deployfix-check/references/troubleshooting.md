# Troubleshooting paths

## MCP unavailable

Check `DEPLOYFIX_MCP_BINARY`, the adjacent `deployfix-mcp` package, and the
source checkout. Rebuild only from a reviewed commit. Report
`SKILL_RESULT=FAIL(preflight)`.

## Tools do not match

Run the launcher with:

```text
python scripts/safe-deployfix-mcp --binary <path> --list-names
```

The expected surface has 14 tools. A missing or renamed tool is a connection
failure, not a deployment failure.

## Write blocked

An unset `DEPLOYFIX_JIUWEN_MCP_WRITE` means the write path is disabled. A set
switch still requires interactive operator approval. Keep the session read-only
if approval is unavailable.

## Compose build fails

Read the failing Dockerfile and Compose service definition, reproduce the build,
and capture the first actionable error. If a required file is absent, propose
the smallest source fix and request approval before writing it.

## Container is running but service is unknown

Inspect mapped ports, health checks, service events, and HTTP or TCP responses.
If no service target exists, report container state honestly and do not claim
HTTP health.
