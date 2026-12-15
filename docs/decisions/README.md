# Decision records

A decision record states one decision that is costly to reverse or not obvious from the code, and why it was taken.
The code shows what the repository does; a record keeps the reason, so a later change can tell a deliberate choice from
an accident.

| Record | Decision | Status |
| --- | --- | --- |
| [0001](0001-record-decisions.md) | Record decisions in the repository | Accepted |
| [0002](0002-sandbox-on-kind-and-tilt-with-modules.md) | Build the sandbox on kind and Tilt with pluggable modules | Accepted |
| [0003](0003-claude-code-instructions-over-enforced-checks.md) | Keep Claude Code instructions thin and let checks enforce the rules | Accepted |
| [0004](0004-the-service-decides-the-gateway-attaches.md) | The service decides every request; Envoy Gateway resources attach, strip, limit and answer | Accepted |
| [0005](0005-two-gateways-side-by-side-without-a-bridge.md) | Run the old and the new gateway side by side, with a shared ticket store and no bridge | Accepted |
| [0006](0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md) | Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately | Accepted |
| [0007](0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md) | Keep the service's own metric names; the suite reads each gateway's names from its module | Accepted |
| [0008](0008-release-every-artifact-under-one-version.md) | Release every artifact under one version, staged and tested before it is public | Accepted |
| [0009](0009-keep-the-key-set-handling-in-the-service.md) | Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation | Accepted |
| [0010](0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) | Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy | Accepted |

## Convention

- One file per decision, named `NNNN-title.md`: four digits, then the title in lower case with hyphens. Numbers start at
  0001 and have no gaps (`make policy/repo` fails on a gap or a duplicate).
- Every record has the sections Status, Context, Decision and Consequences, in this order (`make policy/repo` checks
  that they are present). Keep it to one page.
- Status is `Proposed`, `Accepted`, `Rejected` or `Superseded by NNNN`.
- Never rewrite an accepted record to reverse it. Write a new record, and change the old status to
  `Superseded by NNNN`. Fixing a typo or a broken link is fine.
- Add the record to the table above and link to it from the page it explains.
- A record states facts and reasons, not names of people, tickets or internal systems: the repository is public.

## Template

```markdown
# NNNN Title

## Status

Proposed

## Context

What forces the decision: the problem, the constraints and the options that were considered.

## Decision

What was decided, in one or two sentences.

## Consequences

What becomes easier, what becomes harder, and what has to stay true for the decision to hold.
```
