# DeployFix Guard

DeployFix Guard is an Agent Plugin for deployment verification and
evidence-driven troubleshooting. It packages the `deployfix-check` Skill with
clear safety, verification, and regression rules.

## Package layout

```text
deployfix-guard/
├── manifest.json
├── README.md
├── assets/
│   ├── avatar.png
│   └── preview.png
└── skills/
    └── deployfix-check/
        ├── SKILL.md
        ├── tools.yaml
        ├── references/
        └── scripts/
```

The plugin archive's package root is this directory. The standalone Skill ZIP
is built from the canonical `competition/swarmskills/deployfix-check` source.

## Prerequisites

The Plugin mounts the deployment workflow and safety policy. Install the
separate `deployfix-mcp-connector` 1.1.0 marketplace package for live tools.
On Windows x64, that package contains the MCP runtime and works for read-only
diagnostics without Go or a source checkout.

The public source repository is:

```text
https://github.com/SUIFeng123149/deployfix-jiuwen
```

See `skills/deployfix-check/references/install.md` for connection details.

## Safety defaults

- Read-only and deployment-state inspection tools are available by default.
- Write and execution tools require a project-scoped, signed approval for the
  exact command or patch. Starting a service through `verify_probe` is an
  attempted write, so it degrades to a read-only check without that approval.
- Approval is signed for one exact action and project, not synthesized from a
  write switch or terminal input.
- Tier 3 commands are always refused.
- A configured but unavailable sandbox refuses execution and never falls back
  to the host.
- The write switch permits an attempt; it is not an approval.

## Results

```text
SKILL_RESULT=PASS | FAIL(<stage>)
project_verdict=healthy | unhealthy | not_run(<reason>)
```

The first describes workflow execution. The second describes service health
from a real observation. `not_run` cannot be reported as healthy or unhealthy.

## Validation

From the repository root:

```text
python competition/swarmskills/deployfix-guard/scripts/build.py
python competition/swarmskills/deployfix-guard/scripts/validate.py
python competition/swarmskills/deployfix-guard/scripts/validate.py --stage release
```

The release stage checks the live MCP binary and release ZIP hashes against
recorded evidence. It does not submit the package or log into the marketplace.

## Known limits

- This Plugin does not embed the operating-system-specific MCP runtime.
- The separately installed connector 1.1.0 bundles a Windows x64 runtime.
- `submission.json` identifies the source snapshot used to build the candidate.
- AIO sandbox and long-term memory are optional services and are disabled by
  default.
- Deployment on hosts without the required runtime tools is reported as
  blocked or unverified rather than successful.
- Marketplace review can reject a structurally valid package.
