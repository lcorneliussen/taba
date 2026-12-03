## OpenClaw

- **The sandbox doctor no longer reads a gh token to find a gh login.** It
  still counts a gh login when `gh auth token` succeeds, offline as before, but
  sends what gh prints to the null device instead of reading it, and reports
  only how gh exited
  ([#542](https://github.com/lcorneliussen/taba/issues/542)).
