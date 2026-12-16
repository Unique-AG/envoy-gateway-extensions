# 0001 Record decisions

## Status

Accepted

## Context

The repository holds a sandbox, a black-box suite and, later, a service. Many choices in it are deliberate but not
visible in the code. Examples: why the sandbox runs on kind, why a check is a make target, why a gap is a known
finding. Pull
request discussions disappear into history, and a contributor who cannot see the reason either repeats the debate or
undoes the choice.

## Decision

Record a decision that is costly to reverse or not obvious from the code as a short Markdown file in `docs/decisions/`,
in the format described in [the convention](README.md#convention).

## Consequences

- The reason for a choice is found where the code is, and a pull request that reverses it must say so in a new record.
- Contributors write a page for such a decision; most changes need none.
- `make policy/repo` keeps the numbering and the sections in order, so the records stay uniform without a reviewer
  counting.
