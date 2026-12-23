# Safety boundaries

## Approval-required actions

- Creating, modifying, or deleting project files.
- Running build, package-install, container, deployment, or service commands.
- Starting or stopping long-running processes.
- Enabling a sandbox or memory service for a deployment session.

## Always refused

- Tier 3 destructive commands.
- Operation of a sandbox that was requested but is unavailable.
- Credential printing, secret extraction, or unapproved publication.

The MCP write switch permits an attempt but is not operator approval. A host
must issue a signed approval bound to the exact reviewed action and project.
One approval covers only that action.

MCP stdio carries JSON-RPC frames; there is no separate interactive terminal
answer. When the host cannot issue an exact-action approval, keep the session
read-only and report `project_verdict=not_run(approval_unavailable)`.
