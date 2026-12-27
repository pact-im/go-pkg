import Formal.ITF
import Formal.TraceCommon
import ProcessFormal.Process

namespace ProcessFormal.TraceCheck.Process

open Lean (Json)
open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Process

inductive Action where
  | startBegin (tid : Nat)
  | startCanceledInitial (tid : Nat)
  | startReject (tid : Nat)
  | runnerEnterCBOk
  | runnerEnterCBAborted
  | runnerExitEarly (err : ErrKind)
  | runnerLeaveCB
  | runnerFinish (err : ErrKind)
  | startFinishOk (tid : Nat)
  | startFinishDone (tid : Nat)
  | startCtxCancel (tid : Nat)
  | stopInitial (tid : Nat)
  | stopStarting (tid : Nat)
  | stopRunning (tid : Nat)
  | stopJoin (tid : Nat)
  | stopAlreadyStopped (tid : Nat)
  | stopEscalate (tid : Nat)
  | stopFinish (tid : Nat)
  | parentCancel

def Action.ctorName : Action → String
  | .startBegin _ => "startBegin"
  | .startCanceledInitial _ => "startCanceledInitial"
  | .startReject _ => "startReject"
  | .runnerEnterCBOk => "runnerEnterCBOk"
  | .runnerEnterCBAborted => "runnerEnterCBAborted"
  | .runnerExitEarly _ => "runnerExitEarly"
  | .runnerLeaveCB => "runnerLeaveCB"
  | .runnerFinish _ => "runnerFinish"
  | .startFinishOk _ => "startFinishOk"
  | .startFinishDone _ => "startFinishDone"
  | .startCtxCancel _ => "startCtxCancel"
  | .stopInitial _ => "stopInitial"
  | .stopStarting _ => "stopStarting"
  | .stopRunning _ => "stopRunning"
  | .stopJoin _ => "stopJoin"
  | .stopAlreadyStopped _ => "stopAlreadyStopped"
  | .stopEscalate _ => "stopEscalate"
  | .stopFinish _ => "stopFinish"
  | .parentCancel => "parentCancel"

def Action.tidBound : Action → Nat
  | .startBegin t | .startCanceledInitial t | .startReject t | .startFinishOk t |
    .startFinishDone t | .startCtxCancel t | .stopInitial t | .stopStarting t | .stopRunning t |
    .stopJoin t | .stopAlreadyStopped t | .stopEscalate t | .stopFinish t => t + 1
  | _ => 0

def requiredConstructors : List String :=
  ["startBegin", "startCanceledInitial", "startReject", "runnerEnterCBOk", "runnerEnterCBAborted",
    "runnerExitEarly", "runnerLeaveCB", "runnerFinish", "startFinishOk", "startFinishDone",
    "startCtxCancel", "stopInitial", "stopStarting", "stopRunning", "stopJoin",
    "stopAlreadyStopped", "stopEscalate", "stopFinish", "parentCancel"]

private def decodeProcState : Json → Except String ProcState :=
  asEnum "ProcState"
    [("StInitial", .initial), ("StStarting", .starting), ("StRunning", .running),
      ("StStopping", .stopping), ("StStopped", .stopped)]

private def decodeErr : String → Except String ErrKind :=
  lookupEnum "Process ErrKind" [("ErrNone", .none), ("ErrRun", .run), ("ErrEarlyExit", .earlyExit)]

private def decodeRunner : Json → Except String RunnerStage :=
  asEnum "RunnerStage"
    [("RIdle", .idle), ("RBeforeCB", .beforeCB), ("RInCB", .inCB), ("RUnwinding", .unwinding),
      ("RDone", .done)]

private def decodeCaller : Json → Except String CallerStage :=
  asEnum "CallerStage"
    [("CIdle", .idle), ("CStartWait", .startWait), ("CStartDoneOk", .startDoneOk),
      ("CStartDoneErr", .startDoneErr), ("CStopWait", .stopWait), ("CStopDone", .stopDone)]

def decodeState (frame : Json) : Except String (State × Nat) := do
  let s ← getField frame "procSmall::proc::s"
  let callers ← asMap asNat decodeCaller (← getField s "callers")
  let st : State :=
    { pState := ← decodeProcState (← getField s "pState")
      bgCanceled := ← asBool (← getField s "bgCanceled")
      stopClosed := ← asBool (← getField s "stopClosed")
      doneClosed := ← asBool (← getField s "doneClosed")
      errFinal := ← decodeErr (← asTag (← getField s "errFinal"))
      initClosed := ← asBool (← getField s "initClosed")
      runner := ← decodeRunner (← getField s "runner")
      enteredCB := ← asBool (← getField s "enteredCB")
      spawned := ← asNat (← getField s "spawned")
      callers := evalMap callers .idle }
  .ok (st, mapBound callers)

def decodeAction (frame : Json) (_ _ : State × Nat) : Except String Action := do
  match ← actionTaken frame with
  | "startBegin" =>
    .ok (.startBegin (← pickNat frame "tid"))
  | "startCanceledInitial" =>
    .ok (.startCanceledInitial (← pickNat frame "tid"))
  | "startReject" =>
    .ok (.startReject (← pickNat frame "tid"))
  | "runnerEnterCBOk" =>
    .ok .runnerEnterCBOk
  | "runnerEnterCBAborted" =>
    .ok .runnerEnterCBAborted
  | "runnerExitEarly" =>
    .ok (.runnerExitEarly (← decodeErr (← pickTag frame "err")))
  | "runnerLeaveCB" =>
    .ok .runnerLeaveCB
  | "runnerFinish" =>
    .ok (.runnerFinish (← decodeErr (← pickTag frame "err")))
  | "startFinishOk" =>
    .ok (.startFinishOk (← pickNat frame "tid"))
  | "startFinishDone" =>
    .ok (.startFinishDone (← pickNat frame "tid"))
  | "startCtxCancel" =>
    .ok (.startCtxCancel (← pickNat frame "tid"))
  | "stopInitial" =>
    .ok (.stopInitial (← pickNat frame "tid"))
  | "stopStarting" =>
    .ok (.stopStarting (← pickNat frame "tid"))
  | "stopRunning" =>
    .ok (.stopRunning (← pickNat frame "tid"))
  | "stopJoin" =>
    .ok (.stopJoin (← pickNat frame "tid"))
  | "stopAlreadyStopped" =>
    .ok (.stopAlreadyStopped (← pickNat frame "tid"))
  | "stopEscalate" =>
    .ok (.stopEscalate (← pickNat frame "tid"))
  | "stopFinish" =>
    .ok (.stopFinish (← pickNat frame "tid"))
  | "parentCancel" =>
    .ok .parentCancel
  | other =>
    .error s!"unknown Process action '{other}'"

end ProcessFormal.TraceCheck.Process
