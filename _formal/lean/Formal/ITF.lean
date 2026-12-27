import Lean.Data.Json
import Std.Data.HashSet

namespace Formal.ITF

open Lean (Json)

def getField (j : Json) (k : String) : Except String Json :=
  j.getObjVal? k

def asBool (j : Json) : Except String Bool :=
  j.getBool?

def asStr (j : Json) : Except String String :=
  j.getStr?

def asInt (j : Json) : Except String Int :=
  match j.getObjVal? "#bigint" with
  | .ok s =>
    match s.getStr? with
    | .ok str =>
      match str.toInt? with
      | some n => .ok n
      | none => .error s!"invalid #bigint '{str}'"
    | .error e => .error e
  | .error _ => j.getInt?

def asNat (j : Json) : Except String Nat := do
  let n ← asInt j
  if n < 0 then
    .error s!"expected non-negative integer, got {n}"
  else
    .ok n.toNat

def asTagVal (j : Json) : Except String (String × Json) := do
  let tag ← (← getField j "tag").getStr?
  let val ← getField j "value"
  .ok (tag, val)

def asTag (j : Json) : Except String String := do
  let (tag, _) ← asTagVal j
  .ok tag

def lookupEnum (kind : String) (table : List (String × α)) (tag : String) : Except String α :=
  match table.lookup tag with
  | some v => .ok v
  | none => .error s!"unknown {kind} '{tag}'"

def asEnum (kind : String) (table : List (String × α)) (j : Json) : Except String α := do
  lookupEnum kind table (← asTag j)

def asOption (decode : Json → Except String α) (j : Json) : Except String (Option α) := do
  let (tag, val) ← asTagVal j
  match tag with
  | "None" =>
    .ok none
  | "Some" =>
    .ok (some (← decode val))
  | other =>
    .error s!"unexpected Option tag '{other}'"

def asList (decode : Json → Except String α) (j : Json) : Except String (List α) := do
  (← j.getArr?).toList.mapM decode

def asSet (decode : Json → Except String α) (j : Json) : Except String (List α) := do
  (← (← getField j "#set").getArr?).toList.mapM decode

def asMap (decodeK : Json → Except String κ) (decodeV : Json → Except String ν) (j : Json) :
    Except String (List (κ × ν)) := do
  (← (← getField j "#map").getArr?).toList.mapM fun pair => do
      let elems ← pair.getArr?
      if h : elems.size = 2 then
        .ok (← decodeK elems[0], ← decodeV elems[1])
      else
        .error s!"expected 2-element #map entry, got {elems.size}"

def parseTrace (content : String) : Except String (Array Json) := do
  (← getField (← Json.parse content) "states").getArr?

def actionTaken (frame : Json) : Except String String := do
  (← getField frame "mbt::actionTaken").getStr?

def nondetPicks (frame : Json) : Except String Json :=
  getField frame "mbt::nondetPicks"

def pickNat (frame : Json) (name : String) : Except String Nat := do
  match ← asOption asNat (← getField (← nondetPicks frame) name) with
  | some n =>
    .ok n
  | none =>
    .error s!"missing {name} in mbt::nondetPicks"

def pickInt (frame : Json) (name : String) : Except String Int := do
  match ← asOption asInt (← getField (← nondetPicks frame) name) with
  | some n =>
    .ok n
  | none =>
    .error s!"missing {name} in mbt::nondetPicks"

def pickBool (frame : Json) (name : String) : Except String Bool := do
  match ← asOption asBool (← getField (← nondetPicks frame) name) with
  | some b =>
    .ok b
  | none =>
    .error s!"missing {name} in mbt::nondetPicks"

def pickTag (frame : Json) (name : String) : Except String String := do
  match ← asOption asTag (← getField (← nondetPicks frame) name) with
  | some t =>
    .ok t
  | none =>
    .error s!"missing {name} in mbt::nondetPicks"

def findMapVal [BEq κ] (m : List (κ × ν)) (k : κ) (label : String) : Except String ν :=
  match m.find? (fun p => p.1 == k) with
  | some (_, v) => .ok v
  | none => .error s!"missing key {label} in #map"

/-- Generic step-by-step trace verification loop shared across all models. -/
def checkLoop (modelName : String) (decodeState : Json → Except String σ) (isInit : σ → Bool)
    (decodeAction : Json → σ → σ → Except String α) (stepOk : α → σ → σ → Bool)
    (ctorName : α → String) (frames : Array Json) : Except String (Nat × List String) := do
  if frames.size == 0 then
    .error "empty trace"
  else
    let s0 ← decodeState frames[0]!
    if !isInit s0 then
      .error s!"frame 0 does not match {modelName}.init"
    else
      let mut prev := s0
      let mut ctors : List String := []
      for i in [1:frames.size] do
        let frame := frames[i]!
        let next ← decodeState frame
        let act ← decodeAction frame prev next
        if !stepOk act prev next then
          .error s!"step {i} ({ctorName act}): transition rejected by {modelName}.Step"
        ctors := ctorName act :: ctors
        prev := next
      .ok (frames.size - 1, ctors)

/-- Per-model trace verifier descriptor. -/
structure ModelChecker where
  name : String
  prefixes : List String
  requiredConstructors : List String
  checkTrace : Array Json → Except String (Nat × List String)

/-- Recursively collect `.itf.json` files from file or directory paths. -/
partial def collectTraceFiles (paths : List System.FilePath) : IO (List System.FilePath) := do
  let mut files : Array System.FilePath := #[]
  for p in paths do
    if ← p.isDir then
      for e in ← p.walkDir do
        if !(← e.isDir) && e.toString.endsWith ".itf.json" then
          files := files.push e
    else
      files := files.push p
  return (files.qsort (fun a b => a.toString < b.toString)).toList

def matchChecker (checkers : List ModelChecker) (file : System.FilePath) : Option ModelChecker :=
  let base := file.fileName.getD ""
  checkers.find? fun c => c.prefixes.any fun pfx => base.startsWith pfx

/-- Unified CLI entry point for verifying ITF traces across all formal models. -/
def runCLI (checkers : List ModelChecker) (args : List String) : IO UInt32 := do
  let mut requireCoverage := false
  let mut rawPaths : List System.FilePath := []
  for arg in args do
    if arg == "--require-coverage" then
      requireCoverage := true
    else
      rawPaths := rawPaths ++ [System.FilePath.mk arg]
  if rawPaths.isEmpty then
    IO.eprintln "usage: tracecheck [--require-coverage] <file-or-dir>..."
    return 2
  let files ← collectTraceFiles rawPaths
  if files.isEmpty then
    IO.eprintln "no .itf.json files found"
    return 1
  let mut seen : Std.HashMap String (Std.HashSet String) := {}
  let mut totalFiles := 0
  let mut totalSteps := 0
  for file in files do
    let some checker := matchChecker checkers file
      | continue
    let frames ←
      match parseTrace (← IO.FS.readFile file) with
      | .ok fs =>
        pure fs
      | .error e =>
        IO.eprintln s!"{file}: parse error: {e}"
        return 1
    match checker.checkTrace frames with
    | .ok (steps, ctors) =>
      totalFiles := totalFiles + 1
      totalSteps := totalSteps + steps
      let mut s := seen.getD checker.name {}
      for c in ctors do
        s := s.insert c
      seen := seen.insert checker.name s
    | .error e =>
      IO.eprintln s!"{file}: {e}"
      return 1
  if totalFiles == 0 then
    IO.eprintln "no matching .itf.json traces checked"
    return 1
  if requireCoverage then
    let mut failed := false
    for c in checkers do
      let s := seen.getD c.name {}
      let missing := c.requiredConstructors.filter fun k => !s.contains k
      if !missing.isEmpty then
        IO.eprintln s!"{c.name}: missing Step constructor coverage: {missing}"
        failed := true
    if failed then
      return 1
  IO.println s!"checked {totalFiles} traces ({totalSteps} steps)"
  return 0

end Formal.ITF
