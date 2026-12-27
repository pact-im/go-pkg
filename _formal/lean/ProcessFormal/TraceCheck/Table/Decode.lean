import Formal.ITF
import Formal.TraceCommon
import ProcessFormal.Table.Model

namespace ProcessFormal.TraceCheck.Table

open Lean (Json)
open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Table

inductive Action where
  | runOpen
  | runBeginClose
  | shutdownStopSlot (k : Nat)
  | shutdownClearStopped (k : Nat)
  | runFinishClose
  | editEnterWait (tid k : Nat)
  | editAcquireOk (tid : Nat)
  | editWaitAbort (tid : Nat)
  | editRelease (tid : Nat)
  | entryPutStopped (tid : Nat)
  | entryStartBegin (tid : Nat)
  | entryStartOk (tid : Nat)
  | entryStartFail (tid : Nat)
  | entryStopBegin (tid : Nat) (remove : Bool)
  | entryDrainDone (tid : Nat) (timedOut : Bool)
  | entryStopFinish (tid : Nat)
  | entryRemoveStopped (tid : Nat)
  | acquireLease (k : Nat)
  | releaseLease (g : Nat)
  | procSelfExit (g : Nat)
  | watcherWakeSkip (g : Nat)
  | watcherWakeClaim (g : Nat)
  | watcherAcquireClaim (g : Nat)
  | watcherAcquireSkip (g : Nat)
  | watcherAbortClose (g : Nat)
  | watcherFinishOnExit (g : Nat) (remove : Bool)

def Action.ctorName : Action → String
  | .runOpen => "runOpen"
  | .runBeginClose => "runBeginClose"
  | .shutdownStopSlot _ => "shutdownStopSlot"
  | .shutdownClearStopped _ => "shutdownClearStopped"
  | .runFinishClose => "runFinishClose"
  | .editEnterWait _ _ => "editEnterWait"
  | .editAcquireOk _ => "editAcquireOk"
  | .editWaitAbort _ => "editWaitAbort"
  | .editRelease _ => "editRelease"
  | .entryPutStopped _ => "entryPutStopped"
  | .entryStartBegin _ => "entryStartBegin"
  | .entryStartOk _ => "entryStartOk"
  | .entryStartFail _ => "entryStartFail"
  | .entryStopBegin _ _ => "entryStopBegin"
  | .entryDrainDone _ _ => "entryDrainDone"
  | .entryStopFinish _ => "entryStopFinish"
  | .entryRemoveStopped _ => "entryRemoveStopped"
  | .acquireLease _ => "acquireLease"
  | .releaseLease _ => "releaseLease"
  | .procSelfExit _ => "procSelfExit"
  | .watcherWakeSkip _ => "watcherWakeSkip"
  | .watcherWakeClaim _ => "watcherWakeClaim"
  | .watcherAcquireClaim _ => "watcherAcquireClaim"
  | .watcherAcquireSkip _ => "watcherAcquireSkip"
  | .watcherAbortClose _ => "watcherAbortClose"
  | .watcherFinishOnExit _ _ => "watcherFinishOnExit"

def Action.tidBound : Action → Nat
  | .editEnterWait t _ | .editAcquireOk t | .editWaitAbort t | .editRelease t | .entryPutStopped t |
    .entryStartBegin t | .entryStartOk t | .entryStartFail t | .entryStopBegin t _ |
    .entryDrainDone t _ | .entryStopFinish t | .entryRemoveStopped t => t + 1
  | _ => 0

def Action.keyBound : Action → Nat
  | .editEnterWait _ k => k + 1
  | _ => 0

def requiredConstructors : List String :=
  ["runOpen", "runBeginClose", "shutdownStopSlot", "shutdownClearStopped", "runFinishClose",
    "editEnterWait", "editAcquireOk", "editWaitAbort", "editRelease", "entryPutStopped",
    "entryStartBegin", "entryStartOk", "entryStartFail", "entryStopBegin", "entryDrainDone",
    "entryStopFinish", "entryRemoveStopped", "acquireLease", "releaseLease", "procSelfExit",
    "watcherWakeSkip", "watcherWakeClaim", "watcherAcquireClaim", "watcherAcquireSkip",
    "watcherAbortClose", "watcherFinishOnExit"]

structure Bounds where
  bK : Nat
  bG : Nat
  bT : Nat

def Bounds.join (a b : Bounds) : Bounds :=
  ⟨max a.bK b.bK, max a.bG b.bG, max a.bT b.bT⟩

private def decodePhase : Json → Except String TablePhase :=
  asEnum "TablePhase" [("PhaseIdle", .idle), ("PhaseOpen", .open_), ("PhaseClosing", .closing)]

private def decodeEntryState : Json → Except String EntryState :=
  asEnum "EntryState"
    [("EAbsent", .absent), ("EStopped", .stopped), ("EStarting", .starting), ("ERunning", .running),
      ("EStopping", .stopping)]

private def decodeOptGen (j : Json) : Except String (Option Nat) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "NoGen" =>
    .ok none
  | "SomeGen" =>
    .ok (some (← asNat val))
  | other =>
    .error s!"unknown OptGen '{other}'"

private def decodeLockedBy (j : Json) : Except String (Option LockOwner) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "NoThread" =>
    .ok none
  | "SomeThread" =>
    let n ← asInt val
    if n < 0 then
      .ok (some (.watcher (-n).toNat))
    else
      .ok (some (.thread n.toNat))
  | other =>
    .error s!"unknown OptThread '{other}'"

private def decodeRun (j : Json) : Except String RunRec := do
  let rd ← getField j "rundown"
  .ok { key := ← asNat (← getField j "key")
        alive := ← asBool (← getField j "alive")
        leases := ← asNat (← getField rd "refs")
        draining := ← asBool (← getField rd "closed")
        explicitStop := ← asBool (← getField j "explicitStop") }

private def decodeSlot (j : Json) : Except String SlotRec := do
  .ok { state := ← decodeEntryState (← getField j "state")
        prevState := ← decodeEntryState (← getField j "prevState")
        runGen := ← decodeOptGen (← getField j "runGen")
        hasInst := ← asBool (← getField j "hasInst")
        lockedBy := ← decodeLockedBy (← getField j "lockedBy")
        refs := ← asNat (← getField j "refs") }

private def decodeThread (j : Json) : Except String ThreadOp := do
  let (tag, val) ← asTagVal j
  match tag with
  | "TIdle" =>
    .ok .idle
  | "TWaitLock" =>
    .ok (.waitLock (← asNat (← getField val "key")))
  | "TInEdit" =>
    .ok (.inEdit (← asNat (← getField val "key")))
  | "TStarting" =>
    .ok (.starting (← asNat (← getField val "key")) (← asNat (← getField val "gen")))
  | "TDraining" =>
    .ok
        (.draining (← asNat (← getField val "key")) (← asNat (← getField val "gen"))
          (← asBool (← getField val "remove")))
  | "TStoppingProc" =>
    .ok
        (.stoppingProc (← asNat (← getField val "key")) (← asNat (← getField val "gen"))
          (← asBool (← getField val "remove")))
  | other =>
    .error s!"unknown ThreadOp '{other}'"

private def decodeWatcher : Json → Except String WatcherStage :=
  asEnum "WatcherStage"
    [("WWaitingProc", .waitingProc), ("WWaitLock", .waitLock), ("WInOnExit", .inOnExit),
      ("WDone", .done)]

def decodeState (frame : Json) : Except String (State × Bounds) := do
  let s ← getField frame "tableSmall::table::s"
  let slots ← asMap asNat decodeSlot (← getField s "slots")
  let runs ← asMap asNat decodeRun (← getField s "runs")
  let watchers ← asMap asNat decodeWatcher (← getField s "watchers")
  let threads ← asMap asNat decodeThread (← getField s "threads")
  let onExit ← asMap asNat asNat (← getField s "onExitCount")
  let nextGen ← asNat (← getField s "nextGen")
  let st : State :=
    { phase := ← decodePhase (← getField s "phase")
      activeOps := ← asNat (← getField s "activeOps")
      nextGen := nextGen
      slots := evalMap (slots.map fun (k, v) => (k, some v)) none
      runs := evalMap (runs.map fun (k, v) => (k, some v)) none
      watchers := evalMap (watchers.map fun (k, v) => (k, some v)) none
      threads := evalMap threads .idle
      onExitCount := evalMap onExit 0 }
  let bG := max (max (mapBound runs) (mapBound watchers)) (max (mapBound onExit) (nextGen + 1))
  .ok (st, ⟨mapBound slots, bG, mapBound threads⟩)

def decodeAction (frame : Json) (prev _ : State × Bounds) : Except String Action := do
  let p := prev.1
  match ← actionTaken frame with
  | "runOpen" =>
    .ok .runOpen
  | "runBeginClose" =>
    .ok .runBeginClose
  | "shutdownStopSlot" =>
    .ok (.shutdownStopSlot (← pickNat frame "k"))
  | "shutdownClearStopped" =>
    .ok (.shutdownClearStopped (← pickNat frame "k"))
  | "runFinishClose" =>
    .ok .runFinishClose
  | "editEnterWait" =>
    .ok (.editEnterWait (← pickNat frame "tid") (← pickNat frame "k"))
  | "editAcquireOk" =>
    .ok (.editAcquireOk (← pickNat frame "tid"))
  | "editWaitAbort" =>
    .ok (.editWaitAbort (← pickNat frame "tid"))
  | "editRelease" =>
    .ok (.editRelease (← pickNat frame "tid"))
  | "entryPutStopped" =>
    .ok (.entryPutStopped (← pickNat frame "tid"))
  | "entryStartBegin" =>
    .ok (.entryStartBegin (← pickNat frame "tid"))
  | "entryStartOk" =>
    .ok (.entryStartOk (← pickNat frame "tid"))
  | "entryStartFail" =>
    .ok (.entryStartFail (← pickNat frame "tid"))
  | "entryStopBegin" =>
    .ok (.entryStopBegin (← pickNat frame "tid") (← pickBool frame "rem"))
  | "entryDrainDone" =>
    .ok (.entryDrainDone (← pickNat frame "tid") (← pickBool frame "timedOut"))
  | "entryStopFinish" =>
    .ok (.entryStopFinish (← pickNat frame "tid"))
  | "entryRemoveStopped" =>
    .ok (.entryRemoveStopped (← pickNat frame "tid"))
  | "acquireLease" =>
    .ok (.acquireLease (← pickNat frame "k"))
  | "releaseLease" =>
    .ok (.releaseLease (← pickNat frame "g"))
  | "procSelfExit" =>
    .ok (.procSelfExit (← pickNat frame "g"))
  | "watcherWakeSkip" =>
    .ok (.watcherWakeSkip (← pickNat frame "g"))
  | "watcherWakeClaim" =>
    .ok (.watcherWakeClaim (← pickNat frame "g"))
  | "watcherAcquireLock" =>
    let g ← pickNat frame "g"
    match p.runs g with
    | some r =>
      match p.slots r.key with
      | some sl =>
        if p.phase == .open_ && sl.runGen == some g && sl.state == .running then
          .ok (.watcherAcquireClaim g)
        else
          .ok (.watcherAcquireSkip g)
      | none =>
        .error s!"watcherAcquireLock on missing slot for run {g}"
    | none =>
      .error s!"watcherAcquireLock on missing run {g}"
  | "watcherAbortClose" =>
    .ok (.watcherAbortClose (← pickNat frame "g"))
  | "watcherFinishOnExit" =>
    .ok (.watcherFinishOnExit (← pickNat frame "g") (← pickBool frame "rem"))
  | other =>
    .error s!"unknown Table action '{other}'"

end ProcessFormal.TraceCheck.Table
