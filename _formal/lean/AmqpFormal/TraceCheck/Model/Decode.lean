import AmqpFormal.Model
import Formal.ITF

namespace AmqpFormal.TraceCheck.Model

open Lean (Json)
open Formal.ITF
open AmqpFormal.Model

inductive Action where
  | connStart
  | connDialOk
  | connDrop
  | connHandleNotifyClose
  | connBeginClose
  | connFinishClose
  | chanStart (id : Fin 2)
  | chanAcquireEpoch (id : Fin 2)
  | chanOpenOk (id : Fin 2)
  | chanOpenFailConnAlive (id : Fin 2)
  | chanOpenFailConnDead (id : Fin 2)
  | chanDrop (id : Fin 2)
  | chanBeginUnwind (id : Fin 2)
  | chanFinishUnwindLive (id : Fin 2)
  | chanFinishUnwindDead (id : Fin 2)
  | leaseAcquire (id : Fin 2)
  | leaseRelease (id : Fin 2)
  | waiterStart (id : Fin 2)
  | waiterCancel (id : Fin 2)
  | waiterAcquire (id : Fin 2)
  | chanBeginGracefulStop (id : Fin 2)
  | chanFinishGracefulStop (id : Fin 2)
  | chanStopWhileWaiting (id : Fin 2)

def Action.ctorName : Action → String
  | .connStart => "connStart"
  | .connDialOk => "connDialOk"
  | .connDrop => "connDrop"
  | .connHandleNotifyClose => "connHandleNotifyClose"
  | .connBeginClose => "connBeginClose"
  | .connFinishClose => "connFinishClose"
  | .chanStart _ => "chanStart"
  | .chanAcquireEpoch _ => "chanAcquireEpoch"
  | .chanOpenOk _ => "chanOpenOk"
  | .chanOpenFailConnAlive _ => "chanOpenFailConnAlive"
  | .chanOpenFailConnDead _ => "chanOpenFailConnDead"
  | .chanDrop _ => "chanDrop"
  | .chanBeginUnwind _ => "chanBeginUnwind"
  | .chanFinishUnwindLive _ => "chanFinishUnwindLive"
  | .chanFinishUnwindDead _ => "chanFinishUnwindDead"
  | .leaseAcquire _ => "leaseAcquire"
  | .leaseRelease _ => "leaseRelease"
  | .waiterStart _ => "waiterStart"
  | .waiterCancel _ => "waiterCancel"
  | .waiterAcquire _ => "waiterAcquire"
  | .chanBeginGracefulStop _ => "chanBeginGracefulStop"
  | .chanFinishGracefulStop _ => "chanFinishGracefulStop"
  | .chanStopWhileWaiting _ => "chanStopWhileWaiting"

def requiredConstructors : List String :=
  ["connStart", "connDialOk", "connDrop", "connHandleNotifyClose", "connBeginClose",
    "connFinishClose", "chanStart", "chanAcquireEpoch", "chanOpenOk", "chanOpenFailConnAlive",
    "chanOpenFailConnDead", "chanDrop", "chanBeginUnwind", "chanFinishUnwindLive",
    "chanFinishUnwindDead", "leaseAcquire", "leaseRelease", "waiterStart", "waiterCancel",
    "waiterAcquire", "chanBeginGracefulStop", "chanFinishGracefulStop", "chanStopWhileWaiting"]

private def decodeConnPhase : Json → Except String ConnPhase :=
  asEnum "ConnPhase" [("CIdle", .idle), ("CRunning", .running), ("CClosing", .closing)]

private def decodeChanPhase : Json → Except String ChanPhase :=
  asEnum "ChanPhase"
    [("ChIdle", .idle), ("ChWaitingEpoch", .waitingEpoch), ("ChOpening", .opening),
      ("ChActive", .active), ("ChUnwinding", .unwinding), ("ChDraining", .draining)]

private def decodeChanState (j : Json) : Except String ChanState := do
  .ok { phase := ← decodeChanPhase (← getField j "phase")
        epGen := ← asNat (← getField j "epGen")
        afterGen := ← asNat (← getField j "afterGen")
        chAlive := ← asBool (← getField j "chAlive")
        leases := ← asNat (← getField j "leases")
        waiters := ← asNat (← getField j "waiters") }

def decodeState (frame : Json) : Except String (SysState (Fin 2)) := do
  let s ← getField frame "amqpSmall::amqp::s"
  let entries ← asMap asNat decodeChanState (← getField s "chans")
  let c1 ← findMapVal entries 1 "1"
  let c2 ← findMapVal entries 2 "2"
  .ok { connPhase := ← decodeConnPhase (← getField s "connPhase")
        nextGen := ← asNat (← getField s "nextGen")
        curGen := ← asNat (← getField s "curGen")
        connAlive := ← asBool (← getField s "connAlive")
        chans := fun
          | ⟨0, _⟩ => c1
          | ⟨1, _⟩ => c2 }

private def decodeChanId (frame : Json) : Except String (Fin 2) := do
  match ← pickNat frame "id" with
  | 1 =>
    .ok ⟨0, by decide⟩
  | 2 =>
    .ok ⟨1, by decide⟩
  | n =>
    .error s!"channel id out of range: {n}"

def decodeAction (frame : Json) (prev _ : SysState (Fin 2)) : Except String Action := do
  match ← actionTaken frame with
  | "doConnStart" =>
    .ok .connStart
  | "doConnDialOk" =>
    .ok .connDialOk
  | "doConnDrop" =>
    .ok .connDrop
  | "doConnHandleNotifyClose" =>
    .ok .connHandleNotifyClose
  | "doConnBeginClose" =>
    .ok .connBeginClose
  | "doConnFinishClose" =>
    .ok .connFinishClose
  | "doChanStart" =>
    .ok (.chanStart (← decodeChanId frame))
  | "doChanAcquireEpoch" =>
    .ok (.chanAcquireEpoch (← decodeChanId frame))
  | "doChanOpenOk" =>
    .ok (.chanOpenOk (← decodeChanId frame))
  | "doChanOpenFailConnAlive" =>
    .ok (.chanOpenFailConnAlive (← decodeChanId frame))
  | "doChanOpenFailConnDead" =>
    .ok (.chanOpenFailConnDead (← decodeChanId frame))
  | "doChanDrop" =>
    .ok (.chanDrop (← decodeChanId frame))
  | "doChanBeginUnwind" =>
    .ok (.chanBeginUnwind (← decodeChanId frame))
  | "doChanFinishUnwind" =>
    let id ← decodeChanId frame
    if prev.connAlive && prev.curGen == (prev.chans id).epGen then
      .ok (.chanFinishUnwindLive id)
    else
      .ok (.chanFinishUnwindDead id)
  | "doLeaseAcquire" =>
    .ok (.leaseAcquire (← decodeChanId frame))
  | "doLeaseRelease" =>
    .ok (.leaseRelease (← decodeChanId frame))
  | "doWaiterStart" =>
    .ok (.waiterStart (← decodeChanId frame))
  | "doWaiterCancel" =>
    .ok (.waiterCancel (← decodeChanId frame))
  | "doWaiterAcquire" =>
    .ok (.waiterAcquire (← decodeChanId frame))
  | "doChanBeginGracefulStop" =>
    .ok (.chanBeginGracefulStop (← decodeChanId frame))
  | "doChanFinishGracefulStop" =>
    .ok (.chanFinishGracefulStop (← decodeChanId frame))
  | "doChanStopWhileWaiting" =>
    .ok (.chanStopWhileWaiting (← decodeChanId frame))
  | other =>
    .error s!"unknown AMQP action '{other}'"

end AmqpFormal.TraceCheck.Model
