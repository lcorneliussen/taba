## Services

- **A tunnel you turned on that is waiting on a failed dependency shows as
  `blocked`, not `tunnel missing`.** The services table, its tunnel column and
  each repository's runtime summary now say `blocked`, and the details still
  name the dependency that holds it. A tunnel turned on that is simply not
  running still shows `tunnel missing`
  ([#654](https://github.com/lcorneliussen/taba/issues/654)).
