## OpenClaw

- **A slow collection status says it timed out, and refreshes no longer pile
  up.** When `wtc status` hits the gateway's 60 s limit, is stopped, or prints
  nothing usable, the Collection card says so (`wtc status timed out after
  60 s`) instead of `Unexpected end of JSON input`. Overlapping refreshes of
  the same collection now share one status run instead of each starting their
  own; a refresh after the card enlisted a pull request, caught up or changed a
  service still reads status afresh
  ([#602](https://github.com/lcorneliussen/taba/issues/602)).
