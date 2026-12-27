/// Models multi-dependency startup and shutdown coordination for both parallel
/// and reverse-LIFO sequential groups. Abstracts individual dependency work to
/// lifecycle stages so startup-abort races, callback unwind barriers, forced
/// escalation, and error precedence can be checked across all interleavings.
module group {
  import common.* from "../common"

  const N: int
  const PARALLEL: bool

  type DepId = int

  type Mode =
    | ModeParallel
    | ModeSequential

  type ErrKind =
    | ErrNone
    | ErrFail

  type DepStage =
    | DIdle
    | DStarting
    | DRunning
    | DWaitCB
    | DUnwinding
    | DDone

  type CoordStage =
    | GInit
    | GStarting
    | GInCB
    | GStopping
    | GDone

  type MemberRec = {
    stage: DepStage,
    entered: bool,
    readyClosed: bool,
    stopClosed: bool,
    bgCanceled: bool,
    err: ErrKind,
  }

  type State = {
    mode: Mode,
    coord: CoordStage,
    nextStart: DepId,
    stopCursor: DepId,
    startDone: bool,
    startAborted: bool,
    startCtxCanceled: bool,
    parentCanceled: bool,
    fgCanceled: bool,
    cbInvoked: bool,
    cbDone: bool,
    cbErr: ErrKind,
    stopErr: ErrKind,
    startErr: ErrKind,
    resultErr: ErrKind,
    members: DepId -> MemberRec,
    stopOrder: List[DepId],
  }

  var s: State

  pure def deps: Set[DepId] = 0.to(N - 1)

  pure def initMember: MemberRec = {
    stage: DIdle,
    entered: false,
    readyClosed: false,
    stopClosed: false,
    bgCanceled: false,
    err: ErrNone,
  }

  // Unentered members have their startup context canceled; entered members in
  // parallel mode receive stop immediately, while sequential mode stops LIFO.
  pure def abortMembers(st: State): DepId -> MemberRec =
    deps.mapBy(i => {
      val m = st.members.get(i)
      if (i < st.nextStart and not(m.entered)) {
        { ...m, bgCanceled: true }
      } else if (st.mode == ModeParallel and i < st.nextStart and m.entered) {
        { ...m, stopClosed: true }
      } else {
        m
      }
    })

  action init = {
    s' = {
      mode: if (PARALLEL) ModeParallel else ModeSequential,
      coord: GInit,
      nextStart: 0,
      stopCursor: -1,
      startDone: false,
      startAborted: false,
      startCtxCanceled: false,
      parentCanceled: false,
      fgCanceled: false,
      cbInvoked: false,
      cbDone: false,
      cbErr: ErrNone,
      stopErr: ErrNone,
      startErr: ErrNone,
      resultErr: ErrNone,
      members: deps.mapBy(_ => initMember),
      stopOrder: [],
    }
  }

  action coordSpawnAll = all {
    s.coord == GInit,
    s.mode == ModeParallel,
    not(s.startCtxCanceled),
    s' = {
      ...s,
      coord: GStarting,
      nextStart: N,
      members: deps.mapBy(_ => { ...initMember, stage: DStarting }),
    },
  }

  action coordSpawnNext = all {
    s.mode == ModeSequential,
    s.coord == GInit or s.coord == GStarting,
    not(s.startAborted),
    not(s.startCtxCanceled),
    s.nextStart < N,
    if (s.nextStart == 0) true else s.members.get(s.nextStart - 1).readyClosed,
    val i = s.nextStart
    s' = {
      ...s,
      coord: GStarting,
      nextStart: i + 1,
      members: s.members.set(i, { ...s.members.get(i), stage: DStarting }),
    },
  }

  action depEnterCBOk(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DStarting,
      not(s.startAborted),
      s' = {
        ...s,
        members: s.members.set(i, {
          ...m,
          stage: DRunning,
          entered: true,
          readyClosed: true,
        }),
      },
    }
  }

  action depEnterCBAborted(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DStarting,
      s.startAborted,
      s' = {
        ...s,
        members: s.members.set(i, { ...m, stage: DUnwinding }),
      },
    }
  }

  action depExitEarly(i: DepId, err: ErrKind): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DStarting,
      err == ErrFail,
      val abortNow = not(s.startDone)
      s' = {
        ...s,
        startAborted: if (abortNow) true else s.startAborted,
        startCtxCanceled: if (abortNow) true else s.startCtxCanceled,
        members: s.members.set(i, {
          ...m,
          stage: DDone,
          readyClosed: true,
          bgCanceled: true,
          err: err,
        }),
      },
    }
  }

  // A running dependency that fails cancels the foreground callback and waits
  // in DWaitCB until the coordinator authorizes unwinding, preserving LIFO order.
  action depCrashRunning(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DRunning,
      val abortNow = not(s.startDone)
      s' = {
        ...s,
        startAborted: if (abortNow) true else s.startAborted,
        startCtxCanceled: if (abortNow) true else s.startCtxCanceled,
        fgCanceled: true,
        members: s.members.set(i, { ...m, stage: DWaitCB }),
      },
    }
  }

  action depObserveStop(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DRunning,
      m.stopClosed,
      s' = {
        ...s,
        members: s.members.set(i, { ...m, stage: DUnwinding }),
      },
    }
  }

  action depResumeUnwind(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DWaitCB,
      m.stopClosed,
      s' = {
        ...s,
        members: s.members.set(i, { ...m, stage: DUnwinding }),
      },
    }
  }

  action depFinish(i: DepId, err: ErrKind): bool = {
    val m = s.members.get(i)
    all {
      m.stage == DUnwinding,
      s' = {
        ...s,
        members: s.members.set(i, {
          ...m,
          stage: DDone,
          readyClosed: true,
          bgCanceled: true,
          err: err,
        }),
      },
    }
  }

  action parentCancel = all {
    not(s.parentCanceled),
    s.coord != GDone,
    s' = {
      ...s,
      parentCanceled: true,
      startCtxCanceled: true,
      fgCanceled: true,
    },
  }

  action coordStartOk = all {
    s.coord == GStarting,
    s.nextStart == N,
    deps.forall(i => s.members.get(i).readyClosed and s.members.get(i).entered),
    not(s.startAborted),
    not(s.startCtxCanceled),
    s' = {
      ...s,
      coord: GInCB,
      startDone: true,
      cbInvoked: true,
    },
  }

  action coordStartAbort = all {
    s.coord == GStarting or (s.coord == GInit and s.parentCanceled),
    s.startAborted or s.startCtxCanceled,
    s' = {
      ...s,
      coord: GStopping,
      startDone: true,
      startAborted: true,
      cbDone: true,
      startErr: ErrFail,
      stopCursor: s.nextStart - 1,
      members: abortMembers(s),
    },
  }

  action coordFinishCB(err: ErrKind): bool = all {
    s.coord == GInCB,
    val nextMembers =
      if (s.mode == ModeParallel) {
        deps.mapBy(i => { ...s.members.get(i), stopClosed: true })
      } else {
        s.members
      }
    s' = {
      ...s,
      coord: GStopping,
      cbDone: true,
      cbErr: err,
      stopCursor: s.nextStart - 1,
      members: nextMembers,
    },
  }

  action coordSeqIssueStop = all {
    s.coord == GStopping,
    s.mode == ModeSequential,
    s.stopCursor >= 0,
    val i = s.stopCursor
    val m = s.members.get(i)
    all {
      m.entered,
      not(m.stopClosed),
      s' = {
        ...s,
        members: s.members.set(i, { ...m, stopClosed: true }),
      },
    },
  }

  action coordSeqAdvanceStop = all {
    s.coord == GStopping,
    s.mode == ModeSequential,
    s.stopCursor >= 0,
    val i = s.stopCursor
    val m = s.members.get(i)
    all {
      m.stage == DDone,
      not(m.entered) or m.stopClosed,
      val nextStopErr = if (m.err != ErrNone) ErrFail else s.stopErr
      s' = {
        ...s,
        stopCursor: i - 1,
        stopErr: nextStopErr,
        stopOrder: s.stopOrder.append(i),
      },
    },
  }

  action coordForceStop(i: DepId): bool = {
    val m = s.members.get(i)
    all {
      s.coord == GStopping,
      s.parentCanceled,
      i < s.nextStart,
      m.stage != DDone,
      not(m.bgCanceled),
      s' = {
        ...s,
        members: s.members.set(i, { ...m, bgCanceled: true }),
      },
    }
  }

  action coordFinish = all {
    s.coord == GStopping,
    s.mode == ModeParallel or s.stopCursor < 0,
    deps.forall(i => (i < s.nextStart) implies (s.members.get(i).stage == DDone)),
    val anyMemberErr = deps.exists(i => i < s.nextStart and s.members.get(i).err != ErrNone)
    val finalStopErr =
      if (s.mode == ModeSequential) s.stopErr
      else if (anyMemberErr) ErrFail
      else ErrNone
    s' = {
      ...s,
      coord: GDone,
      stopErr: finalStopErr,
      resultErr: firstNon(ErrNone, s.cbErr, finalStopErr, s.startErr),
    },
  }

  action step = any {
    coordSpawnAll,
    coordSpawnNext,
    coordStartOk,
    coordStartAbort,
    nondet err = Set(ErrNone, ErrFail).oneOf()
    coordFinishCB(err),
    coordSeqIssueStop,
    coordSeqAdvanceStop,
    coordFinish,
    parentCancel,
    nondet i = deps.oneOf()
    any {
      depEnterCBOk(i),
      depEnterCBAborted(i),
      depExitEarly(i, ErrFail),
      depCrashRunning(i),
      depObserveStop(i),
      depResumeUnwind(i),
      nondet err = Set(ErrNone, ErrFail).oneOf()
      depFinish(i, err),
      coordForceStop(i),
    },
  }

  invariant invNoCallbackOnStartFail =
    (s.startErr != ErrNone) implies not(s.cbInvoked)

  invariant invAllStoppedOnReturn =
    (s.coord == GDone) implies
      deps.forall(i => (i < s.nextStart) implies (s.members.get(i).stage == DDone))

  invariant invCallbackUnwindsBeforeDepStop =
    (s.coord == GInCB) implies deps.forall(i =>
      s.members.get(i).entered implies
        (s.members.get(i).stage == DRunning or s.members.get(i).stage == DWaitCB)
    )

  invariant invSequentialLifoOrder =
    (s.mode == ModeSequential) implies
      s.stopOrder.indices().forall(idx => s.stopOrder[idx] == s.nextStart - 1 - idx)

  invariant invErrorPrecedence =
    (s.coord == GDone) implies
      (s.resultErr == firstNon(ErrNone, s.cbErr, s.stopErr, s.startErr))

  observation obsStartupCrashAbortsWithoutCB =
    s.coord == GDone and not(s.cbInvoked) and deps.exists(i => s.members.get(i).entered)

  observation obsEarlyExitAbortsStart =
    s.coord == GDone and
    not(s.cbInvoked) and
    deps.exists(i =>
      i < s.nextStart and not(s.members.get(i).entered) and s.members.get(i).err == ErrFail
    )

  observation obsRunningCrashCancelsCB =
    s.coord == GInCB and s.fgCanceled and deps.exists(i => s.members.get(i).stage == DWaitCB)

  observation obsForceStopDuringUnwind =
    s.coord == GStopping and
    s.parentCanceled and
    deps.exists(i => s.members.get(i).entered and s.members.get(i).bgCanceled)

  observation obsHappyReturn =
    s.coord == GDone and s.cbInvoked and not(s.fgCanceled) and s.resultErr == ErrNone

  val invAll: bool = all {
    invNoCallbackOnStartFail,
    invAllStoppedOnReturn,
    invCallbackUnwindsBeforeDepStop,
    invSequentialLifoOrder,
    invErrorPrecedence,
  }
}
