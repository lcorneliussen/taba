## OpenClaw

- **Restore names an occupied destination instead of an unknown outcome.**
  When an evicted checkout's path holds something else, such as a build cache
  a still-running dev server wrote after eviction, Restore now says the
  destination is occupied, names the path, and confirms that nothing changed
  and the snapshot is preserved, instead of "Restore outcome unknown". A
  non-empty directory without `.git`, or a path that is not a directory, is
  refused before OpenClaw's native restore is called; an empty directory is
  still left to the native restore. Move what is there aside, then restore again
  ([#561](https://github.com/lcorneliussen/taba/issues/561)).
