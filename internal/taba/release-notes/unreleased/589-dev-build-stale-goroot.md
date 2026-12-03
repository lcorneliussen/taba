## Development

- **Dev builds survive a Go upgrade.** A dev build no longer fails with
  `cannot list dev build inputs: exit status 2` when the shell still exports
  the `GOROOT` of a Go installation removed since; go's own error is now
  shown when a dev build step fails
  ([#589](https://github.com/lcorneliussen/taba/pull/589)).
