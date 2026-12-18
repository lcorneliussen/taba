## Review

- **A review continues when an agent gives no usable result.** If an agent
  fails, times out or leaves no valid result, for example because one of its
  actions was denied, the next agent of the chain takes over, for concerns and
  for the lead; before, only a recognised usage limit did this. `--strong`,
  `--standard` and `--fast` now win over a concern's `prefer:`. `run.log` names
  the agent that finished and why others were left. When a whole chain fails,
  it gives a command that reruns the failed concerns and the lead. If only the
  lead failed, the command also reruns one concern, because it has to name at
  least one. A valid report that declares incomplete coverage still blocks the
  ready gate
  ([#787](https://github.com/lcorneliussen/taba/issues/787)).
