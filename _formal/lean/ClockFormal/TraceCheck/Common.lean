import ClockFormal.Common
import Formal.ITF
import Formal.TraceCommon

namespace ClockFormal.TraceCheck.Common

open Lean (Json)
open Formal.ITF
export Formal.TraceCommon (fnSet fnSet_hi boundedFnEq boundedFnEq_eq lt_of_some evalMap mapBound)

def decodeEventState : Json → Except String EventState :=
  asEnum "EventState" [("EvActive", .active), ("EvStopped", .stopped), ("EvFired", .fired)]

def decodeThreadOp (j : Json) : Except String ThreadOp := do
  let (tag, val) ← asTagVal j
  match tag with
  | "Idle" =>
    .ok .idle
  | "ResetCancelOld" =>
    .ok (.resetCancelOld (← asNat (← getField val "gen")) (← asNat (← getField val "oldE")))
  | "ResetSchedule" =>
    .ok (.resetSchedule (← asNat (← getField val "gen")))
  | "ResetInstall" =>
    .ok (.resetInstall (← asNat (← getField val "gen")) (← asNat (← getField val "eid")))
  | "ResetCancelNew" =>
    .ok (.resetCancelNew (← asNat (← getField val "eid")))
  | "StopCancelOld" =>
    .ok (.stopCancelOld (← asNat (← getField val "oldE")))
  | other =>
    .error s!"unknown ThreadOp '{other}'"

def decodeOptEid (j : Json) : Except String (Option Nat) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "NoEid" =>
    .ok none
  | "SomeEid" =>
    .ok (some (← asNat val))
  | other =>
    .error s!"unknown OptEid '{other}'"

end ClockFormal.TraceCheck.Common
