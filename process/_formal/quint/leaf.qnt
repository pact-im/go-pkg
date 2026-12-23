/// Fine-grained concurrency model of `process.Leaf(runInForeground, gracefulStop)`.
/// Models the two-goroutine interaction between `runInForeground(bgctx)` and
/// `callback(bgctx)`, ensuring `bgctx` stays alive during graceful stop on
/// normal callback return, early foreground exit cancels `bgctx`, the foreground
/// goroutine is joined before `Run` returns, and errors follow `callback > stop > run`.
module leaf {
  import common.* from "./common"

  type ErrKind = ErrNone | ErrCB | ErrStop | ErrRun

  type FgStage = FgRunning | FgDone

  type MainStage =
    | MInCB
    | MInStop
    | MJoining
    | MDone

  type State = {
    hasStop: bool,
    parentCanceled: bool,
    bgCanceled: bool,
    fg: FgStage,
    main: MainStage,
    cbErr: ErrKind,
    stopErr: ErrKind,
    runErr: ErrKind,
    resultErr: ErrKind,
  }

  var s: State

  action initWith(hasStop: bool): bool = {
    s' = {
      hasStop: hasStop,
      parentCanceled: false,
      bgCanceled: false,
      fg: FgRunning,
      main: MInCB,
      cbErr: ErrNone,
      stopErr: ErrNone,
      runErr: ErrNone,
      resultErr: ErrNone,
    }
  }

  action init = {
    nondet hasStop = Set(false, true).oneOf()
    initWith(hasStop)
  }

  action fgFinish(err: ErrKind): bool = all {
    s.fg == FgRunning,
    err == ErrNone or err == ErrRun,
    s' = {
      ...s,
      fg: FgDone,
      bgCanceled: true,
      runErr: err,
    },
  }

  action mainFinishCB(err: ErrKind): bool = all {
    s.main == MInCB,
    err == ErrNone or err == ErrCB,
    if (s.hasStop) {
      s' = {
        ...s,
        main: MInStop,
        cbErr: err,
      }
    } else {
      s' = {
        ...s,
        main: MJoining,
        bgCanceled: true,
        cbErr: err,
      }
    },
  }

  action mainFinishStop(err: ErrKind): bool = all {
    s.main == MInStop,
    err == ErrNone or err == ErrStop,
    s' = {
      ...s,
      main: MJoining,
      bgCanceled: true,
      stopErr: err,
    },
  }

  action mainJoin = all {
    s.main == MJoining,
    s.fg == FgDone,
    s' = {
      ...s,
      main: MDone,
      resultErr: firstNon(ErrNone, s.cbErr, s.stopErr, s.runErr),
    },
  }

  action parentCancel = all {
    not(s.parentCanceled),
    s.main != MDone,
    s' = {
      ...s,
      parentCanceled: true,
      bgCanceled: true,
    },
  }

  action step = any {
    nondet err = Set(ErrNone, ErrRun).oneOf()
    fgFinish(err),
    nondet err = Set(ErrNone, ErrCB).oneOf()
    mainFinishCB(err),
    nondet err = Set(ErrNone, ErrStop).oneOf()
    mainFinishStop(err),
    mainJoin,
    parentCancel,
  }

  invariant invJoinedOnReturn =
    (s.main == MDone) implies (s.fg == FgDone)

  invariant invBgAliveDuringGracefulStop =
    (s.main == MInStop and s.fg == FgRunning and not(s.parentCanceled)) implies not(s.bgCanceled)

  invariant invFgExitCancelsBg =
    (s.fg == FgDone) implies s.bgCanceled

  invariant invErrorPrecedence =
    (s.main == MDone) implies (s.resultErr == firstNon(ErrNone, s.cbErr, s.stopErr, s.runErr))

  observation obsGracefulStopWithLiveBg =
    s.main == MInStop and s.fg == FgRunning and not(s.bgCanceled)

  observation obsFgEarlyExitWhileInCB =
    s.main == MInCB and s.fg == FgDone and s.bgCanceled

  observation obsNilGracefulStopDone =
    not(s.hasStop) and s.main == MDone

  observation obsCallbackOverridesStopAndRun =
    s.main == MDone and s.cbErr == ErrCB and s.stopErr == ErrStop and s.runErr == ErrRun and s.resultErr == ErrCB

  val invAll: bool = all {
    invJoinedOnReturn,
    invBgAliveDuringGracefulStop,
    invFgExitCancelsBg,
    invErrorPrecedence,
  }
}
