import ClockFormal.Ticker.Model
import ClockFormal.TraceCheck.Common

namespace ClockFormal.TraceCheck.Ticker

open Lean (Json)
open Formal.ITF
open ClockFormal.TraceCheck.Common
open ClockFormal.Ticker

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
  | tickBeginOk (eid : Nat)
  | tickBeginStale (eid : Nat)
  | tickSchedule (eid : Nat)
  | tickCommitOk (eid : Nat) (ts : Int)
  | tickCommitCancel (eid : Nat)
  | tickCancelNew (eid : Nat)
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
  | .tickBeginOk _ => "tickBeginOk"
  | .tickBeginStale _ => "tickBeginStale"
  | .tickSchedule _ => "tickSchedule"
  | .tickCommitOk _ _ => "tickCommitOk"
  | .tickCommitCancel _ => "tickCommitCancel"
  | .tickCancelNew _ => "tickCancelNew"
  | .recv => "recv"

def Action.tidBound : Action → Nat
  | .resetStart t | .resetCancelOld t | .resetSchedule t | .resetInstallOk t |
    .resetInstallCancel t | .resetCancelNew t | .stopStart t | .stopCancelOld t => t + 1
  | _ => 0

def requiredConstructors : List String :=
  ["resetStart", "resetCancelOld", "resetSchedule", "resetInstallOk", "resetInstallCancel",
    "resetCancelNew", "stopStart", "stopCancelOld", "schedExpire", "tickBeginOk", "tickBeginStale",
    "tickSchedule", "tickCommitOk", "tickCommitCancel", "tickCancelNew", "recv"]

private def decodeTickStage (j : Json) : Except String TickStage := do
  let (tag, val) ← asTagVal j
  match tag with
  | "TickNone" =>
    .ok .none
  | "TickPending" =>
    .ok .pending
  | "TickNeedSchedule" =>
    .ok (.needSchedule (← asNat (← getField val "nextStep")))
  | "TickNeedCommit" =>
    .ok (.needCommit (← asNat (← getField val "nextStep")) (← asNat (← getField val "nextEid")))
  | "TickCancelNew" =>
    .ok (.cancelNew (← asNat (← getField val "nextEid")))
  | "TickDone" =>
    .ok .done
  | other =>
    .error s!"unknown TickStage '{other}'"

private def decodeEvent (j : Json) : Except String EventRec := do
  .ok { gen := ← asNat (← getField j "gen")
        step := ← asNat (← getField j "step")
        state := ← decodeEventState (← getField j "state")
        tickStage := ← decodeTickStage (← getField j "tickStage") }

private def decodeChan (j : Json) : Except String (Option (Nat × Nat × Int)) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "ChEmpty" =>
    .ok none
  | "ChFull" =>
    .ok
        (some
          (← asNat (← getField val "gen"), ← asNat (← getField val "step"),
            ← asInt (← getField val "ts")))
  | other =>
    .error s!"unknown Ticker ChanVal '{other}'"

def decodeState (frame : Json) : Except String (State × Nat × Nat) := do
  let s ← getField frame "tickerSmall::ticker::s"
  let evList ← asMap asNat decodeEvent (← getField s "events")
  let thList ← asMap asNat decodeThreadOp (← getField s "threads")
  let nextEid ← asNat (← getField s "nextEid")
  let st : State :=
    { gen := ← asNat (← getField s "gen")
      stepNum := ← asNat (← getField s "stepNum")
      installedE := ← decodeOptEid (← getField s "installedE")
      ch := ← decodeChan (← getField s "ch")
      lastRecvStep := ← asNat (← getField s "lastRecvStep")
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
      .ok (if p.gen == g && p.stepNum == 1 then .resetInstallOk tid else .resetInstallCancel tid)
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
  | "tickBegin" =>
    let eid ← pickNat frame "eid"
    match p.events eid with
    | some ev =>
      .ok
          (if p.gen == ev.gen && p.stepNum == ev.step then .tickBeginOk eid
          else .tickBeginStale eid)
    | none =>
      .error s!"tickBegin on missing event {eid}"
  | "tickSchedule" =>
    .ok (.tickSchedule (← pickNat frame "eid"))
  | "tickCommit" =>
    let eid ← pickNat frame "eid"
    match p.events eid with
    | some ev =>
      match ev.tickStage with
      | .needCommit nextStep _ =>
        if p.gen == ev.gen && p.stepNum == nextStep then
          let ts :=
            match n.ch with
            | some (_, _, t) => t
            | none => 0
          .ok (.tickCommitOk eid ts)
        else
          .ok (.tickCommitCancel eid)
      | _ =>
        .error s!"tickCommit on non-needCommit event {eid}"
    | none =>
      .error s!"tickCommit on missing event {eid}"
  | "tickCancelNew" =>
    .ok (.tickCancelNew (← pickNat frame "eid"))
  | "recv" =>
    .ok .recv
  | other =>
    .error s!"unknown Ticker action '{other}'"

end ClockFormal.TraceCheck.Ticker
