# Evidence rules

Every conclusion must identify the observation that supports it.

## Required distinctions

| State | Report as | Example |
|---|---|---|
| Verified pass | `healthy` | Port 8080 accepted an HTTP request |
| Verified failure | `unhealthy` | Container exited with code 1 |
| Not executed | `not_run(<reason>)` | Write approval was unavailable |

`SKILL_RESULT` describes workflow completion. `project_verdict` describes the
project's observed state. Neither replaces the other.

## Evidence quality

- Prefer the narrowest observation that directly tests the claim.
- A successful build is build evidence, not service-health evidence.
- A container in `running` state is container evidence, not HTTP evidence.
- A refused write proves the gate is active; it does not prove the target
  project is healthy.
- Preserve command, working directory, exit code, timestamp, and relevant raw
  output when reporting a failure.
- If output is truncated, retain the exception context and final lines and
  state how much was omitted.

## Regression record

Write `.deployfix/check-regression.json` with the checks performed, expected
condition, actual observation, evidence location, and remaining constraints.
Do not record unexecuted checks as passed.
