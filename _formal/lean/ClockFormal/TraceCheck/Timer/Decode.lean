import ClockFormal.Timer.Model
import ClockFormal.TraceCheck.Common

namespace ClockFormal.TraceCheck.Timer

open Lean (Json)
open Formal.ITF
open ClockFormal.TraceCheck.Common
open ClockFormal.Timer

inductive Action where
  | resetStart (tid : Nat)
  | resetCancelOld (tid : Nat)
  | resetSchedule (tid : Nat)
  | resetInstallOk (tid : Nat)
  | resetInstallCancel (tid : Nat)
  | resetCancelNew (tid : Nat)
  | stopStart (tid : Nat)
  | stopCancelOld (tid : Nat)
  | schedExpire (eid : Nat)
  | fireCommitHit (eid : Nat) (ts : Int)
  | fireCommitStale (eid : Nat)
  | recv

def Action.ctorName : Action → String
  | .resetStart _ => "resetStart"
  | .resetCancelOld _ => "resetCancelOld"
  | .resetSchedule _ => "resetSchedule"
  | .resetInstallOk _ => "resetInstallOk"
  | .resetInstallCancel _ => "resetInstallCancel"
  | .resetCancelNew _ => "resetCancelNew"
  | .stopStart _ => "stopStart"
  | .stopCancelOld _ => "stopCancelOld"
  | .schedExpire _ => "schedExpire"
  | .fireCommitHit _ _ => "fireCommitHit"
  | .fireCommitStale _ => "fireCommitStale"
  | .recv => "recv"

def Action.tidBound : Action → Nat
  | .resetStart t | .resetCancelOld t | .resetSchedule t | .resetInstallOk t |
    .resetInstallCancel t | .resetCancelNew t | .stopStart t | .stopCancelOld t => t + 1
  | _ => 0

def requiredConstructors : List String :=
  ["resetStart", "resetCancelOld", "resetSchedule", "resetInstallOk", "resetInstallCancel",
    "resetCancelNew", "stopStart", "stopCancelOld", "schedExpire", "fireCommitHit",
    "fireCommitStale", "recv"]

private def decodeEvent (j : Json) : Except String EventRec := do
  .ok { gen := ← asNat (← getField j "gen")
        state := ← decodeEventState (← getField j "state")
        callbackPending := ← asBool (← getField j "callbackPending") }

private def decodeChan (j : Json) : Except String (Option (Nat × Int)) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "ChEmpty" =>
    .ok none
  | "ChFull" =>
    .ok (some (← asNat (← getField val "gen"), ← asInt (← getField val "ts")))
  | other =>
    .error s!"unknown Timer ChanVal '{other}'"

def decodeState (frame : Json) : Except String (State × Nat × Nat) := do
  let s ← getField frame "timerSmall::timer::s"
  let evList ← asMap asNat decodeEvent (← getField s "events")
  let thList ← asMap asNat decodeThreadOp (← getField s "threads")
  let nextEid ← asNat (← getField s "nextEid")
  let st : State :=
    { seq := ← asNat (← getField s "seq")
      pending := ← asBool (← getField s "pending")
      installedE := ← decodeOptEid (← getField s "installedE")
      ch := ← decodeChan (← getField s "ch")
      nextEid := nextEid
      events := evalMap (evList.map fun (k, v) => (k, some v)) none
      threads := evalMap thList .idle }
  .ok (st, max (mapBound evList) (nextEid + 1), mapBound thList)

def decodeAction (frame : Json) (prev next : State × Nat × Nat) : Except String Action := do
  let p := prev.1
  let n := next.1
  match ← actionTaken frame with
  | "resetStart" =>
    .ok (.resetStart (← pickNat frame "tid"))
  | "resetCancelOld" =>
    .ok (.resetCancelOld (← pickNat frame "tid"))
  | "resetSchedule" =>
    .ok (.resetSchedule (← pickNat frame "tid"))
  | "resetInstall" =>
    let tid ← pickNat frame "tid"
    match p.threads tid with
    | .resetInstall g _ =>
      .ok (if p.seq == g && p.pending then .resetInstallOk tid else .resetInstallCancel tid)
    | _ =>
      .error s!"resetInstall on non-resetInstall thread {tid}"
  | "resetCancelNew" =>
    .ok (.resetCancelNew (← pickNat frame "tid"))
  | "stopStart" =>
    .ok (.stopStart (← pickNat frame "tid"))
  | "stopCancelOld" =>
    .ok (.stopCancelOld (← pickNat frame "tid"))
  | "schedExpire" =>
    .ok (.schedExpire (← pickNat frame "eid"))
  | "fireCommit" =>
    let eid ← pickNat frame "eid"
    match p.events eid with
    | some ev =>
      if p.seq == ev.gen && p.pending then
        match n.ch with
        | some (_, ts) =>
          .ok (.fireCommitHit eid ts)
        | none =>
          .error "fireCommitHit missing channel value"
      else
        .ok (.fireCommitStale eid)
    | none =>
      .error s!"fireCommit on missing event {eid}"
  | "recv" =>
    .ok .recv
  | other =>
    .error s!"unknown Timer action '{other}'"

end ClockFormal.TraceCheck.Timer
