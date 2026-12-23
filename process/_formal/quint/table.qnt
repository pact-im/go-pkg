/// Fine-grained concurrency model of `process.Table[K, T]` and `Entry[T]`.
/// Models global phases, per-key context-cancelable exclusive locks, per-run
/// atomic draining leases, deadlock-free `OnExit` watchers, and shutdown
/// draining where in-flight operations finish while queued callers get `ErrClosed`.
module table {
  import common.* from "./common"
  import tableTypes.* from "./table_types"

  const KEYS: Set[Key]
  const THREADS: Set[ThreadId]
  const MAX_GEN: int

  var s: State

  action init = {
    s' = {
      phase: PhaseIdle,
      activeOps: 0,
      nextGen: 1,
      slots: Map(),
      runs: Map(),
      watchers: Map(),
      threads: THREADS.mapBy(_ => TIdle),
      onExitCount: Map(),
    }
  }

  // ---- Global Table.Run lifecycle ----

  action runOpen = all {
    s.phase == PhaseIdle,
    s' = { ...s, phase: PhaseOpen },
  }

  action runBeginClose = all {
    s.phase == PhaseOpen,
    s' = { ...s, phase: PhaseClosing },
  }

  action shutdownStopSlot(k: Key): bool = {
    val sl = getSlot(s.slots, k)
    all {
      s.phase == PhaseClosing,
      s.activeOps == 0,
      s.slots.keys().contains(k),
      sl.state == ERunning,
      match sl.runGen {
        | NoGen => all { false, s' = s }
        | SomeGen(g) =>
            s' = {
              ...s,
              runs: s.runs.set(g, stopRunExplicit(s.runs.get(g))),
              slots: putOrGC(s.slots, k, clearSlot(sl, EAbsent)),
            }
      },
    }
  }

  action shutdownClearStopped(k: Key): bool = {
    val sl = getSlot(s.slots, k)
    all {
      s.phase == PhaseClosing,
      s.activeOps == 0,
      s.slots.keys().contains(k),
      sl.state == EStopped,
      s' = {
        ...s,
        slots: putOrGC(s.slots, k, clearSlot(sl, EAbsent)),
      },
    }
  }

  action runFinishClose = all {
    s.phase == PhaseClosing,
    s.activeOps == 0,
    s.slots.keys().forall(k => s.slots.get(k).state == EAbsent and s.slots.get(k).refs == 0),
    s.watchers.keys().forall(g => s.watchers.get(g) == WDone),
    s' = { ...s, phase: PhaseIdle, slots: Map() },
  }

  // ---- Per-key Edit / EditResult lock acquisition & release ----

  action editEnterWait(tid: ThreadId, k: Key): bool = {
    val sl = getSlot(s.slots, k)
    all {
      s.threads.get(tid) == TIdle,
      s.phase == PhaseOpen,
      s' = {
        ...s,
        slots: s.slots.put(k, { ...sl, refs: sl.refs + 1 }),
        threads: s.threads.set(tid, TWaitLock({ key: k })),
      },
    }
  }

  action editAcquireOk(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TWaitLock(w) => {
          val sl = s.slots.get(w.key)
          all {
            s.phase == PhaseOpen,
            sl.lockedBy == NoThread,
            s' = {
              ...s,
              activeOps: s.activeOps + 1,
              slots: s.slots.set(w.key, { ...sl, lockedBy: SomeThread(tid) }),
              threads: s.threads.set(tid, TInEdit({ key: w.key })),
            },
          }
        }
      | _ => all { false, s' = s }
    }

  action editWaitAbort(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TWaitLock(w) => {
          val sl = s.slots.get(w.key)
          s' = {
            ...s,
            slots: putOrGC(s.slots, w.key, { ...sl, refs: sl.refs - 1 }),
            threads: s.threads.set(tid, TIdle),
          }
        }
      | _ => all { false, s' = s }
    }

  action editRelease(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TInEdit(e) => {
          val sl = s.slots.get(e.key)
          s' = {
            ...s,
            activeOps: s.activeOps - 1,
            slots: putOrGC(s.slots, e.key, { ...sl, lockedBy: NoThread, refs: sl.refs - 1 }),
            threads: s.threads.set(tid, TIdle),
          }
        }
      | _ => all { false, s' = s }
    }

  // ---- Entry transitions inside Edit / EditResult ----

  action entryPutStopped(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TInEdit(e) => {
          val sl = s.slots.get(e.key)
          all {
            sl.state == EAbsent,
            s' = { ...s, slots: s.slots.set(e.key, { ...sl, state: EStopped }) },
          }
        }
      | _ => all { false, s' = s }
    }

  action entryStartBegin(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TInEdit(e) => {
          val sl = s.slots.get(e.key)
          val g = s.nextGen
          all {
            g <= MAX_GEN,
            sl.state == EAbsent or sl.state == EStopped,
            val nextSl = { ...sl, state: EStarting, prevState: sl.state, runGen: SomeGen(g), hasInst: true }
            s' = {
              ...s,
              nextGen: g + 1,
              slots: s.slots.set(e.key, nextSl),
              runs: s.runs.put(g, newRun(e.key)),
              onExitCount: s.onExitCount.put(g, 0),
              threads: s.threads.set(tid, TStarting({ key: e.key, gen: g })),
            },
          }
        }
      | _ => all { false, s' = s }
    }

  action entryStartOk(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TStarting(st) => {
          val sl = s.slots.get(st.key)
          s' = {
            ...s,
            slots: s.slots.set(st.key, { ...sl, state: ERunning }),
            watchers: s.watchers.put(st.gen, WWaitingProc),
            threads: s.threads.set(tid, TInEdit({ key: st.key })),
          }
        }
      | _ => all { false, s' = s }
    }

  action entryStartFail(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TStarting(st) => {
          val sl = s.slots.get(st.key)
          s' = {
            ...s,
            slots: s.slots.set(st.key, clearSlot(sl, sl.prevState)),
            runs: s.runs.set(st.gen, stopRunExplicit(s.runs.get(st.gen))),
            threads: s.threads.set(tid, TInEdit({ key: st.key })),
          }
        }
      | _ => all { false, s' = s }
    }

  action entryStopBegin(tid: ThreadId, remove: bool): bool =
    match s.threads.get(tid) {
      | TInEdit(e) => {
          val sl = s.slots.get(e.key)
          all {
            sl.state == ERunning,
            match sl.runGen {
              | NoGen => all { false, s' = s }
              | SomeGen(g) => {
                  val r = s.runs.get(g)
                  s' = {
                    ...s,
                    slots: s.slots.set(e.key, { ...sl, state: EStopping }),
                    runs: s.runs.set(g, { ...r, draining: true, explicitStop: true }),
                    threads: s.threads.set(tid, TDraining({ key: e.key, gen: g, remove: remove })),
                  }
                }
            },
          }
        }
      | _ => all { false, s' = s }
    }

  action entryDrainDone(tid: ThreadId, timedOut: bool): bool =
    match s.threads.get(tid) {
      | TDraining(d) => all {
          timedOut or s.runs.get(d.gen).leases == 0,
          s' = {
            ...s,
            threads: s.threads.set(tid, TStoppingProc({ key: d.key, gen: d.gen, remove: d.remove })),
          },
        }
      | _ => all { false, s' = s }
    }

  action entryStopFinish(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TStoppingProc(sp) => {
          val sl = s.slots.get(sp.key)
          val r = s.runs.get(sp.gen)
          val targetState = if (sp.remove) EAbsent else EStopped
          s' = {
            ...s,
            runs: s.runs.set(sp.gen, { ...r, alive: false }),
            slots: s.slots.set(sp.key, clearSlot(sl, targetState)),
            threads: s.threads.set(tid, TInEdit({ key: sp.key })),
          }
        }
      | _ => all { false, s' = s }
    }

  action entryRemoveStopped(tid: ThreadId): bool =
    match s.threads.get(tid) {
      | TInEdit(e) => {
          val sl = s.slots.get(e.key)
          all {
            sl.state == EStopped,
            s' = { ...s, slots: s.slots.set(e.key, { ...sl, state: EAbsent }) },
          }
        }
      | _ => all { false, s' = s }
    }

  // ---- Lock-free Acquire / Release (per-run isolated atomic leases) ----

  action acquireLease(k: Key): bool = {
    val sl = getSlot(s.slots, k)
    all {
      s.phase == PhaseOpen,
      s.slots.keys().contains(k),
      sl.state == ERunning,
      match sl.runGen {
        | NoGen => all { false, s' = s }
        | SomeGen(g) => {
            val r = s.runs.get(g)
            all {
              not(r.draining),
              r.leases < 2,
              s' = { ...s, runs: s.runs.set(g, { ...r, leases: r.leases + 1 }) },
            }
          }
      },
    }
  }

  action releaseLease(g: RunGen): bool = all {
    s.runs.keys().contains(g),
    s.runs.get(g).leases > 0,
    val r = s.runs.get(g)
    s' = { ...s, runs: s.runs.set(g, { ...r, leases: r.leases - 1 }) },
  }

  // ---- Self-exit & OnExit watcher ----

  action procSelfExit(g: RunGen): bool = all {
    s.runs.keys().contains(g),
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WWaitingProc,
    s.runs.get(g).alive,
    val r = s.runs.get(g)
    s' = { ...s, runs: s.runs.set(g, { ...r, alive: false }) },
  }

  action watcherWakeSkip(g: RunGen): bool = all {
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WWaitingProc,
    not(s.runs.get(g).alive),
    val r = s.runs.get(g)
    val sl = getSlot(s.slots, r.key)
    all {
      not(isSlotLiveForRun(s.phase, sl, g)),
      s' = { ...s, watchers: s.watchers.set(g, WDone) },
    },
  }

  action watcherWakeClaim(g: RunGen): bool = all {
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WWaitingProc,
    not(s.runs.get(g).alive),
    val r = s.runs.get(g)
    val sl = getSlot(s.slots, r.key)
    all {
      isSlotLiveForRun(s.phase, sl, g),
      s' = {
        ...s,
        slots: s.slots.set(r.key, { ...sl, refs: sl.refs + 1 }),
        watchers: s.watchers.set(g, WWaitLock),
      },
    },
  }

  action watcherAcquireLock(g: RunGen): bool = all {
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WWaitLock,
    val r = s.runs.get(g)
    val sl = s.slots.get(r.key)
    all {
      sl.lockedBy == NoThread,
      if (isSlotLiveForRun(s.phase, sl, g)) {
        s' = {
          ...s,
          activeOps: s.activeOps + 1,
          runs: s.runs.set(g, { ...r, draining: true }),
          slots: s.slots.set(r.key, { ...clearSlot(sl, EStopped), lockedBy: SomeThread(-g) }),
          onExitCount: s.onExitCount.set(g, s.onExitCount.get(g) + 1),
          watchers: s.watchers.set(g, WInOnExit),
        }
      } else {
        s' = {
          ...s,
          slots: putOrGC(s.slots, r.key, { ...sl, refs: sl.refs - 1 }),
          watchers: s.watchers.set(g, WDone),
        }
      },
    },
  }

  action watcherAbortClose(g: RunGen): bool = all {
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WWaitLock,
    s.phase == PhaseClosing,
    val r = s.runs.get(g)
    val sl = s.slots.get(r.key)
    s' = {
      ...s,
      slots: putOrGC(s.slots, r.key, { ...sl, refs: sl.refs - 1 }),
      watchers: s.watchers.set(g, WDone),
    },
  }

  action watcherFinishOnExit(g: RunGen, remove: bool): bool = all {
    s.watchers.keys().contains(g),
    s.watchers.get(g) == WInOnExit,
    val r = s.runs.get(g)
    val sl = s.slots.get(r.key)
    val nextState = if (remove) EAbsent else sl.state
    val nextSl = { ...sl, state: nextState, lockedBy: NoThread, refs: sl.refs - 1 }
    s' = {
      ...s,
      activeOps: s.activeOps - 1,
      slots: putOrGC(s.slots, r.key, nextSl),
      watchers: s.watchers.set(g, WDone),
    },
  }

  action step = any {
    runOpen,
    runBeginClose,
    runFinishClose,
    nondet k = KEYS.oneOf()
    any {
      shutdownStopSlot(k),
      shutdownClearStopped(k),
      acquireLease(k),
    },
    nondet tid = THREADS.oneOf()
    any {
      nondet k = KEYS.oneOf()
      editEnterWait(tid, k),
      editAcquireOk(tid),
      editWaitAbort(tid),
      editRelease(tid),
      entryPutStopped(tid),
      entryStartBegin(tid),
      entryStartOk(tid),
      entryStartFail(tid),
      nondet rem = Set(false, true).oneOf()
      entryStopBegin(tid, rem),
      nondet timedOut = Set(false, true).oneOf()
      entryDrainDone(tid, timedOut),
      entryStopFinish(tid),
      entryRemoveStopped(tid),
    },
    nondet g = s.runs.keys().oneOf()
    any {
      releaseLease(g),
      procSelfExit(g),
      watcherWakeSkip(g),
      watcherWakeClaim(g),
      watcherAcquireLock(g),
      watcherAbortClose(g),
      nondet rem = Set(false, true).oneOf()
      watcherFinishOnExit(g, rem),
    },
  }

  invariant invAtMostOneAlivePerKey =
    KEYS.forall(k =>
      s.runs.keys().filter(g => s.runs.get(g).key == k and s.runs.get(g).alive).size() <= 1
    )

  invariant invStoppedAndAbsentDropInst =
    s.slots.keys().forall(k => {
      val sl = s.slots.get(k)
      (sl.state == EAbsent or sl.state == EStopped) implies (not(sl.hasInst) and sl.runGen == NoGen)
    })

  invariant invActiveSlotHasRun =
    s.slots.keys().forall(k => {
      val sl = s.slots.get(k)
      (sl.state == EStarting or sl.state == ERunning or sl.state == EStopping) implies
        match sl.runGen {
          | NoGen => false
          | SomeGen(g) => s.runs.keys().contains(g) and s.runs.get(g).key == k and sl.hasInst
        }
    })

  invariant invNoGhostSlots =
    s.slots.keys().forall(k => (s.slots.get(k).state == EAbsent) implies (s.slots.get(k).refs > 0))

  invariant invIdleIsClean =
    (s.phase == PhaseIdle) implies (
      s.slots.keys().size() == 0 and
      s.activeOps == 0 and
      s.runs.keys().forall(g => not(s.runs.get(g).alive))
    )

  invariant invOnExitExact =
    s.runs.keys().forall(g =>
      s.onExitCount.get(g) <= 1 and
      (s.runs.get(g).explicitStop implies s.onExitCount.get(g) == 0)
    )

  invariant invLeasesNonNeg =
    s.runs.keys().forall(g => s.runs.get(g).leases >= 0)

  invariant invRunningNotDraining =
    s.slots.keys().forall(k => {
      val sl = s.slots.get(k)
      (sl.state == ERunning) implies match sl.runGen {
        | NoGen => false
        | SomeGen(g) => not(s.runs.get(g).draining)
      }
    })

  observation obsSelfExitOnExit =
    s.runs.keys().exists(g => s.onExitCount.get(g) == 1 and s.watchers.get(g) == WDone)

  observation obsOnExitWithActiveLease =
    s.watchers.keys().exists(g => s.watchers.get(g) == WInOnExit and s.runs.get(g).leases > 0)

  observation obsDrainingWithLeases =
    s.runs.keys().exists(g => s.runs.get(g).draining and s.runs.get(g).leases > 0)

  observation obsLeaseReleasedAfterDrain =
    s.runs.keys().exists(g =>
      s.runs.get(g).draining and not(s.runs.get(g).alive) and s.runs.get(g).leases == 0
    ) and s.phase == PhaseOpen

  observation obsWatcherAbortClose =
    s.phase == PhaseClosing and
    s.activeOps > 0 and
    s.watchers.keys().exists(g =>
      s.watchers.get(g) == WDone and
      not(s.runs.get(g).explicitStop) and
      s.onExitCount.get(g) == 0 and
      s.slots.keys().contains(s.runs.get(g).key) and
      s.slots.get(s.runs.get(g).key).lockedBy != NoThread
    )

  observation obsClosingWithActiveEdit =
    s.phase == PhaseClosing and s.activeOps > 0

  observation obsRestartedGeneration =
    s.nextGen >= 3

  val invAll: bool = all {
    invAtMostOneAlivePerKey,
    invStoppedAndAbsentDropInst,
    invActiveSlotHasRun,
    invNoGhostSlots,
    invIdleIsClean,
    invOnExitExact,
    invLeasesNonNeg,
    invRunningNotDraining,
  }
}
