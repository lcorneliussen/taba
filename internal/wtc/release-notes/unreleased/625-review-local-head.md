## Review

- **`taba review bundle --local` reviews committed fixes before they are pushed** ([#625](https://github.com/lcorneliussen/taba/issues/625)). After that exact commit is pushed, `taba review post` publishes the result and the receipt `taba review ready` checks without another run; before that it refuses, even with `--force`.
