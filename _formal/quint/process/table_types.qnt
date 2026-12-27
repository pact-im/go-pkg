/// Core state records and pure slot/run helpers for the keyed process table,
/// including ghost-slot garbage collection when a slot is absent and unreferenced.
module tableTypes {
  import common.* from "../common"
  import rundownCore.* from "./rundown"

  type Key = int
  type RunGen = int

  type TablePhase =
    | PhaseIdle
    | PhaseOpen
    | PhaseClosing

  type EntryState =
    | EAbsent
    | EStopped
    | EStarting
    | ERunning
    | EStopping

  type OptGen =
    | NoGen
    | SomeGen(RunGen)

  // Positive ThreadIds represent Edit callers; negative IDs (-g) represent the
  // OnExit watcher for generation g holding the same per-key exclusive lock.
  type OptThread =
    | NoThread
    | SomeThread(ThreadId)

  type RunRec = {
    key: Key,
    alive: bool,
    rundown: Rundown,
    explicitStop: bool,
  }

  type SlotRec = {
    state: EntryState,
    prevState: EntryState,
    runGen: OptGen,
    hasInst: bool,
    lockedBy: OptThread,
    refs: int,
  }

  type ThreadOp =
    | TIdle
    | TWaitLock({ key: Key })
    | TInEdit({ key: Key })
    | TStarting({ key: Key, gen: RunGen })
    | TDraining({ key: Key, gen: RunGen, remove: bool })
    | TStoppingProc({ key: Key, gen: RunGen, remove: bool })

  type WatcherStage =
    | WWaitingProc
    | WWaitLock
    | WInOnExit
    | WDone

  type State = {
    phase: TablePhase,
    activeOps: int,
    nextGen: RunGen,
    slots: Key -> SlotRec,
    runs: RunGen -> RunRec,
    watchers: RunGen -> WatcherStage,
    threads: ThreadId -> ThreadOp,
    onExitCount: RunGen -> int,
  }

  pure def emptySlot: SlotRec = {
    state: EAbsent,
    prevState: EAbsent,
    runGen: NoGen,
    hasInst: false,
    lockedBy: NoThread,
    refs: 0,
  }

  pure def getSlot(slots: Key -> SlotRec, k: Key): SlotRec =
    if (slots.keys().contains(k)) slots.get(k) else emptySlot

  pure def putOrGC(slots: Key -> SlotRec, k: Key, sl: SlotRec): Key -> SlotRec =
    if (sl.refs == 0 and sl.state == EAbsent) {
      mapRemove(slots, k)
    } else {
      slots.put(k, sl)
    }

  pure def clearSlot(sl: SlotRec, nextState: EntryState): SlotRec =
    { ...sl, state: nextState, runGen: NoGen, hasInst: false }

  pure def isSlotLiveForRun(phase: TablePhase, sl: SlotRec, g: RunGen): bool =
    phase == PhaseOpen and sl.runGen == SomeGen(g) and sl.state == ERunning

  pure def newRun(k: Key): RunRec = {
    key: k,
    alive: true,
    rundown: rundownInit,
    explicitStop: false,
  }

  pure def stopRunExplicit(r: RunRec): RunRec =
    { ...r, alive: false, rundown: rundownClose(r.rundown), explicitStop: true }
}
