module rundownSmall {
  import rundownCore.* from "./rundown"
  import rundown(MAX_REFS = 3).* from "./rundown"

  // Caps redundant post-drain close self-loops during simulation trace sampling
  // so generated traces exercise acquire/release/close interleavings cleanly.
  action simStep = any {
    acquire,
    release,
    all {
      not(s.repeatClosed),
      close,
    },
  }

  temporal livenessAll =
    release.weakFair(s) implies
      always(s.rundown.closed implies eventually(s.closedCount == 1))

  run closeWhenEmptyTest =
    init
      .then(close)
      .then(close)
      .expect(invAll and obsRepeatCloseIdempotent)

  run drainActiveRefsTest =
    init
      .then(acquire)
      .then(acquire)
      .then(close)
      .expect(invAll and obsClosingWithActiveRefs)
      .then(release)
      .expect(invAll and s.closedCount == 0)
      .then(close)
      .then(release)
      .expect(invAll and obsDrainedOnRelease and obsRepeatCloseIdempotent)
}
