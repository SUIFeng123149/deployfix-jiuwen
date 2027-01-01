---
name: deployfix-check
description: >
  Use for first deployment, stalled deployment, service verification, or
  regression checks. Inspect the environment, deploy through the approved
  DeployFix MCP tools, verify with real observations, diagnose failures from
  evidence, and report workflow completion separately from project health.
---

# DeployFix deployment health loop

## When to use

- A project needs a first deployment or a deployment retry.
- A build or container command exited successfully, but health is unknown.
- A service is unavailable and the cause needs evidence-driven diagnosis.
- A previous fix needs a regression check.

## Required flow

1. Run the package preflight. Stop if the MCP connection or 14-tool contract is
   unavailable.
2. Inspect the project shape, entry point, dependencies, and runtime
   prerequisites. Do not treat an unknown shape as healthy.
3. Before running a write or execution tool, show the exact action and obtain
   approval through the engine. Do not synthesize approval from a write gate.
4. Invoke DeployFix through MCP. Do not duplicate deployment, diagnosis, or
   verification logic inside this Skill.
5. Verify with an actual port, URL, container, process, or log observation.
   Separate `SKILL_RESULT` from `project_verdict`.
6. On failure, collect logs, service events, ports, and relevant known issues
   before proposing a reversible repair.
7. Write the regression checklist to `.deployfix/check-regression.json`.

## Verdict rules

| Result | Meaning |
|---|---|
| `SKILL_RESULT=PASS` | The workflow completed and produced evidence |
| `SKILL_RESULT=FAIL(<stage>)` | The named stage could not complete |
| `project_verdict=healthy` | A real verification observation passed |
| `project_verdict=unhealthy` | A real observation failed |
| `project_verdict=not_run(<reason>)` | Verification did not execute |

`project_verdict=healthy` must never be inferred from a build exit code, a
running command, or the absence of an error. If approval is unavailable in a
non-interactive host, remain read-only and report `not_run(approval_unavailable)`.

## Evidence rules

- Name the file, command, port, HTTP response, container state, or log line
  that supports a conclusion.
- Preserve raw failure text when truncating logs, and state what was omitted.
- Distinguish a failed check from a check that could not run.
- Do not claim HTTP health when only container state was observed.
- For non-HTTP services, require a real protocol response (for example a
  Redis RESP banner); an HTTP status alone is not valid health evidence.
- Do not expose credentials, tokens, private keys, or secret-bearing logs.

## Safety boundaries

- Default to read-only tools.
- Writing files and executing commands require explicit enablement and a
  separate operator confirmation.
- Tier 3 commands are always refused.
- A configured but unavailable sandbox must refuse execution and must not fall
  back to the host.
- One approval applies only to the reviewed action. It does not authorize a
  different command, project, or user.
- Never publish, push, or deploy credentials as part of this workflow.

## Package commands

```text
python scripts/preflight.py --package .
```

Connect this Skill to the separately installed `deployfix-mcp-connector`,
version 1.1.1 or later, for the 14 live MCP tools. The package root also
contains `icon.png`, the marketplace Skill icon.

Installation, environment variables, and MCP connection details are in
`references/install.md`. Diagnostic paths are in
`references/troubleshooting.md`.
