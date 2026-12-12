## Services

- **Project tunnel defaults apply only where their repository is checked
  out.** `taba svc`, `taba status` and `taba doctor` no longer list or count a
  project default for a repository the collection lacks. An entry in the
  collection's own tunnel policy is still reported, and a tunnel the
  collection registered keeps its cleanup after its repository is removed
  ([#761](https://github.com/lcorneliussen/taba/issues/761)).
