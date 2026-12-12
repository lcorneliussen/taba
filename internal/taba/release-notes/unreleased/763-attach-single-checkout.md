## Projects

- **Attaching leaves one checkout of the project repository.** A collection
  that already has it checked out under its own name keeps that checkout as
  `harness`, on its branch, so status and service discovery no longer report
  it as ambiguous. A checkout with uncommitted changes, unpublished commits or
  another owner stops the attach before anything changes, and the refusal
  names each one
  ([#763](https://github.com/lcorneliussen/taba/issues/763)).
