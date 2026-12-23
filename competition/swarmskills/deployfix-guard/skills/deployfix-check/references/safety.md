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

The MCP write switch permits an attempt but is not operator approval. The
server must receive the literal response `yes` on its interactive stdin channel
before a mutation. One approval covers only the exact reviewed action.

When the host cannot provide an interactive approval channel, keep the session
read-only and report `project_verdict=not_run(approval_unavailable)`.
