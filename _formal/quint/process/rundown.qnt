/// Pure state and transitions for one-shot rundown protection: callers pin a
/// resource while open, closing rejects new acquisitions, and drain completes
/// once all active pins are released.
module rundownCore {
  type Rundown = {
    closed: bool,
    refs: int,
  }

  pure def rundownInit: Rundown = {
    closed: false,
    refs: 0,
  }

  pure def rundownCanAcquire(r: Rundown): bool =
    not(r.closed)

  pure def rundownAcquire(r: Rundown): Rundown =
    { ...r, refs: r.refs + 1 }

  pure def rundownRelease(r: Rundown): Rundown =
    { ...r, refs: r.refs - 1 }

  pure def rundownClose(r: Rundown): Rundown =
    { ...r, closed: true }

  pure def rundownDrained(r: Rundown): bool =
    r.closed and r.refs == 0
}

/// Standalone transition model of `process.Rundown`, abstracting away channel
/// allocation to prove that drain completion triggers at most once and exactly
/// when the rundown is both closed and empty.
module rundown {
  import rundownCore.*

  const MAX_REFS: int

  type State = {
    rundown: Rundown,
    closedCount: int,
    // Ghost history flags used solely by reachability observations.
    drainedByRelease: bool,
    repeatClosed: bool,
  }

  var s: State

  action init = {
    s' = {
      rundown: rundownInit,
      closedCount: 0,
      drainedByRelease: false,
      repeatClosed: false,
    }
  }

  action acquire = all {
    rundownCanAcquire(s.rundown),
    s.rundown.refs < MAX_REFS,
    s' = { ...s, rundown: rundownAcquire(s.rundown) },
  }

  action release = all {
    s.rundown.refs > 0,
    val nextR = rundownRelease(s.rundown)
    val drainedNow = rundownDrained(nextR)
    val delta = if (drainedNow) 1 else 0
    s' = {
      ...s,
      rundown: nextR,
      closedCount: s.closedCount + delta,
      drainedByRelease: s.drainedByRelease or drainedNow,
    },
  }

  action close = all {
    val wasClosed = s.rundown.closed
    val wasZero = not(wasClosed) and s.rundown.refs == 0
    val delta = if (wasZero) 1 else 0
    s' = {
      ...s,
      rundown: rundownClose(s.rundown),
      closedCount: s.closedCount + delta,
      repeatClosed: s.repeatClosed or wasClosed,
    },
  }

  action step = any {
    acquire,
    release,
    close,
  }

  invariant invRefsBounds =
    s.rundown.refs >= 0 and s.rundown.refs <= MAX_REFS

  invariant invClosedAtMostOnce =
    s.closedCount >= 0 and s.closedCount <= 1

  invariant invClosedIffDrained =
    (s.closedCount == 1) == rundownDrained(s.rundown)

  observation obsDrainedOnClose =
    rundownDrained(s.rundown) and s.closedCount == 1 and not(s.drainedByRelease)

  observation obsDrainedOnRelease =
    rundownDrained(s.rundown) and s.closedCount == 1 and s.drainedByRelease

  observation obsClosingWithActiveRefs =
    s.rundown.closed and s.rundown.refs > 0 and s.closedCount == 0

  observation obsRepeatCloseIdempotent =
    rundownDrained(s.rundown) and s.closedCount == 1 and s.repeatClosed

  val invAll: bool = all {
    invRefsBounds,
    invClosedAtMostOnce,
    invClosedIffDrained,
  }
}
