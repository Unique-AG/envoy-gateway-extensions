# 0003 Keep Claude Code instructions thin and let checks enforce the rules

## Status

Accepted

## Context

Contributors use Claude Code in this repository. Its instruction files are context, not enforced configuration: every
line of `CLAUDE.md` is loaded into each session and costs attention, and an agent may ignore a rule it has been given.
A long file of rules that a tool could decide is both expensive and unreliable. Repository overviews in such files help
little, because an agent can read the tree itself.

## Decision

`CLAUDE.md` holds only what an agent cannot infer from the code and is kept short, within the budget that
`make policy/repo` enforces. Detail for an area lives in path-scoped rules under `.claude/rules/`, which load only when
a matching file is read or edited. Everything a tool can decide is a make target and a CI check, and `make check` runs
them all, so what reaches `main` does not depend on how an agent behaved. The only shared setting is a deny list for
destructive commands. There are no hooks, shared allow lists, skills or subagents, and `make policy/repo` keeps the
Claude Code files to this shape.

## Consequences

- An agent and a human follow the same rule: `make check` passes.
- A new rule that a tool can check becomes a check, not a paragraph of prose.
- Rules that no tool can decide, such as the quality of a comment, stay prose in `CLAUDE.md` or a rule file and rely on
  review.
- The deny list is a seat belt and not a security boundary: a differently spelled command may slip past it.
- Instructions for another coding agent are out of scope until one is used here.
