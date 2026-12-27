module timerSmall {
  import common.* from "../common"
  import clockCommon.* from "./common"
  import timer(MAX_SEQ = 3, THREADS = Set(1, 2)).* from "./timer"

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
    fireCommit(eid),
  }

  temporal livenessAll =
    internalStep.weakFair(s) implies all {
      always(
        THREADS.forall(t =>
          (s.threads.get(t) != Idle) implies eventually(s.threads.get(t) == Idle)
        )
      ),
      always(
        (s.absState == AbsStopped and s.seq == MAX_SEQ) implies
          eventually(s.events.keys().forall(eid => s.events.get(eid).state != EvActive))
      ),
    }

  run resetFireRecvTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(fireCommit(1))
      .then(recv)
      .expect(s.absState == AbsStopped and invAll)

  run fireBeforeInstallTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(schedExpire(1))
      .then(fireCommit(1))
      .then(resetInstall(1))
      .then(resetCancelNew(1))
      .then(recv)
      .expect(s.absState == AbsStopped and invAll)

  run stopBeforeFireCommitTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(stopStart(2))
      .then(stopCancelOld(2))
      .then(fireCommit(1))
      .expect(s.absState == AbsStopped and s.ch == ChEmpty and invAll)

  run stopDrainsUnreadChanTest =
    init
      .then(resetStart(1))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(schedExpire(1))
      .then(fireCommit(1))
      .then(stopStart(2))
      .expect(s.absState == AbsStopped and s.ch == ChEmpty and invAll)

  run concurrentStopDuringResetScheduleTest =
    init
      .then(resetStart(1))
      .then(stopStart(2))
      .then(resetSchedule(1))
      .then(resetInstall(1))
      .then(resetCancelNew(1))
      .expect(s.absState == AbsStopped and invAll)
}
