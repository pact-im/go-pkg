/// Models the monotonic one-shot lifecycle of `process.Process` under arbitrary
/// concurrent `Start`/`Stop` callers, parent cancellation, and an adversarial
/// runner that may exit before or after entering its callback.
module proc {
  import common.* from "../common"

  const CALLERS: Set[ThreadId]

  type ProcState =
    | StInitial
    | StStarting
    | StRunning
    | StStopping
    | StStopped

  type ErrKind =
    | ErrNone
    | ErrRun
    | ErrEarlyExit

  type RunnerStage =
    | RIdle
    | RBeforeCB
    | RInCB
    | RUnwinding
    | RDone

  type CallerStage =
    | CIdle
    | CStartWait
    | CStartDoneOk
    | CStartDoneErr
    | CStopWait
    | CStopDone

  type State = {
    pState: ProcState,
    bgCanceled: bool,
    stopClosed: bool,
    doneClosed: bool,
    errFinal: ErrKind,
    initClosed: bool,
    runner: RunnerStage,
    enteredCB: bool,
    spawned: int,
    callers: ThreadId -> CallerStage,
  }

  var s: State

  action init = {
    s' = {
      pState: StInitial,
      bgCanceled: false,
      stopClosed: false,
      doneClosed: false,
      errFinal: ErrNone,
      initClosed: false,
      runner: RIdle,
      enteredCB: false,
      spawned: 0,
      callers: CALLERS.mapBy(_ => CIdle),
    }
  }

  action startBegin(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StInitial,
    s' = {
      ...s,
      pState: StStarting,
      runner: RBeforeCB,
      spawned: s.spawned + 1,
      callers: s.callers.set(tid, CStartWait),
    },
  }

  // An already-canceled Start context aborts directly to StStopped without spawning.
  action startCanceledInitial(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StInitial,
    s' = {
      ...s,
      pState: StStopped,
      doneClosed: true,
      errFinal: ErrRun,
      callers: s.callers.set(tid, CStartDoneErr),
    },
  }

  action startReject(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState != StInitial,
    s' = {
      ...s,
      callers: s.callers.set(tid, CStartDoneErr),
    },
  }

  action runnerEnterCBOk = all {
    s.runner == RBeforeCB,
    s.pState == StStarting,
    s' = {
      ...s,
      pState: StRunning,
      initClosed: true,
      enteredCB: true,
      runner: RInCB,
    },
  }

  // If Stop or startup cancellation already moved to StStopping, entering the
  // callback must unwind immediately without signaling startup completion.
  action runnerEnterCBAborted = all {
    s.runner == RBeforeCB,
    s.pState == StStopping,
    s' = {
      ...s,
      enteredCB: true,
      runner: RUnwinding,
    },
  }

  action runnerExitEarly(err: ErrKind): bool = all {
    s.runner == RBeforeCB,
    err != ErrNone,
    s' = {
      ...s,
      pState: StStopped,
      bgCanceled: true,
      doneClosed: true,
      errFinal: err,
      runner: RDone,
    },
  }

  action runnerLeaveCB = all {
    s.runner == RInCB,
    s' = {
      ...s,
      pState: if (s.pState == StRunning) StStopping else s.pState,
      runner: RUnwinding,
    },
  }

  action runnerFinish(err: ErrKind): bool = all {
    s.runner == RUnwinding,
    err != ErrEarlyExit,
    s' = {
      ...s,
      pState: StStopped,
      bgCanceled: true,
      doneClosed: true,
      errFinal: err,
      runner: RDone,
    },
  }

  action startFinishOk(tid: ThreadId): bool = all {
    s.callers.get(tid) == CStartWait,
    s.initClosed,
    s' = {
      ...s,
      callers: s.callers.set(tid, CStartDoneOk),
    },
  }

  action startFinishDone(tid: ThreadId): bool = all {
    s.callers.get(tid) == CStartWait,
    s.doneClosed,
    not(s.initClosed),
    s' = {
      ...s,
      callers: s.callers.set(tid, CStartDoneErr),
    },
  }

  action startCtxCancel(tid: ThreadId): bool = all {
    s.callers.get(tid) == CStartWait,
    not(s.doneClosed),
    s' = {
      ...s,
      pState: if (s.pState == StStarting or s.pState == StRunning) StStopping else s.pState,
      stopClosed: if (s.pState == StRunning) true else s.stopClosed,
      bgCanceled: true,
      callers: s.callers.set(tid, CStopWait),
    },
  }

  action stopInitial(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StInitial,
    s' = {
      ...s,
      pState: StStopped,
      doneClosed: true,
      callers: s.callers.set(tid, CStopDone),
    },
  }

  action stopStarting(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StStarting,
    s' = {
      ...s,
      pState: StStopping,
      bgCanceled: true,
      callers: s.callers.set(tid, CStopWait),
    },
  }

  action stopRunning(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StRunning,
    s' = {
      ...s,
      pState: StStopping,
      stopClosed: true,
      callers: s.callers.set(tid, CStopWait),
    },
  }

  action stopJoin(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StStopping,
    s' = {
      ...s,
      callers: s.callers.set(tid, CStopWait),
    },
  }

  action stopAlreadyStopped(tid: ThreadId): bool = all {
    s.callers.get(tid) == CIdle,
    s.pState == StStopped,
    s' = {
      ...s,
      callers: s.callers.set(tid, CStopDone),
    },
  }

  action stopEscalate(tid: ThreadId): bool = all {
    s.callers.get(tid) == CStopWait,
    not(s.doneClosed),
    not(s.bgCanceled),
    s' = {
      ...s,
      bgCanceled: true,
    },
  }

  action stopFinish(tid: ThreadId): bool = all {
    s.callers.get(tid) == CStopWait,
    s.doneClosed,
    s' = {
      ...s,
      callers: s.callers.set(tid, CStopDone),
    },
  }

  action parentCancel = all {
    s.pState == StStarting or s.pState == StRunning or s.pState == StStopping,
    not(s.bgCanceled),
    s' = {
      ...s,
      bgCanceled: true,
    },
  }

  action step = any {
    nondet tid = CALLERS.oneOf()
    any {
      startBegin(tid),
      startCanceledInitial(tid),
      startReject(tid),
      startFinishOk(tid),
      startFinishDone(tid),
      startCtxCancel(tid),
      stopInitial(tid),
      stopStarting(tid),
      stopRunning(tid),
      stopJoin(tid),
      stopAlreadyStopped(tid),
      stopEscalate(tid),
      stopFinish(tid),
    },
    runnerEnterCBOk,
    runnerEnterCBAborted,
    nondet err = Set(ErrRun, ErrEarlyExit).oneOf()
    runnerExitEarly(err),
    runnerLeaveCB,
    nondet err = Set(ErrNone, ErrRun).oneOf()
    runnerFinish(err),
    parentCancel,
  }

  invariant invStoppedIffDone =
    (s.pState == StStopped) == s.doneClosed

  invariant invAtMostOneSpawn =
    s.spawned <= 1

  invariant invNoGoroutineWhenStopped =
    (s.pState == StStopped) implies (s.runner == RIdle or s.runner == RDone)

  invariant invRunningConsistent =
    (s.pState == StRunning) implies (s.runner == RInCB and s.initClosed)

  invariant invStartOkImpliesInit =
    CALLERS.forall(t => (s.callers.get(t) == CStartDoneOk) implies s.initClosed)

  invariant invStopPostcondition =
    CALLERS.forall(t =>
      (s.callers.get(t) == CStopDone) implies (s.pState == StStopped and s.doneClosed)
    )

  invariant invEarlyExitHasError =
    (s.runner == RDone and not(s.enteredCB)) implies (s.errFinal != ErrNone)

  observation obsStopDuringStarting =
    s.runner == RBeforeCB and s.pState == StStopping

  observation obsEnterCBAborted =
    s.enteredCB and
    not(s.initClosed) and
    s.pState == StStopped and
    CALLERS.exists(t => s.callers.get(t) == CStartDoneErr)

  observation obsEarlyExitError =
    s.errFinal == ErrEarlyExit and
    s.spawned == 1 and
    not(s.initClosed) and
    CALLERS.forall(t => s.callers.get(t) != CStartWait and s.callers.get(t) != CStopWait) and
    CALLERS.exists(t => s.callers.get(t) == CStartDoneErr)

  observation obsStartCanceledInitial =
    s.pState == StStopped and s.spawned == 0 and s.errFinal == ErrRun

  observation obsStopInitial =
    s.pState == StStopped and
    s.spawned == 0 and
    s.errFinal == ErrNone and
    CALLERS.forall(t => s.callers.get(t) == CStopDone)

  observation obsConcurrentStopJoin =
    CALLERS.forall(t => s.callers.get(t) == CStopWait)

  observation obsGracefulStopEscalate =
    s.pState == StStopping and
    s.stopClosed and
    s.bgCanceled and
    s.initClosed and
    CALLERS.exists(t => s.callers.get(t) == CStopWait)

  val invAll: bool = all {
    invStoppedIffDone,
    invAtMostOneSpawn,
    invNoGoroutineWhenStopped,
    invRunningConsistent,
    invStartOkImpliesInit,
    invStopPostcondition,
    invEarlyExitHasError,
  }
}
