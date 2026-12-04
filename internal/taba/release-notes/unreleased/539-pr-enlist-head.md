## PR enlistment

- **`taba pr enlist` checks the PR's head branch.** It reads the PR from the
  forge: an explicit `--branch` that is not the PR's head (for example its base,
  `main`) is refused with the head branch named, and omitted `--branch`,
  `--url` and `--title` are filled in from the forge. When the forge cannot be
  read, the PR is enlisted as before with a warning that the entry is
  unverified. The `taba-pr` and `taba-draft-pr` skills and the development
  workflow no longer tell agents to pass `--branch <working-branch>`
  ([#539](https://github.com/lcorneliussen/taba/issues/539)).
