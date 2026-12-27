import ClockFormal.FakeClock
import ClockFormal.TraceCheck.Common

namespace ClockFormal.TraceCheck.FakeClock

open Lean (Json)
open Formal.ITF
open ClockFormal.FakeClock

inductive Action where
  | timerResetImmediate (d : Int)
  | timerResetFuture (d : Int)
  | timerStop
  | tickerReset (d : Int)
  | tickerStop
  | recv (id : Nat)
  | advance (d : Int)
  | nextEvent (d : Int)
  | setWall (w : Int)
  | addWall (dw : Int)

def Action.ctorName : Action → String
  | .timerResetImmediate _ => "timerResetImmediate"
  | .timerResetFuture _ => "timerResetFuture"
  | .timerStop => "timerStop"
  | .tickerReset _ => "tickerReset"
  | .tickerStop => "tickerStop"
  | .recv _ => "recv"
  | .advance _ => "advance"
  | .nextEvent _ => "nextEvent"
  | .setWall _ => "setWall"
  | .addWall _ => "addWall"

def requiredConstructors : List String :=
  ["timerResetImmediate", "timerResetFuture", "timerStop", "tickerReset", "tickerStop", "recv",
    "advance", "nextEvent", "setWall", "addWall"]

private def decodeItemKind : Json → Except String ItemKind :=
  asEnum "ItemKind" [("KindTimer", .timer), ("KindTicker", .ticker)]

private def decodeChan (j : Json) : Except String (Option Int) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "ChEmpty" =>
    .ok none
  | "ChFull" =>
    .ok (some (← asInt val))
  | other =>
    .error s!"unknown FakeClock ChanVal '{other}'"

private def decodeItem (j : Json) : Except String Item := do
  .ok { kind := ← decodeItemKind (← getField j "kind")
        active := ← asBool (← getField j "active")
        whenMono := ← asInt (← getField j "whenMono")
        originMono := ← asInt (← getField j "originMono")
        period := ← asInt (← getField j "period")
        ch := ← decodeChan (← getField j "ch") }

def decodeState (frame : Json) : Except String State := do
  let s ← getField frame "fakeclockSmall::fakeclock::s"
  let items ← asMap asNat decodeItem (← getField s "items")
  let i1 ← findMapVal items 1 "1"
  let i2 ← findMapVal items 2 "2"
  .ok { mono := ← asInt (← getField s "mono")
        wall := ← asInt (← getField s "wall")
        items := fun k => if k = 1 then some i1 else if k = 2 then some i2 else none }

def decodeAction (frame : Json) (prev next : State) : Except String Action := do
  match ← actionTaken frame with
  | "timerReset" =>
    let d ← pickInt frame "d"
    .ok (if d ≤ 0 then .timerResetImmediate d else .timerResetFuture d)
  | "timerStop" =>
    .ok .timerStop
  | "tickerReset" =>
    .ok (.tickerReset (← pickInt frame "p"))
  | "tickerStop" =>
    .ok .tickerStop
  | "recv" =>
    .ok (.recv (← pickNat frame "id"))
  | "advance" =>
    .ok (.advance (← pickInt frame "adv"))
  | "nextEvent" =>
    .ok (.nextEvent (next.mono - prev.mono))
  | "setWall" =>
    .ok (.setWall (← pickInt frame "w"))
  | "addWall" =>
    .ok (.addWall (← pickInt frame "dw"))
  | other =>
    .error s!"unknown FakeClock action '{other}'"

end ClockFormal.TraceCheck.FakeClock
