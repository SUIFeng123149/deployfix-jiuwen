# SwarmSkills release assets

This directory contains three independently publishable assets:

- `deployfix-check`: the standalone deployment-health Skill.
- `deployfix-guard`: the Agent Plugin that embeds the same Skill.
- `deployfix-mcp-connector`: the self-contained Windows x64 stdio MCP
  connector, including its runtime and setup preflight.

The connector is a separate marketplace package. Version 1.1.0 contains the
Windows DeployFix MCP executable, so read-only tools work directly after
installation; no Go build or separate binary download is needed.

## Build and validate

From the repository root:

```text
python competition/swarmskills/deployfix-guard/scripts/build.py
python competition/swarmskills/deployfix-guard/scripts/validate.py
python competition/swarmskills/deployfix-guard/scripts/validate.py --stage release
```

The generated files are in `deployfix-guard/release/`:

```text
deployfix-check-1.0.0.zip
deployfix-guard-1.1.0.zip
deployfix-mcp-1.1.0.zip
submission.json
```

`submission.json` records the source commit and SHA-256 checksums. The Skill
source is canonical and the plugin's embedded Skill is synchronized during
build.

## Live package test

After a release build, exercise both ZIPs in a temporary directory against the
current MCP binary:

```text
python integrations/jiuwen/verify/package-live.py `
  --release competition/swarmskills/deployfix-guard/release `
  --binary integrations/jiuwen/bin/deployfix-mcp.exe `
  --project examples/failing-compose `
  --json release-result-tmp/package-live.json
```

The test covers the packaged launcher, `tools/list`, a read-only call, and
default write refusal.

To verify the connector through openJiuwen 0.1.21 itself, including the
official package loader and stdio client:

```text
integrations/jiuwen/python/.venv/Scripts/python.exe `
  integrations/jiuwen/verify/connector-live.py `
  --connector competition/swarmskills/deployfix-guard/release/deployfix-mcp-1.1.0.zip `
  --plugin-source competition/swarmskills/deployfix-guard `
  --out release-result-tmp/connector-live.json
```

Exact signed-action writes remain covered by the Go interoperability tests.
