/// Bounded verification harness, liveness, and unit runs for `leaf`.
module leafSmall {
  import leaf.* from "./leaf"

  action progressStep = any {
    fgFinish(ErrNone),
    mainFinishCB(ErrNone),
    mainFinishStop(ErrNone),
    mainJoin,
  }

  temporal livenessAll =
    progressStep.weakFair(s) implies eventually(s.main == MDone)

  run normalGracefulStopTest =
    initWith(true)
      .then(mainFinishCB(ErrNone))
      .expect(not(s.bgCanceled) and invAll)
      .then(mainFinishStop(ErrNone))
      .then(fgFinish(ErrNone))
      .then(mainJoin)
      .expect(invAll and s.main == MDone and s.resultErr == ErrNone)

  run fgEarlyExitTest =
    initWith(true)
      .then(fgFinish(ErrRun))
      .expect(s.bgCanceled and invAll)
      .then(mainFinishCB(ErrNone))
      .then(mainFinishStop(ErrNone))
      .then(mainJoin)
      .expect(invAll and s.main == MDone and s.resultErr == ErrRun)

  run nilGracefulStopTest =
    initWith(false)
      .then(mainFinishCB(ErrNone))
      .expect(s.bgCanceled and s.main == MJoining and invAll)
      .then(fgFinish(ErrRun))
      .then(mainJoin)
      .expect(invAll and s.main == MDone and s.resultErr == ErrRun)
}
