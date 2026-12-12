## Services

- **Project tunnel defaults apply only where their repository is checked
  out.** `taba svc`, `taba status` and `taba doctor` no longer list or count a
  project default for a repository the collection lacks. An entry in the
  collection's own tunnel policy is still reported, and a tunnel the
  collection registered stays listed until its cleanup has run
  ([#761](https://github.com/lcorneliussen/taba/issues/761)).
