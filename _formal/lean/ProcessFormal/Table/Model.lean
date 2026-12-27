import Formal.Common

/-!
Models dynamic keyed process management (`process.Table[K, T]`) over unbounded
keys, caller threads, and run generations, including ghost-slot GC, cancelable
per-key locks, per-generation draining leases, and asynchronous `OnExit` watchers.
-/

namespace ProcessFormal.Table

open Formal.Common

inductive TablePhase where
  | idle
  | open_
  | closing
  deriving DecidableEq

inductive EntryState where
  | absent
  | stopped
  | starting
  | running
  | stopping
  deriving DecidableEq

inductive LockOwner where
  | thread (tid : Nat)
  | watcher (gen : Nat)
  deriving DecidableEq

structure RunRec where
  key : Nat
  alive : Bool
  leases : Nat
  draining : Bool
  explicitStop : Bool
  deriving DecidableEq

structure SlotRec where
  state : EntryState
  prevState : EntryState
  runGen : Option Nat
  hasInst : Bool
  lockedBy : Option LockOwner
  refs : Nat
  deriving DecidableEq

inductive ThreadOp where
  | idle
  | waitLock (key : Nat)
  | inEdit (key : Nat)
  | starting (key gen : Nat)
  | draining (key gen : Nat) (remove : Bool)
  | stoppingProc (key gen : Nat) (remove : Bool)
  deriving DecidableEq

inductive WatcherStage where
  | waitingProc
  | waitLock
  | inOnExit
  | done
  deriving DecidableEq

@[grind]
def emptySlot : SlotRec :=
  { state := .absent, prevState := .absent, runGen := none, hasInst := false, lockedBy := none,
    refs := 0 }

@[grind]
def putOrGC (slots : Nat → Option SlotRec) (k : Nat) (sl : SlotRec) : Nat → Option SlotRec :=
  if sl.refs == 0 && sl.state == .absent then fnSet slots k none else fnSet slots k (some sl)

@[grind]
def ThreadOp.holdsLock : ThreadOp → Option Nat
  | .inEdit k | .starting k _ | .draining k _ _ | .stoppingProc k _ _ => some k
  | _ => none

@[grind]
def WatcherStage.holdsLock : WatcherStage → Bool
  | .inOnExit => true
  | _ => false

@[grind]
def WatcherStage.pastWaiting : WatcherStage → Bool
  | .waitLock | .inOnExit => true
  | _ => false

structure State where
  phase : TablePhase
  activeOps : Nat
  nextGen : Nat
  slots : Nat → Option SlotRec
  runs : Nat → Option RunRec
  watchers : Nat → Option WatcherStage
  threads : Nat → ThreadOp
  onExitCount : Nat → Nat

def init : State :=
  { phase := .idle
    activeOps := 0
    nextGen := 1
    slots := fun _ => none
    runs := fun _ => none
    watchers := fun _ => none
    threads := fun _ => .idle
    onExitCount := fun _ => 0 }

inductive Step : State → State → Prop where
  | runOpen (s : State) (hp : s.phase = .idle) : Step s { s with phase := .open_ }
  | runBeginClose (s : State) (hp : s.phase = .open_) : Step s { s with phase := .closing }
  |
  shutdownStopSlot (s : State) (k g : Nat) (sl : SlotRec) (r : RunRec) (hp : s.phase = .closing)
    (ha : s.activeOps = 0) (hsl : s.slots k = some sl) (hst : sl.state = .running)
    (hrg : sl.runGen = some g) (hr : s.runs g = some r) :
    Step s
      { s with
        runs :=
          fnSet s.runs g
            (some
              { r with
                alive := false, draining := true, explicitStop := true })
        slots :=
          putOrGC s.slots k
            { sl with
              state := .absent, runGen := none, hasInst := false } }
  |
  shutdownClearStopped (s : State) (k : Nat) (sl : SlotRec) (hp : s.phase = .closing)
    (ha : s.activeOps = 0) (hsl : s.slots k = some sl) (hst : sl.state = .stopped) :
    Step s
      { s with
        slots :=
          putOrGC s.slots k
            { sl with
              state := .absent, runGen := none, hasInst := false } }
  |
  runFinishClose (s : State) (hp : s.phase = .closing) (ha : s.activeOps = 0)
    (hslots : ∀ k, s.slots k = none) (hwatch : ∀ g st, s.watchers g = some st → st = .done) :
    Step s { s with phase := .idle }
  |
  editEnterWait (s : State) (tid k : Nat) (ht : s.threads tid = .idle) (hp : s.phase = .open_) :
    Step s
      { s with
        slots :=
          fnSet s.slots k
            (some { (s.slots k).getD emptySlot with refs := ((s.slots k).getD emptySlot).refs + 1 })
        threads := fnSet s.threads tid (.waitLock k) }
  |
  editAcquireOk (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .waitLock k)
    (hp : s.phase = .open_) (hsl : s.slots k = some sl) (hfree : sl.lockedBy = none) :
    Step s
      { s with
        activeOps := s.activeOps + 1
        slots := fnSet s.slots k (some { sl with lockedBy := some (.thread tid) })
        threads := fnSet s.threads tid (.inEdit k) }
  |
  editWaitAbort (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .waitLock k)
    (hsl : s.slots k = some sl) :
    Step s
      { s with
        slots := putOrGC s.slots k { sl with refs := sl.refs - 1 }
        threads := fnSet s.threads tid .idle }
  |
  editRelease (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .inEdit k)
    (hsl : s.slots k = some sl) :
    Step s
      { s with
        activeOps := s.activeOps - 1
        slots :=
          putOrGC s.slots k
            { sl with
              lockedBy := none, refs := sl.refs - 1 }
        threads := fnSet s.threads tid .idle }
  |
  entryPutStopped (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .inEdit k)
    (hsl : s.slots k = some sl) (hst : sl.state = .absent) :
    Step s { s with slots := fnSet s.slots k (some { sl with state := .stopped }) }
  |
  entryStartBegin (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .inEdit k)
    (hsl : s.slots k = some sl) (hst : sl.state = .absent ∨ sl.state = .stopped) :
    Step s
      { s with
        nextGen := s.nextGen + 1
        slots :=
          fnSet s.slots k
            (some
              { sl with
                state := .starting, prevState := sl.state, runGen := some s.nextGen,
                hasInst := true })
        runs :=
          fnSet s.runs s.nextGen
            (some
              { key := k, alive := true, leases := 0, draining := false, explicitStop := false })
        onExitCount := fnSet s.onExitCount s.nextGen 0
        threads := fnSet s.threads tid (.starting k s.nextGen) }
  |
  entryStartOk (s : State) (tid k g : Nat) (sl : SlotRec) (ht : s.threads tid = .starting k g)
    (hsl : s.slots k = some sl) :
    Step s
      { s with
        slots := fnSet s.slots k (some { sl with state := .running })
        watchers := fnSet s.watchers g (some .waitingProc)
        threads := fnSet s.threads tid (.inEdit k) }
  |
  entryStartFail (s : State) (tid k g : Nat) (sl : SlotRec) (r : RunRec)
    (ht : s.threads tid = .starting k g) (hsl : s.slots k = some sl) (hr : s.runs g = some r) :
    Step s
      { s with
        slots :=
          fnSet s.slots k
            (some
              { sl with
                state := sl.prevState, runGen := none, hasInst := false })
        runs :=
          fnSet s.runs g
            (some
              { r with
                alive := false, draining := true, explicitStop := true })
        threads := fnSet s.threads tid (.inEdit k) }
  |
  entryStopBegin (s : State) (tid k g : Nat) (remove : Bool) (sl : SlotRec) (r : RunRec)
    (ht : s.threads tid = .inEdit k) (hsl : s.slots k = some sl) (hst : sl.state = .running)
    (hrg : sl.runGen = some g) (hr : s.runs g = some r) :
    Step s
      { s with
        slots := fnSet s.slots k (some { sl with state := .stopping })
        runs :=
          fnSet s.runs g
            (some
              { r with
                draining := true, explicitStop := true })
        threads := fnSet s.threads tid (.draining k g remove) }
  |
  entryDrainDone (s : State) (tid k g : Nat) (remove timedOut : Bool) (r : RunRec)
    (ht : s.threads tid = .draining k g remove) (hr : s.runs g = some r)
    (hcond : timedOut = true ∨ r.leases = 0) :
    Step s { s with threads := fnSet s.threads tid (.stoppingProc k g remove) }
  |
  entryStopFinish (s : State) (tid k g : Nat) (remove : Bool) (sl : SlotRec) (r : RunRec)
    (ht : s.threads tid = .stoppingProc k g remove) (hsl : s.slots k = some sl)
    (hr : s.runs g = some r) :
    Step s
      { s with
        runs := fnSet s.runs g (some { r with alive := false })
        slots :=
          fnSet s.slots k
            (some
              { sl with
                state := if remove then .absent else .stopped, runGen := none, hasInst := false })
        threads := fnSet s.threads tid (.inEdit k) }
  |
  entryRemoveStopped (s : State) (tid k : Nat) (sl : SlotRec) (ht : s.threads tid = .inEdit k)
    (hsl : s.slots k = some sl) (hst : sl.state = .stopped) :
    Step s { s with slots := fnSet s.slots k (some { sl with state := .absent }) }
  |
  acquireLease (s : State) (k g : Nat) (sl : SlotRec) (r : RunRec) (hp : s.phase = .open_)
    (hsl : s.slots k = some sl) (hst : sl.state = .running) (hrg : sl.runGen = some g)
    (hr : s.runs g = some r) (hnd : r.draining = false) :
    Step s { s with runs := fnSet s.runs g (some { r with leases := r.leases + 1 }) }
  |
  releaseLease (s : State) (g : Nat) (r : RunRec) (hr : s.runs g = some r) (hl : 0 < r.leases) :
    Step s { s with runs := fnSet s.runs g (some { r with leases := r.leases - 1 }) }
  |
  procSelfExit (s : State) (g : Nat) (r : RunRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitingProc) (halive : r.alive = true) :
    Step s { s with runs := fnSet s.runs g (some { r with alive := false }) }
  |
  watcherWakeSkip (s : State) (g : Nat) (r : RunRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitingProc) (hdead : r.alive = false)
    (hskip :
      s.phase ≠ .open_ ∨ ∀ sl, s.slots r.key = some sl → sl.runGen ≠ some g ∨ sl.state ≠ .running) :
    Step s { s with watchers := fnSet s.watchers g (some .done) }
  |
  watcherWakeClaim (s : State) (g : Nat) (r : RunRec) (sl : SlotRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitingProc) (hdead : r.alive = false) (hp : s.phase = .open_)
    (hsl : s.slots r.key = some sl) (hrg : sl.runGen = some g) (hst : sl.state = .running) :
    Step s
      { s with
        slots := fnSet s.slots r.key (some { sl with refs := sl.refs + 1 })
        watchers := fnSet s.watchers g (some .waitLock) }
  |
  watcherAcquireClaim (s : State) (g : Nat) (r : RunRec) (sl : SlotRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitLock) (hsl : s.slots r.key = some sl)
    (hfree : sl.lockedBy = none) (hp : s.phase = .open_) (hrg : sl.runGen = some g)
    (hst : sl.state = .running) :
    Step s
      { s with
        activeOps := s.activeOps + 1
        runs := fnSet s.runs g (some { r with draining := true })
        slots :=
          fnSet s.slots r.key
            (some
              { sl with
                state := .stopped, runGen := none, hasInst := false,
                lockedBy := some (.watcher g) })
        onExitCount := fnSet s.onExitCount g (s.onExitCount g + 1)
        watchers := fnSet s.watchers g (some .inOnExit) }
  |
  watcherAcquireSkip (s : State) (g : Nat) (r : RunRec) (sl : SlotRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitLock) (hsl : s.slots r.key = some sl)
    (hfree : sl.lockedBy = none)
    (hskip : s.phase ≠ .open_ ∨ sl.runGen ≠ some g ∨ sl.state ≠ .running) :
    Step s
      { s with
        slots := putOrGC s.slots r.key { sl with refs := sl.refs - 1 }
        watchers := fnSet s.watchers g (some .done) }
  |
  watcherAbortClose (s : State) (g : Nat) (r : RunRec) (sl : SlotRec) (hr : s.runs g = some r)
    (hw : s.watchers g = some .waitLock) (hp : s.phase = .closing) (hsl : s.slots r.key = some sl) :
    Step s
      { s with
        slots := putOrGC s.slots r.key { sl with refs := sl.refs - 1 }
        watchers := fnSet s.watchers g (some .done) }
  |
  watcherFinishOnExit (s : State) (g : Nat) (remove : Bool) (r : RunRec) (sl : SlotRec)
    (hr : s.runs g = some r) (hw : s.watchers g = some .inOnExit) (hsl : s.slots r.key = some sl) :
    Step s
      { s with
        activeOps := s.activeOps - 1
        slots :=
          putOrGC s.slots r.key
            { sl with
              state := if remove then .absent else sl.state, lockedBy := none, refs := sl.refs - 1 }
        watchers := fnSet s.watchers g (some .done) }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} : Reachable s → Step s s' → Reachable s'

end ProcessFormal.Table
