import Formal.ITF
import Formal.TraceCommon
import ProcessFormal.Group.Model

namespace ProcessFormal.TraceCheck.Group

open Lean (Json)
open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Group

inductive Action where
  | coordSpawnAll
  | coordSpawnNext
  | depEnterCBOk (i : Nat)
  | depEnterCBAborted (i : Nat)
  | depExitEarly (i : Nat)
  | depCrashRunning (i : Nat)
  | depObserveStop (i : Nat)
  | depResumeUnwind (i : Nat)
  | depFinish (i : Nat) (err : ErrKind)
  | parentCancel
  | coordStartOk
  | coordStartAbort
  | coordFinishCB (err : ErrKind)
  | coordSeqIssueStop
  | coordSeqAdvanceStop
  | coordForceStop (i : Nat)
  | coordFinish (finalStopErr : ErrKind)

def Action.ctorName : Action → String
  | .coordSpawnAll => "coordSpawnAll"
  | .coordSpawnNext => "coordSpawnNext"
  | .depEnterCBOk _ => "depEnterCBOk"
  | .depEnterCBAborted _ => "depEnterCBAborted"
  | .depExitEarly _ => "depExitEarly"
  | .depCrashRunning _ => "depCrashRunning"
  | .depObserveStop _ => "depObserveStop"
  | .depResumeUnwind _ => "depResumeUnwind"
  | .depFinish _ _ => "depFinish"
  | .parentCancel => "parentCancel"
  | .coordStartOk => "coordStartOk"
  | .coordStartAbort => "coordStartAbort"
  | .coordFinishCB _ => "coordFinishCB"
  | .coordSeqIssueStop => "coordSeqIssueStop"
  | .coordSeqAdvanceStop => "coordSeqAdvanceStop"
  | .coordForceStop _ => "coordForceStop"
  | .coordFinish _ => "coordFinish"

def requiredConstructors : List String :=
  ["coordSpawnAll", "coordSpawnNext", "depEnterCBOk", "depEnterCBAborted", "depExitEarly",
    "depCrashRunning", "depObserveStop", "depResumeUnwind", "depFinish", "parentCancel",
    "coordStartOk", "coordStartAbort", "coordFinishCB", "coordSeqIssueStop", "coordSeqAdvanceStop",
    "coordForceStop", "coordFinish"]

private def decodeErr : String → Except String ErrKind :=
  lookupEnum "Group ErrKind" [("ErrNone", .none), ("ErrFail", .fail)]

private def decodeDepStage : Json → Except String DepStage :=
  asEnum "DepStage"
    [("DIdle", .idle), ("DStarting", .starting), ("DRunning", .running), ("DWaitCB", .waitCB),
      ("DUnwinding", .unwinding), ("DDone", .done)]

private def decodeCoord : Json → Except String CoordStage :=
  asEnum "CoordStage"
    [("GInit", .init), ("GStarting", .starting), ("GInCB", .inCB), ("GStopping", .stopping),
      ("GDone", .done)]

private def decodeMember (j : Json) : Except String MemberRec := do
  .ok { stage := ← decodeDepStage (← getField j "stage")
        entered := ← asBool (← getField j "entered")
        readyClosed := ← asBool (← getField j "readyClosed")
        stopClosed := ← asBool (← getField j "stopClosed")
        bgCanceled := ← asBool (← getField j "bgCanceled")
        err := ← decodeErr (← asTag (← getField j "err")) }

def decodeState (frame : Json) : Except String State := do
  let s ←
    match getField frame "groupParallelSmall::group::s" with
    | .ok v =>
      pure v
    | .error _ =>
      getField frame "groupSequentialSmall::group::s"
  let mode ← asTag (← getField s "mode")
  let parallel := mode == "ModeParallel"
  let stopCursor ← asInt (← getField s "stopCursor")
  let members ← asMap asNat decodeMember (← getField s "members")
  let stopOrder ← asList asNat (← getField s "stopOrder")
  .ok { parallel := parallel
        coord := ← decodeCoord (← getField s "coord")
        nextStart := ← asNat (← getField s "nextStart")
        stopRemaining := if stopCursor < 0 then 0 else (stopCursor + 1).toNat
        startDone := ← asBool (← getField s "startDone")
        startAborted := ← asBool (← getField s "startAborted")
        startCtxCanceled := ← asBool (← getField s "startCtxCanceled")
        parentCanceled := ← asBool (← getField s "parentCanceled")
        fgCanceled := ← asBool (← getField s "fgCanceled")
        cbInvoked := ← asBool (← getField s "cbInvoked")
        cbDone := ← asBool (← getField s "cbDone")
        cbErr := ← decodeErr (← asTag (← getField s "cbErr"))
        stopErr := ← decodeErr (← asTag (← getField s "stopErr"))
        startErr := ← decodeErr (← asTag (← getField s "startErr"))
        resultErr := ← decodeErr (← asTag (← getField s "resultErr"))
        members := evalMap members initMember
        stopOrder := stopOrder }

def decodeAction (frame : Json) (_ next : State) : Except String Action := do
  match ← actionTaken frame with
  | "coordSpawnAll" =>
    .ok .coordSpawnAll
  | "coordSpawnNext" =>
    .ok .coordSpawnNext
  | "depEnterCBOk" =>
    .ok (.depEnterCBOk (← pickNat frame "i"))
  | "depEnterCBAborted" =>
    .ok (.depEnterCBAborted (← pickNat frame "i"))
  | "depExitEarly" =>
    .ok (.depExitEarly (← pickNat frame "i"))
  | "depCrashRunning" =>
    .ok (.depCrashRunning (← pickNat frame "i"))
  | "depObserveStop" =>
    .ok (.depObserveStop (← pickNat frame "i"))
  | "depResumeUnwind" =>
    .ok (.depResumeUnwind (← pickNat frame "i"))
  | "depFinish" =>
    .ok (.depFinish (← pickNat frame "i") (← decodeErr (← pickTag frame "err")))
  | "parentCancel" =>
    .ok .parentCancel
  | "coordStartOk" =>
    .ok .coordStartOk
  | "coordStartAbort" =>
    .ok .coordStartAbort
  | "coordFinishCB" =>
    .ok (.coordFinishCB (← decodeErr (← pickTag frame "err")))
  | "coordSeqIssueStop" =>
    .ok .coordSeqIssueStop
  | "coordSeqAdvanceStop" =>
    .ok .coordSeqAdvanceStop
  | "coordForceStop" =>
    .ok (.coordForceStop (← pickNat frame "i"))
  | "coordFinish" =>
    .ok (.coordFinish next.stopErr)
  | other =>
    .error s!"unknown Group action '{other}'"

end ProcessFormal.TraceCheck.Group
