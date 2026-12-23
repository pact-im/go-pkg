/// Bounded verification harness, liveness, and unit runs for `proc`.
module procSmall {
  import proc(CALLERS = Set(1, 2)).* from "./process"

  action progressStep = any {
    runnerEnterCBOk,
    runnerEnterCBAborted,
    all {
      s.runner == RBeforeCB and s.bgCanceled,
      nondet err = Set(ErrRun, ErrEarlyExit).oneOf()
      runnerExitEarly(err),
    },
    all {
      s.runner == RInCB and (s.stopClosed or s.bgCanceled),
      runnerLeaveCB,
    },
    nondet err = Set(ErrNone, ErrRun).oneOf()
    runnerFinish(err),
    nondet tid = CALLERS.oneOf()
    any {
      startFinishOk(tid),
      startFinishDone(tid),
      stopFinish(tid),
    },
  }

  temporal livenessAll =
    progressStep.weakFair(s) implies (
      CALLERS.forall(t =>
        always((s.callers.get(t) == CStopWait) implies eventually(s.callers.get(t) == CStopDone))
      )
      and
      always((s.pState == StStopping) implies eventually(s.pState == StStopped))
    )

  run startStopHappyTest =
    init
      .then(startBegin(1))
      .then(runnerEnterCBOk)
      .then(startFinishOk(1))
      .then(stopRunning(2))
      .then(runnerLeaveCB)
      .then(runnerFinish(ErrNone))
      .then(stopFinish(2))
      .expect(invAll and s.pState == StStopped)

  run startCanceledInitialTest =
    init
      .then(startCanceledInitial(1))
      .then(stopAlreadyStopped(2))
      .expect(invAll and s.pState == StStopped and s.spawned == 0 and s.errFinal == ErrRun)

  run stopDuringStartingAbortsCBTest =
    init
      .then(startBegin(1))
      .then(stopStarting(2))
      .then(runnerEnterCBAborted)
      .then(runnerFinish(ErrNone))
      .then(startFinishDone(1))
      .then(stopFinish(2))
      .expect(
        invAll and
        not(s.initClosed) and
        s.callers.get(1) == CStartDoneErr and
        s.callers.get(2) == CStopDone
      )

  run earlyNilExitErrorTest =
    init
      .then(startBegin(1))
      .then(runnerExitEarly(ErrEarlyExit))
      .then(startFinishDone(1))
      .expect(invAll and s.errFinal == ErrEarlyExit)
}
