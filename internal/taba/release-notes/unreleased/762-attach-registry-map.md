## Projects

- **Attaching keeps working after `taba registry refresh`.** `taba init
  --remote` at a local project root replaces the generated `.harness-repos`
  map instead of refusing it as configuration; a map that is a link or names
  other owners is still refused
  ([#762](https://github.com/lcorneliussen/taba/issues/762)).
