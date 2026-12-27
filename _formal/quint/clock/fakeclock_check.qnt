module fakeclockSmall {
  import fakeclock(ITEMS = Set(1, 2)).* from "./fakeclock"

  // Cap monotonic growth for finite TLC state exploration while still allowing
  // any already-armed timer to fire via nextEvent and buffered channels to drain.
  action boundedStep = any {
    all {
      s.mono < 6,
      step,
    },
    all {
      s.mono >= 6,
      s.items.get(1).active,
      nextEvent,
    },
    nondet id = ITEMS.oneOf()
    recv(id),
  }

  action drainProgress = any {
    all {
      s.items.get(1).active,
      nextEvent,
    },
    nondet id = ITEMS.oneOf()
    recv(id),
  }

  temporal livenessAll =
    drainProgress.weakFair(s) implies all {
      always(
        (s.mono >= 6 and s.items.get(1).active) implies eventually(not(s.items.get(1).active))
      ),
      always(
        (s.mono >= 6 and s.items.get(1).ch != ChEmpty) implies
          eventually(s.items.get(1).ch == ChEmpty)
      ),
      always(
        (s.mono >= 6 and s.items.get(2).ch != ChEmpty) implies
          eventually(s.items.get(2).ch == ChEmpty)
      ),
    }

  run ntpBackwardJumpPreservesTimerTest =
    init
      .then(timerReset(10))
      .then(advance(3))
      .then(addWall(-100))
      .expect(s.items.get(1).active and s.items.get(1).ch == ChEmpty and invAll)
      .then(advance(7))
      .expect(not(s.items.get(1).active) and s.items.get(1).ch == ChFull(10) and invAll)

  run tickerPhasePreservedOnOvershootTest =
    init
      .then(tickerReset(5))
      .then(advance(12))
      .expect(s.items.get(2).ch == ChFull(112) and s.items.get(2).whenMono == 15 and invAll)

  run timerZeroFiresImmediatelyTest =
    init
      .then(timerReset(0))
      .expect(not(s.items.get(1).active) and s.items.get(1).ch == ChFull(100) and invAll)
}
