/// Models zero-goroutine `clock.eventTicker` over an adversarial scheduler.
/// Each firing tick reserves and schedules `step + 1` before delivering `step`,
/// so out-of-order or superseded scheduler callbacks are dropped without
/// reordering ticks or leaking scheduled events after `Stop`/`Reset`.
module ticker {
  import common.* from "../common"
  import clockCommon.* from "./common"

  const MAX_GEN: int
  const MAX_TICK_STEP: int
  const THREADS: Set[ThreadId]

  type Step = int

  type AbsState =
    | AbsStopped
    | AbsRunning

  type ChanVal =
    | ChEmpty
    | ChFull({ gen: Gen, step: Step, ts: int })

  type TickStage =
    | TickNone
    | TickPending
    | TickNeedSchedule({ nextStep: Step })
    | TickNeedCommit({ nextStep: Step, nextEid: EventId })
    | TickCancelNew({ nextEid: EventId })
    | TickDone

  type EventRec = {
    gen: Gen,
    step: Step,
    state: EventState,
    tickStage: TickStage,
  }

  type State = {
    gen: Gen,
    stepNum: Step,
    installedE: OptEid,
    ch: ChanVal,
    nextEid: EventId,
    events: EventId -> EventRec,
    threads: ThreadId -> ThreadOp,
    absState: AbsState,
    lastRecvStep: Step,
  }

  var s: State

  pure def absOfImpl(st: State): AbsState =
    if (st.stepNum > 0) AbsRunning else AbsStopped

  pure def isTickIdle(st: TickStage): bool =
    st == TickNone or st == TickDone

  pure def isQuiescent(st: State): bool =
    THREADS.forall(t => st.threads.get(t) == Idle) and
    st.events.keys().forall(eid => isTickIdle(st.events.get(eid).tickStage))

  pure def stopEvent(evs: EventId -> EventRec, eid: EventId): EventId -> EventRec = {
    val ev = evs.get(eid)
    evs.set(eid, { ...ev, state: stopEventState(ev.state) })
  }

  action init = {
    s' = {
      gen: 0,
      stepNum: 0,
      installedE: NoEid,
      ch: ChEmpty,
      nextEid: 1,
      events: Map(),
      threads: THREADS.mapBy(_ => Idle),
      absState: AbsStopped,
      lastRecvStep: 0,
    }
  }

  action resetStart(tid: ThreadId): bool = all {
    s.threads.get(tid) == Idle,
    s.gen < MAX_GEN,
    val newGen = s.gen + 1
    val nextOp = match s.installedE {
      | SomeEid(oldE) => ResetCancelOld({ gen: newGen, oldE: oldE })
      | NoEid => ResetSchedule({ gen: newGen })
    }
    s' = {
      ...s,
      gen: newGen,
      stepNum: 1,
      installedE: NoEid,
      ch: ChEmpty,
      absState: AbsRunning,
      lastRecvStep: 0,
      threads: s.threads.set(tid, nextOp),
    },
  }

  action resetCancelOld(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | ResetCancelOld(r) =>
          s' = {
            ...s,
            events: stopEvent(s.events, r.oldE),
            threads: s.threads.set(tid, ResetSchedule({ gen: r.gen })),
          }
      | _ => all { false, s' = s }
    }

  action resetSchedule(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | ResetSchedule(r) =>
          val eid = s.nextEid
          s' = {
            ...s,
            nextEid: eid + 1,
            events: s.events.put(eid, {
              gen: r.gen,
              step: 1,
              state: EvActive,
              tickStage: TickNone,
            }),
            threads: s.threads.set(tid, ResetInstall({ gen: r.gen, eid: eid })),
          }
      | _ => all { false, s' = s }
    }

  action resetInstall(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | ResetInstall(r) =>
          if (s.gen == r.gen and s.stepNum == 1) {
            s' = {
              ...s,
              installedE: SomeEid(r.eid),
              threads: s.threads.set(tid, Idle),
            }
          } else {
            s' = {
              ...s,
              threads: s.threads.set(tid, ResetCancelNew({ eid: r.eid })),
            }
          }
      | _ => all { false, s' = s }
    }

  action resetCancelNew(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | ResetCancelNew(r) =>
          s' = {
            ...s,
            events: stopEvent(s.events, r.eid),
            threads: s.threads.set(tid, Idle),
          }
      | _ => all { false, s' = s }
    }

  action stopStart(tid: ThreadId): bool = all {
    s.threads.get(tid) == Idle,
    s.gen < MAX_GEN,
    val nextOp = match s.installedE {
      | SomeEid(oldE) => StopCancelOld({ oldE: oldE })
      | NoEid => Idle
    }
    s' = {
      ...s,
      gen: s.gen + 1,
      stepNum: 0,
      installedE: NoEid,
      ch: ChEmpty,
      absState: AbsStopped,
      lastRecvStep: 0,
      threads: s.threads.set(tid, nextOp),
    },
  }

  action stopCancelOld(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | StopCancelOld(r) =>
          s' = {
            ...s,
            events: stopEvent(s.events, r.oldE),
            threads: s.threads.set(tid, Idle),
          }
      | _ => all { false, s' = s }
    }

  action schedExpire(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    all {
      ev.state == EvActive,
      s' = {
        ...s,
        events: s.events.set(eid, { ...ev, state: EvFired, tickStage: TickPending }),
      },
    },
  }

  // Claims the next step number under the lock before releasing it to schedule.
  action tickBegin(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    all {
      ev.tickStage == TickPending,
      if (s.gen == ev.gen and s.stepNum == ev.step) all {
        ev.step < MAX_TICK_STEP,
        val nextStep = ev.step + 1
        s' = {
          ...s,
          stepNum: nextStep,
          installedE: NoEid,
          events: s.events.set(eid, {
            ...ev,
            tickStage: TickNeedSchedule({ nextStep: nextStep }),
          }),
        },
      } else {
        s' = { ...s, events: s.events.set(eid, { ...ev, tickStage: TickDone }) }
      },
    },
  }

  action tickSchedule(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    match ev.tickStage {
      | TickNeedSchedule(r) =>
          val newEid = s.nextEid
          val nextEvents = s.events
            .set(eid, {
              ...ev,
              tickStage: TickNeedCommit({ nextStep: r.nextStep, nextEid: newEid }),
            })
            .put(newEid, {
              gen: ev.gen,
              step: r.nextStep,
              state: EvActive,
              tickStage: TickNone,
            })
          s' = { ...s, nextEid: newEid + 1, events: nextEvents }
      | _ => all { false, s' = s }
    }
  }

  // Installs the follow-up event and delivers the current tick only if no
  // newer tick, Reset, or Stop has advanced (gen, stepNum) in the meantime.
  action tickCommit(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    match ev.tickStage {
      | TickNeedCommit(r) =>
          if (s.gen == ev.gen and s.stepNum == r.nextStep) {
            val nextCh =
              if (s.ch == ChEmpty) ChFull({ gen: ev.gen, step: ev.step, ts: ev.step })
              else s.ch
            s' = {
              ...s,
              installedE: SomeEid(r.nextEid),
              ch: nextCh,
              events: s.events.set(eid, { ...ev, tickStage: TickDone }),
            }
          } else {
            s' = {
              ...s,
              events: s.events.set(eid, {
                ...ev,
                tickStage: TickCancelNew({ nextEid: r.nextEid }),
              }),
            }
          }
      | _ => all { false, s' = s }
    }
  }

  action tickCancelNew(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    match ev.tickStage {
      | TickCancelNew(r) =>
          s' = {
            ...s,
            events: stopEvent(s.events, r.nextEid).set(eid, { ...ev, tickStage: TickDone }),
          }
      | _ => all { false, s' = s }
    }
  }

  action recv: bool =
    match s.ch {
      | ChFull(v) => s' = { ...s, ch: ChEmpty, lastRecvStep: v.step }
      | ChEmpty => all { false, s' = s }
    }

  action step = any {
    nondet tid = THREADS.oneOf()
    any {
      resetStart(tid),
      resetCancelOld(tid),
      resetSchedule(tid),
      resetInstall(tid),
      resetCancelNew(tid),
      stopStart(tid),
      stopCancelOld(tid),
    },
    nondet eid = s.events.keys().oneOf()
    any {
      schedExpire(eid),
      tickBegin(eid),
      tickSchedule(eid),
      tickCommit(eid),
      tickCancelNew(eid),
    },
    recv,
  }

  invariant invRefinement =
    absOfImpl(s) == s.absState

  invariant invChanValid = match s.ch {
    | ChEmpty => true
    | ChFull(v) =>
        s.absState == AbsRunning and
        v.gen == s.gen and
        s.stepNum > v.step and
        v.step > s.lastRecvStep
  }

  invariant invInstalledValid = match s.installedE {
    | NoEid => true
    | SomeEid(eid) =>
        eid.in(s.events.keys()) and
        s.stepNum > 0 and
        s.events.get(eid).gen == s.gen and
        s.events.get(eid).step == s.stepNum
  }

  invariant invNoLeakedEventsWhenStopped =
    (isQuiescent(s) and s.absState == AbsStopped)
      implies
    s.events.keys().forall(eid => s.events.get(eid).state != EvActive)

  invariant invNoLeakedOldEventsWhenRunning =
    (isQuiescent(s) and s.absState == AbsRunning)
      implies
    s.events.keys().forall(eid =>
      (s.events.get(eid).state == EvActive) implies (
        s.events.get(eid).gen == s.gen and s.events.get(eid).step == s.stepNum
      )
    )

  invariant invSingleActiveWhenInstalled = match s.installedE {
    | NoEid => true
    | SomeEid(inst) =>
        isQuiescent(s) implies
          s.events.keys().forall(eid =>
            (s.events.get(eid).state == EvActive) implies (eid == inst)
          )
  }

  observation obsMonotonicMultiTick =
    s.lastRecvStep >= 2

  observation obsTickCancelSuperseded =
    s.events.keys().exists(eid => match s.events.get(eid).tickStage {
      | TickCancelNew(_) => true
      | _ => false
    })

  observation obsOvertakenTickDropped =
    s.lastRecvStep >= 2 and s.events.keys().exists(eid =>
      s.events.get(eid).step < s.lastRecvStep and
      match s.events.get(eid).tickStage {
        | TickNeedCommit(_) => true
        | TickCancelNew(_) => true
        | _ => false
      }
    )

  observation obsStopCanceledActive =
    s.absState == AbsStopped and
    isQuiescent(s) and
    s.events.keys().exists(eid => s.events.get(eid).state == EvStopped)

  val invAll: bool = all {
    invRefinement,
    invChanValid,
    invInstalledValid,
    invNoLeakedEventsWhenStopped,
    invNoLeakedOldEventsWhenRunning,
    invSingleActiveWhenInstalled,
  }
}
