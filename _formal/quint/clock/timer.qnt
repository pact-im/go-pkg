/// Models `clock.eventTimer` over an adversarial single-method scheduler.
/// Because `Schedule` and `Stop` execute outside the timer mutex, callbacks can
/// fire before installation completes or after a newer `Reset`/`Stop` has already
/// bumped the generation counter; a two-state abstract spec tracks linearizability.
module timer {
  import common.* from "../common"
  import clockCommon.* from "./common"

  const MAX_SEQ: int
  const THREADS: Set[ThreadId]

  type AbsState =
    | AbsStopped
    | AbsArmed

  type ChanVal =
    | ChEmpty
    | ChFull({ gen: Gen, ts: int })

  type EventRec = {
    gen: Gen,
    state: EventState,
    callbackPending: bool,
  }

  type State = {
    seq: Gen,
    pending: bool,
    installedE: OptEid,
    ch: ChanVal,
    nextEid: EventId,
    events: EventId -> EventRec,
    threads: ThreadId -> ThreadOp,
    absState: AbsState,
  }

  var s: State

  pure def absOfImpl(st: State): AbsState =
    if (st.pending or st.ch != ChEmpty) AbsArmed else AbsStopped

  pure def stopEvent(evs: EventId -> EventRec, eid: EventId): EventId -> EventRec = {
    val ev = evs.get(eid)
    evs.set(eid, { ...ev, state: stopEventState(ev.state) })
  }

  action init = {
    s' = {
      seq: 0,
      pending: false,
      installedE: NoEid,
      ch: ChEmpty,
      nextEid: 1,
      events: Map(),
      threads: THREADS.mapBy(_ => Idle),
      absState: AbsStopped,
    }
  }

  action resetStart(tid: ThreadId): bool = all {
    s.threads.get(tid) == Idle,
    s.seq < MAX_SEQ,
    val newSeq = s.seq + 1
    val nextOp = match s.installedE {
      | SomeEid(oldE) => ResetCancelOld({ gen: newSeq, oldE: oldE })
      | NoEid => ResetSchedule({ gen: newSeq })
    }
    s' = {
      ...s,
      seq: newSeq,
      pending: true,
      installedE: NoEid,
      ch: ChEmpty,
      absState: AbsArmed,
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
              state: EvActive,
              callbackPending: false,
            }),
            threads: s.threads.set(tid, ResetInstall({ gen: r.gen, eid: eid })),
          }
      | _ => all { false, s' = s }
    }

  // If the generation moved or the timer already fired before installation, the
  // caller must stop its newly scheduled event outside the lock to prevent leaks.
  action resetInstall(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | ResetInstall(r) =>
          if (s.seq == r.gen and s.pending) {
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
    s.seq < MAX_SEQ,
    val nextOp = match s.installedE {
      | SomeEid(oldE) => StopCancelOld({ oldE: oldE })
      | NoEid => Idle
    }
    s' = {
      ...s,
      seq: s.seq + 1,
      pending: false,
      installedE: NoEid,
      ch: ChEmpty,
      absState: AbsStopped,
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
        events: s.events.set(eid, { ...ev, state: EvFired, callbackPending: true }),
      },
    },
  }

  action fireCommit(eid: EventId): bool = all {
    eid.in(s.events.keys()),
    val ev = s.events.get(eid)
    val evs = s.events.set(eid, { ...ev, callbackPending: false })
    all {
      ev.callbackPending,
      if (s.seq == ev.gen and s.pending) {
        s' = {
          ...s,
          pending: false,
          installedE: NoEid,
          ch: ChFull({ gen: ev.gen, ts: ev.gen }),
          events: evs,
        }
      } else {
        s' = { ...s, events: evs }
      },
    },
  }

  action recv: bool =
    match s.ch {
      | ChFull(_) => s' = { ...s, ch: ChEmpty, absState: AbsStopped }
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
      fireCommit(eid),
    },
    recv,
  }

  invariant invRefinement =
    absOfImpl(s) == s.absState

  invariant invNoStaleChan = match s.ch {
    | ChEmpty => true
    | ChFull(v) => v.gen == s.seq and not(s.pending) and s.absState == AbsArmed
  }

  invariant invPendingEmpty =
    s.pending implies (s.ch == ChEmpty)

  invariant invInstalledValid = match s.installedE {
    | NoEid => true
    | SomeEid(eid) =>
        eid.in(s.events.keys()) and s.pending and s.events.get(eid).gen == s.seq
  }

  invariant invNoLeakedEventsWhenStopped =
    (THREADS.forall(t => s.threads.get(t) == Idle) and s.absState == AbsStopped)
      implies
    s.events.keys().forall(eid => s.events.get(eid).state != EvActive)

  invariant invNoLeakedOldEvents =
    THREADS.forall(t => s.threads.get(t) == Idle)
      implies
    s.events.keys().forall(eid =>
      (s.events.get(eid).state == EvActive) implies
        (s.pending and s.events.get(eid).gen == s.seq)
    )

  observation obsFiredAndBuffered =
    s.ch != ChEmpty and s.absState == AbsArmed

  observation obsFireBeforeInstall =
    THREADS.exists(t => match s.threads.get(t) {
      | ResetCancelNew(_) => true
      | _ => false
    })

  observation obsConcurrentStopAndReset =
    THREADS.exists(t1 => match s.threads.get(t1) {
      | StopCancelOld(_) => true
      | _ => false
    }) and THREADS.exists(t2 => match s.threads.get(t2) {
      | ResetSchedule(_) => true
      | ResetInstall(_) => true
      | _ => false
    })

  observation obsStopCanceledActive =
    s.absState == AbsStopped and
    THREADS.forall(t => s.threads.get(t) == Idle) and
    s.events.keys().exists(eid =>
      s.events.get(eid).state == EvStopped and s.events.get(eid).gen == s.seq - 1
    )

  val invAll: bool = all {
    invRefinement,
    invNoStaleChan,
    invPendingEmpty,
    invInstalledValid,
    invNoLeakedEventsWhenStopped,
    invNoLeakedOldEvents,
  }
}
