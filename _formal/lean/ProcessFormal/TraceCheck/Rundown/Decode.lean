import Formal.ITF
import ProcessFormal.Rundown

namespace ProcessFormal.TraceCheck.Rundown

open Lean (Json)
open Formal.ITF
open ProcessFormal.Rundown

inductive Action where
  | acquire
  | release
  | close

def Action.ctorName : Action → String
  | .acquire => "acquire"
  | .release => "release"
  | .close => "close"

def requiredConstructors : List String :=
  ["acquire", "release", "close"]

def decodeState (frame : Json) : Except String State := do
  let s ← getField frame "rundownSmall::rundown::s"
  let r ← getField s "rundown"
  let closed ← asBool (← getField r "closed")
  let refs ← asNat (← getField r "refs")
  let closedCount ← asNat (← getField s "closedCount")
  .ok { word := packWord closed refs
        closed := closed
        refs := refs
        closedCount := closedCount }

def decodeAction (frame : Json) (_ _ : State) : Except String Action := do
  match ← actionTaken frame with
  | "acquire" =>
    .ok .acquire
  | "release" =>
    .ok .release
  | "close" =>
    .ok .close
  | other =>
    .error s!"unknown Rundown action '{other}'"

end ProcessFormal.TraceCheck.Rundown
