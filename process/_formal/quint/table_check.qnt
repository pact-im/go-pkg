/// Bounded verification harness, liveness, and unit runs for `table`.
module tableSmall {
  import tableTypes.* from "./table_types"
  import table(KEYS = Set(1), THREADS = Set(1, 2), MAX_GEN = 2).* from "./table"

  action shutdownProgress = any {
    nondet k = KEYS.oneOf()
    any {
      shutdownStopSlot(k),
      shutdownClearStopped(k),
    },
    runFinishClose,
    nondet tid = THREADS.oneOf()
    any {
      editWaitAbort(tid),
      editRelease(tid),
      entryStartOk(tid),
      entryStartFail(tid),
      entryDrainDone(tid, true),
      entryStopFinish(tid),
    },
    nondet g = s.runs.keys().oneOf()
    any {
      watcherWakeSkip(g),
      watcherAbortClose(g),
      watcherAcquireLock(g),
      watcherFinishOnExit(g, false),
    },
  }

  temporal livenessAll =
    shutdownProgress.weakFair(s) implies
      always((s.phase == PhaseClosing) implies eventually(s.phase == PhaseIdle))

  // Restricted subset of table.step focusing on watcherAbortClose so MBT trace
  // generation deterministically reaches a watcher blocked on lock during close.
  action watcherAbortStep = any {
    runOpen,
    nondet tid = Set(1).oneOf()
    any {
      nondet k = KEYS.oneOf() editEnterWait(tid, k),
      editAcquireOk(tid),
      entryStartBegin(tid),
      entryStartOk(tid),
    },
    nondet g = s.runs.keys().oneOf()
    any {
      procSelfExit(g),
      watcherWakeClaim(g),
      watcherAbortClose(g),
    },
    all {
      s.watchers.keys().exists(g => s.watchers.get(g) == WWaitLock),
      runBeginClose,
    },
  }

  run suspendResumeDeleteTest =
    init
      .then(runOpen)
      .then(editEnterWait(1, 1))
      .then(editAcquireOk(1))
      .then(entryStartBegin(1))
      .then(entryStartOk(1))
      .then(acquireLease(1))
      .then(entryStopBegin(1, false))
      .then(releaseLease(1))
      .then(entryDrainDone(1, false))
      .then(entryStopFinish(1))
      .then(entryStartBegin(1))
      .then(entryStartOk(1))
      .then(entryStopBegin(1, true))
      .then(entryDrainDone(1, false))
      .then(entryStopFinish(1))
      .then(editRelease(1))
      .then(watcherWakeSkip(1))
      .then(watcherWakeSkip(2))
      .then(runBeginClose)
      .then(runFinishClose)
      .expect(invAll and s.phase == PhaseIdle)

  run selfExitOnExitTest =
    init
      .then(runOpen)
      .then(editEnterWait(1, 1))
      .then(editAcquireOk(1))
      .then(entryStartBegin(1))
      .then(entryStartOk(1))
      .then(editRelease(1))
      .then(procSelfExit(1))
      .then(watcherWakeClaim(1))
      .then(watcherAcquireLock(1))
      .then(watcherFinishOnExit(1, true))
      .then(runBeginClose)
      .then(runFinishClose)
      .expect(invAll and s.onExitCount.get(1) == 1 and s.slots.keys().size() == 0)

  run leaseTimeoutNoABATest =
    init
      .then(runOpen)
      .then(editEnterWait(1, 1))
      .then(editAcquireOk(1))
      .then(entryStartBegin(1))
      .then(entryStartOk(1))
      .then(acquireLease(1))
      .then(entryStopBegin(1, false))
      .then(entryDrainDone(1, true))
      .then(entryStopFinish(1))
      .then(entryStartBegin(1))
      .then(entryStartOk(1))
      .then(acquireLease(1))
      .then(releaseLease(1))
      .expect(invAll and s.runs.get(1).leases == 0 and s.runs.get(2).leases == 1)
}
