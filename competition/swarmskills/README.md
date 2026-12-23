# SwarmSkills release assets

This directory contains three independently publishable assets:

- `deployfix-check`: the standalone deployment-health Skill.
- `deployfix-guard`: the Agent Plugin that embeds the same Skill.
- `deployfix-mcp-connector`: the stdio MCP connector metadata, launcher, and
  runtime preflight.

The connector is a separate marketplace package and does not embed the
operating-system-specific DeployFix MCP executable.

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
deployfix-guard-1.0.0.zip
deployfix-mcp-1.0.0.zip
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

The test covers the packaged launcher, `tools/list`, a read-only call, default
write refusal, and interactive operator approval.
