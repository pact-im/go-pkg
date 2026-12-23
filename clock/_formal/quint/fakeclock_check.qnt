/// Bounded verification harness and unit runs for `fakeclock`.
module fakeclockSmall {
  import fakeclock(ITEMS = Set(1, 2)).* from "./fakeclock"

  action boundedStep = all {
    s.mono < 8,
    step,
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
