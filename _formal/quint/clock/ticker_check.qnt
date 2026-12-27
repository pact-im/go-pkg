module tickerSmall {
  import common.* from "../common"
  import clockCommon.* from "./common"
  import ticker(MAX_GEN = 2, MAX_TICK_STEP = 3, THREADS = Set(1, 2)).* from "./ticker"

  action internalStep = any {
    nondet tid = THREADS.oneOf()
    any {
      resetCancelOld(tid),
      resetSchedule(tid),
      resetInstall(tid),
      resetCancelNew(tid),
      stopCancelOld(tid),
    },
    nondet eid = s.events.keys().oneOf()
    any {
      tickBegin(eid),
      tickSchedule(eid),
      tickCommit(eid),
      tickCancelNew(eid),
    },
  }

  temporal livenessAll =
    internalStep.weakFair(s) implies all {
      always(
        THREADS.forall(t =>
          (s.threads.get(t) != Idle) implies eventually(s.threads.get(t) == Idle)
        )
      ),
      always(
        (s.absState == AbsStopped and s.gen == MAX_GEN) implies
          eventually(s.events.keys().forall(eid => s.events.get(eid).state != EvActive))
      ),
    }

  run tickThenStopCancelsNextSyncTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(tickBegin(1))
      .then(tickSchedule(1))
      .then(tickCommit(1))
      .then(recv)
      .expect(s.installedE == SomeEid(2) and invAll)
      .then(stopStart(1))
      .then(stopCancelOld(1))
      .expect(s.absState == AbsStopped and s.events.get(2).state == EvStopped and invAll)

  run overtakenTickNoReorderTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(tickBegin(1))
      .then(tickSchedule(1))
      .then(schedExpire(2))
      .then(tickBegin(2))
      .then(tickSchedule(2))
      .then(tickCommit(2))
      .then(recv)
      .then(tickCommit(1))
      .then(tickCancelNew(1))
      .expect(s.installedE == SomeEid(3) and s.ch == ChEmpty and s.lastRecvStep == 2 and invAll)

  run stopDuringTickScheduleTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(tickBegin(1))
      .then(stopStart(2))
      .then(tickSchedule(1))
      .then(tickCommit(1))
      .then(tickCancelNew(1))
      .expect(
        s.absState == AbsStopped and
        s.ch == ChEmpty and
        s.events.get(2).state == EvStopped and
        invAll
      )
}
