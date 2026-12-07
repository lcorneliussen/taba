## Status

- **One scheduled reader per forge account.** Background status reads are
  registered in a shared queue instead of racing for the request budget: the
  same read asked by many panes is one read, and whichever pane holds the
  queue's lock serves it for all of them, settling reads of merged or declined
  PRs first, then open lists, then unsettled checks and builds, and idle
  repositories last. On Bitbucket, the settling reads of several PRs of one
  repository are one query. `r` keeps the refill it waits for
  ([#634](https://github.com/lcorneliussen/taba/issues/634)).
