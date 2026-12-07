## Status

- **A slow Git no longer delays the first frame in a standalone checkout.**
  Outside every collection, `taba status` used to run Git to open the checkout
  before it painted anything, so a slow or held Git left the terminal blank.
  The live view now paints its loading frame first and opens the checkout
  behind it; help and quit work while Git runs. A folder with no Git marker
  still reports its error without starting the live view; one whose `.git`
  turns out not to be a work tree reports the same error after the loading
  frame. Inside a collection, startup already painted before discovery, and
  the saved view of the same credential context before the first refresh;
  both are now covered by terminal regressions that hold discovery and the
  forge provider open
  ([#455](https://github.com/lcorneliussen/taba/issues/455)).
