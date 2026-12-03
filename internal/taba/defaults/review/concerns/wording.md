---
id: wording
title: Plain wording for readers
tier: standard
applies: always
prefer: agy
---
Can the people who read this change's words understand them without reading
the code? Readers include reviewers skimming the PR list, users reading release
notes, and users who hit a message, error or help text.

Read:

- the PR title and description in `pr.md`
- release-note, changelog and upgrade-note text added or changed in
  `diff.patch`
- user-facing strings added or changed in `diff.patch`: command and flag help,
  error and warning messages, diagnostics, status labels, prompts, and UI copy.
  Log lines count only when users are expected to read them.

Flag:

- **Opaque titles and summaries.** The title or first sentence names an internal
  mechanism instead of what changes for the reader, for example "bound a
  starting runner's grace and report lost discovery" instead of "Stop waiting
  forever for a service that never starts, and say why it failed".
- **Internal jargon.** Function, type, field or variable names, internal code
  names, issue shorthand or invented terms used as if the reader knew them,
  with no plain-English explanation of the effect.
- **Filler and boilerplate.** Phrases that carry no information ("This PR
  introduces a comprehensive, robust solution", "seamlessly", "leverage",
  "various improvements"), restating the title, stacked hedges, or long lists
  that bury the one change the reader needs to know.
- **Messages that do not help.** An error or warning that does not say what
  went wrong in the reader's terms, what it affects, or what to do next, when
  the code knows those things.

Do not flag:

- accurate technical detail, exact names a reader must type (commands, flags,
  config keys, environment variables), or established terms the audience
  already knows
- terse wording that is clear
- whether the description matches the diff (scope-and-hygiene covers that) or
  the wording of code comments (comments covers that)
- tone or style preferences with no effect on understanding; mention them in
  `notes` if at all

Every finding quotes the text, says which reader it fails and why, and gives a
concrete plain-English rewrite in `suggestion`. Use file `pr.md` with line
`null` for the PR title and description. Report repeated wording problems with
the same cause as one finding.

Severities:

- **major** — the PR title, a release note, or a user-facing error or message
  cannot be understood without reading the source, or it misleads the reader
  about what changed or what to do
- **minor** — wording a reader can decode only with effort: unexplained jargon,
  filler that hides the main point, or a message that leaves out an available
  next step
- **nit** — awkward or wordy phrasing that is still clear
- Do not use **blocker** for this concern.
