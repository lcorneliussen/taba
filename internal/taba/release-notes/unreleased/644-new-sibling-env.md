## Collections

- **`new` opens the new collection from inside an ad-hoc collection.** With
  the current collection's environment loaded, `new` created the sibling and
  then refused to open it: the current collection's own `TABA_CONFIG_ROOT`
  was read as a conflicting inherited root. `new` now drops the settings the
  current collection's generated `.env.collection` set before it opens the new
  one. A control root from anywhere else is still refused with the same
  guidance. If opening fails for another reason, the message says the
  collection was created but not opened, and gives the command that opens it
  ([#644](https://github.com/lcorneliussen/taba/issues/644)).
