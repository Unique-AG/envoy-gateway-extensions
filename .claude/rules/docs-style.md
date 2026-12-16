---
paths:
  - "docs/**/*.md"
  - "**/README.md"
  - "CONTRIBUTING.md"
---

# Documentation style

The published pages are listed in `docs/site.yaml`. They are read by application teams, operators and contributors
who want to act, not by people who read the code. Write for them.

Judgment rules:

- One idea per sentence. Aim for 20 words or fewer; no sentence is longer than 30.
- More than three items in a row become a bullet list or a table: headers, keys, statuses, paths.
- Lead with what the reader can do or what happens. Details come after.
- Name a config key, header, metric, environment variable or test ID in running text only when the reader must type
  or see it. Otherwise put it in a table, or in a collapsed `<details><summary>Details</summary>` block below.
- Explain each term once and link it to the glossary at its first use on a page.
- Say what happens, not how it is built. Link text names the topic, never an internal file name.
- A diagram is a hand-written SVG in the style of the request-flow diagrams.
- Published pages do not name the gateway this one replaces; only the home page does.
- A concept page starts with an "In short" block: two to four bullets with the main points.
- A decision record keeps its reasoning, in short sentences; it records the past and is not rewritten to match today.

Left to the tools:

- Links, anchors, make targets and paths that no longer exist: `make policy/repo`.
- Markdown style: `make policy/markdown`.
- The built site, its links and requests to other hosts: `make docs/check`.
