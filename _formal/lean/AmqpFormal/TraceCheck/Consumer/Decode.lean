import AmqpFormal.Consumer
import Formal.ITF

namespace AmqpFormal.TraceCheck.Consumer

open Lean (Json)
open Formal.ITF
open AmqpFormal.Consumer

inductive Action where
  | deliver
  | workerStart
  | workerFinishAck
  | workerFinishCanceled
  | unexpectedClose
  | beginGracefulStop
  | beginForcedStop
  | loopExitNormal
  | loopExitForced
  | stopFinish

def Action.ctorName : Action → String
  | .deliver => "deliver"
  | .workerStart => "workerStart"
  | .workerFinishAck => "workerFinishAck"
  | .workerFinishCanceled => "workerFinishCanceled"
  | .unexpectedClose => "unexpectedClose"
  | .beginGracefulStop => "beginGracefulStop"
  | .beginForcedStop => "beginForcedStop"
  | .loopExitNormal => "loopExitNormal"
  | .loopExitForced => "loopExitForced"
  | .stopFinish => "stopFinish"

def requiredConstructors : List String :=
  ["deliver", "workerStart", "workerFinishAck", "workerFinishCanceled", "unexpectedClose",
    "beginGracefulStop", "beginForcedStop", "loopExitNormal", "loopExitForced", "stopFinish"]

private def decodeResult : Json → Except String ConsumerResult :=
  asEnum "ConsumerResult"
    [("ResNone", .none), ("ResNil", .ok), ("ResConsumerClosed", .consumerClosed),
      ("ResCanceled", .canceled)]

def decodeState (frame : Json) : Except String ConsumerState := do
  let s ← getField frame "consumerSmall::consumer::s"
  .ok { deliveriesOpen := ← asBool (← getField s "deliveriesOpen")
        queued := ← asNat (← getField s "queued")
        deliveredTotal := ← asNat (← getField s "deliveredTotal")
        inFlight := ← asNat (← getField s "inFlight")
        acked := ← asNat (← getField s "acked")
        canceled := ← asBool (← getField s "canceled")
        forced := ← asBool (← getField s "forced")
        runCtxCanceled := ← asBool (← getField s "runCtxCanceled")
        loopDone := ← asBool (← getField s "loopDone")
        cbDone := ← asBool (← getField s "cbDone")
        stopDone := ← asBool (← getField s "stopDone")
        resultErr := ← decodeResult (← getField s "resultErr") }

def decodeAction (frame : Json) (_ _ : ConsumerState) : Except String Action := do
  match ← actionTaken frame with
  | "doDeliver" =>
    .ok .deliver
  | "doWorkerStart" =>
    .ok .workerStart
  | "doWorkerFinishAck" =>
    .ok .workerFinishAck
  | "doWorkerFinishCanceled" =>
    .ok .workerFinishCanceled
  | "doUnexpectedClose" =>
    .ok .unexpectedClose
  | "doBeginGracefulStop" =>
    .ok .beginGracefulStop
  | "doBeginForcedStop" =>
    .ok .beginForcedStop
  | "doLoopExitNormal" =>
    .ok .loopExitNormal
  | "doLoopExitForced" =>
    .ok .loopExitForced
  | "doStopFinish" =>
    .ok .stopFinish
  | other =>
    .error s!"unknown Consumer action '{other}'"

end AmqpFormal.TraceCheck.Consumer
