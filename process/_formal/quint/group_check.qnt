/// Bounded verification harnesses, liveness, and unit runs for `group`
/// (Parallel and Sequential modes).
module groupParallelSmall {
  import group(N = 2, PARALLEL = true).* from "./group"

  action progressStep = any {
    coordSpawnAll,
    coordStartOk,
    coordStartAbort,
    nondet err = Set(ErrNone).oneOf()
    coordFinishCB(err),
    coordFinish,
    nondet i = deps.oneOf()
    any {
      depEnterCBOk(i),
      depEnterCBAborted(i),
      depObserveStop(i),
      depResumeUnwind(i),
      nondet err = Set(ErrNone).oneOf()
      depFinish(i, err),
      coordForceStop(i),
    },
  }

  temporal livenessAll =
    progressStep.weakFair(s) implies eventually(s.coord == GDone)

  run parallelHappyTest =
    init
      .then(coordSpawnAll)
      .then(depEnterCBOk(0))
      .then(depEnterCBOk(1))
      .then(coordStartOk)
      .then(coordFinishCB(ErrNone))
      .then(depObserveStop(0))
      .then(depObserveStop(1))
      .then(depFinish(0, ErrNone))
      .then(depFinish(1, ErrNone))
      .then(coordFinish)
      .expect(invAll and s.coord == GDone and s.resultErr == ErrNone)

  run parallelEarlyCrashDuringStartTest =
    init
      .then(coordSpawnAll)
      .then(depEnterCBOk(0))
      .then(depCrashRunning(0))
      .then(coordStartAbort)
      .then(depEnterCBAborted(1))
      .then(depResumeUnwind(0))
      .then(depFinish(0, ErrFail))
      .then(depFinish(1, ErrNone))
      .then(coordFinish)
      .expect(invAll and s.coord == GDone and not(s.cbInvoked) and s.resultErr == ErrFail)
}

module groupSequentialSmall {
  import group(N = 2, PARALLEL = false).* from "./group"

  action progressStep = any {
    coordSpawnNext,
    coordStartOk,
    coordStartAbort,
    nondet err = Set(ErrNone).oneOf()
    coordFinishCB(err),
    coordSeqIssueStop,
    coordSeqAdvanceStop,
    coordFinish,
    nondet i = deps.oneOf()
    any {
      depEnterCBOk(i),
      depEnterCBAborted(i),
      depObserveStop(i),
      depResumeUnwind(i),
      nondet err = Set(ErrNone).oneOf()
      depFinish(i, err),
      coordForceStop(i),
    },
  }

  temporal livenessAll =
    progressStep.weakFair(s) implies eventually(s.coord == GDone)

  run sequentialLifoTest =
    init
      .then(coordSpawnNext)
      .then(depEnterCBOk(0))
      .then(coordSpawnNext)
      .then(depEnterCBOk(1))
      .then(coordStartOk)
      .then(coordFinishCB(ErrNone))
      .then(coordSeqIssueStop)
      .then(depObserveStop(1))
      .then(depFinish(1, ErrNone))
      .then(coordSeqAdvanceStop)
      .then(coordSeqIssueStop)
      .then(depObserveStop(0))
      .then(depFinish(0, ErrNone))
      .then(coordSeqAdvanceStop)
      .then(coordFinish)
      .expect(invAll and s.coord == GDone and s.stopOrder == [1, 0])
}
