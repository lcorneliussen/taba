## Review

- **Unattended reviews no longer depend on someone approving a permission
  prompt.** The built-in review instructions now tell a reviewer to use its file
  tools and to carry on if an action is denied. Evidence it could not read is
  reported as incomplete coverage, which still blocks the ready gate. In private
  reviews, a harness with its own `review/prompts/concern.md` or `lead.md` keeps
  its own instructions
  ([#787](https://github.com/lcorneliussen/taba/issues/787)).
