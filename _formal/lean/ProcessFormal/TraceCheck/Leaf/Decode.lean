import Formal.ITF
import ProcessFormal.Leaf

namespace ProcessFormal.TraceCheck.Leaf

open Lean (Json)
open Formal.ITF
open ProcessFormal.Leaf

inductive Action where
  | fgFinish (err : ErrKind)
  | mainFinishCBStop (err : ErrKind)
  | mainFinishCBNoStop (err : ErrKind)
  | mainFinishStop (err : ErrKind)
  | mainJoin
  | parentCancel

def Action.ctorName : Action → String
  | .fgFinish _ => "fgFinish"
  | .mainFinishCBStop _ => "mainFinishCBStop"
  | .mainFinishCBNoStop _ => "mainFinishCBNoStop"
  | .mainFinishStop _ => "mainFinishStop"
  | .mainJoin => "mainJoin"
  | .parentCancel => "parentCancel"

def requiredConstructors : List String :=
  ["fgFinish", "mainFinishCBStop", "mainFinishCBNoStop", "mainFinishStop", "mainJoin",
    "parentCancel"]

private def decodeErr : String → Except String ErrKind :=
  lookupEnum "Leaf ErrKind"
    [("ErrNone", .none), ("ErrCB", .cb), ("ErrStop", .stop), ("ErrRun", .run)]

private def decodeFg : Json → Except String FgStage :=
  asEnum "FgStage" [("FgRunning", .running), ("FgDone", .done)]

private def decodeMain : Json → Except String MainStage :=
  asEnum "MainStage"
    [("MInCB", .inCB), ("MInStop", .inStop), ("MJoining", .joining), ("MDone", .done)]

def decodeState (frame : Json) : Except String State := do
  let s ← getField frame "s"
  .ok { hasStop := ← asBool (← getField s "hasStop")
        parentCanceled := ← asBool (← getField s "parentCanceled")
        bgCanceled := ← asBool (← getField s "bgCanceled")
        fg := ← decodeFg (← getField s "fg")
        main := ← decodeMain (← getField s "main")
        cbErr := ← decodeErr (← asTag (← getField s "cbErr"))
        stopErr := ← decodeErr (← asTag (← getField s "stopErr"))
        runErr := ← decodeErr (← asTag (← getField s "runErr"))
        resultErr := ← decodeErr (← asTag (← getField s "resultErr")) }

def decodeAction (frame : Json) (prev _ : State) : Except String Action := do
  match ← actionTaken frame with
  | "fgFinish" =>
    .ok (.fgFinish (← decodeErr (← pickTag frame "err")))
  | "mainFinishCB" =>
    let err ← decodeErr (← pickTag frame "err")
    .ok (if prev.hasStop then .mainFinishCBStop err else .mainFinishCBNoStop err)
  | "mainFinishStop" =>
    .ok (.mainFinishStop (← decodeErr (← pickTag frame "err")))
  | "mainJoin" =>
    .ok .mainJoin
  | "parentCancel" =>
    .ok .parentCancel
  | other =>
    .error s!"unknown Leaf action '{other}'"

end ProcessFormal.TraceCheck.Leaf
