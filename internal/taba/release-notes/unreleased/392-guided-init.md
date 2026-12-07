## Projects

- **`taba init` sets a project up where it runs.** `taba init` and
  `taba project init` are one guided command: they detect an empty folder, a
  Git checkout, an ad-hoc collection or an existing project, offer what fits,
  show the plan and ask before writing. In an empty folder `--local` makes an
  ad-hoc project, a local project with its own registry, `.bare/` clones and
  any number of collections, and `--remote <url>` sets one up from an existing
  project repository with a first collection, replacing the manual bootstrap
  steps. A folder holding only `mise.toml` counts as empty and the file is
  kept. `taba new` works from a project root, and `add-repo` in an ad-hoc
  project's collection registers the repository for the whole project.
  `--adopt` and `--promote` show their plans only for now
  ([#392](https://github.com/lcorneliussen/taba/issues/392)).
- **Breaking: `taba init` no longer makes an ad-hoc collection.** That is
  `taba new --standalone [folder] [repo ...]`. A script that ran `taba init` in
  an empty folder now needs `taba init --local --yes` (an ad-hoc project) or
  `taba new --standalone`; without a terminal and a choice flag, `taba init`
  lists the options and exits non-zero. Existing ad-hoc collections are
  unchanged ([#392](https://github.com/lcorneliussen/taba/issues/392)).
